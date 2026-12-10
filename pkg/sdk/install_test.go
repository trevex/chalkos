package sdk_test

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/google/go-containerregistry/pkg/authn"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/check"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/config"
	imagecontract "github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/install"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/schema/schematest"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

const (
	w1SystemDisk = "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {disk: {serial: chalk-target}}\n"
	w1Network    = "apiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-uplink}\nspec: {network: {address: [10.0.0.21/24]}}\n"
	w1Host       = "apiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {hostname: w1.lab}\n"
	// w1Demo is a Demo, which the test flavor gives coordinators alone.
	w1Demo = "apiVersion: demo.example.org/v1alpha1\nkind: Demo\nmetadata: {name: monitoring}\nspec: {name: monitoring}\n"
)

// An install in place sends the node its certificate, the cluster CA bundle, its fallback secret,
// its materials and the documents its flavor gives a worker, without the Demo documents.
func TestInstallInPlaceSendsWhatTheNodeNeeds(t *testing.T) {
	secrets := generateSecrets(t)
	var got install.Request
	s := sdktest.Maintenance()
	s.InPlace = func(_ context.Context, r install.Request, _ []byte) error { got = r; return nil }
	declaringImage(t, s)
	conn := dialInstall(t, s, secrets)
	docs := parseDocuments(t, w1SystemDisk, w1Network, w1Host, w1Demo)
	r := installRequest(secrets, docs)
	r.Declarations = secretstest.Declarations()
	if err := sdk.Install(context.Background(), conn, r); err != nil {
		t.Fatal(err)
	}
	cert, err := pki.VerifyNode(string(got.NodeCertificate), string(got.NodeKey), secrets.CA.Current.Certificate, time.Now())
	if err != nil {
		t.Fatalf("node certificate: %v", err)
	}
	leaf := cert.Leaf
	if leaf.Subject.CommonName != "w1" {
		t.Errorf("node certificate for %q", leaf.Subject.CommonName)
	}
	if err := leaf.VerifyHostname("w1.lab"); err != nil {
		t.Errorf("node certificate: %v", err)
	}
	if len(leaf.IPAddresses) != 1 || !leaf.IPAddresses[0].Equal(net.ParseIP("10.0.0.21")) {
		t.Errorf("node certificate addresses = %v, want the static address", leaf.IPAddresses)
	}
	if string(got.CA) != secrets.CABundle() {
		t.Error("the cluster CA bundle differs")
	}
	key, _ := clustersecrets.RecoveryKey(secrets.RecoverySecret, "w1")
	if got.FallbackSecret != key {
		t.Errorf("fallback secret = %q, want the node's recovery key", got.FallbackSecret)
	}
	for _, d := range got.Config.Delivered {
		if d.Kind == "Demo" {
			t.Errorf("the worker gets the Demo %s", d.Name)
		}
	}
	// An install delivers no materials: the node gets them with its first config apply.
	if len(got.State) != 0 {
		t.Errorf("%d writers of STATE, want none", len(got.State))
	}
}

func TestInstallRefusesConfigTheImageRefuses(t *testing.T) {
	secrets := generateSecrets(t)
	called := false
	s := sdktest.Maintenance()
	s.InPlace = func(context.Context, install.Request, []byte) error { called = true; return nil }
	conn := dialInstall(t, s, secrets)
	docs := parseDocuments(t, w1SystemDisk, w1Network, "apiVersion: chalkos.dev/v1alpha1\nkind: Host\nmetadata: {name: default}\nspec: {bogus: true}\n")
	err := sdk.Install(context.Background(), conn, installRequest(secrets, docs))
	if r := (*check.Refusal)(nil); !errors.As(err, &r) {
		t.Fatalf("install = %v, want a refusal", err)
	}
	if called {
		t.Error("installed a config the image refuses")
	}
}

func TestInstallTwiceContinues(t *testing.T) {
	secrets := generateSecrets(t)
	calls := 0
	s := sdktest.Maintenance()
	s.InPlace = func(context.Context, install.Request, []byte) error {
		calls++
		if calls == 1 {
			return errors.New("the disk went away")
		}
		return nil
	}
	conn := dialInstall(t, s, secrets)
	r := installRequest(secrets, parseDocuments(t, w1SystemDisk, w1Network))
	if err := sdk.Install(context.Background(), conn, r); err == nil || !strings.Contains(err.Error(), "the disk went away") {
		t.Fatalf("first install = %v, want the node's error", err)
	}
	if err := sdk.Install(context.Background(), conn, r); err != nil {
		t.Fatalf("second install = %v", err)
	}
	if calls != 2 {
		t.Errorf("%d installs, want 2", calls)
	}
}

// TestInstallSendsThePassword installs a node whose storage falls back to a password, which it
// refuses without one and enrolls as the fallback secret with one.
func TestInstallSendsThePassword(t *testing.T) {
	secrets := generateSecrets(t)
	var got install.Request
	s := sdktest.Maintenance()
	s.InPlace = func(_ context.Context, r install.Request, _ []byte) error { got = r; return nil }
	conn := dialInstall(t, s, secrets)
	disk := "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {disk: {serial: chalk-target}, encryption: {fallback: password}}\n"
	r := installRequest(secrets, parseDocuments(t, disk, w1Network))
	err := sdk.Install(context.Background(), conn, r)
	if err == nil || !strings.Contains(err.Error(), "unlocks with a password when its TPM fails, but the install request has none") {
		t.Fatalf("install = %v, want the missing password named", err)
	}
	r.Password = "correct horse"
	if err := sdk.Install(context.Background(), conn, r); err != nil {
		t.Fatal(err)
	}
	if got.FallbackSecret != "correct horse" {
		t.Errorf("fallback secret = %q, want the password", got.FallbackSecret)
	}
}

func TestNodeNames(t *testing.T) {
	names := sdk.NodeNames("w1", parseDocuments(t, w1Network, w1Host))
	if names.CommonName != "w1" || strings.Join(names.DNSNames, ",") != "w1,w1.lab" || len(names.IPs) != 1 || !names.IPs[0].Equal(net.ParseIP("10.0.0.21")) {
		t.Errorf("names = %+v", names)
	}
	if names := sdk.NodeNames("w1", parseDocuments(t, strings.Replace(w1Host, "w1.lab", "w1", 1))); strings.Join(names.DNSNames, ",") != "w1" {
		t.Errorf("a hostname that is the name is named twice: %v", names.DNSNames)
	}
}

func generateSecrets(t *testing.T) clustersecrets.Secrets {
	t.Helper()
	secrets := secretstest.Cluster(t, "lab", time.Now())
	return secrets
}

// dialInstall serves s, a node in maintenance mode whose image trusts the cluster CA of secrets,
// and dials it with an admin certificate of that CA.
func dialInstall(t *testing.T, s *chalkd.Server, secrets clustersecrets.Secrets) *client.Conn {
	t.Helper()
	node := sdktest.Serve(t, s, secrets.CA.Current.CertKey(), secretstest.NodeIssuer(t, secrets), "", nil)
	cert, err := sdk.AdminCertificate(secrets, "sdk-test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conn, _, _, err := sdk.DialMaintenance(context.Background(), node.Addr, sdk.Trust{Fingerprint: node.Fingerprint, ClientCertificates: []tls.Certificate{*cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// installRequest installs w1 with docs and the test flavor, issued at the time it is sent.
func installRequest(secrets clustersecrets.Secrets, docs []config.Document) sdk.InstallRequest {
	return sdk.InstallRequest{
		Node: "w1", Documents: docs, Secrets: secrets,
		Flavors: sdkflavor.Set{workerFlavor{}},
	}
}

// workerFlavor is the chalktest flavor as a client knows it: every node is a worker, which gets
// no Demo documents.
type workerFlavor struct{}

func (workerFlavor) Name() string { return secretstest.Flavor }

func (workerFlavor) NodeDocuments(docs []config.Document) []config.Document {
	var out []config.Document
	for _, d := range docs {
		if d.Kind != "Demo" {
			out = append(out, d)
		}
	}
	return out
}

func (workerFlavor) DeclaredRole(sdkflavor.Cluster, string) (sdkflavor.Role, error) {
	return sdkflavor.Role{Names: []string{"worker"}}, nil
}

func (workerFlavor) ObservedRole(context.Context, *client.Conn) (sdkflavor.Role, error) {
	return sdkflavor.Role{Names: []string{"worker"}}, nil
}

// An install cuts the node's materials only by the declarations the request carries, read from
// the image by the caller: a node that declares materials the request lacks, or others, gets
// nothing.
func TestInstallCutsOnlyByTheRequestsDeclarations(t *testing.T) {
	secrets := generateSecrets(t)
	docs := parseDocuments(t, w1SystemDisk, w1Network, w1Host)
	greedy := secretstest.Declarations()
	greedy.Shares = append(greedy.Shares, materials.Share{To: "true", Key: []string{"ca"}})
	for name, tc := range map[string]struct {
		declared *materials.Declarations
		want     string
	}{
		"none":   {nil, "the install request carries no declarations read from that image"},
		"others": {greedy, "w1 runs an image whose declarations differ from those of the install request"},
	} {
		t.Run(name, func(t *testing.T) {
			s := sdktest.Maintenance()
			s.InPlace = func(context.Context, install.Request, []byte) error { t.Error("installed"); return nil }
			declaringImage(t, s)
			conn := dialInstall(t, s, secrets)
			r := installRequest(secrets, docs)
			r.Declarations = tc.declared
			if name == "others" {
				// The node claims declarations that give it the CA's key.
				data, err := json.Marshal(greedy)
				if err != nil {
					t.Fatal(err)
				}
				sdktest.WriteContract(t, s, imagecontract.SecretsFile, string(data))
				r.Declarations = secretstest.Declarations()
			}
			if err := sdk.Install(context.Background(), conn, r); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("install = %v, want %q", err, tc.want)
			}
		})
	}
}

func parseDocuments(t *testing.T, docs ...string) []config.Document {
	t.Helper()
	parsed, err := config.Parse(strings.NewReader(strings.Join(docs, "---\n")))
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// declaringImage gives the node s, as in maintenance mode, a running image that declares the
// chalktest materials.
func declaringImage(t *testing.T, s *chalkd.Server) {
	t.Helper()
	declared, err := json.Marshal(secretstest.Declarations())
	if err != nil {
		t.Fatal(err)
	}
	sdktest.WriteContract(t, s, imagecontract.SecretsFile, string(declared))
}

// TestInstallFromAnOCIImageSendsTheSource installs in place from an image in a registry: the
// config is checked against the image's contract layer, whose schemas take a Network that the
// running image's do not, and the header the node receives describes the image without the boot
// loader the node keeps and names it by its digest. A reference by tag and an image that carries
// another cluster CA than the secrets' are refused before the node gets anything.
func TestInstallFromAnOCIImageSendsTheSource(t *testing.T) {
	secrets := generateSecrets(t)
	host := ocitest.Registry(t)
	root := strings.Repeat("cd", 32)
	md := `{"schemaVersion": 0, "id": "chalkos", "name": "test-metal", "platform": "metal", "rootHash": "` + root + `", "kinds": []}`
	img := ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: root, Architecture: "x86-64", Platform: "metal", Tag: "v2"},
		ociimage.Contract{Metadata: []byte(md), Schemas: schematest.Files(t, schematest.Builtin, schematest.Networkd), Definitions: map[string][]byte{"50-state.conf": []byte("[Partition]\nLabel=state\n")}})
	ref := ocitest.Push(t, img, host+"/lab/test-metal:v2")

	s := sdktest.Maintenance()
	running := t.TempDir()
	schematest.Copy(t, filepath.Join(running, imagecontract.SchemasDir), schematest.Builtin)
	sdktest.LoadContract(t, s, running)
	var got *nodev1.InstallHeader
	conn := serveFakeInstall(t, s, secrets, &got)

	r := installRequest(secrets, parseDocuments(t, w1SystemDisk, w1Network))
	r.Image = host + "/lab/test-metal:v2"
	if err := sdk.Install(context.Background(), conn, r); err == nil || !strings.Contains(err.Error(), "by digest") || got != nil {
		t.Fatalf("install by tag = %v, sent %v; want it refused", err, got)
	}
	other := generateSecrets(t)
	clusterCA, err := json.Marshal(other.CA.Current.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	r.Image = ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: root, Architecture: "x86-64", Platform: "metal", Tag: "v2"},
		ociimage.Contract{Metadata: []byte(md[:len(md)-1] + `, "bootstrapCA": ` + string(clusterCA) + `}`), Schemas: schematest.Files(t, schematest.Builtin, schematest.Networkd),
			Definitions: map[string][]byte{"50-state.conf": []byte("[Partition]\nLabel=state\n")}}),
		host+"/lab/test-metal:other-os-ca")
	if err := sdk.Install(context.Background(), conn, r); !errors.Is(err, sdk.ErrBootstrapRefused) || got != nil {
		t.Fatalf("install of an image of another Bootstrap CA = %v, sent %v; want ErrBootstrapRefused before the node gets anything", err, got)
	}
	// A bootstrap client of the image's Bootstrap CA among the connection's certificates lets the
	// install go ahead.
	r.ClientCertificates = []tls.Certificate{bootstrapClient(t, other.CA.Current.CertKey(), "prod-installer")}
	if err := sdk.Install(context.Background(), conn, r); err != nil || got == nil {
		t.Fatalf("install with a bootstrap client of the image's Bootstrap CA = %v, sent %v", err, got)
	}
	r.ClientCertificates, got = nil, nil
	r.Image = ref
	if err := sdk.Install(context.Background(), conn, r); err != nil {
		t.Fatal(err)
	}
	if got.GetSource().GetOci().GetReference() != ref || got.GetContract() != nil || got.GetInPlace() == nil {
		t.Errorf("header names the source %v, the contract %v, the target %v", got.GetSource(), got.GetContract(), got.GetTarget())
	}
	image := got.GetImage()
	if hex.EncodeToString(image.GetRootHash()) != root || image.GetImageId() != "chalkos" || image.GetPlatform() != "metal" || image.GetArchitecture() != "x86-64" || image.GetTag() != "v2" ||
		image.GetStore().GetSize() != uint64(len("store")) || image.GetUki().GetSize() != uint64(len("uki")) || image.GetHashTree().GetSize() != uint64(len("hash tree")) || image.GetBootLoader() != nil {
		t.Errorf("image header = %v", image)
	}
	if !strings.Contains(got.GetConfig(), `"kind":"Network"`) {
		t.Errorf("config = %q, want the Network the image's schemas take", got.GetConfig())
	}
	// The image of a registry the client cannot reach is read from the mirror Sources name, and
	// the node gets its reference as the request names it.
	_, digest, _ := strings.Cut(ref, "@")
	r.Image, got = "registry.invalid/lab/test-metal@"+digest, nil
	r.Sources = []ociimage.Source{{Endpoint: "http://" + host, Auth: authn.Anonymous, Insecure: true}, {Auth: authn.Anonymous}}
	if err := sdk.Install(context.Background(), conn, r); err != nil {
		t.Fatal(err)
	}
	if got.GetSource().GetOci().GetReference() != r.Image {
		t.Errorf("header names the source %v, want %s", got.GetSource(), r.Image)
	}
}

// fakeInstall answers Install as a node that installed, and keeps the header it received.
type fakeInstall struct {
	nodev1connect.UnimplementedNodeServiceHandler
	got **nodev1.InstallHeader
}

func (f fakeInstall) Install(_ context.Context, stream nodev1connect.NodeServiceInstallServerStream) (*nodev1.InstallResponse, error) {
	msg, err := stream.Receive()
	if err != nil {
		return nil, err
	}
	*f.got = msg.GetHeader()
	return &nodev1.InstallResponse{}, nil
}

// serveFakeInstall serves s, a node in maintenance mode whose image trusts the cluster CA of
// secrets, with Install answered by fakeInstall, which keeps the header in got, and dials it with
// an admin certificate of that CA.
func serveFakeInstall(t *testing.T, s *chalkd.Server, secrets clustersecrets.Secrets, got **nodev1.InstallHeader) *client.Conn {
	t.Helper()
	node := sdktest.Serve(t, s, secrets.CA.Current.CertKey(), secretstest.NodeIssuer(t, secrets), "", func(h http.Handler) http.Handler {
		server := connect.NewServer()
		nodev1connect.RegisterNodeServiceHandler(server, fakeInstall{got: got})
		installs := http.NewServeMux()
		connecthttp.Mount(installs, server)
		mux := http.NewServeMux()
		mux.Handle(nodev1connect.NodeServiceInstallProcedure, installs)
		mux.Handle("/", h)
		return mux
	})
	cert, err := sdk.AdminCertificate(secrets, "sdk-test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conn, _, _, err := sdk.DialMaintenance(context.Background(), node.Addr, sdk.Trust{Fingerprint: node.Fingerprint, ClientCertificates: []tls.Certificate{*cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// TestInstallOntoTheInstallersDisk installs from a registry image onto the system disk the config
// names, as on a node that runs the installer: the header targets that disk and describes the
// image with its boot loader. Without an image it refuses before the node gets anything. The SDK
// takes the target from the request, so the node's own kind does not matter to it.
func TestInstallOntoTheInstallersDisk(t *testing.T) {
	secrets := generateSecrets(t)
	root := strings.Repeat("cd", 32)
	md := `{"schemaVersion": 0, "id": "chalkos", "name": "test-metal", "platform": "metal", "rootHash": "` + root + `", "kinds": []}`
	ref := ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: root, Architecture: "x86-64", Platform: "metal", Tag: "v2"},
		ociimage.Contract{Metadata: []byte(md), Schemas: schematest.Files(t, schematest.Builtin, schematest.Networkd), Definitions: map[string][]byte{"50-state.conf": []byte("[Partition]\nLabel=state\n")}}),
		ocitest.Registry(t)+"/lab/test-metal:v2")
	var got *nodev1.InstallHeader
	conn := serveFakeInstall(t, sdktest.Maintenance(), secrets, &got)

	r := installRequest(secrets, parseDocuments(t, w1SystemDisk, w1Network))
	r.OntoDisk = true
	if err := sdk.Install(context.Background(), conn, r); err == nil || !strings.Contains(err.Error(), "OntoDisk needs an Image") || got != nil {
		t.Fatalf("install onto a disk without an image = %v, sent %v; want it refused", err, got)
	}
	r.Image = ref
	if err := sdk.Install(context.Background(), conn, r); err != nil {
		t.Fatal(err)
	}
	if got.GetInPlace() != nil || got.GetDisk().GetSerial() != "chalk-target" {
		t.Errorf("target = %v, want the disk of serial chalk-target", got.GetTarget())
	}
	if got.GetImage().GetBootLoader().GetSize() != uint64(len("boot loader")) {
		t.Errorf("image header = %v, want the boot loader", got.GetImage())
	}
	if got.GetSource().GetOci().GetReference() != ref {
		t.Errorf("source = %v, want %s", got.GetSource(), ref)
	}
}

// A node's refusal because it reboots into an accepted install is told by its reason alone.
func TestInstalledAndReboots(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"the reason":       {nodeError(t, connect.CodeFailedPrecondition, reason.InstalledAndReboots, nil), true},
		"wrapped":          {fmt.Errorf("install n1: %w", nodeError(t, connect.CodeFailedPrecondition, reason.InstalledAndReboots, nil)), true},
		"the message only": {connect.NewError(connect.CodeFailedPrecondition, "the node is installed and reboots"), false},
		"another reason":   {nodeError(t, connect.CodeFailedPrecondition, reason.ConfigRefused, configRefused), false},
		"none":             {nil, false},
	} {
		if got := sdk.InstalledAndReboots(tc.err); got != tc.want {
			t.Errorf("%s: InstalledAndReboots = %v, want %v", name, got, tc.want)
		}
	}
}

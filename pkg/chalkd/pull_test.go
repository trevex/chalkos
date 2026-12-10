package chalkd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/install"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/storeslot"
	"github.com/chalkos-dev/chalkos/pkg/upgrade"
)

// registryConfig is a Registry of the host with the user ci-bot and the token s3cret, which
// allows plain HTTP, as the test registries serve it, and its Secret.
func registryConfig(host string) string {
	return fmt.Sprintf(`apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: lab}
spec: {host: %q, insecure: true, username: ci-bot, password: {secretRef: {name: lab, key: token}}}
---
apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: lab}
spec: {data: {token: s3cret}}
`, host)
}

// pulledHeader pushes a small chalkos image to the registry at host and returns the header of an
// upgrade that pulls it, as chalkctl sends it.
func pulledHeader(t *testing.T, host string) *nodev1.UpgradeHeader {
	t.Helper()
	h := ocitest.Header()
	img := ocitest.Image(t, h, ocitest.Contract())
	ref := ocitest.Push(t, img, host+"/lab/node-metal:v1")
	part := func(data string) *nodev1.ImagePart {
		sum := sha256.Sum256([]byte(data))
		return &nodev1.ImagePart{Size: uint64(len(data)), Sha256: sum[:]}
	}
	return &nodev1.UpgradeHeader{
		Image: &nodev1.ImageHeader{ImageId: "chalkos", Platform: "metal", Architecture: "x86-64", RootHash: bytes.Repeat([]byte{0xab}, 32),
			Store: part("store"), HashTree: part("hash tree"), Uki: part("uki")},
		Source: &nodev1.ImageSource{Source: &nodev1.ImageSource_Oci{Oci: &nodev1.RegistryImage{Reference: ref}}},
	}
}

// TestUpgradePullsTheImage pulls the image an upgrade names in a registry, with the credentials of
// the Registry of its host in the config the upgrade delivers, or else in the running config, and
// anonymously without one, which a registry that asks for credentials refuses. It pulls over
// HTTPS alone unless the Registry allows plain HTTP. An image whose
// header is not the upgrade's is refused. The installation reads the store, hash tree and UKI as
// it reads them from chunks; failures name the reference.
func TestUpgradePullsTheImage(t *testing.T) {
	c := newCreds(t)
	host := ocitest.AuthRegistry(t, "ci-bot", "s3cret")
	header := pulledHeader(t, host)
	ref := header.GetSource().GetOci().GetReference()
	for _, tc := range []struct {
		name, running, pending, config, platform, want string
	}{
		{name: "with the running config's Registry", running: registryConfig(host)},
		{name: "with the delivered config's Registry", config: registryConfig(host)},
		{name: "with the delivered config's Registry over the running one's", running: registryConfig("other.example"), config: registryConfig(host)},
		{name: "not with the running config's Registry when the upgrade delivers config", running: registryConfig(host), config: registryConfig("other.example"), want: "plain HTTP to " + host + " is refused"},
		{name: "with the pending config's Registry over the running one's", running: registryConfig("other.example"), pending: registryConfig(host)},
		{name: "not with the pending config's Registry when the upgrade delivers config", pending: registryConfig(host), config: registryConfig("other.example"), want: "plain HTTP to " + host + " is refused"},
		{name: "anonymously", running: fmt.Sprintf("apiVersion: oci.chalkos.dev/v1alpha1\nkind: Registry\nmetadata: {name: lab}\nspec: {host: %q, insecure: true}\n", host), want: "UNAUTHORIZED"},
		{name: "over HTTPS alone without a Registry", want: "plain HTTP to " + host + " is refused: set insecure: true"},
		{name: "over HTTPS alone without insecure", running: strings.Replace(registryConfig(host), "insecure: true, ", "", 1), want: "plain HTTP to " + host + " is refused: set insecure: true"},
		{name: "another header", running: registryConfig(host), platform: "kvm", want: "its header describes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := proto.Clone(header).(*nodev1.UpgradeHeader)
			if tc.platform != "" {
				h.Image.Platform = tc.platform
			}
			got, err := upgradeWith(t, c, h, tc.running, tc.pending, tc.config)
			if tc.want == "" && (err != nil || string(got) != "storehash treeuki") {
				t.Errorf("upgrade = %v, received %q", err, got)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), ref)) {
				t.Errorf("upgrade = %v, want an error naming %s and %q", err, ref, tc.want)
			}
		})
	}
}

// upgradeWith runs an upgrade of header, which pulls its image, on a node whose running config is
// running and whose pending config is pending, when given, delivering cfg, and returns what the
// installation read and the upgrade's error.
func upgradeWith(t *testing.T, c creds, header *nodev1.UpgradeHeader, running, pending, cfg string) ([]byte, error) {
	t.Helper()
	s, _ := configServer(t)
	if running != "" {
		docs, err := config.Parse(strings.NewReader(running))
		if err != nil {
			t.Fatal(err)
		}
		if err := slot.Write(slotOf(t, s), slot.Stored{Delivered: docs, Documents: docs, Version: "v1"}); err != nil {
			t.Fatal(err)
		}
	}
	if pending != "" {
		if err := slot.Write(slot.Pending(s.Loader.Slots), slot.Stored{Delivered: parseConfig(t, pending), Version: "p1"}); err != nil {
			t.Fatal(err)
		}
	}
	var got []byte
	fakeImageSlots(t, s).install = func(_ context.Context, _ upgrade.Header, _, _ string, _ bool, r io.Reader) (upgrade.Result, imageConfig, error) {
		var err error
		got, err = io.ReadAll(r)
		return upgrade.Result{Entry: "chalkos_2+3.efi"}, imageConfig{}, err
	}
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleAdmin])
	h := proto.Clone(header).(*nodev1.UpgradeHeader)
	h.Config = cfg
	stream := openUpgrade(t, conn)
	_, err := sendAll(t, stream, &nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Header{Header: h}})
	return got, err
}

// mirrorConfig is a Mirror of the registry whose one endpoint is http://endpoint, and a Registry
// of the endpoint's host that allows plain HTTP to it unless the config gives one already.
func mirrorConfig(registry, endpoint string, withRegistry bool) string {
	s := fmt.Sprintf("---\napiVersion: oci.chalkos.dev/v1alpha1\nkind: Mirror\nmetadata: {name: lab}\nspec: {registry: %q, endpoints: [\"http://%s\"]}\n", registry, endpoint)
	if withRegistry {
		s += fmt.Sprintf("---\napiVersion: oci.chalkos.dev/v1alpha1\nkind: Registry\nmetadata: {name: mirror}\nspec: {host: %q, insecure: true}\n", endpoint)
	}
	return s
}

// TestUpgradePullsThroughAMirror pulls through the endpoint of the Mirror of the image's registry
// with the Registry of the endpoint's host, passes over an endpoint without the image for the
// registry, and does not send the mirrored registry's credentials to an endpoint.
func TestUpgradePullsThroughAMirror(t *testing.T) {
	c := newCreds(t)
	host := ocitest.AuthRegistry(t, "ci-bot", "s3cret")
	header := pulledHeader(t, host)
	ref := header.GetSource().GetOci().GetReference()
	mirrored := proto.Clone(header).(*nodev1.UpgradeHeader)
	mirroredRef := "mirrored.invalid/" + strings.SplitN(ref, "/", 2)[1]
	mirrored.Source.GetOci().Reference = mirroredRef
	empty := ocitest.Registry(t)
	for _, tc := range []struct {
		name   string
		header *nodev1.UpgradeHeader
		config string
		want   string
	}{
		// The endpoint authenticates with its own Registry; the registry it mirrors does not resolve.
		{"through the endpoint with its Registry", mirrored, registryConfig(host) + mirrorConfig("mirrored.invalid", host, false), ""},
		// An endpoint without the image is passed over for the registry.
		{"past an endpoint without the image", header, registryConfig(host) + mirrorConfig(host, empty, true), ""},
		// The mirrored registry's credentials do not go to the endpoint.
		{"not with the mirrored registry's credentials", mirrored,
			strings.Replace(registryConfig("mirrored.invalid"), "insecure: true, ", "", 1) + mirrorConfig("mirrored.invalid", host, true), "UNAUTHORIZED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := upgradeWith(t, c, tc.header, "", "", tc.config)
			if tc.want == "" && (err != nil || string(got) != "storehash treeuki") {
				t.Errorf("upgrade = %v, received %q", err, got)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), mirroredRef) ||
				!strings.Contains(err.Error(), "after the mirror http://"+host+": ")) {
				t.Errorf("upgrade = %v, want an error naming %s, the mirror and %q", err, mirroredRef, tc.want)
			}
		})
	}
}

// clusterRegistryConfig is a Mirror of mirrored.invalid whose endpoint is the API root
// /v2/mirrored.invalid at host, over HTTPS, as the chalkos-k8s cluster registry serves a mirrored
// host's images, and the Registry of host with spec.
func clusterRegistryConfig(host, spec string) string {
	return fmt.Sprintf(`apiVersion: oci.chalkos.dev/v1alpha1
kind: Mirror
metadata: {name: lab}
spec: {registry: mirrored.invalid, endpoints: ["https://%s/v2/mirrored.invalid"]}
---
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: cluster}
spec: {host: %q%s}
`, host, host, spec)
}

// TestUpgradePullsFromTheClusterRegistry pulls through a mirror that serves a certificate of the
// cluster CA and reads only for a certificate of it, as the chalkos-k8s cluster registry does:
// with ca: cluster and clientCertificate: cluster the node verifies it by its cluster CAs and
// presents its node certificate. Without either the mirror is passed over.
func TestUpgradePullsFromTheClusterRegistry(t *testing.T) {
	c := newCreds(t)
	plain := ocitest.Registry(t)
	header := pulledHeader(t, plain+"/mirrored.invalid")
	ref := "mirrored.invalid/" + strings.TrimPrefix(header.GetSource().GetOci().GetReference(), plain+"/mirrored.invalid/")
	header.Source.GetOci().Reference = ref
	mirror, _, clients := ocitest.TLSRegistry(t, c.ca, plain)
	for _, tc := range []struct{ name, spec, want string }{
		{"with the cluster CAs and the node certificate", ", ca: cluster, clientCertificate: cluster", ""},
		{"without the node certificate", ", ca: cluster", "certificate required"},
		{"without the cluster CAs", ", clientCertificate: cluster", "certificate signed by unknown authority"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := upgradeWith(t, c, header, "", "", clusterRegistryConfig(mirror, tc.spec))
			if tc.want == "" && (err != nil || string(got) != "storehash treeuki") {
				t.Errorf("upgrade = %v, received %q", err, got)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), ref)) {
				t.Errorf("upgrade = %v, want an error naming %s and %q", err, ref, tc.want)
			}
		})
	}
	if _, ok := clients.Load("n1"); !ok {
		t.Error("the mirror saw no certificate of the node n1")
	}
}

// TestUpgradePullsNothingForAnImageItHolds contacts no registry for an image that runs or boots
// next already: the installation reads nothing of the stream.
func TestUpgradePullsNothingForAnImageItHolds(t *testing.T) {
	c := newCreds(t)
	host, manifests := ocitest.CountingRegistry(t)
	header := pulledHeader(t, host)
	before := manifests.Load()
	s, _ := newTestServer(t, normal, vda)
	fakeImageSlots(t, s).install = func(context.Context, upgrade.Header, string, string, bool, io.Reader) (upgrade.Result, imageConfig, error) {
		return upgrade.Result{AlreadyInstalled: true}, imageConfig{}, nil
	}
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleOperator])
	stream := openUpgrade(t, conn)
	resp, err := sendAll(t, stream, &nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Header{Header: header}})
	if err != nil || !resp.GetAlreadyInstalled() {
		t.Fatalf("upgrade = %v, %v", resp, err)
	}
	if n := manifests.Load() - before; n != 0 {
		t.Errorf("fetched %d manifests", n)
	}
}

// TestUpgradeRefusesChunksOfAPull refuses an upgrade that names its image in a registry and
// streams chunks too.
func TestUpgradeRefusesChunksOfAPull(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	fakeImageSlots(t, s).forbidChanges()
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleOperator])
	stream, err := conn.Upgrade(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	stream.Send(&nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Header{Header: pulledHeader(t, ocitest.Registry(t))}})
	stream.Send(&nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Chunk{Chunk: &nodev1.ImageChunk{Data: []byte("store")}}})
	if _, err := stream.CloseAndReceive(); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "an upgrade that pulls its image carries no chunks") {
		t.Errorf("upgrade = %v", err)
	}
}

// TestUpgradePullFailsInternallyWithoutTheRunningConfig answers an upgrade that pulls without
// config with an internal error when the running config cannot be read.
func TestUpgradePullFailsInternallyWithoutTheRunningConfig(t *testing.T) {
	c := newCreds(t)
	s, _ := configServer(t)
	slot := slotOf(t, s)
	if err := os.RemoveAll(slot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(slot, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeImageSlots(t, s).forbidChanges()
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleOperator])
	stream, err := conn.Upgrade(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	stream.Send(&nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Header{Header: pulledHeader(t, ocitest.Registry(t))}})
	if _, err := stream.CloseAndReceive(); connect.CodeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "read the running image's config slot") {
		t.Errorf("upgrade = %v", err)
	}
}

// imagePart is the size and SHA-256 of a part's data.
func imagePart(data string) *nodev1.ImagePart {
	sum := sha256.Sum256([]byte(data))
	return &nodev1.ImagePart{Size: uint64(len(data)), Sha256: sum[:]}
}

// pulledInstall pushes a small chalkos image, whose contract holds the fixture schemas, a repart
// definition and the chalktest flavor's facts, to the registry at host. It returns the header of an
// install from the installer that pulls the image, as chalkctl sends it, with endpointConfig and
// the documents given.
func pulledInstall(t *testing.T, host, docs string) *nodev1.InstallHeader {
	t.Helper()
	root := strings.Repeat("ab", 32)
	md := `{"schemaVersion": 0, "id": "chalkos", "name": "worker-metal", "platform": "metal", "rootHash": "` + root + `", "kinds": []}`
	img := ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: root, Architecture: "x86-64", Platform: "metal"},
		ociimage.Contract{Metadata: []byte(md), Schemas: fixtureSchemas(t), Definitions: map[string][]byte{"50-state.conf": []byte("[Partition]\nLabel=state\n")}, FlavorFacts: []byte(`{"version": 1}`)})
	ref := ocitest.Push(t, img, host+"/lab/worker-metal:v1")
	h := header(t, &nodev1.InstallHeader_Disk{Disk: &nodev1.DiskReference{Serial: "chalk-target"}})
	h.Config = endpointConfig + "---\n" + docs
	h.Image = &nodev1.ImageHeader{ImageId: "chalkos", Platform: "metal", Architecture: "x86-64", RootHash: bytes.Repeat([]byte{0xab}, 32),
		Store: imagePart("store"), HashTree: imagePart("hash tree"), Uki: imagePart("uki"), BootLoader: imagePart("boot loader")}
	h.Origin = &nodev1.InstallHeader_Source{Source: &nodev1.ImageSource{Source: &nodev1.ImageSource_Oci{Oci: &nodev1.RegistryImage{Reference: ref}}}}
	return h
}

// TestInstallPullsTheImage has the installer pull the image an install names in a registry, with
// the credentials of the Registry of its host in the config the install delivers. It reads the
// store, hash tree, UKI and boot loader as it reads them from chunks, and takes the repart
// definitions, schemas and flavor facts from the image's contract layer, which it translates the
// config with to lay the target out.
func TestInstallPullsTheImage(t *testing.T) {
	host := ocitest.AuthRegistry(t, "ci-bot", "s3cret")
	s, _ := newTestServer(t, maintenance, vda)
	s.Installer = true
	var got install.PartsRequest
	var pulled []byte
	s.FromParts = func(_ context.Context, req install.PartsRequest) error {
		got = req
		var err error
		pulled, err = io.ReadAll(req.Parts)
		return err
	}
	if err := sendInstall(t, s, pulledInstall(t, host, registryConfig(host)), nil); err != nil {
		t.Fatal(err)
	}
	if string(pulled) != "storehash treeukiboot loader" || got.Image.BootLoader.Size != int64(len("boot loader")) {
		t.Errorf("pulled %q for %+v", pulled, got.Image)
	}
	if !reflect.DeepEqual(got.SystemDefinitions, map[string]string{"50-state.conf": "[Partition]\nLabel=state\n"}) {
		t.Errorf("definitions = %v", got.SystemDefinitions)
	}
	if got.Section.Disks[storage.SystemDisk].Ref.Path != "/dev/vda" {
		t.Errorf("section = %+v, want the one the config gives", got.Section)
	}
}

// TestInstallPullsFromTheClusterRegistry is TestUpgradePullsFromTheClusterRegistry for an
// install, whose node has the cluster CAs and the node certificate of the install header alone.
func TestInstallPullsFromTheClusterRegistry(t *testing.T) {
	clusterCA, err := testClusterCA()
	if err != nil {
		t.Fatal(err)
	}
	plain := ocitest.Registry(t)
	mirror, _, clients := ocitest.TLSRegistry(t, clusterCA, plain)
	s, _ := newTestServer(t, maintenance, vda)
	s.Installer = true
	var pulled []byte
	s.FromParts = func(_ context.Context, req install.PartsRequest) error {
		var err error
		pulled, err = io.ReadAll(req.Parts)
		return err
	}
	h := pulledInstall(t, plain+"/mirrored.invalid", clusterRegistryConfig(mirror, ", ca: cluster, clientCertificate: cluster"))
	h.GetSource().GetOci().Reference = "mirrored.invalid/" + strings.TrimPrefix(h.GetSource().GetOci().GetReference(), plain+"/mirrored.invalid/")
	node, err := pki.IssueNode(testNodeIssuer(t), pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h.NodeCertificate, h.NodeKey = []byte(node.Certificate), []byte(node.Key)
	if err := sendInstall(t, s, h, nil); err != nil {
		t.Fatal(err)
	}
	if string(pulled) != "storehash treeukiboot loader" {
		t.Errorf("pulled %q", pulled)
	}
	if _, ok := clients.Load("n1"); !ok {
		t.Error("the mirror saw no certificate of the node n1")
	}
}

// TestInstallPassesOverAStoreItHolds lets the install pass over the store and hash tree of a
// pulled image without fetching them, as it does for a slot an earlier attempt wrote.
func TestInstallPassesOverAStoreItHolds(t *testing.T) {
	host, served := ocitest.ServedBlobs(t)
	s, _ := newTestServer(t, maintenance, vda)
	s.Installer = true
	var rest []byte
	s.FromParts = func(_ context.Context, req install.PartsRequest) error {
		if _, ok := req.Parts.(storeslot.Skipper); !ok {
			return errors.New("the pulled parts cannot be passed over")
		}
		if err := storeslot.Skip(req.Image.Image, req.Parts); err != nil {
			return err
		}
		var err error
		rest, err = io.ReadAll(req.Parts)
		return err
	}
	if err := sendInstall(t, s, pulledInstall(t, host, fmt.Sprintf("apiVersion: oci.chalkos.dev/v1alpha1\nkind: Registry\nmetadata: {name: lab}\nspec: {host: %q, insecure: true}\n", host)), nil); err != nil {
		t.Fatal(err)
	}
	if string(rest) != "ukiboot loader" {
		t.Errorf("after the store: %q", rest)
	}
	for _, part := range []string{"store", "hash tree"} {
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(part)))
		if _, ok := served.Load(digest); ok {
			t.Errorf("fetched the %s, %s", part, digest)
		}
	}
	uki := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("uki")))
	if _, ok := served.Load(uki); !ok {
		t.Errorf("did not fetch the UKI, %s", uki)
	}
}

// TestInstallRefusesAPull refuses an install that pulls its image with the image's contract or
// chunks of its own, in place without the image's header or with a boot loader, without
// credentials the registry accepts, or of another image than the header's. Each refusal comes
// before the disk is touched; a registry's refusal names the reference.
func TestInstallRefusesAPull(t *testing.T) {
	host := ocitest.AuthRegistry(t, "ci-bot", "s3cret")
	for name, tc := range map[string]struct {
		edit    func(*nodev1.InstallHeader)
		chunk   bool
		code    connect.Code
		want    string
		inPlace bool
	}{
		"without a reference":                 {edit: func(h *nodev1.InstallHeader) { h.GetSource().GetOci().Reference = "" }, code: connect.CodeInvalidArgument, want: "names no image in a registry"},
		"without config":                      {edit: func(h *nodev1.InstallHeader) { h.Config = "" }, code: connect.CodeInvalidArgument, want: "the header delivers no config"},
		"without a boot loader":               {edit: func(h *nodev1.InstallHeader) { h.Image.BootLoader = nil }, code: connect.CodeInvalidArgument, want: "brings no boot loader"},
		"of an invalid image":                 {edit: func(h *nodev1.InstallHeader) { h.Image.ImageId = "" }, code: connect.CodeInvalidArgument, want: "the image: the image's ID and platform are required"},
		"with chunks":                         {chunk: true, code: connect.CodeInvalidArgument, want: "an install that pulls its image carries no chunks"},
		"in place without the image's header": {inPlace: true, edit: func(h *nodev1.InstallHeader) { h.Image = nil }, code: connect.CodeInvalidArgument, want: "the header describes no image"},
		"in place with a boot loader":         {inPlace: true, code: connect.CodeInvalidArgument, want: "an install in place keeps the node's boot loader"},
		"with a reference by tag":             {edit: func(h *nodev1.InstallHeader) { h.GetSource().GetOci().Reference = host + "/lab/worker-metal:v1" }, code: connect.CodeInvalidArgument, want: "is no image reference by digest"},
		"with bad Registry documents": {edit: func(h *nodev1.InstallHeader) {
			h.Config = endpointConfig + "---\n" + strings.Replace(registryConfig(host), "key: token", "key: other", 1)
		}, code: connect.CodeInvalidArgument, want: "the Registry and Mirror documents"},
		"without credentials": {edit: func(h *nodev1.InstallHeader) {
			h.Config = endpointConfig + "---\n" + strings.Replace(registryConfig(host), "s3cret", "wrong", 1)
		}, code: connect.CodeFailedPrecondition, want: "install: pull "},
		"over HTTPS alone without a Registry": {edit: func(h *nodev1.InstallHeader) { h.Config = endpointConfig }, code: connect.CodeFailedPrecondition, want: "plain HTTP to " + host + " is refused"},
		"another header":                      {edit: func(h *nodev1.InstallHeader) { h.Image.Platform = "kvm" }, code: connect.CodeFailedPrecondition, want: "its header describes"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestServer(t, maintenance, vda)
			s.Installer = !tc.inPlace
			s.FromParts = func(context.Context, install.PartsRequest) error { t.Error("installed onto the disk"); return nil }
			s.InPlace = func(context.Context, install.Request, []byte) error { t.Error("installed in place"); return nil }
			h := pulledInstall(t, host, registryConfig(host))
			if tc.inPlace {
				h.Target = &nodev1.InstallHeader_InPlace{InPlace: &nodev1.InPlace{}}
			}
			if tc.edit != nil {
				tc.edit(h)
			}
			var chunks []byte
			if tc.chunk {
				chunks = []byte("store")
			}
			err := sendInstall(t, s, h, chunks)
			if err == nil {
				t.Fatalf("install succeeded, want %v and %q", tc.code, tc.want)
			}
			if connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("install = %v, want %v and %q", err, tc.code, tc.want)
			}
			if tc.code == connect.CodeFailedPrecondition && !strings.Contains(err.Error(), "install: pull "+h.GetSource().GetOci().GetReference()) {
				t.Errorf("install = %v, want the reference named", err)
			}
		})
	}
}

package chalkd

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/api/kubernetes/v1/kubernetesv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/api/node/v1/nodev1connect"
	routerv1 "github.com/trevex/chalkos/pkg/api/router/v1"
	"github.com/trevex/chalkos/pkg/api/router/v1/routerv1connect"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	"github.com/trevex/chalkos/pkg/chalkd/flavor/flavortest"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/config/slot"
	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/facts"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/imagecheck"
	"github.com/trevex/chalkos/pkg/install"
	"github.com/trevex/chalkos/pkg/nodeconfig"
	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/reason"
	"github.com/trevex/chalkos/pkg/rules"
	"github.com/trevex/chalkos/pkg/secureboot"
	"github.com/trevex/chalkos/pkg/storage/storagetest"
	"github.com/trevex/chalkos/pkg/tool/tooltest"
	"github.com/trevex/chalkos/pkg/upgrade"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// systemPin and extraPin are the disks.json entries that pin vda as the disk system and vdb as
// extra, with their partitions' PARTUUIDs by name.
func systemPin(partitions map[string]string) string {
	return `"system": {"ref": "/dev/vda", "identity": {"path": "pci-0000:00:04.0", "size": 17179869184, "type": "hdd"}, "partitions": ` + partitionsJSON(partitions) + `}`
}

func extraPin(partitions map[string]string) string {
	return `"extra": {"ref": {"serial": "chalk-extra"}, "identity": {"serial": "chalk-extra", "path": "pci-0000:00:05.0", "size": 17179869184, "type": "hdd"}, "partitions": ` + partitionsJSON(partitions) + `}`
}

func partitionsJSON(partitions map[string]string) string {
	if partitions == nil {
		return "{}"
	}
	data, err := json.Marshal(partitions)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// writePins writes the server's disks.json with the pins.
func writePins(t *testing.T, s *Server, pins ...string) {
	t.Helper()
	write(t, filepath.Join(s.Paths.StateDir, "storage", "disks.json"), `{"disks": {`+strings.Join(pins, ", ")+`}}`)
}

var (
	vda = storagetest.Disk{Name: "vda", Devnum: "253:0", Props: map[string]string{"ID_PATH": "pci-0000:00:04.0"}}
	vdb = storagetest.Disk{Name: "vdb", Devnum: "253:16", Props: map[string]string{"ID_PATH": "pci-0000:00:05.0", "ID_SERIAL": "chalk-extra"}}
)

// stayUp is a reboot or shutdown of a test node that does not start, so the node keeps serving
// and its change locks stay free.
func stayUp() error { return errors.New("the test node stays up") }

// newTestServer returns a server in the mode whose paths point at fixture trees: vda is the
// boot disk and carries VAR as vda7.
func newTestServer(t *testing.T, mode nodev1.Mode, disks ...storagetest.Disk) (*Server, *tooltest.Runner) {
	t.Helper()
	root := t.TempDir()
	h := storagetest.NewHost(t, "vda", disks...)
	if err := os.MkdirAll(filepath.Join(h.DevRoot, "disk", "chalk-boot"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &tooltest.Runner{}
	s := &Server{
		Mode:      mode,
		Paths:     PathsUnder(root),
		Run:       r,
		Host:      h,
		InPlace:   func(context.Context, install.Request, []byte) error { return errors.New("no install expected") },
		FromParts: func(context.Context, install.PartsRequest) error { return errors.New("no install expected") },
		Journal: func(context.Context, *nodev1.LogsRequest) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("")), nil
		},
		RebootNode:   stayUp,
		PowerOffNode: stayUp,
		// Tests never read the host's file systems.
		Statfs: func(string) (uint64, uint64, error) { return 0, 0, errors.New("no file system to read") },
		// The node reboots or powers off before it answers, so a test sees whether it did once
		// the call returned.
		AfterResponse: func(f func()) { f() },
	}
	s.Loader = nodeconfig.LoaderUnder(root)
	s.Loader.Render.Run = outputs.Direct{}
	s.Loader.SetHostname = func(string) error { return nil }
	s.Loader.Contract = &contract.Contract{Dir: filepath.Join(root, "etc")}
	osCA, err := testOSCA()
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(s.Paths.StateDir, "chalkd", CAFile), osCA.Certificate)
	write(t, s.Paths.MountInfo, "30 1 0:27 / / rw - tmpfs tmpfs rw\n")
	write(t, s.Paths.Cmdline, "init=/x usrhash="+runningRoot+"\n")
	write(t, s.Paths.OSRelease, "IMAGE_ID=chalkos\nIMAGE_VERSION=\"\"\nCHALKOS_IMAGE=worker-metal\nCHALKOS_PLATFORM=metal\n")
	writeSchemas(t, s)
	s.Facts = storageFacts{s}
	// An image that does not run checks its config with s's own code, in the test's process.
	s.CheckImage = imagecheck.Local{Check: s.Check}
	writeFacts(t, s, "")
	writeServices(t, s, "{}")
	writeEffects(t, s, "{}")
	s.Plugins = chalkdtest.Plugins(t, s, imageflavor.None)
	return s, r
}

// writeEffects declares the effects of the Kubernetes image, which the tests carry out, and those
// of extra, a JSON object of effects by name, at the test server's path. An effect of the
// Kubernetes image that runs an action of a flavor s's image does not carry is left out, as an
// image without the flavor has none; addFlavorEffects adds it once s has the flavor.
func writeEffects(t *testing.T, s *Server, extra string) {
	t.Helper()
	writeMerged(t, s, contract.EffectsFile, chalkdtest.Effects(t, s.Plugins.Flavor()), extra)
}

// addFlavorEffects adds the Kubernetes image's effects that run an action of a flavor s's image
// carries, which writeEffects left out before s had the flavor, to the effects s declares.
func addFlavorEffects(t *testing.T, s *Server) {
	t.Helper()
	var declared map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readFile(t, contractFile(s, contract.EffectsFile))), &declared); err != nil {
		t.Fatal(err)
	}
	for name, raw := range chalkdtest.Effects(t, s.Plugins.Flavor()) {
		if _, ok := declared[name]; !ok {
			declared[name] = raw
		}
	}
	data, err := json.Marshal(declared)
	if err != nil {
		t.Fatal(err)
	}
	writeContract(t, s, contract.EffectsFile, string(data))
}

// writeServices grants the kinds the Kubernetes image's units read, and those of extra, a JSON
// object of grants by unit, at the test server's path.
func writeServices(t *testing.T, s *Server, extra string) {
	t.Helper()
	var services map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readFile(t, "../../test/fixtures/kinds/services.json")), &services); err != nil {
		t.Fatal(err)
	}
	writeMerged(t, s, contract.ServicesFile, services, extra)
}

// writeMerged writes the JSON object base with the keys of extra added as the file name of s's
// contract.
func writeMerged(t *testing.T, s *Server, name string, base map[string]json.RawMessage, extra string) {
	t.Helper()
	var more map[string]json.RawMessage
	if err := json.Unmarshal([]byte(extra), &more); err != nil {
		t.Fatal(err)
	}
	maps.Copy(base, more)
	data, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	writeContract(t, s, name, string(data))
}

// contractFile is the path of the file name of the test server's contract.
func contractFile(s *Server, name string) string {
	return filepath.Join(s.Loader.Contract.Dir, name)
}

// writeContract writes the file name of the test server's contract and loads the contract again,
// as chalkd loads the running image's as it starts.
func writeContract(t *testing.T, s *Server, name, content string) {
	t.Helper()
	write(t, contractFile(s, name), content)
	reloadContract(t, s)
}

// reloadContract loads the test server's contract again from its directory.
func reloadContract(t *testing.T, s *Server) {
	t.Helper()
	c, err := contract.Load(s.Loader.Contract.Dir, contract.RenderRoot(s.Loader.Render.Root))
	if err != nil {
		t.Fatal(err)
	}
	s.Loader.Contract = c
}

// storageCommand is chalkos-storage as the test image's facts run it, from the image's store.
const storageCommand = "/nix/store/x-chalkos-storage/bin/chalkos-storage"

// storageFacts runs the commands of the storage facts in the test, as chalkos-storage facts would,
// against the test server's disks and with its runner.
type storageFacts struct{ s *Server }

func (f storageFacts) Run(ctx context.Context, c facts.Command, stdin []byte, _ int, _ io.Writer) ([]byte, error) {
	argv := c.Argv
	if len(argv) != 3 || argv[0] != storageCommand || argv[1] != "facts" {
		return nil, fmt.Errorf("the test runs no command %v", argv)
	}
	return f.s.storage().Facts(ctx, argv[2], stdin)
}

// writeFacts declares the facts of the built-in kinds' rules and effects as an image does, at
// the test server's paths; the cluster file, when given, is the one the server writes and its
// Kubernetes flavor reads.
func writeFacts(t *testing.T, s *Server, cluster string) {
	t.Helper()
	defined := map[string]facts.Definition{
		"materials": {File: filepath.Join(s.Paths.StateDir, "kubernetes", "materials.json"), Fields: []string{"kind", "materials"}},
		"recorded":  {File: filepath.Join(s.Paths.StateDir, "storage", "storage.json")},
		"disks":     {Command: []string{storageCommand, "facts", "disks"}},
		"fallback":  {Command: []string{storageCommand, "facts", "fallback"}, Inputs: []string{facts.FallbackSecret}},
	}
	if cluster != "" {
		defined["cluster"] = facts.Definition{File: cluster}
	}
	defs, err := json.Marshal(defined)
	if err != nil {
		t.Fatal(err)
	}
	writeContract(t, s, contract.FactsFile, string(defs))
}

// runningRoot is the root hash of the store the test server's node runs, as its kernel command
// line names it.
var runningRoot = strings.Repeat("ab", 32)

// slotOf is the running image's config slot.
func slotOf(t *testing.T, s *Server) string {
	t.Helper()
	dir, err := s.Loader.Slot()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// writeIdentity records identity in the running image's slot, keeping the documents it holds.
func writeIdentity(t *testing.T, s *Server, identity string) {
	t.Helper()
	dir := slotOf(t, s)
	stored, _, err := slot.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	stored.Identity = []byte(identity)
	if err := slot.Write(dir, stored); err != nil {
		t.Fatal(err)
	}
}

// readIdentity is the identity the running image's slot records.
func readIdentity(s *Server) ([]byte, error) {
	dir, err := s.Loader.Slot()
	if err != nil {
		return nil, err
	}
	stored, found, err := slot.Read(dir)
	if err == nil && !found {
		err = fs.ErrNotExist
	}
	return stored.Identity, err
}

// identityOf is the identity the running image's slot records, which must be there.
func identityOf(t *testing.T, s *Server) string {
	t.Helper()
	data, err := readIdentity(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// creds holds the OS CA, the node CA, client certificates of each role and the node certificate.
type creds struct {
	ca      pki.CertKey
	pool    *x509.CertPool
	clients map[pki.Role]*tls.Certificate
	nodeCA  pki.CertKey
	node    pki.CertKey
}

// trust is the trust bundle of a node of cluster lab with these credentials.
func (c creds) trust() *nodev1.TrustBundle {
	return &nodev1.TrustBundle{OsCa: []byte(c.ca.Certificate), Cluster: "lab", NodeCa: []byte(c.nodeCA.Certificate)}
}

func newCreds(t *testing.T) creds {
	t.Helper()
	return newCredsAt(t, time.Now())
}

// newCredsAt issues the credentials at now.
func newCredsAt(t *testing.T, now time.Time) creds {
	t.Helper()
	ca, err := pki.NewOSCA(now)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := pki.ParseCertificate([]byte(ca.Certificate))
	c := creds{ca: ca, pool: x509.NewCertPool(), clients: map[pki.Role]*tls.Certificate{}}
	c.pool.AddCert(cert)
	for _, role := range []pki.Role{pki.RoleAdmin, pki.RoleOperator, pki.RoleReader} {
		ck, err := pki.IssueClient(ca, string(role), role, time.Hour, now)
		if err != nil {
			t.Fatal(err)
		}
		pair, _ := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
		c.clients[role] = &pair
	}
	nodeCA, err := pki.NewNodeCA(ca, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	c.nodeCA = nodeCA
	if c.node, err = pki.IssueNode(nodeCA, pki.NodeNames{CommonName: "n1", DNSNames: []string{"n1"}}, now); err != nil {
		t.Fatal(err)
	}
	pair, _ := tls.X509KeyPair([]byte(c.node.Certificate), []byte(c.node.Key))
	c.clients[pki.RoleNode] = &pair
	c.clients[unknownOrganization] = clientWithOrganization(t, ca, []string{"root"})
	c.clients[noOrganization] = clientWithOrganization(t, ca, nil)
	c.clients[consoleOrganization] = clientWithOrganization(t, ca, []string{"console"})
	admin := clientWithOrganization(t, nodeCA, []string{string(pki.RoleAdmin)})
	nodeCACert, _ := pki.ParseCertificate([]byte(nodeCA.Certificate))
	admin.Certificate = append(admin.Certificate, nodeCACert.Raw)
	c.clients[nodeCAAdmin] = admin
	return c
}

// Clients whose certificates the OS CA issued without a role.
const (
	unknownOrganization = "unknown organization"
	noOrganization      = "no organization"
	// consoleOrganization names the console, which no certificate stands for.
	consoleOrganization = "console organization"
	// nodeCAAdmin holds a certificate of the node CA that names the admin role.
	nodeCAAdmin = "admin organization from the node CA"
)

// deniedEverything is what a client without a role gets in normal mode; the RPCs of the
// Kubernetes flavor, which the test image lacks, are unimplemented before any role is checked.
var deniedEverything = map[string]connect.Code{
	"Info": connect.CodePermissionDenied, "Disks": connect.CodePermissionDenied, "Contract": connect.CodePermissionDenied, "Status": connect.CodePermissionDenied,
	"Logs": connect.CodePermissionDenied, "Reboot": connect.CodePermissionDenied, "Shutdown": connect.CodePermissionDenied, "ApplyConfig": connect.CodePermissionDenied,
	"ResetVolume": connect.CodePermissionDenied, "ConfirmConfig": connect.CodePermissionDenied, "Install": connect.CodeFailedPrecondition, "Bootstrap": connect.CodeUnimplemented,
	"RenewNodeCertificate": connect.CodeUnimplemented, "RotationStep": connect.CodeUnimplemented, "Upgrade": connect.CodePermissionDenied,
	"DrainNode": connect.CodeUnimplemented, "UncordonNode": connect.CodeUnimplemented, "GetConfig": connect.CodePermissionDenied,
	"RevokeNode": connect.CodeUnimplemented, "UnrevokeNode": connect.CodeUnimplemented, "Diagnostics": connect.CodePermissionDenied,
	"RunDiagnostic": connect.CodePermissionDenied, "KubernetesStatus": connect.CodeUnimplemented, "RouterStatus": connect.CodeUnimplemented,
	"Fence": connect.CodePermissionDenied, "HookRun": connect.CodePermissionDenied,
}

// nodeRole is what a node gets in normal mode on an image without a flavor: nothing of the node
// API, and the unimplemented RPCs of the flavors, RenewNodeCertificate among them.
var nodeRole = map[string]connect.Code{
	"Info": connect.CodePermissionDenied, "Contract": connect.CodePermissionDenied, "Status": connect.CodePermissionDenied, "Reboot": connect.CodePermissionDenied, "Shutdown": connect.CodePermissionDenied,
	"ApplyConfig": connect.CodePermissionDenied, "ConfirmConfig": connect.CodePermissionDenied, "EtcdMembers": connect.CodeUnimplemented, "RenewNodeCertificate": connect.CodeUnimplemented,
	"RotationStep": connect.CodeUnimplemented, "Upgrade": connect.CodePermissionDenied, "UpgradeWithConfig": connect.CodePermissionDenied, "DrainNode": connect.CodeUnimplemented,
	"UncordonNode": connect.CodeUnimplemented, "GetConfig": connect.CodePermissionDenied, "RevokeNode": connect.CodeUnimplemented,
	"UnrevokeNode": connect.CodeUnimplemented, "Diagnostics": connect.CodePermissionDenied,
	"RunDiagnostic": connect.CodePermissionDenied, "KubernetesStatus": connect.CodeUnimplemented, "RouterStatus": connect.CodeUnimplemented,
	"Fence": connect.CodePermissionDenied, "HookRun": connect.CodePermissionDenied,
}

// clientWithOrganization issues a client certificate with the Organization given, bypassing the
// role check of pki.IssueClient.
func clientWithOrganization(t *testing.T, ca pki.CertKey, organization []string) *tls.Certificate {
	t.Helper()
	caCert, caKey, err := ca.Parse()
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "intruder", Organization: organization},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// serve starts s with its normal-mode node certificate, or a self-signed one in maintenance
// mode; clientCAs nil accepts any client.
func serve(t *testing.T, s *Server, c creds, clientCAs *x509.CertPool) string {
	t.Helper()
	cert := c.node
	if s.Mode == maintenance {
		var err error
		if cert, err = pki.SelfSigned("chalkd", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	pair, err := tls.X509KeyPair([]byte(cert.Certificate), []byte(cert.Key))
	if err != nil {
		t.Fatal(err)
	}
	s.AnyClient = clientCAs == nil
	s.ClientCAs = StaticCAs(clientCAs)
	// The node belongs to the cluster of c's node CA, so the nodes of c are its node peers.
	if s.Certificate != nil && s.Mode == normal {
		var err error
		if s.Certificate, err = LoadNodeCertificate(nodeCertificateDir(t, c)); err != nil {
			t.Fatal(err)
		}
	}
	return serveTLS(t, s.Handler(), TLSConfig(StaticCertificate(&pair), StaticCAs(clientCAs)))
}

// serveTLS serves h with the configuration as chalkd does, and returns the address. httptest's
// servers would add a certificate of their own, which TLS prefers to GetCertificate.
func serveTLS(t *testing.T, h http.Handler, cfg *tls.Config) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, TLSConfig: cfg}
	go srv.ServeTLS(ln, "", "")
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

func dial(t *testing.T, addr string, cert *tls.Certificate) *client.Conn {
	t.Helper()
	c, err := client.Dial(addr, client.Options{Verify: client.AnyCertificate(), Certificate: cert})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// sendAll sends msgs on the stream and returns the server's answer. A server may answer before it
// reads them all, which fails the sends after with io.EOF; the answer then says why.
func sendAll[Req, Res any](t *testing.T, stream interface {
	Send(*Req) error
	CloseAndReceive() (*Res, error)
}, msgs ...*Req) (*Res, error) {
	t.Helper()
	for _, m := range msgs {
		if err := stream.Send(m); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	return stream.CloseAndReceive()
}

// openUpgrade and openInstall open an Upgrade and an Install call on c.
func openUpgrade(t *testing.T, c nodev1connect.NodeServiceClient) nodev1connect.NodeServiceUpgradeClientStream {
	t.Helper()
	stream, err := c.Upgrade(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func openInstall(t *testing.T, c nodev1connect.NodeServiceClient) nodev1connect.NodeServiceInstallClientStream {
	t.Helper()
	stream, err := c.Install(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

// drain receives a stream's messages until it ends, and returns why it failed: nil when it ended
// cleanly.
func drain[T any](s interface{ Receive() (*T, error) }) error {
	for {
		if _, err := s.Receive(); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// call runs one RPC and returns its error code; 0 when it succeeded.
func call(c *client.Conn, procedure string) connect.Code {
	ctx := context.Background()
	k := kubernetesv1connect.NewKubernetesServiceClient(c.RPC())
	rt := routerv1connect.NewRouterServiceClient(c.RPC())
	var err error
	switch procedure {
	case "Info":
		_, err = c.Info(ctx, &nodev1.InfoRequest{})
	case "Status":
		_, err = c.Status(ctx, &nodev1.StatusRequest{})
	case "Reboot":
		_, err = c.Reboot(ctx, &nodev1.RebootRequest{})
	case "Shutdown":
		_, err = c.Shutdown(ctx, &nodev1.ShutdownRequest{})
	case "Fence":
		_, err = c.Fence(ctx, &nodev1.FenceRequest{})
	case "ApplyConfig":
		_, err = c.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{})
	case "RollbackConfig":
		_, err = c.RollbackConfig(ctx, &nodev1.RollbackConfigRequest{})
	case "ConfirmConfig":
		_, err = c.ConfirmConfig(ctx, &nodev1.ConfirmConfigRequest{})
	case "RollbackImage":
		_, err = c.RollbackImage(ctx, &nodev1.RollbackImageRequest{})
	case "DeactivateImage":
		_, err = c.DeactivateImage(ctx, &nodev1.DeactivateImageRequest{})
	case "ResetVolume":
		_, err = c.ResetVolume(ctx, &nodev1.ResetVolumeRequest{Volume: "data"})
	case "Contract":
		_, err = c.Contract(ctx, &nodev1.ContractRequest{})
	case "Disks":
		_, err = c.Disks(ctx, &nodev1.DisksRequest{})
	case "Bootstrap":
		_, err = k.Bootstrap(ctx, &kubernetesv1.BootstrapRequest{})
	case "EtcdMembers":
		_, err = k.EtcdMembers(ctx, &kubernetesv1.EtcdMembersRequest{})
	case "EtcdRemoveMember":
		_, err = k.EtcdRemoveMember(ctx, &kubernetesv1.EtcdRemoveMemberRequest{Member: "cp2"})
	case "EtcdLeave":
		_, err = k.EtcdLeave(ctx, &kubernetesv1.EtcdLeaveRequest{})
	case "RenewNodeCertificate":
		_, err = k.RenewNodeCertificate(ctx, &kubernetesv1.RenewNodeCertificateRequest{})
	case "RotationStep":
		_, err = k.RotationStep(ctx, &kubernetesv1.RotationStepRequest{Step: kubernetesv1.RotationStep_ROTATION_STEP_COUNT_ENCRYPTED})
	case "Logs":
		var s interface {
			Receive() (*nodev1.LogsResponse, error)
		}
		if s, err = c.Logs(ctx, &nodev1.LogsRequest{}); err == nil {
			err = drain(s)
		}
	case "SecureBootDrivers":
		_, err = c.SecureBootDrivers(ctx, &nodev1.SecureBootDriversRequest{})
	case "EnrollSecureBoot":
		_, err = c.EnrollSecureBoot(ctx, &nodev1.EnrollSecureBootRequest{})
	case "Install":
		var stream nodev1connect.NodeServiceInstallClientStream
		if stream, err = c.Install(ctx); err == nil {
			stream.Send(&nodev1.InstallRequest{})
			_, err = stream.CloseAndReceive()
		}
	case "DrainNode":
		_, err = k.DrainNode(ctx, &kubernetesv1.DrainNodeRequest{Node: "w1"})
	case "UncordonNode":
		_, err = k.UncordonNode(ctx, &kubernetesv1.UncordonNodeRequest{Node: "w1"})
	case "RevokeNode":
		_, err = k.RevokeNode(ctx, &kubernetesv1.RevokeNodeRequest{Node: "w1"})
	case "UnrevokeNode":
		_, err = k.UnrevokeNode(ctx, &kubernetesv1.UnrevokeNodeRequest{Node: "w1"})
	case "Diagnostics":
		_, err = c.Diagnostics(ctx, &nodev1.DiagnosticsRequest{})
	case "RunDiagnostic":
		// A diagnostic the test image lacks: refused after authorisation.
		var s interface {
			Receive() (*nodev1.RunDiagnosticResponse, error)
		}
		if s, err = c.RunDiagnostic(ctx, &nodev1.RunDiagnosticRequest{Name: "nope"}); err == nil {
			err = drain(s)
		}
	case "RunOperatorDiagnostic":
		// testDiagnostics's ping, which needs the operator role.
		_, _, _, err = runDiagnostic(c, "ping", map[string]string{"address": "192.0.2.1"})
	case "Routes":
		_, err = rt.Routes(ctx, &routerv1.RoutesRequest{})
	case "KubernetesStatus":
		_, err = k.Status(ctx, &kubernetesv1.StatusRequest{})
	case "RouterStatus":
		_, err = rt.Status(ctx, &routerv1.StatusRequest{})
	case "GetConfig":
		_, err = c.GetConfig(ctx, &nodev1.GetConfigRequest{})
	case "HookRun":
		// The test image declares no hooks: refused after authorisation.
		_, err = hookv1connect.NewHookServiceClient(c.RPC()).Run(ctx, &hookv1.RunRequest{Hook: "none"})
	case "UpgradeWithConfig":
		// A header with config and no image: refused for its role before it is read further.
		var stream nodev1connect.NodeServiceUpgradeClientStream
		if stream, err = c.Upgrade(ctx); err == nil {
			stream.Send(&nodev1.UpgradeRequest{Message: &nodev1.UpgradeRequest_Header{Header: &nodev1.UpgradeHeader{Config: "kind: Node"}}})
			_, err = stream.CloseAndReceive()
		}
	case "Upgrade":
		var stream nodev1connect.NodeServiceUpgradeClientStream
		if stream, err = c.Upgrade(ctx); err == nil {
			stream.Send(&nodev1.UpgradeRequest{})
			_, err = stream.CloseAndReceive()
		}
	}
	if err == nil {
		return 0
	}
	return connect.CodeOf(err)
}

func TestAuthorisation(t *testing.T) {
	c := newCreds(t)
	for _, tc := range []struct {
		name      string
		mode      nodev1.Mode
		clientCAs bool
		// codes holds, by role (empty: no certificate), the outcome of each procedure.
		codes map[pki.Role]map[string]connect.Code
	}{
		{"normal", normal, true, map[pki.Role]map[string]connect.Code{
			// The test image has no flavor, so every flavor's RPC is unimplemented for every role.
			pki.RoleReader: {"Info": 0, "Disks": 0, "Contract": 0, "Status": 0, "Logs": 0, "Diagnostics": 0, "RunDiagnostic": connect.CodeNotFound, "Reboot": connect.CodePermissionDenied, "Shutdown": connect.CodePermissionDenied, "ApplyConfig": connect.CodePermissionDenied, "ResetVolume": connect.CodePermissionDenied, "RollbackConfig": connect.CodePermissionDenied, "ConfirmConfig": connect.CodePermissionDenied, "RollbackImage": connect.CodePermissionDenied, "DeactivateImage": connect.CodePermissionDenied, "Install": connect.CodeFailedPrecondition, "EnrollSecureBoot": connect.CodeFailedPrecondition, "SecureBootDrivers": connect.CodeFailedPrecondition,
				"EtcdMembers": connect.CodeUnimplemented, "EtcdRemoveMember": connect.CodeUnimplemented, "EtcdLeave": connect.CodeUnimplemented,
				"RotationStep": connect.CodeUnimplemented, "Upgrade": connect.CodePermissionDenied, "UpgradeWithConfig": connect.CodePermissionDenied, "DrainNode": connect.CodeUnimplemented,
				"UncordonNode": connect.CodeUnimplemented, "GetConfig": connect.CodePermissionDenied, "RevokeNode": connect.CodeUnimplemented, "UnrevokeNode": connect.CodeUnimplemented,
				"KubernetesStatus": connect.CodeUnimplemented, "RouterStatus": connect.CodeUnimplemented, "Routes": connect.CodeUnimplemented,
				"Fence": connect.CodePermissionDenied, "HookRun": connect.CodeInvalidArgument},
			// A request without a header is refused after authorisation, an upgrade with config for
			// the role.
			pki.RoleOperator: {"Reboot": 0, "Shutdown": 0, "ApplyConfig": connect.CodePermissionDenied, "ResetVolume": connect.CodePermissionDenied, "RollbackConfig": connect.CodePermissionDenied, "ConfirmConfig": connect.CodePermissionDenied, "RollbackImage": connect.CodeInvalidArgument, "DeactivateImage": connect.CodeInvalidArgument, "Bootstrap": connect.CodeUnimplemented,
				"EtcdRemoveMember": connect.CodeUnimplemented, "EtcdLeave": connect.CodeUnimplemented, "RotationStep": connect.CodeUnimplemented,
				"Upgrade": connect.CodeInvalidArgument, "UpgradeWithConfig": connect.CodePermissionDenied, "DrainNode": connect.CodeUnimplemented, "UncordonNode": connect.CodeUnimplemented,
				"GetConfig": connect.CodePermissionDenied, "RevokeNode": connect.CodeUnimplemented, "UnrevokeNode": connect.CodeUnimplemented,
				"Fence": 0, "HookRun": connect.CodeInvalidArgument},
			// An empty request and a reset without config are refused after authorisation; refusing
			// them means the call got through.
			pki.RoleAdmin: {"ApplyConfig": connect.CodeInvalidArgument, "ResetVolume": connect.CodeInvalidArgument, "RollbackConfig": connect.CodeInvalidArgument, "ConfirmConfig": connect.CodeInvalidArgument, "RollbackImage": connect.CodeInvalidArgument, "Reboot": 0, "Shutdown": 0, "Bootstrap": connect.CodeUnimplemented,
				"EtcdRemoveMember": connect.CodeUnimplemented, "EtcdLeave": connect.CodeUnimplemented, "RenewNodeCertificate": connect.CodeUnimplemented,
				"RotationStep": connect.CodeUnimplemented, "GetConfig": 0, "UpgradeWithConfig": connect.CodeInvalidArgument, "RevokeNode": connect.CodeUnimplemented,
				"UnrevokeNode": connect.CodeUnimplemented, "Fence": 0, "HookRun": connect.CodeInvalidArgument},
			// A certificate of the OS CA without a role's Organization grants nothing.
			unknownOrganization: deniedEverything,
			noOrganization:      deniedEverything,
			consoleOrganization: deniedEverything,
			// Whatever its Organization says, a certificate of the node CA is a node's.
			nodeCAAdmin:  nodeRole,
			pki.RoleNode: nodeRole,
		}},
		{"maintenance with OS CA", maintenance, true, map[pki.Role]map[string]connect.Code{
			pki.RoleReader: {"Info": 0, "Disks": 0, "Contract": 0, "Diagnostics": 0, "RunDiagnostic": connect.CodeNotFound, "Install": connect.CodePermissionDenied, "EnrollSecureBoot": connect.CodePermissionDenied, "SecureBootDrivers": 0, "Status": connect.CodeFailedPrecondition, "EtcdMembers": connect.CodeUnimplemented, "HookRun": connect.CodeFailedPrecondition},
			// A header without a target is refused after authorisation.
			pki.RoleAdmin: {"Install": connect.CodeInvalidArgument, "EnrollSecureBoot": connect.CodeFailedPrecondition, "ApplyConfig": connect.CodeFailedPrecondition, "ResetVolume": connect.CodeFailedPrecondition, "RollbackConfig": connect.CodeFailedPrecondition, "ConfirmConfig": connect.CodeFailedPrecondition, "RollbackImage": connect.CodeFailedPrecondition, "DeactivateImage": connect.CodeFailedPrecondition, "Bootstrap": connect.CodeUnimplemented, "Upgrade": connect.CodeFailedPrecondition, "DrainNode": connect.CodeUnimplemented,
				"UncordonNode": connect.CodeUnimplemented, "GetConfig": connect.CodeFailedPrecondition, "RevokeNode": connect.CodeUnimplemented, "UnrevokeNode": connect.CodeUnimplemented,
				"Fence": connect.CodeFailedPrecondition, "HookRun": connect.CodeFailedPrecondition},
			unknownOrganization: {"Info": connect.CodePermissionDenied, "Install": connect.CodePermissionDenied, "HookRun": connect.CodeFailedPrecondition},
		}},
		{"maintenance on a generic image", maintenance, false, map[pki.Role]map[string]connect.Code{
			"": {"Info": 0, "Diagnostics": 0, "RunDiagnostic": connect.CodeNotFound, "Install": connect.CodeInvalidArgument, "EnrollSecureBoot": connect.CodeFailedPrecondition, "SecureBootDrivers": 0, "Reboot": 0, "Shutdown": 0, "Disks": 0, "Contract": 0, "ResetVolume": connect.CodeFailedPrecondition, "Fence": connect.CodeFailedPrecondition, "HookRun": connect.CodeFailedPrecondition},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestServer(t, tc.mode, vda)
			writeIdentity(t, s, "{}")
			write(t, filepath.Join(s.Paths.StateDir, "storage", "storage.json"), "{}")
			var pool *x509.CertPool
			if tc.clientCAs {
				pool = c.pool
			}
			addr := serve(t, s, c, pool)
			for role, codes := range tc.codes {
				conn := dial(t, addr, c.clients[role])
				for procedure, want := range codes {
					if got := call(conn, procedure); got != want {
						t.Errorf("%s as %q: code %v, want %v", procedure, role, got, want)
					}
				}
			}
		})
	}
}

func TestClientWithoutCertificateIsRejected(t *testing.T) {
	c := newCreds(t)
	for _, mode := range []nodev1.Mode{normal, maintenance} {
		s, _ := newTestServer(t, mode, vda)
		called := false
		s.Journal = func(context.Context, *nodev1.LogsRequest) (io.ReadCloser, error) {
			called = true
			return io.NopCloser(strings.NewReader("")), nil
		}
		addr := serve(t, s, c, c.pool)
		conn := dial(t, addr, nil)
		if code := call(conn, "Info"); code == 0 {
			t.Errorf("%v: a client without a certificate was served", mode)
		}
		if call(conn, "Logs"); called {
			t.Errorf("%v: a client without a certificate reached a handler", mode)
		}
	}
}

func TestInfo(t *testing.T) {
	s, _ := newTestServer(t, maintenance, vda)
	s.Installer = true
	s.Fingerprint = "ab01"
	write(t, s.Paths.OSRelease, "ID=nixos\nIMAGE_ID=\"chalkos-installer\"\nIMAGE_VERSION=\"\"\nCHALKOS_IMAGE=\"worker-metal\"\n")
	write(t, filepath.Join(s.Paths.EFIVars, "SecureBoot-"+secureboot.GlobalVendor), "\x06\x00\x00\x00\x01")
	write(t, filepath.Join(s.Paths.EFIVars, "SetupMode-"+secureboot.GlobalVendor), "\x06\x00\x00\x00\x00")
	write(t, filepath.Join(s.Paths.TPM, "tpm0", "dev"), "10:224\n")
	write(t, s.Paths.Cmdline, "init=/x usrhash="+strings.Repeat("ab", 32)+"\n")

	resp, err := s.Info(context.Background(), &nodev1.InfoRequest{})
	if err != nil {
		t.Fatal(err)
	}
	got := resp
	if got.Mode != maintenance || got.ImageId != "chalkos-installer" || !got.Installer || !bytes.Equal(got.RootHash, bytes.Repeat([]byte{0xab}, 32)) || got.Revision != "" || got.Tag != "" ||
		got.BootDisk != "/dev/vda" || !got.Tpm || got.SecureBoot != nodev1.SecureBoot_SECURE_BOOT_ENABLED || got.Fingerprint != "ab01" || got.Image != "worker-metal" || got.Platform != "" {
		t.Errorf("info = %+v", got)
	}

	// The record of installed images names the running image's provenance.
	write(t, filepath.Join(s.Paths.StateDir, "chalkd", "images.json"), `{"`+strings.Repeat("ab", 32)+`": {"revision": "a1b2c3d4e5f6", "tag": "v1.5.0"}}`)
	if resp, err = s.Info(context.Background(), &nodev1.InfoRequest{}); err != nil || resp.Revision != "a1b2c3d4e5f6" || resp.Tag != "v1.5.0" {
		t.Errorf("info with the record = %+v, %v", resp, err)
	}

	// An installed node names itself as its node certificate does; maintenance mode names none.
	if resp.NodeName != "" {
		t.Errorf("node name in maintenance mode = %q", resp.NodeName)
	}
	c := newCreds(t)
	s.Mode, s.Certificate = normal, loadedCertificate(t, c, c.node)
	if resp, err = s.Info(context.Background(), &nodev1.InfoRequest{}); err != nil || resp.NodeName != "n1" {
		t.Errorf("node name = %q, %v; want n1", resp.GetNodeName(), err)
	}
}

// TestPlatform reports the platform the running image was built for in Info and Status.
func TestPlatform(t *testing.T) {
	s, _ := installedServer(t, section("", ""), false)
	info, err := s.Info(context.Background(), &nodev1.InfoRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Platform; got != "metal" {
		t.Errorf("Info names the platform %q, want metal", got)
	}
	if got := status(t, s).Platform; got != "metal" {
		t.Errorf("Status names the platform %q, want metal", got)
	}
}

func TestDisks(t *testing.T) {
	s, _ := newTestServer(t, normal, vda, vdb)
	dir := filepath.Join(s.Host.SysRoot, "block", "vda", "vda7")
	write(t, filepath.Join(dir, "partition"), "7\n")
	write(t, filepath.Join(dir, "dev"), "253:7\n")
	write(t, filepath.Join(dir, "size"), "2048\n")
	write(t, filepath.Join(s.Host.UdevRoot, "b253:7"), "E:ID_PART_ENTRY_NAME=var\nE:ID_FS_TYPE=crypto_LUKS\n")
	writePins(t, s, `"extra": {"ref": {"serial": "chalk-extra"}, "identity": {"serial": "chalk-extra", "size": 1, "type": "hdd"}, "partitions": {}}`)

	resp, err := s.Disks(context.Background(), &nodev1.DisksRequest{})
	if err != nil {
		t.Fatal(err)
	}
	disks := resp.Disks
	if len(disks) != 2 || disks[0].Usage != "boot" || disks[1].Usage != "disk extra" || disks[1].Serial != "chalk-extra" {
		t.Fatalf("disks = %+v", disks)
	}
	p := disks[0].Partitions
	if len(p) != 1 || p[0].Number != 7 || p[0].Label != "var" || p[0].Content != "crypto_LUKS" || p[0].Size != 1<<20 {
		t.Errorf("vda partitions = %+v", p)
	}
}

func TestStatus(t *testing.T) {
	s, r := newTestServer(t, normal, vda)
	identityJSON := `{"hostname": "n1"}`
	writeIdentity(t, s, identityJSON)
	write(t, filepath.Join(s.Paths.StateDir, "storage", "storage.json"), `{
	  "disks": {"system": {"ref": "/dev/vda", "seed": "s", "repart": {}}, "extra": {"ref": {"serial": "chalk-extra"}, "seed": "e", "repart": {}}},
	  "volumes": {
	    "var": {"disk": "system", "label": "var", "format": "ext4", "mountPoint": "/var", "encryption": "tpm2"},
	    "extra": {"disk": "extra", "label": "extra", "format": "ext4", "mountPoint": "/srv/extra", "encryption": "tpm2"}
	  },
	  "fallback": "recovery-key", "encryption": "tpm2"}`)
	writePins(t, s, `"system": {"ref": "/dev/vda", "identity": {"path": "p", "size": 1, "type": "hdd"}, "partitions": {"var": "a"}}`)
	write(t, s.Paths.StorageStatus, `{"installed": true, "disks": {"system": {"device": "/dev/disk/chalk-boot-disk"}, "extra": {"error": "no disk matches serial \"chalk-extra\""}}}`)
	write(t, s.Paths.MountInfo, "30 1 0:27 / / rw - tmpfs tmpfs rw\n41 30 253:1 / /var rw - ext4 /dev/mapper/var rw\n")
	r.Rules = []tooltest.Rule{{Prefix: "systemctl list-units --state=failed", Out: "systemd-cryptsetup@extra.service loaded failed failed Unlock chalkos volume extra\nsrv-extra.mount loaded failed failed chalkos volume extra\n"}}
	s.Statfs = func(path string) (size, used uint64, err error) {
		if path != "/var" {
			return 0, 0, fmt.Errorf("statfs %s", path)
		}
		return 10 << 30, 3 << 30, nil
	}

	resp, err := s.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	got := resp
	if got.ConfigVersion != "" {
		t.Errorf("config version of a node without config = %q", got.ConfigVersion)
	}
	if !reflect.DeepEqual(got.FailedUnits, []string{"systemd-cryptsetup@extra.service", "srv-extra.mount"}) {
		t.Errorf("failed units = %v", got.FailedUnits)
	}
	if len(got.Disks) != 2 || got.Disks[0].Name != "extra" || !strings.Contains(got.Disks[0].Error, "no disk matches") {
		t.Errorf("disks = %+v", got.Disks)
	}
	if len(got.Volumes) != 2 || got.Volumes[0].Name != "extra" || got.Volumes[0].Present || got.Volumes[0].Mounted ||
		got.Volumes[1].Name != "var" || !got.Volumes[1].Present || !got.Volumes[1].Mounted {
		t.Errorf("volumes = %+v", got.Volumes)
	}
	if v := got.Volumes[1]; v.Encryption != "tpm2" || v.SizeBytes != 10<<30 || v.UsedBytes != 3<<30 {
		t.Errorf("var = %+v; want tpm2, 10 GiB, 3 GiB used", v)
	}
	if v := got.Volumes[0]; v.SizeBytes != 0 || v.UsedBytes != 0 {
		t.Errorf("an unmounted volume reports its use: %+v", v)
	}
}

func TestLogsStreamsJournal(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	var unit string
	var follow bool
	var last uint32
	s.Journal = func(_ context.Context, req *nodev1.LogsRequest) (io.ReadCloser, error) {
		unit, follow, last = req.Unit, req.Follow, req.Lines
		return io.NopCloser(strings.NewReader("line one\nline two\n")), nil
	}
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleReader])
	stream, err := conn.Logs(context.Background(), &nodev1.LogsRequest{Unit: "chalkd.service", Follow: true, Lines: 100})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for {
		msg, err := stream.Receive()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatal(err)
		}
		lines = append(lines, msg.Line)
	}

	if !reflect.DeepEqual(lines, []string{"line one", "line two"}) || unit != "chalkd.service" || !follow || last != 100 {
		t.Errorf("lines = %v, unit = %q, follow = %v, last = %d", lines, unit, follow, last)
	}
}

func TestRebootAfterResponse(t *testing.T) {
	s, _ := newTestServer(t, normal, vda)
	rebooted := make(chan struct{})
	s.RebootNode = func() error { close(rebooted); return nil }
	if _, err := s.Reboot(context.Background(), &nodev1.RebootRequest{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-rebooted:
	case <-time.After(time.Minute):
		t.Fatal("the node did not reboot")
	}
}

// TestShutdownAfterResponse powers the node off once Shutdown answered, as Reboot reboots it.
func TestShutdownAfterResponse(t *testing.T) {
	s, _ := newTestServer(t, normal, vda)
	off := make(chan struct{})
	s.PowerOffNode = func() error { close(off); return nil }
	s.RebootNode = func() error { t.Error("Shutdown rebooted the node"); return nil }
	if _, err := s.Shutdown(context.Background(), &nodev1.ShutdownRequest{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-off:
	case <-time.After(time.Minute):
		t.Fatal("the node was not powered off")
	}
}

// A procedure without an entry is refused, so a new one must be given its modes and role; each
// RPC's comment in node.proto, which the API reference shows, names them. The console's
// actions are those named here alone.
func TestNodeAPIPermissions(t *testing.T) {
	service := nodev1.File_chalkos_node_v1_node_proto.Services().ByName("NodeService")
	flavortest.CheckAPI(t, filepath.Join("..", "..", "api", "chalkos", "node", "v1", "node.proto"), service, permissions, "", nodev1connect.NodeServiceRebootProcedure, nodev1connect.NodeServiceShutdownProcedure, nodev1connect.NodeServiceRollbackImageProcedure, nodev1connect.NodeServiceRollbackConfigProcedure, nodev1connect.NodeServiceFenceProcedure)
}

func TestRequestSizeLimit(t *testing.T) {
	c := newCreds(t)
	s, r := installedServer(t, section("", ""), false)
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleAdmin])
	ctx := context.Background()

	large := strings.Repeat("x", maxMessageBytes+1)
	_, err := conn.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{Config: large})
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("err = %v, want resource exhausted", err)
	}
	if len(r.Calls) != 0 {
		t.Errorf("ran %v", r.Calls)
	}
	// Below the limit, the request reaches the handler, which refuses what is not config.
	_, err = conn.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{Config: large[:maxMessageBytes-1024]})
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("err = %v, want the handler's refusal", err)
	}
	if code := call(conn, "Info"); code != 0 {
		t.Errorf("Info after an oversized request: %v", code)
	}
}

// rawClient is a NodeServiceClient with its own connect options, so a test can send compressed
// requests, which client.Conn does not support.
func rawClient(t *testing.T, addr string, opts ...connecthttp.Option) nodev1connect.NodeServiceClient {
	t.Helper()
	transport := &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		ForceAttemptHTTP2: true,
	}
	t.Cleanup(transport.CloseIdleConnections)
	return nodev1connect.NewNodeServiceClient(connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: transport}, "https://"+addr, opts...)))
}

// TestCompressionRefused checks that a gzip-compressed request is refused before chalkd spends
// CPU decompressing it, and that the server does not advertise gzip support in return.
func TestCompressionRefused(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, maintenance, vda)
	addr := serve(t, s, c, nil)

	gzip := rawClient(t, addr, connecthttp.WithSendGzip())
	if _, err := gzip.Info(context.Background(), &nodev1.InfoRequest{}); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("gzip request: err = %v, want CodeUnimplemented", err)
	}

	plain := rawClient(t, addr)
	ctx, info := connect.NewClientContext(context.Background())
	if _, err := plain.Info(ctx, &nodev1.InfoRequest{}); err != nil {
		t.Fatalf("uncompressed request: %v", err)
	}
	if ae := info.ResponseHeader().Get("Accept-Encoding"); strings.Contains(ae, "gzip") {
		t.Errorf("server advertised compression: %q", ae)
	}
}

// A node serves maxLogStreams Logs calls of its network's clients at a time, and a call that ends
// frees its slot.
func TestLogsLimitsStreams(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	var journal atomic.Int32
	s.Journal = func(context.Context, *nodev1.LogsRequest) (io.ReadCloser, error) {
		journal.Add(1)
		return io.NopCloser(strings.NewReader("")), nil
	}
	conn := dial(t, serve(t, s, c, c.pool), c.clients[pki.RoleReader])
	logs := func() error {
		stream, err := conn.Logs(context.Background(), &nodev1.LogsRequest{})
		if err != nil {
			return err
		}
		return drain(stream)
	}
	released := fill(t, &s.logStreams, peerContext("a"), logLimits, maxLogStreams/2)
	fill(t, &s.logStreams, peerContext("b"), logLimits, maxLogStreams/2)
	if err := logs(); connect.CodeOf(err) != connect.CodeResourceExhausted || journal.Load() != 0 {
		t.Errorf("over the limit: err = %v, journal read %d times", err, journal.Load())
	}
	if n := s.logStreams.running(); n != maxLogStreams {
		t.Errorf("%d streams counted after a refused call", n)
	}
	released[0]()
	if err := logs(); err != nil || journal.Load() != 1 {
		t.Errorf("below the limit: err = %v, journal read %d times", err, journal.Load())
	}
	if n := s.logStreams.running(); n != maxLogStreams-1 {
		t.Errorf("%d streams counted after the call ended", n)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// testOSCA is the OS CA of every test server's STATE, which the node CAs of the Kubernetes
// fixtures chain to.
var testOSCA = kubernetestest.OSCA

// codeOf is the code a handler's err answers an RPC with, as errorCodes gives it.
func codeOf(err error) connect.Code { return domainCodes.Of(err) }

// reasonOf is the reason a handler's err answers an RPC with, as the client reads it.
func reasonOf(err error) reason.Reason {
	if err == nil {
		return reason.Reason{}
	}
	r, _ := client.ReasonOf(domainCodes.Error(err))
	return r
}

// rpcErr is err as the node answers it, through errorCodes; false for no error.
func rpcErr(err error) (*connect.Error, bool) {
	if err == nil {
		return nil, false
	}
	return domainCodes.Error(err), true
}

// errorCodes answers a handler's error with its code, the code of a domain error it wraps, or
// CodeInternal, and with its whole text.
func TestErrorCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want connect.Code
	}{
		"plain":   {fmt.Errorf("read the slot: %w", fs.ErrNotExist), connect.CodeInternal},
		"coded":   {fmt.Errorf("upgrade: %w", rpc.Errorf(connect.CodeInvalidArgument, "no image")), connect.CodeInvalidArgument},
		"refusal": {fmt.Errorf("activate: %w", &upgrade.RefusalError{Err: errors.New("no staged UKI")}), connect.CodeFailedPrecondition},
		"trust":   {refusedTrust{errors.New("the OS CAs do not verify the node's certificate")}, connect.CodeInvalidArgument},
	} {
		handler := errorCodes(func(context.Context, connect.Spec, connect.ServerStream) error { return tc.err })
		err := handler(context.Background(), connect.Spec{}, nil)
		ce, ok := err.(*connect.Error)
		if !ok || ce.Code() != tc.want || ce.Message() != tc.err.Error() {
			t.Errorf("%s: %v, want %v with %q", name, err, tc.want, tc.err.Error())
		}
	}
}

// mustRules are the compiled change rules of c.
func mustRules(t *testing.T, c *contract.Contract) *rules.Set {
	t.Helper()
	set, err := c.Rules()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

package deliver_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	imagecontract "github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/schema/schematest"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
	"github.com/chalkos-dev/chalkos/pkg/storage"
)

// installedNode is a node in normal mode that runs the image test-metal and holds no config, no
// volume and no materials: what Front.Prepare asks of a node before it delivers.
type installedNode struct {
	nodev1connect.UnimplementedNodeServiceHandler
	name    string
	schemas map[string][]byte
	secrets []byte
}

func (n *installedNode) Info(context.Context, *nodev1.InfoRequest) (*nodev1.InfoResponse, error) {
	return &nodev1.InfoResponse{Mode: nodev1.Mode_MODE_NORMAL, NodeName: n.name}, nil
}

func (n *installedNode) Contract(context.Context, *nodev1.ContractRequest) (*nodev1.ContractResponse, error) {
	return &nodev1.ContractResponse{Schemas: n.schemas, Image: "test-metal", Platform: "metal", Secrets: n.secrets}, nil
}

func (n *installedNode) Status(context.Context, *nodev1.StatusRequest) (*nodev1.StatusResponse, error) {
	return &nodev1.StatusResponse{Boot: &nodev1.BootStatus{Running: &nodev1.BootImage{RootHash: []byte{0xab}}}}, nil
}

func (n *installedNode) GetConfig(context.Context, *nodev1.GetConfigRequest) (*nodev1.GetConfigResponse, error) {
	return nil, connect.NewError(connect.CodeNotFound, "no config")
}

// secretsLab is the cluster lab of n1 and n2, whose image declares the materials of
// secretstest.Declarations with the CA ca's lifetime changed, and whose nodes enroll a recovery
// key on a new encrypted volume; the secrets of lab; and a connection to each node, served over
// TLS with a node certificate issued an hour ago.
func secretsLab(t *testing.T) (*deliver.Cluster, *clustersecrets.Secrets, map[string]*client.Conn) {
	t.Helper()
	path := delivertest.Lab(t, "n1", "n2")
	dir := filepath.Dir(path)
	d := secretstest.Declarations()
	ca := d.Materials["ca"]
	ca.Lifetime = "20y"
	d.Materials["ca"] = ca
	declared, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	delivertest.WriteFile(t, filepath.Join(dir, "images", "test-metal", imagecontract.SecretsFile), string(declared))
	for i, n := range []string{"n1", "n2"} {
		delivertest.WriteFile(t, filepath.Join(dir, "nodes", n+".yaml"),
			strings.Replace(delivertest.SystemDisk, "spec: {disk: {serial: chalk-target}}", "spec: {disk: {serial: chalk-target}, encryption: {fallback: recovery-key}}", 1)+
				"---\n"+delivertest.Network(fmt.Sprintf("10.0.0.%d", 11+i))+
				"---\napiVersion: storage.chalkos.dev/v1alpha1\nkind: Volume\nmetadata: {name: data}\nspec: {size: 1G, format: ext4, mountPoint: /srv/data, encryption: {mode: tpm2}}\n")
	}
	set, fc := delivertest.Load(t, path)
	c := deliver.NewCluster(set, fc, nil, nil)

	s := secretstest.Cluster(t, "lab", time.Now())
	schemas := map[string][]byte{}
	schemaDir := t.TempDir()
	schematest.Copy(t, schemaDir, sdktest.Schemas...)
	entries, err := os.ReadDir(schemaDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(schemaDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		schemas[e.Name()] = data
	}
	nodeCA, err := s.NodeCAOf("lab")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sdk.AdminCertificate(s, "deliver-test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conns := map[string]*client.Conn{}
	for _, name := range []string{"n1", "n2"} {
		cert, err := pki.IssueNode(nodeCA, pki.NodeNames{CommonName: name, DNSNames: []string{name}}, time.Now().Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		pair, err := tls.X509KeyPair([]byte(cert.Certificate), []byte(cert.Key))
		if err != nil {
			t.Fatal(err)
		}
		server := connect.NewServer()
		nodev1connect.RegisterNodeServiceHandler(server, &installedNode{name: name, schemas: schemas, secrets: declared})
		mux := http.NewServeMux()
		connecthttp.Mount(mux, server)
		addr := sdktest.ServeTLS(t, mux, &tls.Config{Certificates: []tls.Certificate{pair}})
		conn, _, err := sdk.DialInstalled(t.Context(), addr, s, "lab", name, admin)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		conns[name] = conn
	}
	return c, &s, conns
}

// warnedOnce is a WarnOnce that keeps each warning once, as chalkctl prints the materials
// preflight's, and counts the calls.
type warnedOnce struct {
	mu    sync.Mutex
	calls int
	kept  []string
}

func (w *warnedOnce) warn(warning string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls++
	for _, k := range w.kept {
		if k == warning {
			return
		}
	}
	w.kept = append(w.kept, warning)
}

// TestPrepareWithSecrets prepares deliveries to two nodes side by side, with the cluster's
// secrets: each request carries the node's cut of the materials and the fallback secret its new
// encrypted volume enrolls, and the warning of the changed generation parameters goes through
// WarnOnce from each node, which keeps it once.
func TestPrepareWithSecrets(t *testing.T) {
	c, s, conns := secretsLab(t)
	once := &warnedOnce{}
	var mu sync.Mutex
	var warned []string
	asked := map[string]string{}
	f := &deliver.Front{
		Cluster: c, Secrets: s,
		Output: deliver.Output{
			WarnOnce: once.warn,
			Warn: func(format string, args ...any) {
				mu.Lock()
				defer mu.Unlock()
				warned = append(warned, format)
			},
		},
		Fallback: func(_ context.Context, node, fallback string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			asked[node] = fallback
			return clustersecrets.RecoveryKey(s.RecoverySecret, node)
		},
	}
	prepared := map[string]*deliver.Prepared{}
	var wg sync.WaitGroup
	for name, conn := range conns {
		wg.Go(func() {
			p, err := f.Prepare(t.Context(), conn, name)
			if err != nil {
				t.Errorf("Prepare(%s) = %v", name, err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			prepared[name] = p
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	for name, p := range prepared {
		want, err := clustersecrets.RecoveryKey(s.RecoverySecret, name)
		if err != nil {
			t.Fatal(err)
		}
		if p.Request.Materials == nil || p.Request.FallbackSecret != want || asked[name] != storage.FallbackRecoveryKey {
			t.Errorf("%s: materials %v, fallback %q asked as %q", name, p.Request.Materials != nil, p.Request.FallbackSecret, asked[name])
		}
	}
	if once.calls != 2 || len(once.kept) != 1 || !strings.Contains(once.kept[0], "generation parameters changed") {
		t.Errorf("WarnOnce heard %d calls, kept %q", once.calls, once.kept)
	}
	if len(warned) != 0 {
		t.Errorf("Warn heard %q", warned)
	}
}

// TestPrepareRefusesARevokedNode refuses a node whose certificate was issued before its name's
// cutoff, and with IgnoreRevoked delivers to it all the same. A Front without Output callbacks
// says nothing.
func TestPrepareRefusesARevokedNode(t *testing.T) {
	c, s, conns := secretsLab(t)
	if _, err := s.Revoke("n1", "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	f := &deliver.Front{Cluster: c, Secrets: s, Fallback: func(_ context.Context, node, _ string) (string, error) {
		return clustersecrets.RecoveryKey(s.RecoverySecret, node)
	}}
	_, err := f.Prepare(t.Context(), conns["n1"], "n1")
	if err == nil || !strings.HasPrefix(err.Error(), "n1 is revoked: its certificate was issued ") || !strings.HasSuffix(err.Error(), "; pass --ignore-revoked to reach it") {
		t.Errorf("Prepare of a revoked node = %v", err)
	}
	if _, err := f.Prepare(t.Context(), conns["n2"], "n2"); err != nil {
		t.Errorf("Prepare of n2 = %v", err)
	}
	f.Options.IgnoreRevoked = true
	if _, err := f.Prepare(t.Context(), conns["n1"], "n1"); err != nil {
		t.Errorf("Prepare with IgnoreRevoked = %v", err)
	}
}

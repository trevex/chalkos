package chalkctl

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	ctlflavor "github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotate"
	sdkrotation "github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
	rotationtest "github.com/chalkos-dev/chalkos/pkg/sdk/rotation/rotationtest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// rotationLab is a cluster of fake nodes and chalkctl with its secrets file.
type rotationLab struct {
	*rotationtest.Cluster
	t  *testing.T
	ta *testApp
	// failIn makes the failNodes refuse every call while the secrets file records that phase
	// not yet applied; Mu guards them.
	failIn    clustersecrets.Phase
	failNodes []string
	// OnShare, when set, runs as a node of the chalktest flavor receives its materials; Mu guards
	// it.
	OnShare func(node string)
	// nodeIssuers are the fingerprints of the node issuer each node of the chalktest flavor holds,
	// as its materials last delivered it; Mu guards them.
	nodeIssuers map[string]string
}

// labNode is the chalktest flavor's part of a node of a rotationLab: it records each delivery of
// the node's materials as "<node> share", runs the lab's OnShare, and reports the node issuer the
// materials carry in its status, as chalkd does.
type labNode struct {
	l    *rotationLab
	name string
}

var _ rotationtest.Flavor = labNode{}

func (labNode) FlavorName() string       { return secretstest.Flavor }
func (labNode) Register(*connect.Server) {}

func (n labNode) AddStatus(st *nodev1.StatusResponse) {
	n.l.Mu.Lock()
	defer n.l.Mu.Unlock()
	if fp, ok := n.l.nodeIssuers[n.name]; ok {
		st.Certificates = append(st.Certificates, &nodev1.CertificateStatus{Name: client.NameNodeIssuer, Fingerprint: fp})
	}
}

func (n labNode) ApplyFlavor(ms *nodev1.Materials) error {
	n.l.Record(n.name + " share")
	for _, m := range ms.GetMaterials() {
		if m.GetName() != materials.NodeIssuer {
			continue
		}
		cert, err := pki.ParseCertificate(m.GetCurrent())
		if err != nil {
			return err
		}
		n.l.Mu.Lock()
		if n.l.nodeIssuers == nil {
			n.l.nodeIssuers = map[string]string{}
		}
		n.l.nodeIssuers[n.name] = pki.Fingerprint(cert.Raw)
		n.l.Mu.Unlock()
	}
	// OnShare runs without Mu, so it may take it.
	n.l.Mu.Lock()
	onShare := n.l.OnShare
	n.l.Mu.Unlock()
	if onShare != nil {
		onShare(n.name)
	}
	return nil
}

// holdsNodeIssuer reports whether the node was delivered the node issuer ca among its materials.
func holdsNodeIssuer(t *testing.T, n *rotationtest.Node, ca pki.CertKey) bool {
	t.Helper()
	n.Mu.Lock()
	defer n.Mu.Unlock()
	for _, m := range n.Materials.GetMaterials() {
		if m.GetName() == materials.NodeIssuer {
			return rotationtest.Fingerprint(t, string(m.GetCurrent())) == rotationtest.Fingerprint(t, ca.Certificate)
		}
	}
	return false
}

// failing reports whether the node is to refuse calls now.
func (l *rotationLab) failing(node string) bool {
	l.Mu.Lock()
	phase, nodes := l.failIn, l.failNodes
	l.Mu.Unlock()
	if phase == "" || !slices.Contains(nodes, node) {
		return false
	}
	data, err := os.ReadFile(filepath.Join(l.ta.dir, "secrets.json"))
	if err != nil {
		return false
	}
	s, err := clustersecrets.Read(data, nil)
	return err == nil && anyRotation(s) != nil && anyRotation(s).Phase == phase && !anyRotation(s).Applied
}

func newRotationLab(t *testing.T) *rotationLab {
	t.Helper()
	// Two coordinators and two other nodes of the chalktest flavor.
	return newRotationLabOf(t, []testNode{
		{"cp1", secretstest.Flavor, "cp-metal"}, {"cp2", secretstest.Flavor, "cp-metal"},
		{"w1", secretstest.Flavor, "w-metal"}, {"n1", secretstest.Flavor, "n-metal"},
	})
}

// newRotationLabOf builds a lab of the nodes.
func newRotationLabOf(t *testing.T, nodes []testNode) *rotationLab {
	t.Helper()
	return newRotationLabWith(t, newTestApp(t), nodes)
}

// newRotationLabWith builds a lab of the nodes with the test app ta, which knows the chalktest
// flavor.
func newRotationLabWith(t *testing.T, ta *testApp, nodes []testNode) *rotationLab {
	t.Helper()
	ta.pollInterval = 5 * time.Millisecond
	ta.setFlavors([]ctlflavor.Plugin{chalktest{}})
	ta.fleetFile = writeNodes(t, ta.dir, nodes, nil)
	l := &rotationLab{t: t, ta: ta}
	l.Cluster = rotationtest.New(t, ta.secrets, l.specs(t, nodes))
	l.Failing = l.failing
	return l
}

// specs writes the images of the nodes, from which chalkctl reads what each node's materials are
// cut by, and returns the nodes' specs: a node of the chalktest flavor gets the lab's part of it.
func (l *rotationLab) specs(t *testing.T, nodes []testNode) []rotationtest.Spec {
	t.Helper()
	var specs []rotationtest.Spec
	for _, n := range nodes {
		writeImageDir(t, filepath.Join(l.ta.dir, "images", n.image), n.image, "metal", testRootHash, n.flavor != "")
		spec := rotationtest.Spec{Name: n.name}
		if n.flavor != "" {
			spec.Flavor = labNode{l: l, name: n.name}
		}
		specs = append(specs, spec)
	}
	return specs
}

// run runs chalkctl with the lab's cluster files and every node's address.
func (l *rotationLab) run(args ...string) error {
	args = append(slices.Clone(args), "--file", l.ta.fleetFile)
	for name, addr := range l.Addrs {
		args = append(args, "--address", name+"="+addr)
	}
	return l.ta.run(context.Background(), args)
}

// rotate runs chalkctl rotate with the lab's cluster.
func (l *rotationLab) rotate(args ...string) error {
	return l.rotateWith(context.Background(), args...)
}

// rotateWith runs chalkctl rotate with the lab's cluster until ctx ends.
func (l *rotationLab) rotateWith(ctx context.Context, args ...string) error {
	args = append([]string{"rotate"}, args...)
	args = append(args, "--file", l.ta.fleetFile)
	for name, addr := range l.Addrs {
		args = append(args, "--address", name+"="+addr)
	}
	return l.ta.run(ctx, args)
}

// secrets reads the lab's secrets file.
func (l *rotationLab) secrets() clustersecrets.Secrets {
	l.t.Helper()
	return l.ta.readSecrets(l.t)
}

// phase is the phase the secrets file records, "" without a rotation.
func (l *rotationLab) phase() string {
	r := anyRotation(l.secrets())
	if r == nil {
		return ""
	}
	if !r.Applied {
		return string(r.Phase)
	}
	return string(r.Phase) + " applied"
}

// TestRotateClusterCA runs the cluster CA's rotation up to its finish, whose guard waits for the
// old cluster CA's client certificates to expire: every node trusts both cluster CAs,
// coordinators get the node issuer the new CA signed, every node a certificate of it, and a client
// file of the old CA alone still verifies the nodes through the cross certificate they serve.
// --resume still waits; --finish-now passes the guard, saying so, and leaves the new cluster CA
// alone, after which a client file of the old one is refused, with the advice to issue a new one,
// and one issued during the rotation still works.
func TestRotateClusterCA(t *testing.T) {
	l := newRotationLab(t)
	oldConfig := l.ta.writeConfig(t, "alice", pki.RoleReader, time.Hour, time.Now())
	if err := l.rotate("lab/ca"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "refresh applied" {
		t.Fatalf("the secrets file records %q, want the refresh applied and the finish waiting", l.phase())
	}
	for _, want := range []string{"rotation lab/ca: the finish waits for 1 guard:\n",
		"\n  clientCertificates: the finish waits until ", "when the last client certificate of the old cluster CA expires",
		"\nchalkctl rotate lab/ca --resume finishes the rotation once they pass; --finish-now finishes it now.\n"} {
		if !strings.Contains(l.ta.stdout.String(), want) {
			t.Errorf("the rotation does not say %q: %s", want, l.ta.stdout)
		}
	}
	s := l.secrets()
	both, _ := pki.Fingerprints(s.CABundle())
	nodeIssuer := rotationtest.Fingerprint(t, secretstest.NodeIssuer(t, s).Certificate)
	for name, n := range l.Nodes {
		if fps, _ := pki.Fingerprints(n.Cert.ClusterCA()); !slices.Equal(slices.Sorted(slices.Values(fps)), slices.Sorted(slices.Values(both))) || len(fps) != 2 {
			t.Errorf("%s trusts %d cluster CAs, want both", name, len(fps))
		}
		if !n.ServesNodeIssuer(nodeIssuer) {
			t.Errorf("%s does not serve a certificate of the new node issuer", name)
		}
		if strings.HasPrefix(name, "cp") && !holdsNodeIssuer(t, n, secretstest.NodeIssuer(t, s)) {
			t.Errorf("%s does not hold the new node issuer", name)
		}
	}
	// The old client file verifies the nodes' new certificates through the cross certificate, and
	// the nodes accept its certificate until the finish.
	if _, err := l.statusWith(oldConfig, "w1"); err != nil {
		t.Errorf("before the finish, a client file of the old cluster CA: %v", err)
	}
	// A client file issued during the rotation carries both roots and works throughout.
	carol := filepath.Join(l.ta.dir, "carol.json")
	if err := l.ta.run(context.Background(), []string{"client", "new", "--name", "carol", "--role", "reader", "--out", carol}); err != nil {
		t.Fatal(err)
	}
	if creds, err := l.ta.configCredentials(carol); err != nil || strings.Count(creds.clusterCA, "BEGIN CERTIFICATE") != 2 {
		t.Fatalf("the client file issued during the rotation: %v, want both cluster CAs", err)
	}
	if _, err := l.statusWith(carol, "w1"); err != nil {
		t.Errorf("a client file issued during the rotation: %v", err)
	}
	if err := l.rotate("lab/ca", "--resume"); err != nil || l.phase() != "refresh applied" {
		t.Fatalf("--resume before the old client certificates expired: %v, the secrets file records %q", err, l.phase())
	}

	l.ta.stdout.Reset()
	if err := l.rotate("lab/ca", "--finish-now"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "" {
		t.Fatalf("the secrets file still records %q", l.phase())
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "rotation lab/ca is finished") || !strings.Contains(out, "chalkctl client new --cluster lab") {
		t.Errorf("the finish does not advise on client files: %s", out)
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "rotation lab/ca: --finish-now passes 1 guard without waiting for it:\n  clientCertificates: the finish waits until ") {
		t.Errorf("the finish does not say which guard --finish-now passed: %s", out)
	}
	s = l.secrets()
	if len(s.CA.Accepted) != 0 {
		t.Error("the secrets file still accepts the old cluster CA")
	}
	only, _ := pki.Fingerprints(s.CABundle())
	for name, n := range l.Nodes {
		if fps, _ := pki.Fingerprints(n.Cert.ClusterCA()); !slices.Equal(fps, only) {
			t.Errorf("%s still trusts %d cluster CAs", name, len(fps))
		}
	}
	// A client file of the old cluster CA is refused, with the advice to issue a new one; one
	// issued during the rotation or now works.
	err := l.ta.run(context.Background(), []string{"status", "w1", "--client", oldConfig, "--file", l.ta.fleetFile, "--address", l.Addrs["w1"]})
	if err == nil || !strings.Contains(err.Error(), "chalkctl client new --cluster lab") {
		t.Errorf("a client file of the old cluster CA after the finish: %v, want the advice to issue a new one", err)
	}
	if err := l.authenticatesWith(oldConfig, "w1"); err == nil {
		t.Error("after the finish, a node accepted the certificate of a client file of the old cluster CA")
	}
	if _, err := l.statusWith(carol, "w1"); err != nil {
		t.Errorf("after the finish, a client file issued during the rotation: %v", err)
	}
	l.ta.secrets = s
	newConfig := l.ta.writeConfig(t, "bob", pki.RoleReader, time.Hour, time.Now())
	if _, err := l.statusWith(newConfig, "w1"); err != nil {
		t.Errorf("a client file of the new cluster CA: %v", err)
	}
}

// statusWith reads a node's status with a client file.
func (l *rotationLab) statusWith(config, node string) (*nodev1.StatusResponse, error) {
	creds, err := l.ta.configCredentials(config)
	if err != nil {
		return nil, err
	}
	pool, err := creds.roots()
	if err != nil {
		return nil, err
	}
	conn, err := dialWith(l.Addrs[node], node, pool, creds)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	resp, err := conn.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// TestRotateResumesAfterAnUnreachableNode checks that a node that does not answer stops the phase,
// naming it and --resume, that the secrets file records the phase as not applied, and that
// --resume completes it once the node answers.
func TestRotateResumesAfterAnUnreachableNode(t *testing.T) {
	l := newRotationLab(t)
	l.Nodes["w1"].Down = true
	err := l.rotate("lab/ca")
	if err == nil || !strings.Contains(err.Error(), "w1") || !strings.Contains(err.Error(), "--resume") {
		t.Fatalf("err = %v, want the phase stopped naming w1 and --resume", err)
	}
	if l.phase() != string(clustersecrets.PhaseAccept) {
		t.Fatalf("the secrets file records %q, want the accept phase not applied", l.phase())
	}
	// The other nodes took the phase.
	if fps, _ := pki.Fingerprints(l.Nodes["cp1"].Cert.ClusterCA()); len(fps) != 2 {
		t.Error("cp1 did not take the accept phase")
	}
	l.Nodes["w1"].Down = false
	if err := l.rotate("lab/ca", "--resume"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "refresh applied" {
		t.Errorf("after --resume the secrets file records %q", l.phase())
	}
	// Resuming once more repeats nothing that changed a node.
	l.TakeEvents()
	if err := l.rotate("lab/ca", "--resume"); err != nil {
		t.Fatal(err)
	}
	if events := l.TakeEvents(); len(events) != 0 {
		t.Errorf("resuming while the finish waits asked the nodes %v", events)
	}
}

// dialWith reaches a node with a client file's credentials.
func dialWith(addr, node string, roots *x509.CertPool, creds *credentials) (*client.Conn, error) {
	return client.Dial(addr, client.Options{Verify: client.ByCA(roots, node), Certificate: creds.cert})
}

// authenticatesWith reads a node's status with a client file's certificate without verifying
// the node, so it tells whether the node accepts the certificate.
func (l *rotationLab) authenticatesWith(config, node string) error {
	creds, err := l.ta.configCredentials(config)
	if err != nil {
		return err
	}
	conn, err := client.Dial(l.Addrs[node], client.Options{Verify: client.AnyCertificate(), Certificate: creds.cert})
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Status(context.Background(), &nodev1.StatusRequest{})
	return err
}

// TestRotateTimeoutNamesTheNode checks that a node that does not confirm a phase within the
// timeout stops it, naming the node and what it waited for.
func TestRotateTimeoutNamesTheNode(t *testing.T) {
	l := newRotationLab(t)
	// cp2's unit granted the rotated key does not start again on its delivery.
	d := secretstest.Declarations()
	d.GrantTo = map[string][]string{"chalktest.service": {"encryptionKey"}}
	declared, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{"cp-metal", "w-metal", "n-metal"} {
		writeFile(t, filepath.Join(l.ta.dir, "images", image, materials.File), string(declared))
	}
	l.Nodes["cp2"].Stuck = []string{"chalktest.service"}
	err = l.rotate("encryptionKey", "--timeout", "200ms")
	if err == nil || !strings.Contains(err.Error(), "cp2") || !strings.Contains(err.Error(), "waiting for") || !strings.Contains(err.Error(), "chalktest.service") {
		t.Errorf("err = %v, want the phase stopped naming cp2 and its pending unit", err)
	}
	if l.phase() != string(clustersecrets.PhaseAccept) {
		t.Errorf("the secrets file records %q, want the accept phase not applied", l.phase())
	}
}

// TestRotateResumesEveryPhase interrupts each phase of each kind at a node that stops answering,
// and checks that the phase stays unapplied and that --resume completes the rotation once the
// node answers again.
func TestRotateResumesEveryPhase(t *testing.T) {
	for _, kind := range []clustersecrets.Target{{Cluster: "lab", Name: "ca"}, {Cluster: "lab", Name: "node-issuer"}, {Cluster: "lab", Name: "cas"}, {Cluster: "lab", Name: "tokenKey"}, {Cluster: "lab", Name: "encryptionKey"}} {
		for _, phase := range []clustersecrets.Phase{clustersecrets.PhaseAccept, clustersecrets.PhaseSwitch, clustersecrets.PhaseRefresh, clustersecrets.PhaseFinish} {
			// The node issuer's accept and finish reach no node, so no node can stop them.
			if kind == (clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeIssuer}) && (phase == clustersecrets.PhaseAccept || phase == clustersecrets.PhaseFinish) {
				continue
			}
			t.Run(kind.String()+"/"+string(phase), func(t *testing.T) {
				l := newRotationLab(t)
				l.Mu.Lock()
				l.failIn, l.failNodes = phase, []string{"cp2"}
				l.Mu.Unlock()
				// next runs what continues the rotation from where the secrets file is.
				next := func() error {
					args := []string{kind.String(), "--timeout", "1s"}
					switch r := l.secrets().Rotation; {
					case r == nil:
					case r.Phase == clustersecrets.PhaseRefresh && r.Applied:
						args = append(args, "--finish-now")
					default:
						args = append(args, "--resume")
					}
					return l.rotate(args...)
				}
				var err error
				for range 5 {
					if err = next(); err != nil {
						break
					}
				}
				// The run that reaches the cluster CA's finish runs with --finish-now, which continues
				// it, as --resume would wait for the old client certificates to expire; a material's
				// rotation waits for nothing.
				continues := "--resume"
				if phase == clustersecrets.PhaseFinish && kind.IsCA() {
					continues = "--finish-now"
				}
				if err == nil || !strings.Contains(err.Error(), "continue with chalkctl rotate "+kind.String()+" "+continues) {
					t.Fatalf("err = %v, want the %s phase stopped naming %s", err, phase, continues)
				}
				if l.phase() != string(phase) {
					t.Fatalf("the secrets file records %q, want the %s phase not applied", l.phase(), phase)
				}
				l.Mu.Lock()
				l.failIn = ""
				l.Mu.Unlock()
				for i := 0; l.phase() != "" || i == 0; i++ {
					if i == 5 {
						t.Fatalf("the rotation did not end; the secrets file records %q", l.phase())
					}
					if err := next(); err != nil {
						t.Fatal(err)
					}
				}
				s := l.secrets()
				for name, n := range l.Nodes {
					if fps, _ := pki.Fingerprints(n.Cert.ClusterCA()); kind == (clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetCA}) && len(fps) != 1 {
						t.Errorf("%s trusts %d cluster CAs after the rotation", name, len(fps))
					}
					n.Mu.Lock()
					// The node issuer's finish reaches no node, so its holders keep the old one
					// accepted.
					for _, m := range n.Materials.GetMaterials() {
						if len(m.GetAccepted()) > 0 && m.GetName() != materials.NodeIssuer {
							t.Errorf("%s still accepts an old %s", name, m.GetName())
						}
					}
					n.Mu.Unlock()
				}
				if s.Rotating() || s.CA.Accepted != nil {
					t.Errorf("the secrets file still records the rotation: %v", s)
				}
			})
		}
	}
}

// TestSecretsLockedWhileChanged checks that while a rotation changes the secrets file, another
// rotation is refused at once, and that the lock is released at the end.
func TestSecretsLockedWhileChanged(t *testing.T) {
	l := newRotationLab(t)
	path := filepath.Join(l.ta.dir, "secrets.json")
	var refused []error
	l.OnShare = func(string) {
		if refused != nil {
			return
		}
		// A second chalkctl with its own output, as another process would be.
		second := *l.ta.app
		second.stdout, second.stderr = &bytes.Buffer{}, &bytes.Buffer{}
		base := []string{"--file", l.ta.fleetFile, "--secrets", path}
		for _, args := range [][]string{{"rotate", "cas", "--resume"}, {"rotate", "lab/ca", "--finish-now"}, {"rotate", "node-issuer"}} {
			refused = append(refused, second.run(context.Background(), append(args, base...)))
		}
	}
	if err := l.rotate("cas"); err != nil {
		t.Fatal(err)
	}
	if len(refused) == 0 {
		t.Fatal("no share was delivered")
	}
	// The rotation holds lab's run lock, not the secrets file's: a command of the same cluster
	// is refused by the run lock or the record, and the cluster CA's rotation reads the file.
	for i, want := range []string{"another command holds", "records rotation lab/cas, not lab/ca", "rotation lab/cas is in its accept phase"} {
		if err := refused[i]; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	if info, err := os.Stat(path + ".lock"); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%s.lock: %v, want mode 0600", path, err)
	}
	l.OnShare = nil
	if err := l.rotate("cas"); err != nil {
		t.Errorf("the lock outlived the rotation that held it: %v", err)
	}
}

// TestSecretsChangedMeanwhileNotOverwritten checks that a rotation writes its part of the secrets
// file into the file as it is when it saves: a change something else made meanwhile, between two
// of its saves, stays.
func TestSecretsChangedMeanwhileNotOverwritten(t *testing.T) {
	l := newRotationLab(t)
	before := l.secrets().Materials["ca"].Current.Certificate
	path := filepath.Join(l.ta.dir, "secrets.json")
	changed := false
	l.OnShare = func(string) {
		if changed {
			return
		}
		changed = true
		s := l.secrets()
		s.Recipients = []string{"age1meanwhile"}
		data, err := s.Encode()
		if err != nil {
			t.Error(err)
			return
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Error(err)
		}
	}
	if err := l.rotate("cas"); err != nil {
		t.Fatal(err)
	}
	if s := l.secrets(); !changed || !slices.Equal(s.Recipients, []string{"age1meanwhile"}) || s.Materials["ca"].Current.Certificate == before {
		t.Errorf("after the rotation's saves the file records recipients %q, and ca rotated: %v", s.Recipients, s.Materials["ca"].Current.Certificate != before)
	}
}

// TestRotateSkipsRevokedNodes leaves a node whose certificate was issued before its name's cutoff
// out of every phase, and names it; a name no node has is left alone.
func TestRotateSkipsRevokedNodes(t *testing.T) {
	l := newRotationLab(t)
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		if _, err := s.Revoke("w1", "", time.Now().Add(time.Hour)); err != nil {
			return err
		}
		_, err := s.Revoke("gone", "", time.Now())
		return err
	})
	if err := l.rotate("lab/ca"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "refresh applied" {
		t.Fatalf("the secrets file records %q, want the refresh applied", l.phase())
	}
	out := l.ta.stdout.String()
	if strings.Count(out, "skipping w1: revoked: its certificate was issued ") != 1 || strings.Contains(out, "gone") {
		t.Errorf("stdout does not skip w1 alone, once:\n%s", out)
	}
	for _, e := range l.TakeEvents() {
		if strings.HasPrefix(e, "w1 ") {
			t.Errorf("the rotation asked w1: %s", e)
		}
	}
	if fps, _ := pki.Fingerprints(l.Nodes["w1"].Cert.ClusterCA()); len(fps) != 1 {
		t.Errorf("w1 trusts %d cluster CAs, want the old one alone", len(fps))
	}
}

// TestRotateResumeSkipsRevokedNodes resumes a rotation of the cluster CA after its switch: the
// revoked w1, which trusts the old CA alone, refuses the run's admin certificate of the new one,
// and the run still reads the certificate w1 presents and skips it instead of waiting for it.
func TestRotateResumeSkipsRevokedNodes(t *testing.T) {
	l := newRotationLab(t)
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("w1", "", time.Now().Add(time.Hour))
		return err
	})
	if err := l.rotate("lab/ca"); err != nil {
		t.Fatal(err)
	}
	l.ta.stdout.Reset()
	if err := l.rotate("lab/ca", "--resume", "--finish-now", "--timeout", "2s"); err != nil {
		t.Fatal(err)
	}
	if s := l.secrets(); s.Rotation != nil {
		t.Errorf("the secrets file records %q, want the rotation finished", l.phase())
	}
	if out := l.ta.stdout.String(); strings.Count(out, "skipping w1: revoked: its certificate was issued ") != 1 {
		t.Errorf("stdout does not skip w1 once:\n%s", out)
	}
}

// TestRotateResumeWaitsForUnverifiedRevokedNodes resumes the rotation of
// TestRotateResumeSkipsRevokedNodes with w1's address answered by another party, which presents a
// certificate issued before w1's cutoff: a self-signed one, or w1's own chain, which is public,
// without its key. Anyone at the address may do either, so the run waits for w1 instead of
// skipping it.
func TestRotateResumeWaitsForUnverifiedRevokedNodes(t *testing.T) {
	for _, tc := range []struct {
		name string
		cert func(t *testing.T, l *rotationLab) tls.Certificate
	}{
		{"self-signed", func(t *testing.T, _ *rotationLab) tls.Certificate {
			ck, err := pki.SelfSigned("w1", time.Now().Add(-time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			cert, err := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
			if err != nil {
				t.Fatal(err)
			}
			return cert
		}},
		{"w1's chain without its key", func(t *testing.T, l *rotationLab) tls.Certificate {
			conn, err := tls.Dial("tcp", l.Addrs["w1"], &tls.Config{InsecureSkipVerify: true})
			if err != nil {
				t.Fatal(err)
			}
			cs := conn.ConnectionState()
			conn.Close()
			ck, err := pki.SelfSigned("other", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			other, err := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
			if err != nil {
				t.Fatal(err)
			}
			cert := tls.Certificate{PrivateKey: other.PrivateKey}
			for _, c := range cs.PeerCertificates {
				cert.Certificate = append(cert.Certificate, c.Raw)
			}
			return cert
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newRotationLab(t)
			l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
				_, err := s.Revoke("w1", "", time.Now().Add(time.Hour))
				return err
			})
			if err := l.rotate("lab/ca"); err != nil {
				t.Fatal(err)
			}
			impostor := httptest.NewUnstartedServer(http.NotFoundHandler())
			impostor.TLS = &tls.Config{Certificates: []tls.Certificate{tc.cert(t, l)}}
			impostor.Config.ErrorLog = log.New(io.Discard, "", 0)
			impostor.StartTLS()
			t.Cleanup(impostor.Close)
			l.Addrs["w1"] = impostor.Listener.Addr().String()
			l.ta.stdout.Reset()
			if err := l.rotate("lab/ca", "--resume", "--finish-now", "--timeout", "200ms"); err == nil {
				t.Error("the resumed run finished, want it to wait for w1")
			}
			if l.secrets().Rotation == nil {
				t.Error("the secrets file records no rotation, want it unfinished")
			}
			if out := l.ta.stdout.String(); strings.Contains(out, "skipping w1") {
				t.Errorf("stdout skips w1:\n%s", out)
			}
		})
	}
}

// TestRotateIgnoreRevoked rotates every node, the revoked ones too, and warns that revoked nodes
// in the cluster files take part.
func TestRotateIgnoreRevoked(t *testing.T) {
	l := newRotationLab(t)
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("w1", "", time.Now().Add(time.Hour))
		return err
	})
	for _, args := range [][]string{{"lab/ca", "--ignore-revoked"}, {"lab/ca", "--resume", "--ignore-revoked"}} {
		if err := l.rotate(args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if l.phase() != "refresh applied" {
		t.Fatalf("the secrets file records %q, want the refresh applied", l.phase())
	}
	if out := l.ta.stdout.String(); strings.Contains(out, "skipping") {
		t.Errorf("stdout skips a node:\n%s", out)
	}
	if fps, _ := pki.Fingerprints(l.Nodes["w1"].Cert.ClusterCA()); len(fps) != 2 {
		t.Errorf("w1 trusts %d cluster CAs, want both", len(fps))
	}
	warning := "chalkctl: warning: --ignore-revoked: rotate skips no revoked or retired node, so one still in the cluster files receives"
	if got := l.ta.stderr.String(); strings.Count(got, warning) != 2 || !strings.Contains(got, "remove them from the cluster files first") {
		t.Errorf("stderr = %q, want the warning once a run", got)
	}
}

// TestRotateUnknownTarget refuses a target the images of the cluster do not declare before the
// secrets file records anything, naming what the cluster has.
func TestRotateUnknownTarget(t *testing.T) {
	l := newRotationLab(t)
	err := l.rotate("nope")
	if want := "cluster lab declares no material or group nope (it has: cas, encryptionKey, tokenKey)"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
	// A cluster without a flavor declares none.
	plain := newRotationLabOf(t, []testNode{{"r1", "", "plain-metal"}, {"r2", "", "plain-metal"}})
	if err := plain.rotate("cas"); err == nil || !strings.Contains(err.Error(), "the images of cluster lab declare no materials, so it has no cas to rotate") {
		t.Errorf("rotate cas of a cluster without a flavor: %v", err)
	}
	if l.phase() != "" || plain.phase() != "" {
		t.Errorf("the secrets files record %q and %q", l.phase(), plain.phase())
	}
	// The refusal comes before any fence is taken.
	if rec, err := engine.ReadRecord(filepath.Join(l.ta.dir, "runs"), "lab"); err != nil || rec != nil {
		t.Errorf("the run record after the refusal: %+v, %v", rec, err)
	}
}

// TestRotateNodeIssuer runs the node issuer's rotation in one go: the coordinators hold the new
// node issuer, every node serves a certificate of it, nobody's trust changes, and the secrets file
// records no rotation afterwards.
func TestRotateNodeIssuer(t *testing.T) {
	l := newRotationLab(t)
	before := l.secrets()
	if err := l.rotate("node-issuer"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "" {
		t.Fatalf("the secrets file records %q, want the rotation ended", l.phase())
	}
	s := l.secrets()
	if secretstest.NodeIssuer(t, s) == secretstest.NodeIssuer(t, before) || s.CA.Current.CertKey() != before.CA.Current.CertKey() {
		t.Fatalf("node issuer changed %v, cluster CA kept %v", secretstest.NodeIssuer(t, s) != secretstest.NodeIssuer(t, before), s.CA.Current.CertKey() == before.CA.Current.CertKey())
	}
	nodeIssuer := rotationtest.Fingerprint(t, secretstest.NodeIssuer(t, s).Certificate)
	clusterCA, _ := pki.Fingerprints(s.CABundle())
	for name, n := range l.Nodes {
		if !n.ServesNodeIssuer(nodeIssuer) {
			t.Errorf("%s does not serve a certificate of the new node issuer", name)
		}
		if fps, _ := pki.Fingerprints(n.Cert.ClusterCA()); !slices.Equal(fps, clusterCA) {
			t.Errorf("%s trusts %d cluster CAs, want the one", name, len(fps))
		}
		if cas := n.Cert.NodeIssuers(); len(cas) != 1 || pki.Fingerprint(cas[0].Raw) != nodeIssuer {
			t.Errorf("%s trusts %d node issuers, want the new one alone", name, len(cas))
		}
		if strings.HasPrefix(name, "cp") && !holdsNodeIssuer(t, n, secretstest.NodeIssuer(t, s)) {
			t.Errorf("%s does not hold the new node issuer", name)
		}
	}
	out := l.ta.stdout.String()
	for _, want := range []string{"trusts the 1 cluster CA and the 2 node issuers of the secrets", "cp1 renews node certificates with the new node issuer", "n1 serves a certificate of the new node issuer", "rotation lab/node-issuer is finished", "accepts node peers of it alone"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "--finish") {
		t.Errorf("the rotation paused:\n%s", out)
	}
}

// TestRotateNodeIssuerWithoutHolders rotates the node issuer of a cluster no node of which holds
// it, as a cluster of plain images: every node gets a certificate of the new node issuer.
func TestRotateNodeIssuerWithoutHolders(t *testing.T) {
	l := newRotationLabOf(t, []testNode{{"r1", "", "plain-metal"}, {"r2", "", "plain-metal"}})
	if err := l.rotate("node-issuer"); err != nil {
		t.Fatal(err)
	}
	nodeIssuer := rotationtest.Fingerprint(t, secretstest.NodeIssuer(t, l.secrets()).Certificate)
	for name, n := range l.Nodes {
		if !n.ServesNodeIssuer(nodeIssuer) {
			t.Errorf("%s does not serve a certificate of the new node issuer", name)
		}
	}
	if !strings.Contains(l.ta.stdout.String(), "no node renews node certificates itself; chalkctl node renew issues them from the new node issuer") {
		t.Errorf("output:\n%s", l.ta.stdout)
	}
}

// A rotation takes the coordinators first, then every other node in name order.
func TestRotationOrdersAllNodes(t *testing.T) {
	dir := t.TempDir()
	nodes := []testNode{{"w1", secretstest.Flavor, "w-metal"}, {"a0", secretstest.Flavor, "a-metal"}, {"cp1", secretstest.Flavor, "cp-metal"}}
	path := writeNodes(t, dir, nodes, nil)
	for _, n := range nodes {
		writeImageDir(t, filepath.Join(dir, "images", n.image), n.image, "metal", testRootHash, true)
	}
	a := &app{}
	a.setFlavors([]ctlflavor.Plugin{chalktest{}})
	c, err := a.loadAt(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	ordered, err := rotate.Nodes(c.Cluster)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range ordered {
		got = append(got, n.Name)
	}
	if want := []string{"cp1", "a0", "w1"}; !slices.Equal(got, want) {
		t.Errorf("nodes = %v, want %v", got, want)
	}
}

// TestRotationKeepsTheVersionBeforeIt leaves the secrets file's previous version at the one the
// rotation started from, whatever the phases wrote, and names it at the finish.
func TestRotationKeepsTheVersionBeforeIt(t *testing.T) {
	l := newRotationLab(t)
	path := filepath.Join(l.ta.dir, "secrets.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.rotate("node-issuer"); err != nil {
		t.Fatalf("%v\n%s", err, l.ta.stdout)
	}
	if prev, _ := os.ReadFile(path + ".prev"); !bytes.Equal(prev, before) {
		t.Error("secrets.json.prev is not the file from before the rotation")
	}
	if want := "the version from before the rotation is " + path + ".prev"; !strings.Contains(l.ta.stdout.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, l.ta.stdout)
	}
}

// A phase that did not start continues with the command that repeats the Step: one of a run with
// --finish-now with --finish-now, so the retry passes the guards the operator chose to pass.
func TestStepErrorRepeatsTheRequest(t *testing.T) {
	pe := &sdkrotation.PhaseError{Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetCA}, Rotation: clustersecrets.Rotation{Target: clustersecrets.TargetCA, Phase: clustersecrets.PhaseRefresh, Applied: true}, Err: errors.New("no answer")}
	req := sdkrotation.Request{Declarations: secretstest.Declarations(), Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetCA}, FinishNow: true}
	if err := stepError(pe, again(req)); !strings.HasSuffix(err.Error(), "; continue with chalkctl rotate lab/ca --finish-now") {
		t.Errorf("err = %v, want it to continue with --finish-now", err)
	}
}

// A phase that stopped continues with the command that repeats the run: --finish-now for a run
// with it, whether it stopped at a node or as it started; --resume for another.
func TestStoppedRepeatsTheRequest(t *testing.T) {
	clusterCA := clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetCA}
	rot := clustersecrets.Rotation{Target: clustersecrets.TargetCA, Phase: clustersecrets.PhaseFinish}
	now := sdkrotation.Request{Declarations: secretstest.Declarations(), Target: clusterCA, FinishNow: true}
	if err := stopped(clusterCA, rot, errors.New("w1 does not answer"), again(now)); !strings.Contains(err.Error(), "continue with chalkctl rotate lab/ca --finish-now") || strings.Contains(err.Error(), "--resume") {
		t.Errorf("err = %v, want it to continue with --finish-now", err)
	}
	pe := &sdkrotation.PhaseError{Target: clusterCA, Rotation: rot, Started: true, Err: errors.New("no answer")}
	if err := stepError(pe, again(now)); !strings.Contains(err.Error(), "continue with chalkctl rotate lab/ca --finish-now") || strings.Contains(err.Error(), "--resume") {
		t.Errorf("a started phase: err = %v, want it to continue with --finish-now", err)
	}
	resume := sdkrotation.Request{Declarations: secretstest.Declarations(), Target: clusterCA}
	if err := stopped(clusterCA, rot, errors.New("w1 does not answer"), again(resume)); !strings.Contains(err.Error(), "continue with chalkctl rotate lab/ca --resume") || strings.Contains(err.Error(), "--finish") {
		t.Errorf("err = %v, want it to continue with --resume", err)
	}
}

// again gives --finish-now for a request that passes the overridable guards, --resume for any
// other, a begin too: the retry continues the rotation the begin recorded.
func TestAgainKeepsFinishNow(t *testing.T) {
	req := sdkrotation.Request{Declarations: secretstest.Declarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "tokenKey"}, Begin: true, FinishNow: true}
	if got := again(req); got != "chalkctl rotate lab/tokenKey --finish-now" {
		t.Errorf("again = %q", got)
	}
	req.FinishNow = false
	if got := again(req); got != "chalkctl rotate lab/tokenKey --resume" {
		t.Errorf("again = %q", got)
	}
}

// chalkctl keeps stepping at the guards only while each may pass on its own before --timeout
// ends: a RETRY, or a Time guard whose Until comes first.
func TestPassOnTheirOwn(t *testing.T) {
	deadline := time.Now().Add(10 * time.Minute)
	retry := sdkrotation.Guard{Kind: sdkrotation.GuardHook, Hook: &sdkrotation.HookAnswer{Answer: "RETRY"}}
	soon := sdkrotation.Guard{Kind: sdkrotation.GuardTime, Until: time.Now().Add(time.Minute)}
	late := sdkrotation.Guard{Kind: sdkrotation.GuardTime, Until: time.Now().Add(time.Hour)}
	denied := sdkrotation.Guard{Kind: sdkrotation.GuardHook, Hook: &sdkrotation.HookAnswer{Answer: "DENIED recreate"}}
	unanswered := sdkrotation.Guard{Kind: sdkrotation.GuardHook, Hook: &sdkrotation.HookAnswer{Answer: "UNANSWERED"}}
	for _, c := range []struct {
		guards []sdkrotation.Guard
		want   bool
	}{
		{[]sdkrotation.Guard{retry, soon}, true},
		{[]sdkrotation.Guard{retry, late}, false},
		{[]sdkrotation.Guard{retry, denied}, false},
		{[]sdkrotation.Guard{unanswered}, false},
	} {
		if got := passOnTheirOwn(c.guards, deadline); got != c.want {
			t.Errorf("%+v: %t", c.guards, got)
		}
	}
}

// A node whose name is retired needs no address: rotate leaves it out before it reaches any node,
// so cluster files that name no address of it, without --address, rotate.
func TestRotateNeedsNoAddressOfARetiredNode(t *testing.T) {
	l := newRotationLab(t)
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Retire("w1")
		return err
	})
	data, err := os.ReadFile(l.ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	inv := regexp.MustCompile(`(w1: \{)address: [0-9.]+, `).ReplaceAllString(string(data), "$1")
	if inv == string(data) {
		t.Fatalf("the cluster files name no address of w1 to drop:\n%s", data)
	}
	if err := os.WriteFile(l.ta.fleetFile, []byte(inv), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"rotate", "lab/ca", "--file", l.ta.fleetFile}
	for name, addr := range l.Addrs {
		if name != "w1" {
			args = append(args, "--address", name+"="+addr)
		}
	}
	if err := l.ta.run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "refresh applied" {
		t.Errorf("the secrets file records %q, want the refresh applied", l.phase())
	}
}

// rotate os-ca is refused with what replaced it: each cluster has its own CA.
func TestRotateOSCAIsGone(t *testing.T) {
	l := newRotationLab(t)
	for _, target := range []string{"os-ca", "lab/os-ca"} {
		err := l.rotate(target)
		if want := "os-ca is gone: each cluster has its own CA; rotate <cluster>/ca"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("rotate %s = %v, want %q", target, err, want)
		}
	}
	if l.secrets().Rotating() {
		t.Errorf("the secrets file records a rotation: %v", anyRotation(l.secrets()))
	}
}

// rotate lab2/cas, on a fleet of two chalktest clusters, changes the four CAs of lab2's group cas
// alone and delivers to lab2's nodes alone: lab's nodes serve no fake, so a call to one fails.
func TestRotateCASOfOneOfTwoClusters(t *testing.T) {
	ta := newTestApp(t)
	ta.pollInterval = 5 * time.Millisecond
	ta.setFlavors([]ctlflavor.Plugin{chalktest{}})
	lab2Secrets := secretstest.Cluster(t, "lab2", time.Now())
	data, err := lab2Secrets.Encode()
	if err != nil {
		t.Fatal(err)
	}
	lab2Path := filepath.Join(ta.dir, "lab2.json")
	writeFile(t, lab2Path, string(data))
	nodes := []testNode{{"cp1", secretstest.Flavor, "cp-metal"}, {"w1", secretstest.Flavor, "w-metal"}}
	ta.fleetFile = writeNodes(t, ta.dir, nodes, nil)
	docs, err := os.ReadFile(ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	labDoc := otherCluster(t, string(docs), "lab", "  flavor: chalktest\n  files: [cluster.yaml]\n")
	lab2 := strings.ReplaceAll(string(docs), "clusterRef: {name: lab}", "clusterRef: {name: lab2}")
	lab2 = strings.Replace(lab2, "kind: Cluster\nmetadata: {name: lab}", "kind: Cluster\nmetadata: {name: lab2}", 1)
	cpa, err := os.ReadFile(filepath.Join(ta.dir, "nodes", "cp1.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ta.dir, "nodes", "cpa.yaml"), strings.Replace(string(cpa), "10.0.0.11/24", "10.0.0.21/24", 1))
	lab2 += labDoc +
		"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: pool-lab}\nspec:\n  clusterRef: {name: lab}\n  imageName: cp-metal\n  machines:\n    cpa: {address: 10.0.0.21, files: [nodes/cpa.yaml]}\n"
	writeFile(t, ta.fleetFile, lab2)
	l := &rotationLab{t: t, ta: ta}
	l.Cluster = rotationtest.New(t, lab2Secrets, l.specs(t, nodes))
	// The target names its cluster, over the context's.
	ta.setContext(t, "lab", contexts.Context{File: ta.fleetFile, Cluster: "lab"})
	if err := l.rotate("lab2/cas", "--secrets", lab2Path); err != nil {
		t.Fatalf("rotate lab2/cas: %v\n%s", err, ta.stdout)
	}
	after := readSecretsAt(t, lab2Path)
	if after.Rotating() {
		t.Fatalf("the secrets file still records a rotation: %v", anyRotation(after))
	}
	lab := ta.readSecrets(t)
	for _, m := range []string{"ca", "proxyCA", "storeCA", "servingCA"} {
		if after.Materials[m].Current.Certificate == lab2Secrets.Materials[m].Current.Certificate {
			t.Errorf("lab2's %s did not rotate", m)
		}
		if lab.Materials[m].Current.Certificate != ta.secrets.Materials[m].Current.Certificate {
			t.Errorf("rotating lab2/cas changed lab's %s", m)
		}
	}
	if !strings.Contains(ta.stdout.String(), "rotation lab2/cas is finished") || strings.Contains(ta.stdout.String(), "cpa") {
		t.Errorf("output:\n%s", ta.stdout)
	}
}

// rotate's completion lists the targets of the cluster files: each cluster's CA and node issuer,
// then the groups and materials of its images.
func TestRotateTargetCompletion(t *testing.T) {
	l := newRotationLab(t)
	out, err := l.ta.app.rotationTargets(context.Background(), ctlflavor.ClusterFlags{File: l.ta.fleetFile})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"lab/ca", "lab/node-issuer", "lab/cas", "lab/encryptionKey", "lab/tokenKey"}; !slices.Equal(out, want) {
		t.Errorf("targets %q, want %q", out, want)
	}
	if err := l.ta.run(context.Background(), []string{"__complete", "rotate", "--file", l.ta.fleetFile, ""}); err != nil {
		t.Fatal(err)
	}
	if got := l.ta.stdout.String(); !strings.Contains(got, "lab/cas\n") || !strings.Contains(got, "lab/ca\n") {
		t.Errorf("rotate's completion printed:\n%s", got)
	}
	// With --cluster, the targets of that cluster alone.
	out, err = l.ta.app.rotationTargets(context.Background(), ctlflavor.ClusterFlags{File: l.ta.fleetFile, Cluster: "lab"})
	if err != nil || !slices.Contains(out, "lab/ca") || !slices.Contains(out, "lab/cas") {
		t.Errorf("targets of --cluster lab: %q, %v", out, err)
	}
	// Completion runs no pre-run hooks, yet takes the cluster files of the context in effect, and
	// --file given beats them.
	complete := func(args ...string) string {
		t.Helper()
		l.ta.stdout.Reset()
		if err := l.ta.run(context.Background(), append([]string{"__complete", "rotate"}, args...)); err != nil {
			t.Fatal(err)
		}
		return l.ta.stdout.String()
	}
	l.ta.setContext(t, "lab", contexts.Context{File: l.ta.fleetFile})
	if got := complete(""); !strings.Contains(got, "lab/cas\n") {
		t.Errorf("rotate's completion in context lab printed:\n%s", got)
	}
	l.ta.setContext(t, "lab", contexts.Context{File: filepath.Join(l.ta.dir, "missing.yaml")})
	if got := complete("--file", l.ta.fleetFile, ""); !strings.Contains(got, "lab/cas\n") {
		t.Errorf("rotate's completion with --file printed:\n%s", got)
	}
}

// A rotation the images' descriptor declares runs the flavor's hooks: gate on every node in turn,
// and at the finish its guards. chalkctl stops at once at a DENIED, printing each guard and how to
// go on; --finish-now on the recorded rotation passes the guard, saying so, and finishes it.
func TestRotateDeclaredRotation(t *testing.T) {
	l := newRotationLab(t)
	read := func(name string) hook.Handler {
		return hook.Read(name, func(context.Context, hook.Call, hook.None) hook.Result[hook.None] { return hook.OK(hook.None{}, "") })
	}
	table := simnode.Table(t, secretstest.Flavor, read("current"), read("tokens"))
	desc := `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest", "rotations": {"tokenKey":
		{"gate": {"hook": "current"}, "finishGuards": {"tokensCurrent": {"hook": "tokens", "on": {"anyOf": "true"}}}}}}`
	for _, image := range []string{"cp-metal", "w-metal", "n-metal"} {
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "orchestration.json"), desc)
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "hooks.json"), string(table))
	}
	l.Nodes["cp1"].Script = map[string][]string{"tokens": {"DENIED recreate 1 Secret holds a token of the old key"}}
	if err := l.rotate("lab/tokenKey"); err != nil {
		t.Fatalf("rotate: %v\n%s", err, l.ta.stdout)
	}
	out := l.ta.stdout.String()
	for _, want := range []string{"  cp1: gate current on cp1: OK", "rotation lab/tokenKey: the finish waits for 1 guard:\n" +
		`  tokensCurrent (tokens on cp1): DENIED recreate "1 Secret holds a token of the old key"` + "\n" +
		"chalkctl rotate lab/tokenKey --resume finishes the rotation once they pass; --finish-now finishes it now.\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if l.phase() != "refresh applied" {
		t.Errorf("phase %q, want the refresh applied", l.phase())
	}
	l.ta.stdout.Reset()
	if err := l.rotate("lab/tokenKey", "--finish-now"); err != nil || l.phase() != "" {
		t.Fatalf("--finish-now: %v, phase %q\n%s", err, l.phase(), l.ta.stdout)
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "rotation lab/tokenKey: --finish-now passes 1 guard without waiting for it:\n  tokensCurrent: not asked\n") {
		t.Errorf("--finish-now does not name the guard it passed:\n%s", out)
	}
}

// A guard --finish-now cannot pass holds the finish: chalkctl names it and says only --resume
// finishes the rotation once it passes.
func TestRotateGuardFinishNowCannotPass(t *testing.T) {
	l := newRotationLab(t)
	read := func(name string) hook.Handler {
		return hook.Read(name, func(context.Context, hook.Call, hook.None) hook.Result[hook.None] { return hook.OK(hook.None{}, "") })
	}
	table := simnode.Table(t, secretstest.Flavor, read("encrypted"))
	desc := `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest", "rotations": {"tokenKey":
		{"finishGuards": {"encryptedCurrent": {"hook": "encrypted", "on": {"anyOf": "true"}, "overridable": false}}}}}`
	for _, image := range []string{"cp-metal", "w-metal", "n-metal"} {
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "orchestration.json"), desc)
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "hooks.json"), string(table))
	}
	l.Nodes["cp1"].Script = map[string][]string{"encrypted": {"DENIED old 3 objects under the old key", "OK"}}
	if err := l.rotate("lab/tokenKey", "--finish-now"); err != nil {
		t.Fatalf("rotate: %v\n%s", err, l.ta.stdout)
	}
	if want := "encryptedCurrent cannot be overridden. chalkctl rotate lab/tokenKey --resume finishes the rotation once they pass.\n"; !strings.Contains(l.ta.stdout.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, l.ta.stdout)
	}
	if l.phase() != "refresh applied" {
		t.Fatalf("phase %q, want the refresh applied", l.phase())
	}
	if err := l.rotate("lab/tokenKey", "--resume"); err != nil || l.phase() != "" {
		t.Fatalf("--resume once the guard passes: %v, phase %q\n%s", err, l.phase(), l.ta.stdout)
	}
}

// --finish-now on a target without a recorded rotation begins one and runs it to its end.
func TestRotateFinishNowFromTheBegin(t *testing.T) {
	l := newRotationLab(t)
	if err := l.rotate("lab/ca", "--finish-now"); err != nil || l.phase() != "" {
		t.Fatalf("rotate --finish-now: %v, phase %q\n%s", err, l.phase(), l.ta.stdout)
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "rotation lab/ca: --finish-now passes 1 guard") || !strings.Contains(out, "rotation lab/ca is finished") {
		t.Errorf("output:\n%s", out)
	}
}

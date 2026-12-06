package chalkctl

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	ctlflavor "github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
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
	// nodeCAs are the fingerprints of the node CA each node of the chalktest flavor holds, as its
	// materials last delivered it; Mu guards them.
	nodeCAs map[string]string
}

// labNode is the chalktest flavor's part of a node of a rotationLab: it records each delivery of
// the node's materials as "<node> share", runs the lab's OnShare, and reports the node CA the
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
	if fp, ok := n.l.nodeCAs[n.name]; ok {
		st.Certificates = append(st.Certificates, &nodev1.CertificateStatus{Name: client.NameNodeCA, Fingerprint: fp})
	}
}

func (n labNode) ApplyFlavor(ms *nodev1.Materials) error {
	n.l.Record(n.name + " share")
	for _, m := range ms.GetMaterials() {
		if m.GetName() != materials.NodeCA {
			continue
		}
		cert, err := pki.ParseCertificate(m.GetCurrent())
		if err != nil {
			return err
		}
		n.l.Mu.Lock()
		if n.l.nodeCAs == nil {
			n.l.nodeCAs = map[string]string{}
		}
		n.l.nodeCAs[n.name] = pki.Fingerprint(cert.Raw)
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

// holdsNodeCA reports whether the node was delivered the node CA ca among its materials.
func holdsNodeCA(t *testing.T, n *rotationtest.Node, ca pki.CertKey) bool {
	t.Helper()
	n.Mu.Lock()
	defer n.Mu.Unlock()
	for _, m := range n.Materials.GetMaterials() {
		if m.GetName() == materials.NodeCA {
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
	l.Cluster = rotationtest.New(t, ta.secrets, l.specs(t, nodes, ""))
	l.Failing = l.failing
	return l
}

// specs writes the images of the nodes, from which chalkctl reads what each node's materials are
// cut by, and returns the nodes' specs in the cluster, "" for New's: a node of the chalktest
// flavor gets the lab's part of it.
func (l *rotationLab) specs(t *testing.T, nodes []testNode, cluster string) []rotationtest.Spec {
	t.Helper()
	var specs []rotationtest.Spec
	for _, n := range nodes {
		writeImageDir(t, filepath.Join(l.ta.dir, "images", n.image), n.image, "metal", testRootHash, n.flavor != "")
		spec := rotationtest.Spec{Name: n.name, Cluster: cluster}
		if n.flavor != "" {
			spec.Flavor = labNode{l: l, name: n.name}
		}
		specs = append(specs, spec)
	}
	return specs
}

// run runs chalkctl with the lab's fleet documents and every node's address.
func (l *rotationLab) run(args ...string) error {
	args = append(slices.Clone(args), "--fleet", l.ta.fleetFile)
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
	args = append(args, "--fleet", l.ta.fleetFile)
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

// TestRotateOSCA runs the OS CA's rotation: every node trusts both OS CAs and the rotation pauses
// for new client files, coordinators get the new node CA, every node a certificate of it, and
// the finish leaves the new OS CA alone, after which a client file of the old one is refused and
// one issued at the pause still works.
func TestRotateOSCA(t *testing.T) {
	l := newRotationLab(t)
	oldConfig := l.ta.writeConfig(t, "alice", pki.RoleReader, time.Hour, time.Now())
	if err := l.rotate("os-ca"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "accept applied" {
		t.Fatalf("the secrets file records %q, want the accept phase applied and the rotation paused", l.phase())
	}
	for _, want := range []string{"Issue new client files now", "chalkctl client new", "--resume"} {
		if !strings.Contains(l.ta.stdout.String(), want) {
			t.Errorf("the pause after the accept phase does not say %q: %s", want, l.ta.stdout)
		}
	}
	// A client file issued at the pause carries both roots and works throughout.
	carol := filepath.Join(l.ta.dir, "carol.json")
	if err := l.ta.run(context.Background(), []string{"client", "new", "--name", "carol", "--role", "reader", "--out", carol}); err != nil {
		t.Fatal(err)
	}
	if creds, err := l.ta.configCredentials(carol); err != nil || strings.Count(creds.osCA, "BEGIN CERTIFICATE") != 2 {
		t.Fatalf("the client file issued at the pause: %v, want both OS CAs", err)
	}
	if _, err := l.statusWith(carol, "w1"); err != nil {
		t.Errorf("a client file issued at the pause: %v", err)
	}

	l.ta.stdout.Reset()
	if err := l.rotate("os-ca", "--resume"); err != nil {
		t.Fatal(err)
	}
	s := l.secrets()
	if l.phase() != "refresh applied" {
		t.Fatalf("the secrets file records %q, want the refresh applied", l.phase())
	}
	both, _ := pki.Fingerprints(s.OSCABundle())
	nodeCA := rotationtest.Fingerprint(t, secretstest.NodeCA(t, s).Certificate)
	for name, n := range l.Nodes {
		if fps, _ := pki.Fingerprints(n.Cert.OSCA()); !slices.Equal(slices.Sorted(slices.Values(fps)), slices.Sorted(slices.Values(both))) || len(fps) != 2 {
			t.Errorf("%s trusts %d OS CAs, want both", name, len(fps))
		}
		if !n.ServesNodeCA(nodeCA) {
			t.Errorf("%s does not serve a certificate of the new node CA", name)
		}
		if strings.HasPrefix(name, "cp") && !holdsNodeCA(t, n, secretstest.NodeCA(t, s)) {
			t.Errorf("%s does not hold the new node CA", name)
		}
	}
	for _, want := range []string{"serves a certificate of the new node CA", "chalkctl client new", "--finish"} {
		if !strings.Contains(l.ta.stdout.String(), want) {
			t.Errorf("the pause after the refresh does not say %q: %s", want, l.ta.stdout)
		}
	}
	if _, err := l.statusWith(carol, "w1"); err != nil {
		t.Errorf("after the refresh, a client file issued at the pause: %v", err)
	}
	// Before the finish the old client file still authenticates; it cannot verify the nodes'
	// new certificates any more.
	if _, err := l.statusWith(oldConfig, "w1"); err == nil {
		t.Error("a client file of the old OS CA verified a node serving a certificate of the new node CA")
	}
	if err := l.authenticatesWith(oldConfig, "w1"); err != nil {
		t.Errorf("before the finish, a node refused the certificate of a client file of the old OS CA: %v", err)
	}
	if err := l.rotate("os-ca", "--finish"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "" {
		t.Fatalf("the secrets file still records %q", l.phase())
	}
	s = l.secrets()
	if len(s.Accepted.OSCA) != 0 {
		t.Error("the secrets file still accepts the old OS CA")
	}
	only, _ := pki.Fingerprints(s.OSCABundle())
	for name, n := range l.Nodes {
		if fps, _ := pki.Fingerprints(n.Cert.OSCA()); !slices.Equal(fps, only) {
			t.Errorf("%s still trusts %d OS CAs", name, len(fps))
		}
	}
	// A client file of the old OS CA is refused; one issued at the pause or now works.
	if err := l.ta.run(context.Background(), []string{"status", "w1", "--config", oldConfig, "--fleet", l.ta.fleetFile, "--address", l.Addrs["w1"]}); err == nil {
		t.Error("a client file of the old OS CA reached a node after the finish")
	}
	if err := l.authenticatesWith(oldConfig, "w1"); err == nil {
		t.Error("after the finish, a node accepted the certificate of a client file of the old OS CA")
	}
	if _, err := l.statusWith(carol, "w1"); err != nil {
		t.Errorf("after the finish, a client file issued at the pause: %v", err)
	}
	l.ta.secrets = s
	newConfig := l.ta.writeConfig(t, "bob", pki.RoleReader, time.Hour, time.Now())
	if _, err := l.statusWith(newConfig, "w1"); err != nil {
		t.Errorf("a client file of the new OS CA: %v", err)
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
	err := l.rotate("os-ca")
	if err == nil || !strings.Contains(err.Error(), "w1") || !strings.Contains(err.Error(), "--resume") {
		t.Fatalf("err = %v, want the phase stopped naming w1 and --resume", err)
	}
	if l.phase() != string(clustersecrets.PhaseAccept) {
		t.Fatalf("the secrets file records %q, want the accept phase not applied", l.phase())
	}
	// The other nodes took the phase.
	if fps, _ := pki.Fingerprints(l.Nodes["cp1"].Cert.OSCA()); len(fps) != 2 {
		t.Error("cp1 did not take the accept phase")
	}
	l.Nodes["w1"].Down = false
	if err := l.rotate("os-ca", "--resume"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "accept applied" {
		t.Errorf("after --resume the secrets file records %q", l.phase())
	}
	if err := l.rotate("os-ca", "--resume"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "refresh applied" {
		t.Errorf("after the second --resume the secrets file records %q", l.phase())
	}
	// Resuming once more repeats nothing that changed a node.
	l.TakeEvents()
	if err := l.rotate("os-ca", "--resume"); err != nil {
		t.Fatal(err)
	}
	if events := l.TakeEvents(); len(events) != 0 {
		t.Errorf("resuming at the pause asked the nodes %v", events)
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
	// cp2's unit granted the materials does not start again on its delivery.
	l.Nodes["cp2"].Stuck = []string{"chalktest.service"}
	err := l.rotate("encryptionKey", "--timeout", "200ms")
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
	for _, kind := range []clustersecrets.Target{{Name: "os-ca"}, {Cluster: "lab", Name: "node-ca"}, {Cluster: "lab", Name: "cas"}, {Cluster: "lab", Name: "tokenKey"}, {Cluster: "lab", Name: "encryptionKey"}} {
		for _, phase := range []clustersecrets.Phase{clustersecrets.PhaseAccept, clustersecrets.PhaseSwitch, clustersecrets.PhaseRefresh, clustersecrets.PhaseFinish} {
			// The node CA's accept and finish reach no node, so no node can stop them.
			if kind == (clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}) && (phase == clustersecrets.PhaseAccept || phase == clustersecrets.PhaseFinish) {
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
					switch r := l.secrets().RotationOf(kind.Cluster); {
					case r == nil:
					case r.Phase == clustersecrets.PhaseRefresh && r.Applied:
						args = append(args, "--finish", "--now")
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
				// The run that reaches the OS CA's finish runs with --finish, which continues it, as
				// --resume would stop short of it; a material's rotation pauses nowhere.
				continues := "--resume"
				if phase == clustersecrets.PhaseFinish && kind.IsOSCA() {
					continues = "--finish"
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
					if fps, _ := pki.Fingerprints(n.Cert.OSCA()); kind == (clustersecrets.Target{Name: clustersecrets.TargetOSCA}) && len(fps) != 1 {
						t.Errorf("%s trusts %d OS CAs after the rotation", name, len(fps))
					}
					n.Mu.Lock()
					// The node CA's finish reaches no node, so its holders keep the old one accepted.
					for _, m := range n.Materials.GetMaterials() {
						if len(m.GetAccepted()) > 0 && m.GetName() != materials.NodeCA {
							t.Errorf("%s still accepts an old %s", name, m.GetName())
						}
					}
					n.Mu.Unlock()
				}
				if s.Rotating() || s.Accepted.OSCA != nil {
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
		base := []string{"--fleet", l.ta.fleetFile, "--secrets", path}
		for _, args := range [][]string{{"rotate", "cas", "--resume"}, {"rotate", "os-ca", "--finish"}, {"rotate", "node-ca"}} {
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
	// is refused by the run lock or the record, and the OS CA's rotation reads the file.
	for i, want := range []string{"another command holds", "records no rotation of os-ca", "rotation lab/cas is in its accept phase"} {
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
	before := l.secrets().Clusters["lab"].Materials["ca"].Current.Certificate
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
	if s := l.secrets(); !changed || !slices.Equal(s.Recipients, []string{"age1meanwhile"}) || s.Clusters["lab"].Materials["ca"].Current.Certificate == before {
		t.Errorf("after the rotation's saves the file records recipients %q, and ca rotated: %v", s.Recipients, s.Clusters["lab"].Materials["ca"].Current.Certificate != before)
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
	if err := l.rotate("os-ca"); err != nil {
		t.Fatal(err)
	}
	if err := l.rotate("os-ca", "--resume"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "refresh applied" {
		t.Fatalf("the secrets file records %q, want the refresh applied", l.phase())
	}
	out := l.ta.stdout.String()
	if strings.Count(out, "skipping w1: revoked: its certificate was issued ") != 2 || strings.Contains(out, "gone") {
		t.Errorf("stdout does not skip w1 alone in each run:\n%s", out)
	}
	for _, e := range l.TakeEvents() {
		if strings.HasPrefix(e, "w1 ") {
			t.Errorf("the rotation asked w1: %s", e)
		}
	}
	if fps, _ := pki.Fingerprints(l.Nodes["w1"].Cert.OSCA()); len(fps) != 1 {
		t.Errorf("w1 trusts %d OS CAs, want the old one alone", len(fps))
	}
}

// TestRotateIgnoreRevoked rotates every node, the revoked ones too, and warns that revoked nodes
// in the fleet documents take part.
func TestRotateIgnoreRevoked(t *testing.T) {
	l := newRotationLab(t)
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("w1", "", time.Now().Add(time.Hour))
		return err
	})
	for _, args := range [][]string{{"os-ca", "--ignore-revoked"}, {"os-ca", "--resume", "--ignore-revoked"}} {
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
	if fps, _ := pki.Fingerprints(l.Nodes["w1"].Cert.OSCA()); len(fps) != 2 {
		t.Errorf("w1 trusts %d OS CAs, want both", len(fps))
	}
	warning := "chalkctl: warning: --ignore-revoked: rotate skips no revoked or retired node, so one still in the fleet documents receives"
	if got := l.ta.stderr.String(); strings.Count(got, warning) != 2 || !strings.Contains(got, "remove them from the fleet documents first") {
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

// TestRotateNodeCA runs the node CA's rotation in one go: the coordinators hold the new node
// CA, every node serves a certificate of it, nobody's trust changes, and the secrets file records
// no rotation afterwards.
func TestRotateNodeCA(t *testing.T) {
	l := newRotationLab(t)
	before := l.secrets()
	if err := l.rotate("node-ca"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "" {
		t.Fatalf("the secrets file records %q, want the rotation ended", l.phase())
	}
	s := l.secrets()
	if secretstest.NodeCA(t, s) == secretstest.NodeCA(t, before) || s.OSCA != before.OSCA {
		t.Fatalf("node CA changed %v, OS CA kept %v", secretstest.NodeCA(t, s) != secretstest.NodeCA(t, before), s.OSCA == before.OSCA)
	}
	nodeCA := rotationtest.Fingerprint(t, secretstest.NodeCA(t, s).Certificate)
	osCA, _ := pki.Fingerprints(s.OSCABundle())
	for name, n := range l.Nodes {
		if !n.ServesNodeCA(nodeCA) {
			t.Errorf("%s does not serve a certificate of the new node CA", name)
		}
		if fps, _ := pki.Fingerprints(n.Cert.OSCA()); !slices.Equal(fps, osCA) {
			t.Errorf("%s trusts %d OS CAs, want the one", name, len(fps))
		}
		if cas := n.Cert.NodeCAs(); len(cas) != 1 || pki.Fingerprint(cas[0].Raw) != nodeCA {
			t.Errorf("%s trusts %d node CAs, want the new one alone", name, len(cas))
		}
		if strings.HasPrefix(name, "cp") && !holdsNodeCA(t, n, secretstest.NodeCA(t, s)) {
			t.Errorf("%s does not hold the new node CA", name)
		}
	}
	out := l.ta.stdout.String()
	for _, want := range []string{"trusts the 1 OS CA and the 2 node CAs of the secrets", "cp1 renews node certificates with the new node CA", "n1 serves a certificate of the new node CA", "rotation lab/node-ca is finished", "accepts node peers of it alone"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "--finish") {
		t.Errorf("the rotation paused:\n%s", out)
	}
}

// TestRotateNodeCAWithoutHolders rotates the node CA of a cluster no node of which holds it, as
// a cluster of plain images: every node gets a certificate of the new node CA.
func TestRotateNodeCAWithoutHolders(t *testing.T) {
	l := newRotationLabOf(t, []testNode{{"r1", "", "plain-metal"}, {"r2", "", "plain-metal"}})
	if err := l.rotate("node-ca"); err != nil {
		t.Fatal(err)
	}
	nodeCA := rotationtest.Fingerprint(t, secretstest.NodeCA(t, l.secrets()).Certificate)
	for name, n := range l.Nodes {
		if !n.ServesNodeCA(nodeCA) {
			t.Errorf("%s does not serve a certificate of the new node CA", name)
		}
	}
	if !strings.Contains(l.ta.stdout.String(), "no node renews node certificates itself; chalkctl node renew issues them from the new node CA") {
		t.Errorf("output:\n%s", l.ta.stdout)
	}
}

// A rotation takes the coordinators first, then every other node in name order.
func TestRotationOrdersAllNodes(t *testing.T) {
	path := writeNodes(t, t.TempDir(), []testNode{
		{"w1", secretstest.Flavor, "w-metal"}, {"a0", secretstest.Flavor, "a-metal"}, {"cp1", secretstest.Flavor, "cp-metal"},
	}, nil)
	a := &app{}
	a.setFlavors([]ctlflavor.Plugin{chalktest{}})
	c, err := a.loadAt(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := nodesInOrder(c), []string{"cp1", "a0", "w1"}; !slices.Equal(got, want) {
		t.Errorf("allNodes = %v, want %v", got, want)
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
	if err := l.rotate("node-ca"); err != nil {
		t.Fatalf("%v\n%s", err, l.ta.stdout)
	}
	if prev, _ := os.ReadFile(path + ".prev"); !bytes.Equal(prev, before) {
		t.Error("secrets.json.prev is not the file from before the rotation")
	}
	if want := "the version from before the rotation is " + path + ".prev"; !strings.Contains(l.ta.stdout.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, l.ta.stdout)
	}
}

// A phase that did not start continues with the command that repeats the Step: a finish whose
// read of the revoked nodes failed with --finish, which --resume would stop short of.
func TestStepErrorRepeatsTheRequest(t *testing.T) {
	pe := &sdkrotation.PhaseError{Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Rotation: clustersecrets.Rotation{Target: clustersecrets.TargetOSCA, Phase: clustersecrets.PhaseRefresh, Applied: true}, Err: errors.New("no answer")}
	req := sdkrotation.Request{Declarations: secretstest.Declarations(), Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Proceed: sdkrotation.ProceedFinish}
	if err := stepError(pe, again(req)); !strings.HasSuffix(err.Error(), "; continue with chalkctl rotate os-ca --finish") {
		t.Errorf("err = %v, want it to continue with --finish", err)
	}
}

// A phase that stopped continues with the command that repeats the run: a finish that stopped at
// a node, or as it started, with --finish; another run with --resume.
func TestStoppedRepeatsTheRequest(t *testing.T) {
	osCA := clustersecrets.Target{Name: clustersecrets.TargetOSCA}
	rot := clustersecrets.Rotation{Target: clustersecrets.TargetOSCA, Phase: clustersecrets.PhaseFinish}
	finish := sdkrotation.Request{Declarations: secretstest.Declarations(), Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Proceed: sdkrotation.ProceedFinish}
	if err := stopped(osCA, rot, errors.New("w1 does not answer"), again(finish)); !strings.Contains(err.Error(), "continue with chalkctl rotate os-ca --finish") || strings.Contains(err.Error(), "--resume") {
		t.Errorf("err = %v, want it to continue with --finish", err)
	}
	pe := &sdkrotation.PhaseError{Target: osCA, Rotation: rot, Started: true, Err: errors.New("no answer")}
	if err := stepError(pe, again(finish)); !strings.Contains(err.Error(), "continue with chalkctl rotate os-ca --finish") || strings.Contains(err.Error(), "--resume") {
		t.Errorf("a started phase: err = %v, want it to continue with --finish", err)
	}
	resume := sdkrotation.Request{Declarations: secretstest.Declarations(), Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Proceed: sdkrotation.ProceedSwitch}
	if err := stopped(osCA, rot, errors.New("w1 does not answer"), again(resume)); !strings.Contains(err.Error(), "continue with chalkctl rotate os-ca --resume") || strings.Contains(err.Error(), "--finish") {
		t.Errorf("err = %v, want it to continue with --resume", err)
	}
}

// A run with --finish --now that stops continues with --finish --now, so the retry passes the
// guard the operator chose to pass; --finish alone continues with --finish.
func TestAgainKeepsNow(t *testing.T) {
	req := sdkrotation.Request{Declarations: secretstest.Declarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "tokenKey"}, Proceed: sdkrotation.ProceedFinish, Now: true}
	if got := again(req); got != "chalkctl rotate lab/tokenKey --finish --now" {
		t.Errorf("again = %q", got)
	}
	req.Now = false
	if got := again(req); got != "chalkctl rotate lab/tokenKey --finish" {
		t.Errorf("again = %q", got)
	}
}

// A node whose name is retired needs no address: rotate leaves it out before it reaches any node,
// so fleet documents that name no address of it, without --address, rotate.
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
		t.Fatalf("the fleet documents name no address of w1 to drop:\n%s", data)
	}
	if err := os.WriteFile(l.ta.fleetFile, []byte(inv), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"rotate", "os-ca", "--fleet", l.ta.fleetFile}
	for name, addr := range l.Addrs {
		if name != "w1" {
			args = append(args, "--address", name+"="+addr)
		}
	}
	if err := l.ta.run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "accept applied" {
		t.Errorf("the secrets file records %q, want the accept applied", l.phase())
	}
}

// rotate os-ca runs over the nodes of every cluster: each cluster's run takes a token of its own,
// every delivery to a node carries the token of the node's cluster, and the rotation finishes
// with each node trusting the new OS CA alone.
func TestRotateOSCAOnSeveralClusters(t *testing.T) {
	ta := newTestApp(t)
	ta.pollInterval = 5 * time.Millisecond
	if err := ta.secrets.AddCluster("edge", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	data, err := ta.secrets.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ta.dir, "secrets.json"), string(data))
	ta.setFlavors([]ctlflavor.Plugin{chalktest{}})
	lab, edge := []testNode{{"cp1", secretstest.Flavor, "cp-metal"}, {"w1", secretstest.Flavor, "w-metal"}}, []testNode{{"n1", "", "plain-metal"}}
	ta.fleetFile = writeNodes(t, ta.dir, append(slices.Clone(lab), edge...), nil)
	fleetDocs, err := os.ReadFile(ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	split := strings.Replace(string(fleetDocs), "clusterRef: {name: lab}\n  imageName: plain-metal", "clusterRef: {name: edge}\n  imageName: plain-metal", 1) +
		"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: edge}\nspec: {files: [cluster.yaml]}\n"
	writeFile(t, ta.fleetFile, split)
	l := &rotationLab{t: t, ta: ta}
	l.Cluster = rotationtest.New(t, ta.secrets, append(l.specs(t, lab, ""), l.specs(t, edge, "edge")...))
	for _, args := range [][]string{{"os-ca"}, {"os-ca", "--resume"}, {"os-ca", "--finish"}} {
		if err := l.rotate(args...); err != nil {
			t.Fatalf("rotate %v: %v\n%s", args, err, ta.stdout)
		}
	}
	if !strings.Contains(ta.stdout.String(), "rotation os-ca is finished") || l.secrets().Rotating() {
		t.Errorf("the rotation did not finish:\n%s", ta.stdout)
	}
	for name, cluster := range map[string]string{"cp1": "lab", "w1": "lab", "n1": "edge"} {
		n := l.Nodes[name]
		if f := n.DeliveredFence(); !strings.HasPrefix(f, cluster+"/") {
			t.Errorf("%s's last delivery carried the fence %q, want one of %s", name, f, cluster)
		}
		n.Mu.Lock()
		fps, _ := pki.Fingerprints(n.Cert.OSCA())
		n.Mu.Unlock()
		if len(fps) != 1 {
			t.Errorf("%s trusts %d OS CAs after the finish", name, len(fps))
		}
	}
}

// rotate lab2/cas, on a fleet of two chalktest clusters, changes the four CAs of lab2's group cas
// alone and delivers to lab2's nodes alone: lab's nodes serve no fake, so a call to one fails.
func TestRotateCASOfOneOfTwoClusters(t *testing.T) {
	ta := newTestApp(t)
	ta.pollInterval = 5 * time.Millisecond
	ta.setFlavors([]ctlflavor.Plugin{chalktest{}})
	secretstest.AddCluster(t, &ta.secrets, "lab2", time.Now())
	data, err := ta.secrets.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ta.dir, "secrets.json"), string(data))
	nodes := []testNode{{"cp1", secretstest.Flavor, "cp-metal"}, {"w1", secretstest.Flavor, "w-metal"}}
	ta.fleetFile = writeNodes(t, ta.dir, nodes, nil)
	docs, err := os.ReadFile(ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	lab2 := strings.ReplaceAll(string(docs), "clusterRef: {name: lab}", "clusterRef: {name: lab2}")
	lab2 = strings.Replace(lab2, "kind: Cluster\nmetadata: {name: lab}", "kind: Cluster\nmetadata: {name: lab2}", 1)
	cpa, err := os.ReadFile(filepath.Join(ta.dir, "nodes", "cp1.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ta.dir, "nodes", "cpa.yaml"), strings.Replace(string(cpa), "10.0.0.11/24", "10.0.0.21/24", 1))
	lab2 += "---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: lab}\nspec: {flavor: chalktest, files: [cluster.yaml]}\n" +
		"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: StaticMachinePool\nmetadata: {name: pool-lab}\nspec:\n  clusterRef: {name: lab}\n  imageName: cp-metal\n  nodes:\n    cpa: {address: 10.0.0.21, files: [nodes/cpa.yaml]}\n"
	writeFile(t, ta.fleetFile, lab2)
	l := &rotationLab{t: t, ta: ta}
	l.Cluster = rotationtest.New(t, ta.secrets, l.specs(t, nodes, "lab2"))
	before := ta.secrets
	if err := l.rotate("lab2/cas"); err != nil {
		t.Fatalf("rotate lab2/cas: %v\n%s", err, ta.stdout)
	}
	after := l.secrets()
	if after.Rotating() {
		t.Fatalf("the secrets file still records a rotation: %v", anyRotation(after))
	}
	for _, m := range []string{"ca", "proxyCA", "storeCA", "servingCA"} {
		if after.Clusters["lab2"].Materials[m].Current.Certificate == before.Clusters["lab2"].Materials[m].Current.Certificate {
			t.Errorf("lab2's %s did not rotate", m)
		}
		if after.Clusters["lab"].Materials[m].Current.Certificate != before.Clusters["lab"].Materials[m].Current.Certificate {
			t.Errorf("rotating lab2/cas changed lab's %s", m)
		}
	}
	if !strings.Contains(ta.stdout.String(), "rotation lab2/cas is finished") || strings.Contains(ta.stdout.String(), "cpa") {
		t.Errorf("output:\n%s", ta.stdout)
	}
}

// rotate's completion lists the targets of the fleet documents: os-ca, then each cluster's node
// CA and the groups and materials of its images.
func TestRotateTargetCompletion(t *testing.T) {
	l := newRotationLab(t)
	out, err := l.ta.app.rotationTargets(context.Background(), ctlflavor.ClusterFlags{Fleet: l.ta.fleetFile})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"os-ca", "lab/node-ca", "lab/cas", "lab/encryptionKey", "lab/tokenKey"}; !slices.Equal(out, want) {
		t.Errorf("targets %q, want %q", out, want)
	}
	if err := l.ta.run(context.Background(), []string{"__complete", "rotate", "--fleet", l.ta.fleetFile, ""}); err != nil {
		t.Fatal(err)
	}
	if got := l.ta.stdout.String(); !strings.Contains(got, "lab/cas\n") || !strings.Contains(got, "os-ca\n") {
		t.Errorf("rotate's completion printed:\n%s", got)
	}
	// With --cluster, the targets of that cluster alone, without the fleet's os-ca.
	out, err = l.ta.app.rotationTargets(context.Background(), ctlflavor.ClusterFlags{Fleet: l.ta.fleetFile, Cluster: "lab"})
	if err != nil || slices.Contains(out, "os-ca") || !slices.Contains(out, "lab/cas") {
		t.Errorf("targets of --cluster lab: %q, %v", out, err)
	}
}

// A rotation the images' descriptor declares runs the flavor's hooks: gate on every node in turn,
// and at the pause after the accept the lines notes answers, before the command that continues.
func TestRotateDeclaredRotation(t *testing.T) {
	l := newRotationLab(t)
	read := func(name string) hook.Handler {
		return hook.Read(name, func(context.Context, hook.Call, hook.None) hook.Result[hook.None] { return hook.OK(hook.None{}, "") })
	}
	table := simnode.Table(t, secretstest.Flavor, read("current"), read("notes"))
	desc := `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest", "rotations": {"tokenKey":
		{"gate": {"hook": "current"}, "pauseAfter": ["accept"], "notes": {"hook": "notes", "on": {"anyOf": "true"}}}}}`
	for _, image := range []string{"cp-metal", "w-metal", "n-metal"} {
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "orchestration.json"), desc)
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "hooks.json"), string(table))
	}
	l.Nodes["cp1"].Script = map[string][]string{"notes": {"OK recreate the Secret s1"}}
	if err := l.rotate("lab/tokenKey"); err != nil {
		t.Fatalf("rotate: %v\n%s", err, l.ta.stdout)
	}
	out := l.ta.stdout.String()
	for _, want := range []string{"  cp1: gate current on cp1: OK", "recreate the Secret s1\nContinue with chalkctl rotate lab/tokenKey --resume."} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if l.phase() != "accept applied" {
		t.Errorf("phase %q, want the accept applied", l.phase())
	}
}

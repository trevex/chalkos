package chalkctl

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	ctlflavor "github.com/trevex/chalkos/pkg/chalkctl/flavor"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	kuberotationtest "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes/kuberotationtest"
	sdkrotation "github.com/trevex/chalkos/pkg/sdk/rotation"
	rotationtest "github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
)

// rotationLab is a cluster of fake nodes and chalkctl with its secrets file.
type rotationLab struct {
	*kuberotationtest.Cluster
	t  *testing.T
	ta *testApp
	// failIn makes the failNodes refuse every call while the secrets file records that phase
	// not yet applied; Mu guards them.
	failIn    clustersecrets.Phase
	failNodes []string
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
	// Two control planes, a worker and a node without Kubernetes.
	return newRotationLabOf(t, []testNode{
		{"cp1", kubernetes.KindControlPlane, "cp-metal"}, {"cp2", kubernetes.KindControlPlane, "cp-metal"},
		{"w1", kubernetes.KindWorker, "w-metal"}, {"n1", "", "plain-metal"},
	})
}

// newRotationLabOf builds a lab of the nodes.
func newRotationLabOf(t *testing.T, nodes []testNode) *rotationLab {
	t.Helper()
	ta := newTestApp(t)
	ta.pollInterval = 5 * time.Millisecond
	ta.fleetFile = writeNodes(t, ta.dir, nodes, nil)
	// The images of the cluster's flavor, from which chalkctl reads what each node's materials are
	// cut by: every image of a cluster declares the same materials.
	kubernetes := slices.ContainsFunc(nodes, func(n testNode) bool { return n.kind != "" })
	for _, n := range nodes {
		writeImageDir(t, filepath.Join(ta.dir, "images", n.image), n.image, "metal", testRootHash, kubernetes)
	}
	var specs []kuberotationtest.Spec
	for _, n := range nodes {
		specs = append(specs, kuberotationtest.Spec{Name: n.name, Kind: n.kind})
	}
	l := &rotationLab{Cluster: kuberotationtest.New(t, ta.secrets, specs), t: t, ta: ta}
	l.RefreshedAt = refreshedAt
	l.Failing = l.failing
	return l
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
// for new client files, control planes get the new node CA, every node a certificate of it, and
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
		if n.Kind == kubernetes.KindControlPlane && *n.Share.NodeCA != secretstest.NodeCA(t, s) {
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

// TestRotateControlPlanesWaitForEachOther checks, for every kind that restarts control planes,
// that cp2 takes a phase only once cp1 runs on its new files again and etcd has every member a
// healthy voter: it gets no share while cp1 reports a learner, an unhealthy member or a stale
// control plane.
func TestRotateControlPlanesWaitForEachOther(t *testing.T) {
	// Every kind reaches the same wait; TestRotateControlPlanesInTurn runs each kind.
	kind := clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}
	for _, hold := range []string{"learner", "unhealthy", "stale"} {
		t.Run(hold, func(t *testing.T) {
			l := newRotationLab(t)
			var once sync.Once
			l.OnShare = func(node string) {
				if node == "cp1" {
					once.Do(func() { l.HoldFor(hold, "cp1", 5) })
				}
			}
			if err := l.rotate(kind.String()); err != nil {
				t.Fatal(err)
			}
			events := l.TakeEvents()
			cp1, cleared, cp2 := slices.Index(events, "cp1 share"), slices.Index(events, hold+" cleared"), slices.Index(events, "cp2 share")
			if cp1 < 0 || cleared < cp1 || cp2 < cleared {
				t.Errorf("events %v: want cp1's share, cp1 held back for five polls, and only then cp2's share", events)
			}
		})
	}
}

// TestRotateTimeoutNamesTheNode checks that a node that does not confirm a phase within the
// timeout stops it, naming the node and what it waited for.
func TestRotateTimeoutNamesTheNode(t *testing.T) {
	l := newRotationLab(t)
	l.OnShare = func(node string) {
		if node == "cp2" {
			l.HoldFor("stale", "cp2", 1<<30)
		}
	}
	err := l.rotate("encryptionKey", "--timeout", "200ms")
	if err == nil || !strings.Contains(err.Error(), "cp2") || !strings.Contains(err.Error(), "waiting for") || !strings.Contains(err.Error(), "stale") {
		t.Errorf("err = %v, want the phase stopped naming cp2 and its stale control plane", err)
	}
	if l.phase() != string(clustersecrets.PhaseAccept) {
		t.Errorf("the secrets file records %q, want the accept phase not applied", l.phase())
	}
}

// TestRotateResumesEveryPhase interrupts each phase of each kind at a node that stops answering,
// and checks that the phase stays unapplied and that --resume completes the rotation once the
// node answers again.
func TestRotateResumesEveryPhase(t *testing.T) {
	for _, kind := range []clustersecrets.Target{{Name: "os-ca"}, {Cluster: "lab", Name: "node-ca"}, {Cluster: "lab", Name: "cas"}, {Cluster: "lab", Name: "serviceAccountKey"}, {Cluster: "lab", Name: "encryptionKey"}} {
		for _, phase := range []clustersecrets.Phase{clustersecrets.PhaseAccept, clustersecrets.PhaseSwitch, clustersecrets.PhaseRefresh, clustersecrets.PhaseFinish} {
			// The node CA's accept and finish reach no node, so no node can stop them.
			if kind == (clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}) && (phase == clustersecrets.PhaseAccept || phase == clustersecrets.PhaseFinish) {
				continue
			}
			t.Run(kind.String()+"/"+string(phase), func(t *testing.T) {
				l := newRotationLab(t)
				failing := []string{"cp2"}
				// The refresh of these kinds runs through whichever control plane answers.
				if phase == clustersecrets.PhaseRefresh && (kind == (clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}) || kind == (clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"})) {
					failing = []string{"cp1", "cp2"}
				}
				l.Mu.Lock()
				l.failIn, l.failNodes = phase, failing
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
				// The run that reaches the finish runs with --finish, which continues it, as
				// --resume would stop short of it.
				continues := "--resume"
				if phase == clustersecrets.PhaseFinish {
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
					if n.Share != nil && n.Share.Accepted != nil {
						t.Errorf("%s still accepts %v", name, n.Share.Accepted)
					}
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
	if err := l.rotate("cas", "--resume"); err != nil {
		t.Errorf("the lock outlived the rotation that held it: %v", err)
	}
}

// TestSecretsChangedMeanwhileNotOverwritten checks that a rotation writes its part of the secrets
// file into the file as it is when it saves: a change something else made meanwhile, between two
// of its saves, stays.
func TestSecretsChangedMeanwhileNotOverwritten(t *testing.T) {
	l := newRotationLab(t)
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
	if s := l.secrets(); !changed || !slices.Equal(s.Recipients, []string{"age1meanwhile"}) || s.RotationOf("lab") == nil {
		t.Errorf("after the rotation's saves the file records recipients %q and rotation %v", s.Recipients, s.RotationOf("lab"))
	}
}

// TestRotateSkipsRevokedNodes leaves the nodes the first control plane that answers lists as
// revoked out of every phase, and names them.
func TestRotateSkipsRevokedNodes(t *testing.T) {
	l := newRotationLab(t)
	l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(revokedAt)}, {Name: "gone"}}
	l.RevokedErr = map[string]string{"cp1": "read the revoked nodes: connection refused"}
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
	if strings.Count(out, "skipping w1: revoked since 2026-10-23T12:00:00Z\n") != 2 || strings.Contains(out, "gone") {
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

// TestRotateRefusesWithoutRevokedNodes starts no rotation while no control plane says which
// nodes are revoked, and needs no control plane on a cluster without Kubernetes.
func TestRotateRefusesWithoutRevokedNodes(t *testing.T) {
	l := newRotationLab(t)
	l.RevokedErr = map[string]string{"cp1": "read the revoked nodes: connection refused"}
	l.Nodes["cp2"].Down = true
	err := l.rotate("os-ca")
	if err == nil || !strings.Contains(err.Error(), "revoked nodes") || !strings.Contains(err.Error(), "; rotate runs only once one does, so it never hands a certificate to a revoked node, or with --ignore-revoked") || !strings.Contains(err.Error(), "cp1: ") || !strings.Contains(err.Error(), "connection refused") || !strings.Contains(err.Error(), "cp2: ") {
		t.Errorf("err = %v, want a refusal naming both control planes", err)
	}
	if l.phase() != "" {
		t.Errorf("the secrets file records %q, want no rotation", l.phase())
	}
	if events := l.TakeEvents(); len(events) != 0 {
		t.Errorf("the refused rotation asked the nodes %v", events)
	}

	plain := newRotationLab(t)
	plain.ta.fleetFile = writeNodes(t, plain.ta.dir, []testNode{{"n1", "", "plain-metal"}}, nil)
	writeImageDir(t, filepath.Join(plain.ta.dir, "images", "plain-metal"), "plain-metal", "metal", testRootHash, false)
	for name := range plain.Nodes {
		if name != "n1" {
			plain.Nodes[name].Down = true
			delete(plain.Addrs, name)
		}
	}
	if err := plain.rotate("os-ca"); err != nil {
		t.Fatal(err)
	}
	if plain.phase() != "accept applied" || strings.Contains(plain.ta.stdout.String(), "skipping") {
		t.Errorf("without Kubernetes the secrets file records %q:\n%s", plain.phase(), plain.ta.stdout)
	}
}

// TestRotateBeforeBootstrap takes a cluster whose control planes all answer and none of which is
// bootstrapped to have no revoked nodes; one that does not answer leaves that unknown.
func TestRotateBeforeBootstrap(t *testing.T) {
	l := newRotationLab(t)
	l.States = map[string]string{"cp1": "no share", "cp2": "waiting for the first control plane"}
	if err := l.rotate("os-ca"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "accept applied" {
		t.Errorf("the secrets file records %q", l.phase())
	}

	down := newRotationLab(t)
	down.States = map[string]string{"cp1": "no share"}
	down.Nodes["cp2"].Down = true
	err := down.rotate("os-ca")
	if err == nil || !strings.Contains(err.Error(), "cp1: is not bootstrapped") || !strings.Contains(err.Error(), "cp2: ") {
		t.Errorf("err = %v, want a refusal naming both control planes", err)
	}
}

// TestRotateReadsRevokedNodesBeforeEachPhase skips a node revoked while a phase ran in the phases
// after it.
func TestRotateReadsRevokedNodesBeforeEachPhase(t *testing.T) {
	l := newRotationLab(t)
	if err := l.rotate("os-ca"); err != nil {
		t.Fatal(err)
	}
	// The switch delivers the control planes their shares; w1 is revoked meanwhile.
	l.OnShare = func(string) {
		l.Mu.Lock()
		defer l.Mu.Unlock()
		l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(revokedAt)}}
	}
	l.TakeEvents()
	if err := l.rotate("os-ca", "--resume"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "refresh applied" {
		t.Fatalf("the secrets file records %q, want the refresh applied", l.phase())
	}
	if out := l.ta.stdout.String(); strings.Count(out, "skipping w1: revoked since 2026-10-23T12:00:00Z\n") != 1 {
		t.Errorf("stdout does not skip w1 once:\n%s", out)
	}
	for _, e := range l.TakeEvents() {
		if strings.HasPrefix(e, "w1 ") {
			t.Errorf("the rotation asked w1 after its revocation: %s", e)
		}
	}
}

// TestRotateIgnoreRevoked rotates every node, as while no control plane can say which nodes are
// revoked, and warns that revoked nodes in the fleet documents take part. Each run applies its
// phases and then fails, as no revocation could be refreshed after them.
func TestRotateIgnoreRevoked(t *testing.T) {
	l := newRotationLab(t)
	l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1"}}
	l.RevokedErr = map[string]string{"cp1": "read the revoked nodes: connection refused", "cp2": "read the revoked nodes: connection refused"}
	for _, args := range [][]string{{"os-ca", "--ignore-revoked"}, {"os-ca", "--resume", "--ignore-revoked"}} {
		err := l.rotate(args...)
		if err == nil || !strings.Contains(err.Error(), "no control-plane node said which nodes are revoked") ||
			!strings.Contains(err.Error(), "which of cp1, cp2, n1 and w1 are revoked is unknown") || !strings.Contains(err.Error(), "chalkctl node revoke <node> --refresh") {
			t.Errorf("%v: err = %v, want the refresh's failure", args, err)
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
	warning := "chalkctl: warning: --ignore-revoked: rotate skips no revoked node, so a revoked node still in the fleet documents receives"
	if got := l.ta.stderr.String(); strings.Count(got, warning) != 2 || !strings.Contains(got, "remove revoked nodes from the fleet documents first") {
		t.Errorf("stderr = %q, want the warning once a run", got)
	}
	// Without it, the rotation stops and names the flag.
	if err := l.rotate("os-ca", "--finish"); err == nil || !strings.Contains(err.Error(), "--ignore-revoked") {
		t.Errorf("err = %v, want a refusal naming --ignore-revoked", err)
	}
}

// TestRotateUnknownTarget refuses a target the images of the cluster do not declare before the
// secrets file records anything, naming what the cluster has.
func TestRotateUnknownTarget(t *testing.T) {
	l := newRotationLab(t)
	err := l.rotate("nope")
	if want := "cluster lab declares no material or group nope (it has: cas, encryptionKey, serviceAccountKey)"; err == nil || !strings.Contains(err.Error(), want) {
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

// TestRotateNodeCA runs the node CA's rotation in one go: the control planes hold the new node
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
		if n.Kind == kubernetes.KindControlPlane && *n.Share.NodeCA != secretstest.NodeCA(t, s) {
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
// a router fleet: every node gets a certificate of the new node CA.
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

// A rotation takes the coordinators first, then every other node in name order: a node without
// Kubernetes comes between the workers by its name, not after them.
func TestRotationOrdersAllNodes(t *testing.T) {
	path := writeNodes(t, t.TempDir(), []testNode{
		{"w1", kubernetes.KindWorker, "w-metal"}, {"a0", "", "plain-metal"}, {"cp1", kubernetes.KindControlPlane, "cp-metal"},
	}, nil)
	c, err := builtin().loadAt(context.Background(), path)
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
	req := sdkrotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Proceed: sdkrotation.ProceedFinish}
	if err := (&rotation{a: builtin()}).stepError(pe, again(req)); !strings.HasSuffix(err.Error(), "; continue with chalkctl rotate os-ca --finish") {
		t.Errorf("err = %v, want it to continue with --finish", err)
	}
}

// A phase that stopped continues with the command that repeats the run: a finish that stopped at
// a node, or as it started, with --finish; another run with --resume.
func TestStoppedRepeatsTheRequest(t *testing.T) {
	osCA := clustersecrets.Target{Name: clustersecrets.TargetOSCA}
	rot := clustersecrets.Rotation{Target: clustersecrets.TargetOSCA, Phase: clustersecrets.PhaseFinish}
	finish := sdkrotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Proceed: sdkrotation.ProceedFinish}
	if err := stopped(osCA, rot, errors.New("w1 does not answer"), again(finish)); !strings.Contains(err.Error(), "continue with chalkctl rotate os-ca --finish") || strings.Contains(err.Error(), "--resume") {
		t.Errorf("err = %v, want it to continue with --finish", err)
	}
	pe := &sdkrotation.PhaseError{Target: osCA, Rotation: rot, Started: true, Err: errors.New("no answer")}
	if err := (&rotation{a: builtin()}).stepError(pe, again(finish)); !strings.Contains(err.Error(), "continue with chalkctl rotate os-ca --finish") || strings.Contains(err.Error(), "--resume") {
		t.Errorf("a started phase: err = %v, want it to continue with --finish", err)
	}
	resume := sdkrotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Name: clustersecrets.TargetOSCA}, Proceed: sdkrotation.ProceedSwitch}
	if err := stopped(osCA, rot, errors.New("w1 does not answer"), again(resume)); !strings.Contains(err.Error(), "continue with chalkctl rotate os-ca --resume") || strings.Contains(err.Error(), "--finish") {
		t.Errorf("err = %v, want it to continue with --resume", err)
	}
}

// A run with --finish --now that stops continues with --finish --now, so the retry passes the
// guard the operator chose to pass; --finish alone continues with --finish.
func TestAgainKeepsNow(t *testing.T) {
	req := sdkrotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}, Proceed: sdkrotation.ProceedFinish, Now: true}
	if got := again(req); got != "chalkctl rotate lab/serviceAccountKey --finish --now" {
		t.Errorf("again = %q", got)
	}
	req.Now = false
	if got := again(req); got != "chalkctl rotate lab/serviceAccountKey --finish" {
		t.Errorf("again = %q", got)
	}
}

// A node the flavors list as revoked needs no address: rotate leaves it out before it reaches any
// node, so fleet documents that names no address of it, without --address, rotates.
func TestRotateNeedsNoAddressOfARevokedNode(t *testing.T) {
	l := newRotationLab(t)
	l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(revokedAt)}}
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
	nodes := []testNode{{"cp1", kubernetes.KindControlPlane, "cp-metal"}, {"w1", kubernetes.KindWorker, "w-metal"}, {"n1", "", "plain-metal"}}
	ta.fleetFile = writeNodes(t, ta.dir, nodes, nil)
	fleetDocs, err := os.ReadFile(ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	split := strings.Replace(string(fleetDocs), "clusterRef: {name: lab}\n  imageName: plain-metal", "clusterRef: {name: edge}\n  imageName: plain-metal", 1) +
		"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: edge}\nspec: {files: [cluster.yaml]}\n"
	writeFile(t, ta.fleetFile, split)
	for _, n := range nodes {
		writeImageDir(t, filepath.Join(ta.dir, "images", n.image), n.image, "metal", testRootHash, n.kind != "")
	}
	l := &rotationLab{Cluster: kuberotationtest.New(t, ta.secrets, []kuberotationtest.Spec{
		{Name: "cp1", Kind: kubernetes.KindControlPlane}, {Name: "w1", Kind: kubernetes.KindWorker}, {Name: "n1", Cluster: "edge"},
	}), t: t, ta: ta}
	l.RefreshedAt = refreshedAt
	for _, args := range [][]string{{"os-ca"}, {"os-ca", "--resume"}, {"os-ca", "--finish"}} {
		if err := l.rotate(args...); err != nil {
			t.Fatalf("rotate %v: %v\n%s", args, err, ta.stdout)
		}
	}
	if !strings.Contains(ta.stdout.String(), "rotation os-ca is finished") || l.secrets().Rotating() {
		t.Errorf("the rotation did not finish:\n%s", ta.stdout)
	}
	for name, cluster := range map[string]string{"cp1": "lab", "w1": "lab", "n1": "edge"} {
		n := l.Cluster.Cluster.Nodes[name]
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

// rotate lab2/cas, on a fleet of two Kubernetes clusters, changes the four Kubernetes CAs of lab2
// alone and delivers to lab2's nodes alone: lab's nodes serve no fake, so a call to one fails.
func TestRotateCASOfOneOfTwoKubernetesClusters(t *testing.T) {
	ta := newTestApp(t)
	ta.pollInterval = 5 * time.Millisecond
	secretstest.AddKubernetes(t, &ta.secrets, "lab2", time.Now())
	data, err := ta.secrets.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ta.dir, "secrets.json"), string(data))
	nodes := []testNode{{"cp1", kubernetes.KindControlPlane, "cp-metal"}, {"w1", kubernetes.KindWorker, "w-metal"}}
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
	lab2 += "---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: Cluster\nmetadata: {name: lab}\nspec: {flavor: kubernetes, files: [cluster.yaml]}\n" +
		"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: StaticMachinePool\nmetadata: {name: pool-lab}\nspec:\n  clusterRef: {name: lab}\n  imageName: cp-metal\n  nodes:\n    cpa: {address: 10.0.0.21, files: [nodes/cpa.yaml]}\n"
	writeFile(t, ta.fleetFile, lab2)
	for _, n := range nodes {
		writeImageDir(t, filepath.Join(ta.dir, "images", n.image), n.image, "metal", testRootHash, true)
	}
	l := &rotationLab{Cluster: kuberotationtest.New(t, ta.secrets, []kuberotationtest.Spec{
		{Name: "cp1", Kind: kubernetes.KindControlPlane, Cluster: "lab2"}, {Name: "w1", Kind: kubernetes.KindWorker, Cluster: "lab2"},
	}), t: t, ta: ta}
	l.RefreshedAt = refreshedAt
	before := ta.secrets
	for _, args := range [][]string{{"lab2/cas"}, {"lab2/cas", "--resume"}, {"lab2/cas", "--finish"}} {
		if err := l.rotate(args...); err != nil {
			t.Fatalf("rotate %v: %v\n%s", args, err, ta.stdout)
		}
	}
	after := l.secrets()
	if after.Rotating() {
		t.Fatalf("the secrets file still records a rotation: %v", anyRotation(after))
	}
	for _, m := range []string{"ca", "etcdCA", "frontProxyCA", "kubeletServingCA"} {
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
	if want := []string{"os-ca", "lab/node-ca", "lab/cas", "lab/encryptionKey", "lab/serviceAccountKey"}; !slices.Equal(out, want) {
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

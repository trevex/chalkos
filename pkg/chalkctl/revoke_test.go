package chalkctl

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"golang.org/x/crypto/ssh"

	"github.com/chalkos-dev/chalkos/pkg/agefile"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// revocationLab is a rotationLab whose chalktest flavor has a revoke phase.
type revocationLab struct {
	*rotationLab
	revoker *revoker
}

// revokeLab is a chalktest cluster of three coordinators and two other nodes, of which w5 does
// not answer. Its CAs were made two hours ago, so a node can hold a certificate older than a
// cutoff set now. Its images' descriptor has a revoke phase.
func revokeLab(t *testing.T) *revocationLab {
	t.Helper()
	l := newRotationLabWith(t, newTestAppAt(t, time.Now().Add(-2*time.Hour)), []testNode{
		{"cp1", secretstest.Flavor, "cp-metal"}, {"cp2", secretstest.Flavor, "cp-metal"}, {"cp3", secretstest.Flavor, "cp-metal"},
		{"w1", secretstest.Flavor, "w-metal"}, {"w5", secretstest.Flavor, "w-metal"},
	})
	l.ta.setFlavors([]flavor.Plugin{warningChalktest{}})
	l.Nodes["w5"].Down = true
	writeRevokePhase(t, l)
	return &revocationLab{rotationLab: l, revoker: &revoker{l: l}}
}

// revokePhase is a chalktest descriptor whose revoke phase has the first coordinator that answers
// refuse each retired name, and whose remove phase drains the node on another coordinator.
const revokePhase = `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest",
	"roles": {"coordinator": "node.name.startsWith('cp')"},
	"phases": {
		"revoke": {"actions": [{"hook": "revoke", "on": {"anyOf": "role.coordinator"}, "when": "entry.retired", "args": {"node": "entry.name"}}]},
		"remove": {"actions": [{"hook": "drain", "on": {"anyOf": "role.coordinator && node.name != target.name"}, "args": {"node": "target.name"}}]}}}`

type revokeArgs struct {
	Node string `json:"node"`
}

// writeRevokePhase gives the lab's images revokePhase and its hooks, which write.
func writeRevokePhase(t *testing.T, l *rotationLab) {
	t.Helper()
	write := func(name string) hook.Handler {
		return hook.Write(name, func(context.Context, hook.Call, revokeArgs) hook.Result[hook.None] { return hook.OK(hook.None{}, "") })
	}
	table := simnode.Table(t, secretstest.Flavor, write("revoke"), write("drain"))
	for _, image := range []string{"cp-metal", "w-metal"} {
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "orchestration.json"), revokePhase)
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "hooks.json"), string(table))
	}
	l.Flavor, l.Writes = secretstest.Flavor, map[string]bool{"revoke": true, "drain": true}
}

// warningChalktest is chalkctl's plugin of the chalktest flavor, which warns of a cutoff as a
// flavor whose cluster accepts credentials a cutoff can't refuse.
type warningChalktest struct{ chalktest }

var _ flavor.CutoffWarning = warningChalktest{}

func (warningChalktest) CutoffWarning(_, name string, _ time.Time, _ *materials.Declarations) string {
	return name + "'s client certificates issued before the cutoff stay valid in the cluster"
}

// revoker is the cluster's side of the revoke phase: the calls its nodes answered.
type revoker struct{ l *rotationLab }

// refusedNames are the names a coordinator was asked to refuse, and answered OK for.
func (r *revoker) refusedNames() []string {
	var names []string
	for _, e := range r.l.TakeEvents() {
		if name, ok := strings.CutPrefix(e, "hook revoke on cp1 with {\"node\":\""); ok && strings.HasSuffix(name, "\"}: OK") {
			names = append(names, strings.TrimSuffix(name, "\"}: OK"))
		}
	}
	return names
}

// setErr has every coordinator fail the revoke hook from now on; nil has them answer OK.
func (r *revoker) setErr(err error) {
	for _, name := range []string{"cp1", "cp2", "cp3"} {
		n := r.l.Nodes[name]
		n.Mu.Lock()
		n.Script = nil
		if err != nil {
			n.Script = map[string][]string{"revoke": {"FAILED " + err.Error()}}
		}
		n.Mu.Unlock()
	}
}

// refuseTrust makes the node refuse UpdateTrust with err; nil takes it again.
func (l *rotationLab) refuseTrust(name string, err error) {
	n := l.Nodes[name]
	n.Mu.Lock()
	defer n.Mu.Unlock()
	n.TrustErr = err
}

// reissue gives the node a node certificate issued at at, as one it got before a cutoff; at is
// no earlier than the lab's CAs.
func (l *rotationLab) reissue(name string, at time.Time) {
	l.t.Helper()
	cert, err := pki.IssueNode(l.secrets().NodeIssuer.Current.CertKey(), pki.NodeNames{CommonName: name, DNSNames: []string{name}}, at)
	if err != nil {
		l.t.Fatal(err)
	}
	n := l.Nodes[name]
	n.Mu.Lock()
	defer n.Mu.Unlock()
	if err := n.Cert.Replace(cert.Certificate, cert.Key, time.Now()); err != nil {
		l.t.Fatal(err)
	}
}

// node revoke sets a cutoff for every node of the fleet: it takes the cluster's run lock, writes
// the list with a new version and trust generation, pushes it to every node that answers, says
// which connections the nodes closed, and passes on the flavor's warning.
func TestNodeRevoke(t *testing.T) {
	l := revokeLab(t)
	l.Closed = map[string][]string{"cp1": {"cp2 (1 connection)"}, "cp3": {"cp2 (1 connection)"}}
	from := l.secrets().TrustGeneration
	if err := l.run("node", "revoke", "cp2", "--reason", "disk replaced; reinstalling"); err != nil {
		t.Fatal(err)
	}
	s := l.secrets()
	cutoff, ok := s.CutoffOf("cp2")
	rev, _ := s.RevocationList()
	if !ok || rev.Version != 2 || rev.Entries[0].Reason != "disk replaced; reinstalling" || s.TrustGeneration != from+1 {
		t.Fatalf("revocations %+v, generation %d", rev, s.TrustGeneration)
	}
	want := "revocations v2: certificates of cp2 issued before " + cutoff.UTC().Format(time.RFC3339) + " are revoked\n" +
		fmt.Sprintf("trust generation %d → %d\n", from, from+1) +
		"pushed to 4 of 5 nodes (w5: unreachable; it gets the lists with its next delivery)\n" +
		"chalkd closed 2 connections authenticated as cp2 (on cp1, cp3)\n"
	if got := l.ta.stdout.String(); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if got, want := l.ta.stderr.String(), "chalkctl: warning: cluster lab (chalktest): cp2's client certificates issued before the cutoff stay valid in the cluster\n"; !strings.Contains(got, want) {
		t.Errorf("stderr = %q, want the flavor's warning %q", got, want)
	}
	for _, name := range []string{"cp1", "cp2", "cp3", "w1"} {
		if st := l.Nodes[name].Cert.TrustState(); st.GetGeneration() != from+1 || st.GetRevocationsVersion() != 2 {
			t.Errorf("%s holds %v", name, st)
		}
	}
	if rec, err := engine.ReadRecord(filepath.Join(l.ta.dir, "runs"), "lab"); err != nil || rec == nil || rec.Fence.Generation != 1 {
		t.Errorf("the record: %+v, %v", rec, err)
	}
	// A cutoff needs nothing from the flavor.
	if refused := l.revoker.refusedNames(); len(refused) != 0 {
		t.Errorf("a cutoff retired %v", refused)
	}
	for _, args := range [][]string{{"node", "revoke"}, {"node", "revoke", "a", "b"}, {"node", "unrevoke"}, {"node", "prune-revoked", "x"}} {
		if err := l.run(args...); !errors.Is(err, cli.ErrUsage) {
			t.Errorf("%v: %v, want the usage", args, err)
		}
	}
}

// node revoke waits, naming the holder, for a command that holds a cluster's run lock, as a
// rotation of the cluster does, and revokes once it is released.
func TestNodeRevokeWaitsForARun(t *testing.T) {
	l := revokeLab(t)
	held, err := engine.OpenFileStore(filepath.Join(l.ta.dir, "runs"), "lab", "chalkctl rotate lab/cas (pid 7)")
	if err != nil {
		t.Fatal(err)
	}
	out := &lineWriter{want: "waiting for the run of lab (chalkctl rotate lab/cas (pid 7))", waiting: make(chan struct{})}
	l.ta.app.stdout = out
	done := make(chan error, 1)
	go func() { done <- l.run("node", "revoke", "cp2") }()
	select {
	case <-out.waiting:
	case err := <-done:
		t.Fatalf("node revoke ended while lab's run lock was held: %v\n%s", err, out)
	}
	if _, ok := l.secrets().CutoffOf("cp2"); ok {
		t.Error("node revoke wrote while lab's run lock was held")
	}
	held.Close()
	if err := <-done; err != nil {
		t.Fatalf("node revoke: %v\n%s", err, out)
	}
	if _, ok := l.secrets().CutoffOf("cp2"); !ok {
		t.Error("cp2 has no cutoff")
	}
}

// node revoke --retire retires the name, has the flavor's coordinator refuse it, and asks for
// the name to leave the cluster files.
func TestNodeRevokeRetire(t *testing.T) {
	l := revokeLab(t)
	if err := l.run("node", "revoke", "w1", "--retire"); err != nil {
		t.Fatal(err)
	}
	s := l.secrets()
	if !s.IsRetired("w1") {
		t.Fatal("w1 is not retired")
	}
	if _, ok := s.CutoffOf("w1"); ok {
		t.Error("retiring w1 gave it a cutoff")
	}
	out := l.ta.stdout.String()
	for _, line := range []string{"retired: w1 (cluster lab). The name can never be issued again.\n", "chalktest (lab): revoke revoke on cp1: OK \"\"\n"} {
		if !strings.Contains(out, line) {
			t.Errorf("stdout = %q, want %q", out, line)
		}
	}
	if got := l.ta.stderr.String(); !strings.Contains(got, "chalkctl: remove w1 from MachinePool pool-w-metal (") || !strings.Contains(got, "); a retired name can't be listed") {
		t.Errorf("stderr = %q", got)
	}
	if refused := l.revoker.refusedNames(); !slices.Equal(refused, []string{"w1"}) {
		t.Errorf("the cluster refuses %v", refused)
	}
}

// A node its own Machine document declares is named by that document: node revoke --retire asks
// for the document to go, and the next command refuses the retired name it declares.
func TestNodeRevokeRetireMachineDocument(t *testing.T) {
	l := revokeLab(t)
	data, err := os.ReadFile(l.ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^    w1: \{address: ([^,]+), files: \[nodes/w1.yaml\]\}\n`)
	m := line.FindSubmatch(data)
	if m == nil {
		t.Fatalf("the cluster files list no w1:\n%s", data)
	}
	docs := string(line.ReplaceAll(data, nil)) + "---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: Machine\nmetadata: {name: w1}\n" +
		"spec: {clusterRef: {name: lab}, poolRef: {name: pool-w-metal}, address: " + string(m[1]) + ", files: [nodes/w1.yaml]}\n"
	writeFile(t, l.ta.fleetFile, docs)
	if err := l.run("node", "revoke", "w1", "--retire"); err != nil {
		t.Fatal(err)
	}
	if got, want := l.ta.stderr.String(), "chalkctl: delete the Machine document of w1 ("+l.ta.fleetFile+"); a retired name can't be declared\n"; !strings.Contains(got, want) {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	want := "w1 is retired, but Machine w1 (" + l.ta.fleetFile + ") declares it; remove it from the cluster files"
	if err := l.run("node", "renew", "w1"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("node renew w1 = %v, want %q", err, want)
	}
}

// A name no cluster file lists, as an old client certificate's, is revoked as well, with no
// flavor part and no warning.
func TestNodeRevokeUnlistedName(t *testing.T) {
	l := revokeLab(t)
	if err := l.run("node", "revoke", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.secrets().CutoffOf("alice"); !ok {
		t.Error("alice has no cutoff")
	}
	if len(l.revoker.refusedNames()) != 0 || strings.Contains(l.ta.stderr.String(), "warning") {
		t.Errorf("events or warnings for an unlisted name: %q", l.ta.stderr.String())
	}
}

// node unrevoke drops the cutoff and pushes the list; a retired name is refused.
func TestNodeUnrevoke(t *testing.T) {
	l := revokeLab(t)
	if err := l.run("node", "revoke", "cp2"); err != nil {
		t.Fatal(err)
	}
	l.ta.stdout.Reset()
	if err := l.run("node", "unrevoke", "cp2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.secrets().CutoffOf("cp2"); ok {
		t.Error("cp2 keeps its cutoff")
	}
	if got := l.ta.stdout.String(); !strings.HasPrefix(got, "revocations v3: cp2 has no cutoff any more\n") || !strings.Contains(got, "pushed to 4 of 5 nodes") {
		t.Errorf("stdout = %q", got)
	}
	if err := l.run("node", "unrevoke", "cp2"); err == nil || err.Error() != "cp2 is not revoked" {
		t.Errorf("unrevoking again: %v", err)
	}
}

// A node that answers but refuses the pushed lists fails the command: it may go on refusing what
// the lists now allow.
func TestNodeUnrevokeRefusedPush(t *testing.T) {
	l := revokeLab(t)
	if err := l.run("node", "revoke", "cp2"); err != nil {
		t.Fatal(err)
	}
	l.refuseTrust("cp1", connect.NewError(connect.CodeInvalidArgument, "the lists do not verify"))
	err := l.run("node", "unrevoke", "cp2")
	if err == nil || err.Error() != "the trust bundle was refused: cp1: the lists do not verify" {
		t.Errorf("unrevoke = %v, want cp1's refusal", err)
	}
	if _, ok := l.secrets().CutoffOf("cp2"); ok {
		t.Error("cp2 keeps its cutoff")
	}
}

// Running a retirement again once a node that refused its push takes bundles again gives that node
// the current lists, which the command's fence finds it lacks, though the file changes no more.
func TestNodeRevokeRetireAgainDeliversARefusedPush(t *testing.T) {
	l := revokeLab(t)
	l.refuseTrust("cp1", connect.NewError(connect.CodeInvalidArgument, "the lists do not verify"))
	if err := l.run("node", "revoke", "w1", "--retire"); err == nil || !strings.Contains(err.Error(), "the trust bundle was refused: cp1") {
		t.Fatalf("revoke = %v, want cp1's refusal", err)
	}
	l.refuseTrust("cp1", nil)
	l.ta.stdout.Reset()
	if err := l.run("node", "revoke", "w1", "--retire"); err != nil {
		t.Fatal(err)
	}
	s := l.secrets()
	if st := l.Nodes["cp1"].Cert.TrustState(); st.GetGeneration() != s.TrustGeneration {
		t.Errorf("cp1 holds generation %d, want %d", st.GetGeneration(), s.TrustGeneration)
	}
	want := fmt.Sprintf("cp1 gets trust generation %d, which it lacked\nw1 is retired already\n", s.TrustGeneration)
	if got := l.ta.stdout.String(); !strings.HasPrefix(got, want) {
		t.Errorf("stdout = %q, want it to begin with %q", got, want)
	}
}

// Retiring a retired name again and pruning nothing change nothing, so they run from a secrets
// file chalkctl can't write.
func TestNodeRevokeUnchangedWithAReadOnlySecretsFile(t *testing.T) {
	l := revokeLab(t)
	if err := l.run("node", "revoke", "w1", "--retire"); err != nil {
		t.Fatal(err)
	}
	path := readOnlySecrets(t, l.ta)
	if err := l.run("node", "revoke", "w1", "--retire", "--secrets", path); err != nil {
		t.Errorf("retire again: %v", err)
	}
	if err := l.run("node", "prune-revoked", "--secrets", path); err != nil {
		t.Errorf("prune-revoked: %v", err)
	}
}

func TestNodeUnrevokeRetired(t *testing.T) {
	l := revokeLab(t)
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Retire("w7")
		return err
	})
	err := l.run("node", "unrevoke", "w7")
	if err == nil || err.Error() != "w7 is retired, and retired names can't be restored; a replacement node needs a new name" {
		t.Errorf("err = %v", err)
	}
}

// node prune-revoked drops the cutoffs whose certificates have all expired, and nothing while a
// cluster has a pending revocation, saying which.
func TestNodePruneRevocations(t *testing.T) {
	l := revokeLab(t)
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		if _, err := s.Revoke("old", "", time.Now().Add(-pki.LeafValidity-time.Hour)); err != nil {
			return err
		}
		_, err := s.Revoke("young", "", time.Now())
		return err
	})
	if err := l.run("node", "prune-revoked"); err != nil {
		t.Fatal(err)
	}
	// The cutoffs were set behind the nodes' backs, so the command's fence gives them the lists
	// first.
	if got := l.ta.stdout.String(); !strings.HasPrefix(got, "cp1, cp2, cp3 and w1 get trust generation 3, which they lacked\nrevocations v4: pruned old, whose certificates have all expired\n") {
		t.Errorf("stdout = %q", got)
	}
	s := l.secrets()
	if _, ok := s.CutoffOf("old"); ok {
		t.Error("old was not pruned")
	}
	if _, ok := s.CutoffOf("young"); !ok {
		t.Error("young was pruned")
	}
	l.ta.stdout.Reset()
	if err := l.run("node", "prune-revoked"); err != nil || !strings.HasPrefix(l.ta.stdout.String(), "pruned nothing") {
		t.Errorf("pruning again: %v, %q", err, l.ta.stdout.String())
	}
}

// A flavor part that fails leaves the revocation pending in the cluster's part of the secrets
// file; prune-revoked drops nothing while it is, and the cluster's next command runs it again
// first and clears it.
func TestRevokeFlavorFailureIsPending(t *testing.T) {
	l := revokeLab(t)
	l.revoker.setErr(errors.New("the cluster does not answer"))
	if err := l.run("node", "revoke", "w1", "--retire"); err != nil {
		t.Fatal(err)
	}
	if got := l.ta.stderr.String(); !strings.Contains(got, "chalkctl: warning: cluster lab (chalktest): ") || !strings.Contains(got, "the revocation is pending") {
		t.Errorf("stderr = %q", got)
	}
	pending := l.secrets().PendingRevocations
	if len(pending) != 1 || pending[0].Name != "w1" || !pending[0].Retired {
		t.Fatalf("pending %v", pending)
	}
	data, _ := os.ReadFile(filepath.Join(l.ta.dir, "secrets.json"))
	if !bytes.Contains(data, []byte(`"pendingRevocations"`)) {
		t.Error("the secrets file does not write pendingRevocations")
	}
	if err := l.run("node", "prune-revoked"); err == nil || !strings.Contains(err.Error(), "revocations are pending (cluster lab: w1)") {
		t.Errorf("prune-revoked = %v, want a refusal naming w1", err)
	}
	// The operator removes w1 from the cluster files; the cluster's next command, a rotation,
	// runs the revocation again first.
	dropNode(t, l.rotationLab, "w1")
	l.revoker.setErr(nil)
	w5 := l.Nodes["w5"]
	w5.Mu.Lock()
	w5.Down = false
	w5.Mu.Unlock()
	l.ta.stdout.Reset()
	if err := l.rotate("lab/ca"); err != nil {
		t.Fatal(err)
	}
	if got := l.ta.stdout.String(); !strings.Contains(got, "chalktest (lab): revoke revoke on cp1: OK \"\"\n") {
		t.Errorf("stdout = %q, want the pending revocation run", got)
	}
	if p := l.secrets().PendingRevocations; len(p) != 0 {
		t.Errorf("still pending: %v", p)
	}
}

// dropNode removes the node from the lab's cluster files and its addresses.
func dropNode(t *testing.T, l *rotationLab, name string) {
	t.Helper()
	data, err := os.ReadFile(l.ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), name+": {") {
			kept = append(kept, line)
		}
	}
	writeFile(t, l.ta.fleetFile, strings.Join(kept, "\n"))
	delete(l.Addrs, name)
}

// node renew refuses a node whose certificate was issued before its cutoff; with
// --ignore-revoked it renews it, and the cutoff moves past the new certificate, so it stays
// revoked, and every node gets the moved cutoff.
func TestIgnoreRevokedMovesTheCutoff(t *testing.T) {
	l := revokeLab(t)
	l.reissue("cp2", time.Now().Add(-time.Hour))
	// Revoked a minute ago, so the cutoff lies behind and a certificate may be issued at once.
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("cp2", "", time.Now().Add(-time.Minute))
		return err
	})
	err := l.run("node", "renew", "cp2")
	if err == nil || !strings.Contains(err.Error(), "cp2 is revoked: its certificate was issued ") || !strings.Contains(err.Error(), "; pass --ignore-revoked to reach it") {
		t.Fatalf("renew = %v, want the refusal", err)
	}
	if err := l.run("node", "renew", "cp2", "--ignore-revoked"); err != nil {
		t.Fatal(err)
	}
	s := l.secrets()
	cutoff, _ := s.CutoffOf("cp2")
	if issued := pki.IssuedAt(l.Nodes["cp2"].Cert.Current().Leaf); !issued.Before(cutoff) {
		t.Errorf("cp2's new certificate was issued %v, not before the moved cutoff %v", issued, cutoff)
	}
	if got := l.ta.stderr.String(); !strings.Contains(got, "chalkctl: cp2 stays revoked: its cutoff moves to "+cutoff.UTC().Format(time.RFC3339)) {
		t.Errorf("stderr = %q", got)
	}
	if st := l.Nodes["cp1"].Cert.TrustState(); st.GetGeneration() != s.TrustGeneration {
		t.Errorf("cp1 holds generation %d, want %d", st.GetGeneration(), s.TrustGeneration)
	}
}

// With --ignore-revoked the other nodes hold the moved cutoff before the revoked node gets its
// new certificate, and a node that answers but refuses the cutoff stops the renewal before it.
func TestIgnoreRevokedPushesTheCutoffFirst(t *testing.T) {
	revoked := func() *revocationLab {
		l := revokeLab(t)
		l.reissue("cp2", time.Now().Add(-time.Hour))
		l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
			_, err := s.Revoke("cp2", "", time.Now().Add(-time.Minute))
			return err
		})
		l.TakeEvents()
		return l
	}
	l := revoked()
	if err := l.run("node", "renew", "cp2", "--ignore-revoked"); err != nil {
		t.Fatal(err)
	}
	events := l.TakeEvents()
	pushed, delivered := slices.Index(events, "cp1 update trust"), slices.Index(events, "cp2 node certificate")
	if pushed < 0 || delivered < 0 || pushed > delivered {
		t.Errorf("events %q: cp1 gets the moved cutoff after cp2 gets its certificate", events)
	}

	l = revoked()
	l.refuseTrust("cp1", connect.NewError(connect.CodeInvalidArgument, "the lists do not verify"))
	before := pki.IssuedAt(l.Nodes["cp2"].Cert.Current().Leaf)
	err := l.run("node", "renew", "cp2", "--ignore-revoked")
	if err == nil || err.Error() != "the trust bundle was refused: cp1: the lists do not verify" {
		t.Fatalf("renew = %v, want cp1's refusal", err)
	}
	if issued := pki.IssuedAt(l.Nodes["cp2"].Cert.Current().Leaf); !issued.Equal(before) {
		t.Error("cp2 got a new certificate that cp1 does not refuse")
	}
}

// A cluster whose cluster files list a retired name gets nothing until it leaves them, and
// status shows the node as retired.
func TestRetiredNodeRefused(t *testing.T) {
	l := revokeLab(t)
	l.ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Retire("w1")
		return err
	})
	// The pool's file is named as the cluster files were loaded, an absolute path here.
	const want = "w1 is retired, but MachinePool pool-w-metal ("
	for _, args := range [][]string{{"node", "renew", "w1"}, {"node", "renew", "cp1"}, {"config", "apply", "w1", "--staged"}, {"node", "reboot", "w1"}} {
		if err := l.run(args...); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "chalkos.yaml) declares it; remove it from the cluster files") {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
	l.ta.stdout.Reset()
	if err := l.run("status", "w1"); err != nil {
		t.Fatal(err)
	}
	if got := l.ta.stdout.String(); !strings.Contains(got, "retired") {
		t.Errorf("status does not show w1 retired:\n%s", got)
	}
}

// node revoke, node unrevoke, node remove and node prune-revoked are core commands that take the
// secrets file and act on one cluster, which --cluster names; UpdateTrust, which they push the
// lists with, takes the admin role.
func TestRevokeCommandsMeta(t *testing.T) {
	all := commands(t)
	for _, name := range []string{"node revoke", "node unrevoke", "node remove", "node prune-revoked"} {
		cmd, ok := all[name]
		if !ok {
			t.Errorf("no command %s", name)
			continue
		}
		if c := flavor.MetaOf(cmd).Credentials; c != flavor.SecretsFile {
			t.Errorf("%s declares %q", name, c)
		}
		if cmd.Flags().Lookup("via") != nil {
			t.Errorf("%s takes --via", name)
		}
		for _, flag := range []string{"cluster", "runs-dir", "file"} {
			if cmd.Flags().Lookup(flag) == nil {
				t.Errorf("%s takes no --%s", name, flag)
			}
		}
	}
	if p := chalkd.Permissions()[nodev1connect.NodeServiceUpdateTrustProcedure]; p.Role != pki.RoleAdmin {
		t.Errorf("UpdateTrust takes the role %q", p.Role)
	}
}

// A revocation runs on one cluster with its own secrets file: another cluster's is refused before
// anything changes.
func TestRevokeRefusesAnotherClustersSecrets(t *testing.T) {
	l := splitLab(t, 1)
	before := l.ta.readSecrets(t)
	edge := filepath.Join(l.ta.dir, "edge.json")
	for _, args := range [][]string{
		{"node", "revoke", "w1", "--reason", "test"},
		{"node", "unrevoke", "w1"},
		{"node", "remove", "w1"},
		{"node", "prune-revoked"},
	} {
		what := strings.Join(args[:2], " ")
		err := l.runLab(append(args, "--secrets", edge)...)
		if want := "the secrets file is cluster edge's, not lab's"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %q", what, err, want)
		}
	}
	if after := readSecretsAt(t, edge); after.StoreVersion != 0 {
		t.Errorf("edge's secrets file moved to store version %d", after.StoreVersion)
	}
	if after := l.ta.readSecrets(t); after.StoreVersion != before.StoreVersion {
		t.Errorf("the secrets file moved from store version %d to %d", before.StoreVersion, after.StoreVersion)
	}
}

// A secrets file from standard input is refused: the changed lists could not be written back.
func TestRevokeRefusesSecretsFromStdin(t *testing.T) {
	l := revokeLab(t)
	err := l.run("node", "revoke", "cp2", "--secrets", "-")
	if err == nil || !strings.Contains(err.Error(), "can't be written back") {
		t.Errorf("err = %v", err)
	}
}

// encryptedToProtectedKey age-encrypts the lab's secrets to an SSH key whose passphrase is
// hunter2, written as the identity file it returns.
func encryptedToProtectedKey(t *testing.T, ta *testApp) ([]byte, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("hunter2"))
	if err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(ta.dir, "id_ed25519")
	writeFile(t, identity, string(pem.EncodeToMemory(block)))
	writeFile(t, identity+".pub", string(ssh.MarshalAuthorizedKey(sshPub)))
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	recipient, err := agefile.ParseRecipient(authorized, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The file records its recipient, as one chalkctl encrypted does.
	s := ta.secrets
	s.Recipients = []string{authorized}
	encrypted, err := s.Encrypt(recipient)
	if err != nil {
		t.Fatal(err)
	}
	return encrypted, identity
}

// rotate reads an age-encrypted secrets file from standard input, decrypting it once, and writes
// the changed secrets with --out, encrypted to the recipients inside.
func TestRotateEncryptedSecretsFromStdin(t *testing.T) {
	l := newRotationLab(t)
	encrypted, identity := encryptedToProtectedKey(t, l.ta)
	l.ta.stdin, l.ta.answers = bytes.NewReader(encrypted), []string{"hunter2", "hunter2"}
	out := filepath.Join(l.ta.dir, "rotated.age")
	if err := l.rotate("lab/ca", "--secrets", "-", "--identity", identity, "--out", out, "--public-out", filepath.Join(l.ta.dir, "rotated.pub.json")); err != nil {
		t.Fatal(err)
	}
	if len(l.ta.prompts) != 1 {
		t.Errorf("prompts = %q, want the passphrase asked once", l.ta.prompts)
	}
	if data, err := os.ReadFile(out); err != nil || !bytes.HasPrefix(data, []byte("age-encryption.org/")) {
		t.Errorf("%s = %.20q, %v; want it age-encrypted", out, data, err)
	}
}

// node remove runs the remove phase about the node and then retires its name; a remove phase that
// fails retires nothing, and --keep-name keeps the name.
func TestNodeRemove(t *testing.T) {
	l := revokeLab(t)
	for _, name := range []string{"cp1", "cp2", "cp3"} {
		l.Nodes[name].Script = map[string][]string{"drain": {"FAILED the drain timed out"}}
	}
	if err := l.run("node", "remove", "w1"); err == nil || !strings.Contains(err.Error(), "the remove phase of w1 stopped") || !strings.Contains(err.Error(), "the drain timed out") {
		t.Fatalf("a failing remove phase: %v", err)
	}
	if l.secrets().IsRetired("w1") {
		t.Fatal("a failed remove retired w1")
	}
	for _, name := range []string{"cp1", "cp2", "cp3"} {
		l.Nodes[name].Script = nil
	}
	l.ta.stdout.Reset()
	if err := l.run("node", "remove", "cp3", "--keep-name"); err != nil {
		t.Fatal(err)
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "chalktest (lab): remove drain on cp1: OK \"\"\n") || !strings.Contains(out, "removed: cp3. Its name stays") || l.secrets().IsRetired("cp3") {
		t.Errorf("--keep-name: %q", out)
	}
	l.ta.stdout.Reset()
	if err := l.run("node", "remove", "w1"); err != nil {
		t.Fatal(err)
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "remove drain on cp1: OK") || !strings.Contains(out, "retired: w1 (cluster lab)") || !l.secrets().IsRetired("w1") {
		t.Errorf("remove: %q", out)
	}
	if err := l.run("node", "remove", "nobody"); err == nil || err.Error() != "no MachinePool or Machine of the cluster files declares nobody" {
		t.Errorf("an unlisted node: %v", err)
	}
}

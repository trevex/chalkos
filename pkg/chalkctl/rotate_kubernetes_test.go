package chalkctl

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/pki"
	rotationtest "github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
)

// TestRotateOneAtATime checks that a rotation of a cluster refuses another of the same cluster,
// and the finish of another target, while the OS CA's has its own record.
func TestRotateOneAtATime(t *testing.T) {
	l := newRotationLab(t)
	if err := l.rotate("serviceAccountKey"); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		"cas":                    "rotation lab/serviceAccountKey is in its refresh phase; finish it first",
		"encryptionKey --finish": "records rotation lab/serviceAccountKey, not lab/encryptionKey",
		"os-ca --resume":         "records no rotation of os-ca",
	} {
		if err := l.rotate(strings.Fields(args)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("rotate %s while the service-account key rotates: %v, want %q", args, err, want)
		}
	}
	if err := l.rotate("os-ca", "--now"); err == nil {
		t.Error("--now without --finish was accepted")
	}
}

// TestRotateKubernetesCA checks the Kubernetes CAs' rotation: the pause after the accept phase,
// the addons restarted, control planes before workers, and kubelets' certificates of the new CAs:
// client certificates of the Kubernetes CA, serving certificates of the kubelet serving CA.
func TestRotateKubernetesCA(t *testing.T) {
	l := newRotationLab(t)
	if err := l.rotate("cas"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "accept applied" {
		t.Fatalf("the secrets file records %q, want the accept phase applied and the rotation paused", l.phase())
	}
	events := l.TakeEvents()
	if !slices.Contains(events, "cp1 RESTART_ADDONS") {
		t.Errorf("the addons were not restarted: %v", events)
	}
	if i, j := slices.Index(events, "cp2 share"), slices.Index(events, "w1 share"); i < 0 || j < i {
		t.Errorf("events %v: want the control planes' shares before the worker's", events)
	}
	for _, want := range []string{"--resume", "chalkctl kubeconfig", "carry both CAs", "stop verifying the API server at the switch", "the Addon documents, StatefulSets included", "not waited for: apps/DaemonSet/on-delete"} {
		if !strings.Contains(l.ta.stdout.String(), want) {
			t.Errorf("the pause after the accept phase does not say %q: %s", want, l.ta.stdout)
		}
	}
	l.ta.stdout.Reset()
	if err := l.rotate("cas", "--resume"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cannot verify the API server any more", "refused after the finish", "--finish"} {
		if !strings.Contains(l.ta.stdout.String(), want) {
			t.Errorf("the pause after the refresh does not say %q: %s", want, l.ta.stdout)
		}
	}
	s := l.secrets()
	ca, servingCA := rotationtest.Fingerprint(t, kubeOf(t, s).CA.Certificate), rotationtest.Fingerprint(t, kubeOf(t, s).KubeletServingCA.Certificate)
	for name, n := range l.Nodes {
		if n.Kind == "" {
			continue
		}
		if n.KubeletServing != servingCA || n.KubeletClient != ca {
			t.Errorf("%s's kubelet has certificates of another CA", name)
		}
		if n.Kind == kubernetes.KindControlPlane && (n.Share.CA.Certificate != kubeOf(t, s).CA.Certificate ||
			n.Share.KubeletServingCA.Certificate != kubeOf(t, s).KubeletServingCA.Certificate) {
			t.Errorf("%s does not issue with the new CA", name)
		}
	}
	if err := l.rotate("cas", "--finish"); err != nil {
		t.Fatal(err)
	}
	for name, n := range l.Nodes {
		if n.Share != nil && n.Share.Accepted != nil {
			t.Errorf("%s still accepts %v", name, n.Share.Accepted)
		}
	}
}

// TestRotateControlPlanesInTurn checks, for every kind that restarts control planes, that a
// control plane takes a phase only once etcd is healthy and the control plane before runs on its
// new files.
func TestRotateControlPlanesInTurn(t *testing.T) {
	for _, kind := range []clustersecrets.Target{clustersecrets.Target{Cluster: "lab", Name: "cas"}, clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}, clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}} {
		t.Run(kind.String(), func(t *testing.T) {
			l := newRotationLab(t)
			if err := l.rotate(kind.String()); err != nil {
				t.Fatal(err)
			}
			if kind == (clustersecrets.Target{Cluster: "lab", Name: "cas"}) {
				if err := l.rotate(kind.String(), "--resume"); err != nil {
					t.Fatal(err)
				}
			}
			events := l.TakeEvents()
			// Per phase: quorum and share on cp1, quorum on cp1 once it runs on its new files, then
			// quorum and share on cp2, and once cp2 runs on its new files quorum on each before the
			// phase is applied.
			var turns []string
			for _, e := range events {
				if strings.HasPrefix(e, "cp") && (strings.HasSuffix(e, " share") || strings.HasSuffix(e, " quorum")) {
					turns = append(turns, e)
				}
			}
			want := []string{"cp1 quorum", "cp1 share", "cp1 quorum", "cp2 quorum", "cp2 share", "cp1 quorum", "cp2 quorum"}
			if len(turns) < 2*len(want) || !slices.Equal(turns[:len(want)], want) || !slices.Equal(turns[len(want):2*len(want)], want) {
				t.Errorf("events %v, want %v for the accept and the switch phases", turns, want)
			}
			// Only the Kubernetes CAs reach other nodes, after the control planes.
			if kind != (clustersecrets.Target{Cluster: "lab", Name: "cas"}) && slices.ContainsFunc(events, func(e string) bool { return strings.HasPrefix(e, "w1") || strings.HasPrefix(e, "n1") }) {
				t.Errorf("a node without a control plane took part: %v", events)
			}
		})
	}
}

// TestRotateEncryptionKey checks that the refresh rewrites every encrypted object and that the
// finish rewrites what is left under the old key and waits until etcd holds none there.
func TestRotateEncryptionKey(t *testing.T) {
	l := newRotationLab(t)
	if err := l.rotate("encryptionKey"); err != nil {
		t.Fatal(err)
	}
	s := l.secrets()
	if l.Encrypted[l.FirstKey] != 0 || l.Encrypted[kubeOf(t, s).EncryptionKeyName] != 3 {
		t.Fatalf("etcd holds %v, want the 3 objects under the new key", l.Encrypted)
	}
	// An object a rewrite leaves under the old key, as one a control plane still encrypts with it,
	// stops the finish.
	l.Mu.Lock()
	l.Encrypted[l.FirstKey], l.StaleRewrite = 1, true
	l.Mu.Unlock()
	if err := l.rotate("encryptionKey", "--finish"); err == nil || !strings.Contains(err.Error(), "1 object encrypted with the old key") {
		t.Fatalf("err = %v, want the finish refused", err)
	}
	// --now overrides the service-account key's wait alone, never data left under the old key.
	if err := l.rotate("encryptionKey", "--finish", "--now"); err == nil || !strings.Contains(err.Error(), "1 object encrypted with the old key") {
		t.Fatalf("--now: err = %v, want the finish refused", err)
	}
	if l.phase() != "refresh applied" {
		t.Errorf("a refused finish left %q", l.phase())
	}
	// One a rewrite moves to the new key, as one written from a backup, is rewritten by the finish.
	l.Mu.Lock()
	l.StaleRewrite = false
	l.Mu.Unlock()
	if err := l.rotate("encryptionKey", "--finish"); err != nil {
		t.Fatal(err)
	}
	if l.Encrypted[l.FirstKey] != 0 {
		t.Errorf("etcd holds %v after the finish, want nothing under the old key", l.Encrypted)
	}
	for _, name := range []string{"cp1", "cp2"} {
		if keys := l.Nodes[name].Share.EncryptionKeys(); len(keys) != 1 || keys[0].Name != kubeOf(t, s).EncryptionKeyName {
			t.Errorf("%s decrypts with %v after the finish", name, keys)
		}
	}
}

// TestRotateServiceAccountKeyWaitsTheTokenLifetime checks that the service-account key's finish
// waits the cluster's token lifetime, two hours here, and a minute for clock skew after every
// control plane applied the switch, unless forced, and that the pause lists the Secrets of legacy
// tokens and says when the finish may follow.
func TestRotateServiceAccountKeyWaitsTheTokenLifetime(t *testing.T) {
	l := newRotationLab(t)
	writeFile(t, filepath.Join(l.ta.dir, "cluster.yaml"),
		testClusterDoc+"  serviceAccount: {maxTokenExpirationSeconds: 7200}\n---\n"+testEndpointYAML)
	var (
		mu     sync.Mutex
		shared []time.Time
	)
	l.OnShare = func(string) { mu.Lock(); defer mu.Unlock(); shared = append(shared, time.Now()) }
	if err := l.rotate("serviceAccountKey"); err != nil {
		t.Fatal(err)
	}
	l.OnShare = nil
	// The accept and the switch phases each restarted both control planes.
	switched := anyRotation(l.secrets()).Switched
	if len(shared) == 0 || switched.Before(shared[len(shared)-1]) {
		t.Errorf("the switch is recorded at %v, before the shares of %v, want it once every control plane applied it", switched, shared)
	}
	stdout := l.ta.stdout.String()
	if !strings.Contains(stdout, "the Addon documents, StatefulSets included") {
		t.Errorf("the pause does not say which workloads restarted: %s", stdout)
	}
	if !strings.Contains(stdout, "default/legacy") {
		t.Errorf("the pause does not list the Secrets of legacy tokens: %s", stdout)
	}
	if at := switched.Add(2*time.Hour + time.Minute).Local().Format(time.RFC3339); !strings.Contains(stdout, at) {
		t.Errorf("the pause does not name %s, two hours and a minute after the switch was applied: %s", at, stdout)
	}
	if events := l.TakeEvents(); !slices.Contains(events, "cp1 RESTART_ADDONS") {
		t.Errorf("the addons did not restart with tokens of the new key: %v", events)
	}
	l.switchedAgo(120 * time.Minute)
	if err := l.rotate("serviceAccountKey", "--finish"); err == nil || !strings.Contains(err.Error(), "finish then, or pass --now to refuse the tokens not renewed yet") {
		t.Fatalf("err = %v, want a refusal within the token lifetime naming --now", err)
	}
	l.switchedAgo(122 * time.Minute)
	if err := l.rotate("serviceAccountKey", "--finish"); err != nil {
		t.Fatalf("a finish after the token lifetime = %v", err)
	}
	if l.phase() != "" {
		t.Errorf("the secrets file still records %q", l.phase())
	}
	s := l.secrets()
	pubs, _ := kubeOf(t, s).ServiceAccountPublicKeys()
	for _, name := range []string{"cp1", "cp2"} {
		if got, _ := l.Nodes[name].Share.ServiceAccountPublicKeys(); !slices.Equal(got, pubs) || len(got) != 1 {
			t.Errorf("%s accepts %d service-account keys after the finish", name, len(got))
		}
	}
}

// TestRotateNamesAnUnreachableControlPlane checks that a control plane whose chalkd does not
// answer stops the phase promptly, naming it, rather than after the whole timeout.
func TestRotateNamesAnUnreachableControlPlane(t *testing.T) {
	l := newRotationLab(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Addrs["cp2"] = ln.Addr().String()
	ln.Close()
	began := time.Now()
	err = l.rotate("encryptionKey", "--timeout", "30s")
	if err == nil || !strings.Contains(err.Error(), "cp2") || !strings.Contains(err.Error(), "does not answer") {
		t.Fatalf("err = %v, want the phase stopped naming cp2", err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("naming the unreachable node took %v", took)
	}
}

// TestRotateRewriteTimeoutSuggestsMoreTime checks that a rewrite of the encrypted objects that
// outlasts --timeout says to resume with a larger one, and that resuming repeats it safely.
func TestRotateRewriteTimeoutSuggestsMoreTime(t *testing.T) {
	l := newRotationLab(t)
	l.Mu.Lock()
	l.SlowRewrite = true
	l.Mu.Unlock()
	err := l.rotate("encryptionKey", "--timeout", "1s")
	for _, want := range []string{"longer than --timeout 1s", "--resume --timeout 2s", "repeats the rewrite safely"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to say %q", err, want)
		}
	}
	if l.phase() != string(clustersecrets.PhaseRefresh) {
		t.Fatalf("the secrets file records %q, want the refresh phase not applied", l.phase())
	}
	l.Mu.Lock()
	l.SlowRewrite = false
	l.Mu.Unlock()
	if err := l.rotate("encryptionKey", "--resume", "--timeout", "2s"); err != nil {
		t.Fatal(err)
	}
	if l.phase() != "refresh applied" {
		t.Errorf("the secrets file records %q after the resumed rewrite", l.phase())
	}
	// The finish rewrites what it finds under the old key, and a rewrite that outlasts --timeout
	// there is repeated with --finish.
	l.Mu.Lock()
	l.Encrypted[l.FirstKey], l.SlowRewrite = 1, true
	l.Mu.Unlock()
	err = l.rotate("encryptionKey", "--finish", "--timeout", "1s")
	for _, want := range []string{"longer than --timeout 1s", "--finish --timeout 2s", "--finish repeats the rewrite safely"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the finish: err = %v, want it to say %q", err, want)
		}
	}
}

// TestRotateFinishSaysWhatToReissue checks that the finish of a CA's rotation says that client
// files or kubeconfigs issued during it still trust the old CA until they are issued again.
func TestRotateFinishSaysWhatToReissue(t *testing.T) {
	for kind, want := range map[clustersecrets.Target][]string{
		clustersecrets.Target{Name: clustersecrets.TargetOSCA}: {"Client files issued during the rotation still trust the old OS CA", "chalkctl client new"},
		clustersecrets.Target{Cluster: "lab", Name: "cas"}:     {"Kubeconfigs issued during the rotation still trust the old Kubernetes CA", "chalkctl kubeconfig"},
	} {
		t.Run(kind.String(), func(t *testing.T) {
			l := newRotationLab(t)
			for _, args := range [][]string{{kind.String()}, {kind.String(), "--resume"}} {
				if err := l.rotate(args...); err != nil {
					t.Fatal(err)
				}
			}
			l.ta.stdout.Reset()
			if err := l.rotate(kind.String(), "--finish"); err != nil {
				t.Fatal(err)
			}
			for _, w := range want {
				if !strings.Contains(l.ta.stdout.String(), w) {
					t.Errorf("the finish does not say %q: %s", w, l.ta.stdout)
				}
			}
		})
	}
}

// TestRotateStepMovesPastADownControlPlane checks that a rotation step a control plane runs is
// asked of the next control plane when the first one cannot run it.
func TestRotateStepMovesPastADownControlPlane(t *testing.T) {
	l := newRotationLab(t)
	if err := l.rotate("serviceAccountKey"); err != nil {
		t.Fatal(err)
	}
	l.TakeEvents()
	// cp1 answers but refuses its rotation steps, as when its API server does not answer; the
	// pause after the refresh lists the Secrets of tokens of the old key through a control plane.
	l.Mu.Lock()
	l.StepErr = map[string]error{"cp1": connect.NewError(connect.CodeUnavailable, "the API server does not answer")}
	l.Mu.Unlock()
	if err := l.rotate("serviceAccountKey", "--resume"); err != nil {
		t.Fatal(err)
	}
	if events := l.TakeEvents(); !slices.Contains(events, "cp2 LIST_TOKEN_SECRETS") {
		t.Errorf("events = %v, want cp2 to list the Secrets of tokens", events)
	}
}

// switchedAgo records in the lab's secrets file that every control plane of lab applied the switch
// of its rotation d ago.
func (l *rotationLab) switchedAgo(d time.Duration) {
	l.t.Helper()
	path := filepath.Join(l.ta.dir, "secrets.json")
	data, err := os.ReadFile(path)
	if err != nil {
		l.t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(data, &s); err != nil {
		l.t.Fatal(err)
	}
	lab := s["clusters"].(map[string]any)["lab"].(map[string]any)
	lab["rotation"].(map[string]any)["switched"] = time.Now().Add(-d).UTC().Format(time.RFC3339Nano)
	if data, err = json.Marshal(s); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		l.t.Fatal(err)
	}
}

// TestRotateFinishPrunesRevoked checks that the finish of a rotation of the OS CA or the
// Kubernetes CA has a control plane drop the revoked nodes once every node confirmed it, and says
// how many it dropped; the other kinds prune nothing.
func TestRotateFinishPrunesRevoked(t *testing.T) {
	for kind, prunes := range map[clustersecrets.Target]bool{
		clustersecrets.Target{Name: clustersecrets.TargetOSCA}:                   true,
		clustersecrets.Target{Cluster: "lab", Name: "cas"}:                       true,
		clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}: false,
		clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}:             false,
	} {
		t.Run(kind.String(), func(t *testing.T) {
			l := newRotationLab(t)
			l.Pruned = []string{"w-old", "w-older"}
			for _, args := range [][]string{{kind.String()}, {kind.String(), "--resume"}} {
				if anyRotation(l.secrets()) == nil && len(args) > 1 {
					break
				}
				if err := l.rotate(args...); err != nil {
					t.Fatal(err)
				}
			}
			if anyRotation(l.secrets()) != nil {
				if err := l.rotate(kind.String(), "--finish"); err != nil {
					t.Fatal(err)
				}
			}
			events := l.TakeEvents()
			if got := slices.Contains(events, "cp1 prune revoked"); got != prunes {
				t.Fatalf("events %v: pruned %v, want %v", events, got, prunes)
			}
			if !prunes {
				return
			}
			if events[len(events)-1] != "cp1 prune revoked" {
				t.Errorf("events %v: want the prune after every node applied the finish", events)
			}
			if want := "dropped 2 nodes from the revoked nodes, which nothing lets back in: w-old, w-older\nthe revoked nodes fill 0% of their room\n"; !strings.Contains(l.ta.stdout.String(), want) {
				t.Errorf("the finish does not say %q: %s", want, l.ta.stdout)
			}
		})
	}
}

// TestRotateFinishSurvivesAFailedPrune checks that a prune that fails is a warning: the rotation
// is finished all the same.
func TestRotateFinishSurvivesAFailedPrune(t *testing.T) {
	l := newRotationLab(t)
	for _, args := range [][]string{{"os-ca"}, {"os-ca", "--resume"}} {
		if err := l.rotate(args...); err != nil {
			t.Fatal(err)
		}
	}
	l.PruneErr = connect.NewError(connect.CodeUnavailable, "the API server does not answer")
	if err := l.rotate("os-ca", "--finish"); err != nil {
		t.Fatalf("finish with the prune failing: %v", err)
	}
	if anyRotation(l.secrets()) != nil {
		t.Error("the secrets file still records the rotation")
	}
	if got := l.ta.stderr.String(); !strings.Contains(got, "warning") || !strings.Contains(got, "the API server does not answer") ||
		!strings.Contains(got, "chalkctl node prune-revoked") {
		t.Errorf("stderr = %q, want a warning with the prune's error", got)
	}
}

// refreshedAt is when the lab's control planes refresh a revocation.
var refreshedAt = revokedAt.Add(time.Hour)

// TestRotateIgnoreRevokedRefreshes checks that each phase run with --ignore-revoked, once it handed
// every node of the fleet documents what it delivers, refreshes the revocations of the revoked
// ones, so the finish prunes after them; a node in no fleet documents are left alone.
func TestRotateIgnoreRevokedRefreshes(t *testing.T) {
	l := newRotationLab(t)
	l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(revokedAt)}, {Name: "gone", RevokedAt: timestamppb.New(revokedAt)}}
	for _, args := range [][]string{{"os-ca"}, {"os-ca", "--resume"}, {"os-ca", "--finish"}} {
		l.TakeEvents()
		if err := l.rotate(append(args, "--ignore-revoked")...); err != nil {
			t.Fatal(err)
		}
		events := l.TakeEvents()
		refreshes := slices.DeleteFunc(slices.Clone(events), func(e string) bool { return !strings.Contains(e, " refresh ") })
		if len(refreshes) == 0 || slices.ContainsFunc(refreshes, func(e string) bool { return e != "cp1 refresh w1" }) {
			t.Errorf("%v: events %v, want cp1 to refresh w1 alone", args, events)
		}
		// Each refresh follows the phase that handed w1 something.
		for i, e := range events {
			if strings.HasPrefix(e, "w1 ") && !slices.Contains(events[i:], "cp1 refresh w1") {
				t.Errorf("%v: events %v: no refresh after %q", args, events, e)
			}
		}
	}
	out := l.ta.stdout.String()
	if want := "refreshed the revocation of w1: revoked since 2026-10-23T13:00:00Z\n"; strings.Count(out, want) != 4 {
		t.Errorf("stdout does not say %q after each of the four phases:\n%s", want, out)
	}
	if i, j := strings.LastIndex(out, "refreshed the revocation"), strings.Index(out, "dropped no node"); j < i {
		t.Errorf("the finish pruned before the refresh:\n%s", out)
	}
	l.Mu.Lock()
	defer l.Mu.Unlock()
	if i := slices.IndexFunc(l.Revoked, func(r *kubernetesv1.RevokedNode) bool { return r.Name == "w1" }); i < 0 || !l.Revoked[i].RevokedAt.AsTime().Equal(refreshedAt) {
		t.Errorf("the control planes list %v, want w1 revoked at the refresh, %v", l.Revoked, refreshedAt)
	}
}

// TestRotateIgnoreRevokedRefreshesAfterALateDelivery checks that a phase applied that hands a
// revoked node something again, as one that lost what it got, refreshes its revocation before the
// rotation moves on.
func TestRotateIgnoreRevokedRefreshesAfterALateDelivery(t *testing.T) {
	l := newRotationLab(t)
	l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(revokedAt)}}
	if err := l.rotate("os-ca", "--ignore-revoked"); err != nil {
		t.Fatal(err)
	}
	// w1 trusts the old OS CA alone again, so the accept phase, applied, delivers it both.
	w1 := l.Nodes["w1"]
	w1.Mu.Lock()
	trust := w1.Cert.Trust()
	trust.OsCa = []byte(l.secrets().OSCA.Certificate)
	err := w1.Cert.ReplaceTrust(trust)
	w1.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	l.TakeEvents()
	l.ta.stdout.Reset()
	if err := l.rotate("os-ca", "--resume", "--ignore-revoked"); err != nil {
		t.Fatal(err)
	}
	events := l.TakeEvents()
	if i, j := slices.Index(events, "w1 trust"), slices.Index(events, "cp1 refresh w1"); i < 0 || j < i {
		t.Errorf("events %v, want w1's trust, then its refresh", events)
	}
	out := l.ta.stdout.String()
	if i, j := strings.Index(out, "refreshed the revocation of w1"), strings.Index(out, "os-ca: the switch phase"); i < 0 || j < i {
		t.Errorf("the refresh after the late delivery does not precede the switch:\n%s", out)
	}
}

// with adds revocations to those pending, each node once per flavor, Listed when either lists it.
func TestRefreshesWith(t *testing.T) {
	rs := refreshes{"kubernetes": {{Node: "w1"}, {Node: "w2", Listed: true}}}
	got := rs.with(refreshes{"kubernetes": {{Node: "w1", Listed: true}, {Node: "w3"}}, "other": {{Node: "w1"}}})
	want := refreshes{"kubernetes": {{Node: "w1", Listed: true}, {Node: "w2", Listed: true}, {Node: "w3"}}, "other": {{Node: "w1"}}}
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("with = %v, want %v", got, want)
	}
	if rs["kubernetes"][0].Listed {
		t.Error("with changed the revocations it adds to")
	}
}

// TestRotateIgnoreRevokedFailedRefresh checks that a phase whose refresh failed is applied and the
// run fails, naming the node and the command that refreshes it, and that the finish then prunes
// nothing.
func TestRotateIgnoreRevokedFailedRefresh(t *testing.T) {
	l := newRotationLab(t)
	l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(revokedAt)}}
	l.RefreshErr = connect.NewError(connect.CodeUnavailable, "the API server does not answer")
	err := l.rotate("os-ca", "--ignore-revoked")
	if err == nil || !strings.Contains(err.Error(), "the revocation of w1, which was handed certificates while revoked, was not refreshed") ||
		!strings.Contains(err.Error(), "the API server does not answer") || !strings.Contains(err.Error(), "chalkctl node revoke w1 --refresh") {
		t.Errorf("err = %v, want the failed refresh of w1", err)
	}
	if l.phase() != "accept applied" {
		t.Fatalf("the secrets file records %q, want the accept applied", l.phase())
	}
	for _, args := range [][]string{{"os-ca", "--resume"}, {"os-ca", "--finish"}} {
		if err := l.rotate(append(args, "--ignore-revoked")...); err == nil {
			t.Fatalf("%v: no error", args)
		}
	}
	if anyRotation(l.secrets()) != nil {
		t.Error("the secrets file still records the rotation")
	}
	if events := l.TakeEvents(); slices.Contains(events, "cp1 prune revoked") {
		t.Errorf("events %v: the finish pruned", events)
	}
	if got := l.ta.stderr.String(); !strings.Contains(got, "the revoked nodes were not pruned: their revocations were not refreshed") {
		t.Errorf("stderr = %q, want the prune skipped", got)
	}
}

// TestRotateRecordsAFailedRefresh checks that the secrets file records a refresh that failed with
// --ignore-revoked, so that later runs without the flag retry it first and the finish prunes
// nothing while it fails; once node prune-revoked refreshes it, the record is gone and it prunes.
func TestRotateRecordsAFailedRefresh(t *testing.T) {
	l := newRotationLab(t)
	l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(revokedAt)}}
	l.RefreshErr = connect.NewError(connect.CodeUnavailable, "the API server does not answer")
	err := l.rotate("os-ca", "--ignore-revoked")
	if err == nil || !strings.Contains(err.Error(), "the secrets file records the revocations not refreshed") {
		t.Errorf("err = %v, want the record named", err)
	}
	want := []clustersecrets.Unrefreshed{{Node: "w1", Listed: true}}
	if got := l.secrets().PendingOf("lab"); !slices.Equal(unstamped(got), want) {
		t.Fatalf("the secrets file records %v, want %v", got, want)
	}
	for _, args := range [][]string{{"os-ca", "--resume"}, {"os-ca", "--finish"}} {
		l.TakeEvents()
		if err := l.rotate(args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if events := l.TakeEvents(); len(events) == 0 || events[0] != "cp1 refresh w1" {
			t.Errorf("%v: events %v, want the refresh retried first", args, events)
		} else if slices.Contains(events, "cp1 prune revoked") || slices.Contains(events, "cp2 prune revoked") {
			t.Errorf("%v: events %v: the finish pruned", args, events)
		}
	}
	if anyRotation(l.secrets()) != nil {
		t.Error("the secrets file still records the rotation")
	}
	if got := l.ta.stderr.String(); !strings.Contains(got, "the kubernetes flavor was not asked to prune its revoked nodes: the secrets record the revocations of w1 as not refreshed") {
		t.Errorf("stderr = %q, want the prune skipped for the record", got)
	}
	if got := l.secrets().PendingOf("lab"); !slices.Equal(unstamped(got), want) {
		t.Fatalf("the secrets file records %v, want %v", got, want)
	}

	err = l.run("node", "prune-revoked")
	if err == nil || !strings.Contains(err.Error(), "the API server does not answer") || !strings.Contains(err.Error(), "node prune-revoked prunes once") {
		t.Errorf("node prune-revoked with the refresh failing: %v", err)
	}
	l.RefreshErr = nil
	l.TakeEvents()
	if err := l.run("node", "prune-revoked"); err != nil {
		t.Fatal(err)
	}
	if events := l.TakeEvents(); !slices.Equal(events, []string{"cp1 refresh w1", "cp1 prune revoked"}) {
		t.Errorf("events %v, want the refresh, then the prune", events)
	}
	if got := l.secrets().PendingOf("lab"); got != nil {
		t.Errorf("the secrets file still records %v", got)
	}
}

// TestRotateIgnoreRevokedRecordsAnInterruptedPhase checks that a run ended while a phase waits
// for a node, as on Ctrl-C, still refreshes the revocations of the revoked nodes the phase handed
// something, and that the secrets file records them as not refreshed when that refresh fails too.
func TestRotateIgnoreRevokedRecordsAnInterruptedPhase(t *testing.T) {
	l := newRotationLab(t)
	l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(revokedAt)}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var shared atomic.Bool
	l.OnShare = func(node string) {
		if node == "cp2" {
			l.HoldFor("stale", "cp2", 1<<30)
			shared.Store(true)
		}
	}
	// The first look at cp2 after its share ends the run while the phase waits for it.
	failing := l.Failing
	l.Failing = func(node string) bool {
		if node == "cp2" && shared.Load() {
			cancel()
		}
		return failing(node)
	}
	if err := l.rotateWith(ctx, "encryptionKey", "--ignore-revoked"); err == nil {
		t.Fatal("the interrupted run did not fail")
	}
	if l.phase() != string(clustersecrets.PhaseAccept) {
		t.Fatalf("the secrets file records %q, want the accept phase not applied", l.phase())
	}
	want := []clustersecrets.Unrefreshed{{Node: "w1", Listed: true}}
	if got := l.secrets().PendingOf("lab"); !slices.Equal(unstamped(got), want) {
		t.Errorf("the secrets file records %v, want %v", got, want)
	}
}

// TestRotateIgnoreRevokedRevokesAgain checks that a node listed as revoked before a phase, and
// dropped from the list while the phase ran, is revoked again after it rather than skipped.
func TestRotateIgnoreRevokedRevokesAgain(t *testing.T) {
	l := newRotationLab(t)
	l.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(revokedAt)}}
	var once sync.Once
	l.OnShare = func(node string) {
		once.Do(func() {
			l.Mu.Lock()
			defer l.Mu.Unlock()
			l.Revoked = nil
		})
	}
	if err := l.rotate("cas", "--ignore-revoked"); err != nil {
		t.Fatal(err)
	}
	if events := l.TakeEvents(); !slices.Contains(events, "cp1 revoke w1") {
		t.Errorf("events %v, want w1 revoked again", events)
	}
	if out := l.ta.stdout.String(); !strings.Contains(out, "revoked node w1 again (since 2026-10-23T13:00:00Z): it was handed certificates while revoked, then dropped from the revoked nodes, pruned or unrevoked; if it was unrevoked deliberately, run chalkctl node unrevoke w1 with the secrets file") {
		t.Errorf("stdout = %q", out)
	}
}

// run runs chalkctl with the lab's cluster, reaching each node where it serves.
func (l *rotationLab) run(args ...string) error {
	args = append(slices.Clone(args), "--fleet", l.ta.fleetFile)
	for name, addr := range l.Addrs {
		args = append(args, "--address", name+"="+addr)
	}
	return l.ta.run(context.Background(), args)
}

// A rotation without --ignore-revoked skips a node whose revocation the secrets file records as
// not refreshed, as when the revoked nodes dropped its entry, and the refresh it retries first
// fails: the node may hold what an earlier run handed it.
func TestRotateSkipsARecordedNode(t *testing.T) {
	l := newRotationLab(t)
	l.ta.recordUnrefreshed(t, []clustersecrets.Unrefreshed{{Node: "w1", Listed: true}})
	l.RefreshErr = connect.NewError(connect.CodeUnavailable, "the API server does not answer")
	l.TakeEvents()
	if err := l.rotate("os-ca"); err != nil {
		t.Fatal(err)
	}
	if out := l.ta.stdout.String(); strings.Count(out, "skipping w1: the secrets record its revocation as not refreshed\n") != 1 {
		t.Errorf("stdout does not skip w1 once:\n%s", out)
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

package kubernetes_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/config"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
	"github.com/trevex/chalkos/pkg/materials"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes/kuberotationtest"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
	"github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
)

// lab serves two control planes and a worker of fresh secrets, with a store and a driver that
// knows the Kubernetes flavor.
func lab(t *testing.T) (*kuberotationtest.Cluster, *rotationtest.Store, *rotation.Driver, []rotation.Node) {
	t.Helper()
	s := secretstest.Kubernetes(t, "lab", time.Now())
	c := kuberotationtest.New(t, s, []kuberotationtest.Spec{{Name: "cp1", Kind: k8s.KindControlPlane}, {Name: "cp2", Kind: k8s.KindControlPlane}, {Name: "w1", Kind: k8s.KindWorker}})
	d := &rotation.Driver{Client: "rotation-test", Flavors: sdkflavor.Set{sdkkubernetes.Flavor{}}}
	return c, rotationtest.NewStore(t, s), d, c.RotationNodes("cp1", "cp2", "w1")
}

// kubeOf is the Kubernetes view of the cluster lab of s.
func kubeOf(t *testing.T, s clustersecrets.Secrets) clustersecrets.KubernetesSecrets {
	t.Helper()
	k, err := s.KubernetesOf("lab")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// The Kubernetes flavor claims its CAs' group and its two keys, and no other material.
func TestRotates(t *testing.T) {
	d := secretstest.KubernetesDeclarations()
	for name, want := range map[string]bool{"cas": true, "serviceAccountKey": true, "encryptionKey": true, "ca": false, "node-ca": false, "token": false} {
		if got := (sdkkubernetes.Flavor{}).Rotates(clustersecrets.Target{Cluster: "lab", Name: name}, d); got != want {
			t.Errorf("Rotates(lab/%s) = %v", name, got)
		}
	}
	// A cluster of another flavor that declares an encryptionKey rotates it generically.
	other := &materials.Declarations{Flavor: "router", Materials: map[string]materials.Material{"encryptionKey": {Type: materials.NamedSymmetricKey, Bytes: 32, NameTemplate: "k-{time}"}}}
	if (sdkkubernetes.Flavor{}).Rotates(clustersecrets.Target{Cluster: "edge", Name: "encryptionKey"}, other) {
		t.Error("the Kubernetes flavor claims the encryptionKey of a cluster of another flavor")
	}
	if (sdkkubernetes.Flavor{}).Rotates(clustersecrets.Target{Cluster: "lab", Name: "cas"}, nil) {
		t.Error("the Kubernetes flavor claims cas without declarations")
	}
	// An image that dropped the encryption key: its target no longer resolves.
	dropped := secretstest.KubernetesDeclarations()
	delete(dropped.Materials, "encryptionKey")
	if (sdkkubernetes.Flavor{}).Rotates(clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, dropped) {
		t.Error("the Kubernetes flavor claims an encryptionKey the images no longer declare")
	}
}

// An image that groups the encryption key otherwise is refused before the rotation begins, so
// the generic rotation never drops an old key etcd still holds Secrets under.
func TestRotationRefusesTheKubernetesMaterialsGroupedOtherwise(t *testing.T) {
	_, store, d, nodes := lab(t)
	grouped := secretstest.KubernetesDeclarations()
	key := grouped.Materials["encryptionKey"]
	key.Group = "keys"
	grouped.Materials["encryptionKey"] = key
	for i := range nodes {
		nodes[i].Declarations = grouped
	}
	_, err := d.Step(context.Background(), store, nodes, rotation.Request{Declarations: grouped, Target: clustersecrets.Target{Cluster: "lab", Name: "keys"}, Begin: true})
	if err == nil || !strings.Contains(err.Error(), "group the Kubernetes materials otherwise") || store.Secrets().Rotating() {
		t.Errorf("err = %v, want the grouping refused and no rotation begun", err)
	}
}

// A Step sends at most one control plane its share, and the next control plane only once the one
// before runs on its new files and etcd's members are healthy as it sees them.
func TestStepTakesControlPlanesOneAtATime(t *testing.T) {
	c, store, d, nodes := lab(t)
	ctx := context.Background()
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, Begin: true}
	if _, err := d.Step(ctx, store, nodes, req); err != nil {
		t.Fatal(err)
	}
	c.TakeEvents()
	var steps [][]string
	for i := 0; ; i++ {
		if i == 10 {
			t.Fatalf("the accept phase was not applied; events by step %v", steps)
		}
		p, err := d.Step(ctx, store, nodes, req)
		if err != nil {
			t.Fatal(err)
		}
		steps = append(steps, c.TakeEvents())
		if p.Saved == rotation.TransitionApplied {
			break
		}
	}
	var shares []string
	for _, step := range steps {
		var sent []string
		for i, e := range step {
			if strings.HasSuffix(e, " share") {
				// A control plane's turn follows a look at etcd's members.
				if i == 0 || step[i-1] != strings.TrimSuffix(e, " share")+" quorum" {
					t.Errorf("%s without a look at etcd's members right before it: %v", e, step)
				}
				sent = append(sent, e)
			}
		}
		if len(sent) > 1 {
			t.Errorf("a step sent %v, want one control plane at a time", sent)
		}
		shares = append(shares, sent...)
	}
	if !slices.Equal(shares, []string{"cp1 share", "cp2 share"}) {
		t.Errorf("shares %v, want cp1's, then cp2's, and none to the worker", shares)
	}
}

// A control plane's turn waits while etcd reports a learner, naming the wait.
func TestStepWaitsForEtcdBeforeATurn(t *testing.T) {
	c, store, d, nodes := lab(t)
	ctx := context.Background()
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, Begin: true}
	for range 2 { // the begin, then cp1's turn
		if _, err := d.Step(ctx, store, nodes, req); err != nil {
			t.Fatal(err)
		}
	}
	c.TakeEvents()
	c.HoldFor("learner", "", 1<<30)
	p, err := d.Step(ctx, store, nodes, req)
	if err != nil {
		t.Fatal(err)
	}
	w := p.WaitingFor.Nodes
	if len(w) != 1 || w[0].What != "etcd's members to be healthy" || !strings.Contains(w[0].Err.Error(), "learner") || w[0].Unanswered || w[0].Failed {
		t.Errorf("waiting for %+v, want etcd held back by a learner", w)
	}
	if events := c.TakeEvents(); slices.Contains(events, "cp2 share") {
		t.Errorf("cp2 got its share while etcd has a learner: %v", events)
	}
}

// A control plane whose chalkd does not answer the look at etcd's members is waited for as
// unanswered, before it is sent anything.
func TestStepNamesAControlPlaneThatDoesNotAnswer(t *testing.T) {
	c, store, d, nodes := lab(t)
	ctx := context.Background()
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, Begin: true}
	if _, err := d.Step(ctx, store, nodes, req); err != nil {
		t.Fatal(err)
	}
	c.Nodes["cp1"].Down = true
	p, err := d.Step(ctx, store, nodes, req)
	if err != nil {
		t.Fatal(err)
	}
	w := p.WaitingFor.Nodes
	if len(w) != 1 || w[0].Node != "cp1" || !w[0].Unanswered {
		t.Fatalf("waiting for %+v, want cp1 unanswered", w)
	}
	if slices.Contains(c.TakeEvents(), "cp1 share") {
		t.Error("cp1 was sent its share")
	}
}

// The finish of the service-account key waits for the token lifetime after the switch, which Now
// overrides, and its reason gives the time in UTC; the encryption key's waits while etcd holds
// objects under the old key after a rewrite, which Now does not override, and rewrites again at
// most once per Driver.Timeout.
func TestFinishGuards(t *testing.T) {
	for _, tc := range []struct {
		kind        clustersecrets.Target
		overridable bool
		reason      string
	}{
		{clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}, true, "the cluster's longest token lifetime and a minute for clock skew after every control plane applied the switch"},
		{clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, false, "encrypted with the old key chalkos-"},
	} {
		t.Run(tc.kind.Name, func(t *testing.T) {
			c, store, d, nodes := lab(t)
			ctx := context.Background()
			req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: tc.kind, Begin: true, Proceed: rotation.ProceedFinish}
			var p rotation.Progress
			var err error
			for i := 0; p.WaitingFor.Guard == nil; i++ {
				if i == 30 {
					t.Fatalf("no guard: %+v", p)
				}
				if tc.kind == (clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}) && p.Rotation != nil && p.Rotation.Phase == clustersecrets.PhaseRefresh && p.Rotation.Applied {
					c.Mu.Lock()
					c.Encrypted[c.FirstKey], c.StaleRewrite = 1, true
					c.Mu.Unlock()
				}
				if p, err = d.Step(ctx, store, nodes, req); err != nil {
					t.Fatal(err)
				}
			}
			g := p.WaitingFor.Guard
			if g.Target != tc.kind || g.Overridable != tc.overridable || !strings.Contains(g.Reason, tc.reason) || strings.Contains(g.Reason, "chalkctl") || p.Saved != rotation.TransitionNone {
				t.Errorf("guard %+v, saved %q", g, p.Saved)
			}
			if tc.overridable && (p.RequeueAfter <= 50*time.Minute || p.RequeueAfter > time.Hour+sdkkubernetes.ClockSkew) {
				t.Errorf("RequeueAfter %v, want about the hour and the clock skew after the switch", p.RequeueAfter)
			}
			if tc.overridable && !strings.Contains(g.Reason, g.Until.UTC().Format(time.RFC3339)) {
				t.Errorf("reason %q, want the time in UTC", g.Reason)
			}
			if !tc.overridable && (!g.Until.IsZero() || p.RequeueAfter != rotation.GuardRequeue) {
				t.Errorf("Until %v, RequeueAfter %v; want only a change on the nodes to pass it", g.Until, p.RequeueAfter)
			}
			if !tc.overridable {
				// The Driver rewrote; it counts again on the next Step and rewrites once its
				// Timeout passed, which a fresh Driver has not seen start.
				c.TakeEvents()
				if p, err = d.Step(ctx, store, nodes, req); err != nil || p.WaitingFor.Guard == nil {
					t.Fatalf("the next Step: %+v, %v", p, err)
				}
				if events := c.TakeEvents(); slices.ContainsFunc(events, rewrote) || len(events) == 0 {
					t.Errorf("the next Step's events %v, want a count and no rewrite", events)
				}
				fresh := &rotation.Driver{Client: d.Client, Flavors: d.Flavors}
				if p, err = fresh.Step(ctx, store, nodes, req); err != nil || p.WaitingFor.Guard == nil {
					t.Fatalf("a fresh Driver: %+v, %v", p, err)
				}
				if events := c.TakeEvents(); !slices.ContainsFunc(events, rewrote) {
					t.Errorf("a fresh Driver's events %v, want a rewrite", events)
				}
			}
			req.Now = true
			p, err = d.Step(ctx, store, nodes, req)
			switch {
			case tc.overridable && (err != nil || p.Saved != rotation.TransitionFinish):
				t.Errorf("with Now: %+v, %v; want the finish saved", p, err)
			case !tc.overridable && (err != nil || p.WaitingFor.Guard == nil || p.WaitingFor.Guard.Overridable || p.Saved != rotation.TransitionNone):
				t.Errorf("with Now: %+v, %v; want the guard kept and nothing saved", p, err)
			}
		})
	}
}

// Objects written under the old encryption key after the refresh's rewrite, as by a control plane
// that encrypted with it a little longer, are rewritten before the finish, which then goes on in
// the same Step without a guard.
func TestFinishRewritesObjectsLeftUnderTheOldKey(t *testing.T) {
	c, store, d, nodes := lab(t)
	var said []string
	d.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, Begin: true, Proceed: rotation.ProceedFinish}
	var p rotation.Progress
	for i := 0; p.Saved != rotation.TransitionFinish; i++ {
		if i == 30 {
			t.Fatalf("not finished: %+v", p)
		}
		if p.Rotation != nil && p.Rotation.Phase == clustersecrets.PhaseRefresh && p.Rotation.Applied {
			c.Mu.Lock()
			c.Encrypted[c.FirstKey] = 1
			c.Mu.Unlock()
			said = nil
		}
		var err error
		if p, err = d.Step(context.Background(), store, nodes, req); err != nil {
			t.Fatal(err)
		}
		if p.WaitingFor.Guard != nil {
			t.Fatalf("guard %+v", p.WaitingFor.Guard)
		}
	}
	c.Mu.Lock()
	left := c.Encrypted[c.FirstKey]
	c.Mu.Unlock()
	if left != 0 {
		t.Errorf("etcd holds %d objects under the old key after the finish", left)
	}
	if !slices.Contains(said, "  rewrote 4 encrypted objects unchanged") {
		t.Errorf("said %q, want the rewrite before the finish", said)
	}
}

// The pause after the service-account key's refresh notes the Secrets that hold tokens of the old
// key, and names no command.
func TestPausedNotesTokenSecrets(t *testing.T) {
	_, store, d, nodes := lab(t)
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}, Begin: true}
	var p rotation.Progress
	for i := 0; p.WaitingFor.Proceed == nil; i++ {
		if i == 20 {
			t.Fatalf("no pause: %+v", p)
		}
		var err error
		if p, err = d.Step(context.Background(), store, nodes, req); err != nil {
			t.Fatal(err)
		}
	}
	g := p.WaitingFor.Proceed
	if g.Phase != clustersecrets.PhaseRefresh || g.Next != rotation.ProceedFinish || len(g.Notes) != 1 ||
		!strings.Contains(g.Notes[0], "default/legacy") || strings.Contains(g.Notes[0], "chalkctl") {
		t.Errorf("gate %+v", g)
	}
}

// A node a control plane lists as revoked takes no part.
func TestStepSkipsANodeTheControlPlanesRevoked(t *testing.T) {
	c, store, d, nodes := lab(t)
	c.Revoked = []*kubernetesv1.RevokedNode{{Name: "w1", RevokedAt: timestamppb.New(time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC))}}
	var said []string
	d.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "cas"}, Begin: true}
	for i := 0; ; i++ {
		p, err := d.Step(context.Background(), store, nodes, req)
		if err != nil {
			t.Fatal(err)
		}
		if p.WaitingFor.Proceed != nil {
			break
		}
		if i == 20 {
			t.Fatal("the accept phase did not pause")
		}
	}
	if !slices.Contains(said, "skipping w1: revoked since 2026-10-23T12:00:00Z") {
		t.Errorf("said %q, want w1 skipped", said)
	}
	for _, e := range c.TakeEvents() {
		if strings.HasPrefix(e, "w1 ") {
			t.Errorf("the rotation asked w1: %s", e)
		}
	}
}

// The Kubernetes CAs' rotation runs to its end on the control planes and the worker: the
// worker trusts the new CAs and its kubelet uses a client certificate of the new Kubernetes CA,
// every kubelet serves a certificate of the new kubelet serving CA, and the addons restart once
// every node trusts both CAs.
func TestKubernetesCARotationRunsToItsEnd(t *testing.T) {
	c, store, d, nodes := lab(t)
	var said []string
	d.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "cas"}, Begin: true, Proceed: rotation.ProceedFinish}
	var p rotation.Progress
	for i := 0; p.Finished == nil; i++ {
		if i == 40 {
			t.Fatalf("not finished: %+v", p)
		}
		var err error
		if p, err = d.Step(context.Background(), store, nodes, req); err != nil {
			t.Fatal(err)
		}
	}
	if p.Finished.Advice == "" || strings.Contains(p.Finished.Advice, "chalkctl") {
		t.Errorf("advice %q", p.Finished.Advice)
	}
	s := store.Secrets()
	ca := rotationtest.Fingerprint(t, kubeOf(t, s).CA.Certificate)
	serving := rotationtest.Fingerprint(t, kubeOf(t, s).KubeletServingCA.Certificate)
	for name, n := range c.Nodes {
		if n.KubeletClient != ca || n.KubeletServing != serving {
			t.Errorf("%s: kubelet client of %s, serving of %s; want the new CAs'", name, n.KubeletClient, n.KubeletServing)
		}
	}
	for _, want := range []string{"  w1 trusts the Kubernetes CAs", "  restarted kube-system/Deployment/coredns, apps/DaemonSet/on-delete", "  w1's kubelet serves a certificate of the new CA"} {
		if !slices.Contains(said, want) {
			t.Errorf("said %q, want %q", said, want)
		}
	}
}

// rewrote reports whether a node's event is a rewrite of the encrypted objects.
func rewrote(event string) bool { return strings.HasSuffix(event, " REWRITE_ENCRYPTED") }

// stepUntil steps until done holds for the Progress, failing after a few steps.
func stepUntil(t *testing.T, d *rotation.Driver, store rotation.Store, nodes []rotation.Node, req rotation.Request, done func(rotation.Progress) bool) rotation.Progress {
	t.Helper()
	for range 40 {
		p, err := d.Step(context.Background(), store, nodes, req)
		if err != nil {
			t.Fatal(err)
		}
		if done(p) {
			return p
		}
	}
	t.Fatal("the rotation did not get there in 40 steps")
	return rotation.Progress{}
}

// A control plane added during the node CA's finish, which holds the old node CA, is sent the new
// one before the rotation ends; the control planes that hold it already are sent nothing.
func TestNodeCAFinishDeliversTheNodeCAToALateHolder(t *testing.T) {
	c, store, d, _ := lab(t)
	var said []string
	d.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, Begin: true}
	stepUntil(t, d, store, c.RotationNodes("cp1", "w1"), req, func(p rotation.Progress) bool {
		return p.Rotation.Phase == clustersecrets.PhaseFinish
	})
	c.TakeEvents()
	stepUntil(t, d, store, c.RotationNodes("cp1", "cp2", "w1"), req, func(p rotation.Progress) bool { return p.Finished != nil })
	// Then the finish has every node trust the new node CA alone.
	if events := c.TakeEvents(); len(events) < 2 || !slices.Equal(events[:2], []string{"cp2 share", "cp2 node certificate"}) || slices.ContainsFunc(events[2:], func(e string) bool { return !strings.HasSuffix(e, " trust") }) {
		t.Errorf("events %v, want cp2's share and node certificate, then trust alone", events)
	}
	if !slices.Contains(said, "  cp2 does not renew node certificates with the new node CA yet; sending it the node CA") {
		t.Errorf("said %q, want cp2's node CA named", said)
	}
	want := rotationtest.Fingerprint(t, secretstest.NodeCA(t, store.Secrets()).Certificate)
	if got := rotationtest.Fingerprint(t, c.Nodes["cp2"].Share.NodeCA.Certificate); got != want {
		t.Errorf("cp2 holds node CA %s, want the new one %s", got, want)
	}
}

// A control plane that accepts the look at etcd's members but does not answer it is waited for as
// unanswered once the Driver's Timeout passes, rather than client.CallTimeout.
func TestStepBoundsTheLookAtEtcd(t *testing.T) {
	c, store, d, nodes := lab(t)
	d.Timeout = time.Second
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, Begin: true}
	if _, err := d.Step(context.Background(), store, nodes, req); err != nil {
		t.Fatal(err)
	}
	c.HoldFor("silent", "cp1", 1<<30)
	began := time.Now()
	p, err := d.Step(context.Background(), store, nodes, req)
	if err != nil {
		t.Fatal(err)
	}
	if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Node != "cp1" || w[0].What != "etcd's members to be healthy" || !w[0].Unanswered {
		t.Errorf("waiting for %+v, want cp1's etcd members unanswered", w)
	}
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("the Step took %v", took)
	}
}

// A control plane that applies the switch of the service-account key only after the switch was
// recorded applied, as one added late, records the switch applied again: the finish waits for
// the token lifetime and ClockSkew after that, the Cluster kind's default of an hour where the
// nodes' documents name none.
func TestALateSwitchMovesTheSwitchTime(t *testing.T) {
	c, store, d, _ := lab(t)
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}, Begin: true, Proceed: rotation.ProceedFinish}
	stepUntil(t, d, store, c.RotationNodes("cp1", "w1"), req, func(p rotation.Progress) bool {
		return p.Rotation.Phase == clustersecrets.PhaseSwitch && p.Rotation.Applied
	})
	first := store.Secrets().RotationOf("lab").Switched
	p := stepUntil(t, d, store, c.RotationNodes("cp1", "cp2", "w1"), req, func(p rotation.Progress) bool { return p.Saved != rotation.TransitionNone })
	if rot := p.Rotation; p.Saved != rotation.TransitionApplied || rot.Phase != clustersecrets.PhaseSwitch || !rot.Switched.After(first) {
		t.Fatalf("%+v; want the switch recorded applied again, later than %v", p, first)
	}
	switched := p.Rotation.Switched
	p = stepUntil(t, d, store, c.RotationNodes("cp1", "cp2", "w1"), req, func(p rotation.Progress) bool { return p.WaitingFor.Guard != nil })
	if g := p.WaitingFor.Guard; !g.Until.Equal(switched.Add(k8s.DefaultMaxTokenExpiration + sdkkubernetes.ClockSkew)) {
		t.Errorf("the guard waits until %v, want an hour after the late switch at %v", g.Until, switched)
	}
}

// The finish of the encryption key waits, before it counts etcd, until every control plane
// confirms again that it runs on the files that encrypt with the new key: the refresh, applied,
// waits for one that does not before etcd is counted, whatever Now.
func TestEncryptionKeyFinishWaitsForEveryControlPlane(t *testing.T) {
	c, store, d, nodes := lab(t)
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, Begin: true, Proceed: rotation.ProceedFinish, Now: true}
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
		return p.Rotation.Phase == clustersecrets.PhaseRefresh && p.Rotation.Applied
	})
	c.HoldFor("stale", "cp2", 1<<30)
	c.TakeEvents()
	// The first Step records the late switch for cp2, the next waits for it.
	for i := range 2 {
		p, err := d.Step(context.Background(), store, nodes, req)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 && (!p.Rotation.LateSwitch || p.Saved != rotation.TransitionNone) {
			t.Fatalf("%+v; want the late switch recorded", p)
		}
		if w := p.WaitingFor.Nodes; i == 1 && (len(w) != 1 || w[0].Node != "cp2" || p.Saved != rotation.TransitionNone) {
			t.Fatalf("%+v; want the finish held back by cp2", p)
		}
	}
	if events := c.TakeEvents(); slices.ContainsFunc(events, func(e string) bool { return strings.HasSuffix(e, "_ENCRYPTED") }) {
		t.Errorf("events %v: etcd was counted before every control plane confirmed", events)
	}
	c.HoldFor("stale", "cp2", 0)
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Saved == rotation.TransitionFinish })
}

// A control plane first passed at the refresh of the service-account key or the encryption key is
// sent the switch in turn before the refresh is applied, as the encryption key's rewrite needs. The
// switch time moves to when it confirmed it, also when the Driver is replaced in between, and the
// service-account key's finish waits for the longest token lifetime the nodes' Cluster documents
// name after that.
func TestRefreshSwitchesAControlPlanePassedThen(t *testing.T) {
	for _, kind := range []clustersecrets.Target{clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}, clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}} {
		t.Run(kind.Name, func(t *testing.T) {
			c, store, d, _ := lab(t)
			var said []string
			d.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
			req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: kind, Begin: true, Proceed: rotation.ProceedFinish}
			stepUntil(t, d, store, c.RotationNodes("cp1", "w1"), req, func(p rotation.Progress) bool {
				return p.Rotation.Phase == clustersecrets.PhaseRefresh
			})
			first := store.Secrets().RotationOf("lab").Switched
			c.TakeEvents()
			nodes := c.RotationNodes("cp1", "cp2", "w1")
			withTokenLifetime(&nodes[0], 172800)
			withTokenLifetime(&nodes[1], 86400)
			var events []string
			stepUntil(t, d, store, nodes, req, func(rotation.Progress) bool {
				events = append(events, c.TakeEvents()...)
				return slices.Contains(events, "cp2 share")
			})
			delivered := time.Now()
			// The Driver is replaced between cp2's switch and its confirmation: the secrets
			// recorded the late switch before it was sent.
			d = &rotation.Driver{Client: d.Client, Flavors: d.Flavors, Say: d.Say}
			p := stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool {
				events = append(events, c.TakeEvents()...)
				return p.Saved == rotation.TransitionApplied
			})
			if !p.Rotation.Switched.After(delivered) || !p.Rotation.Switched.After(first) || p.Rotation.LateSwitch {
				t.Errorf("switched at %v, late %v; want after cp2 was sent the switch at %v", p.Rotation.Switched, p.Rotation.LateSwitch, delivered)
			}
			share := slices.Index(events, "cp2 share")
			if share < 1 || events[share-1] != "cp2 quorum" {
				t.Errorf("events %v, want cp2's share after a look at etcd", events)
			}
			if kind == (clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}) {
				// The rewrite follows cp2's look at etcd after its share, before the refresh is
				// recorded applied.
				quorum := slices.Index(events[share+1:], "cp2 quorum")
				if quorum < 0 || !slices.ContainsFunc(events[share+1+quorum:], rewrote) {
					t.Errorf("events %v, want a rewrite after cp2's look at etcd that follows its share", events)
				}
			}
			if i := slices.IndexFunc(events, rewrote); i >= 0 && i < share {
				t.Errorf("events %v: the rewrite ran before cp2 had the switch", events)
			}
			if !slices.Contains(said, "  cp2 does not run on the switch's files yet; sending it its share") {
				t.Errorf("said %q, want cp2 named", said)
			}
			if kind == (clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}) {
				p = stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.WaitingFor.Guard != nil })
				if g := p.WaitingFor.Guard; !g.Until.Equal(p.Rotation.Switched.Add(48*time.Hour + sdkkubernetes.ClockSkew)) {
					t.Errorf("the guard waits until %v, want two days after cp2's switch at %v", g.Until, p.Rotation.Switched)
				}
				return
			}
			stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
		})
	}
}

// withTokenLifetime gives the node a Cluster document whose token lifetime is seconds.
func withTokenLifetime(n *rotation.Node, seconds int) {
	n.Documents = append(n.Documents, config.Document{APIVersion: translate.API, Kind: "Cluster", Name: "default", Object: map[string]any{
		"spec": map[string]any{"serviceAccount": map[string]any{"maxTokenExpirationSeconds": seconds}},
	}})
}

// A worker first passed at the finish of the Kubernetes CAs gets their trust, and its kubelet a
// serving certificate of the new kubelet serving CA, before the rotation ends.
func TestKubernetesCAFinishRenewsAWorkerPassedThen(t *testing.T) {
	c, store, d, _ := lab(t)
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "cas"}, Begin: true, Proceed: rotation.ProceedFinish}
	stepUntil(t, d, store, c.RotationNodes("cp1", "cp2"), req, func(p rotation.Progress) bool {
		return p.Rotation.Phase == clustersecrets.PhaseFinish
	})
	c.TakeEvents()
	stepUntil(t, d, store, c.RotationNodes("cp1", "cp2", "w1"), req, func(p rotation.Progress) bool { return p.Finished != nil })
	if events := c.TakeEvents(); !slices.Contains(events, "w1 share") || !slices.Contains(events, "w1 RENEW_KUBELET_SERVING") {
		t.Errorf("events %v, want w1's share and its serving certificate renewed", events)
	}
	s := store.Secrets()
	w1 := c.Nodes["w1"]
	if w1.KubeletServing != rotationtest.Fingerprint(t, kubeOf(t, s).KubeletServingCA.Certificate) || w1.KubeletClient != rotationtest.Fingerprint(t, kubeOf(t, s).CA.Certificate) {
		t.Error("w1's kubelet does not use certificates of the new CAs")
	}
}

// The service-account key's finish refuses a node whose Cluster documents give no single token
// lifetime, unless Now, which reads none.
func TestServiceAccountFinishNowReadsNoTokenLifetime(t *testing.T) {
	c, store, d, _ := lab(t)
	nodes := c.RotationNodes("cp1", "cp2", "w1")
	withTokenLifetime(&nodes[2], 7200)
	withTokenLifetime(&nodes[2], 7200)
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "serviceAccountKey"}, Begin: true, Proceed: rotation.ProceedFinish}
	var err error
	for i := 0; err == nil; i++ {
		if i == 30 {
			t.Fatal("no finish refused the two Cluster documents")
		}
		_, err = d.Step(context.Background(), store, nodes, req)
	}
	if !strings.Contains(err.Error(), "node w1: 2 Cluster documents") {
		t.Errorf("err = %v, want w1's two Cluster documents named", err)
	}
	req.Now = true
	stepUntil(t, d, store, nodes, req, func(p rotation.Progress) bool { return p.Finished != nil })
}

// A rotation does not start while a node that holds the node CA runs an image that declares no
// materials: it could never be delivered the node CA, and the rotation would wait for it in vain.
func TestRotationRefusesAHolderWithoutDeclarations(t *testing.T) {
	for _, kind := range []clustersecrets.Target{clustersecrets.Target{Name: clustersecrets.TargetOSCA}, clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, clustersecrets.Target{Cluster: "lab", Name: "cas"}} {
		t.Run(kind.Name, func(t *testing.T) {
			_, store, d, nodes := lab(t)
			nodes[1].Declarations = nil
			_, err := d.Step(context.Background(), store, nodes, rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: kind, Begin: true})
			if want := "cp2 holds the node CA, but its image declares no materials"; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want %q", err, want)
			}
			if store.Secrets().Rotating() {
				t.Error("the rotation began")
			}
		})
	}
}

// A rotation does not start while a node that holds the node CA runs an image whose declarations
// share no node CA with it: its cut, as a delivery cuts it, would never hold the node CA.
func TestRotationRefusesAHolderWhoseCutOmitsTheNodeCA(t *testing.T) {
	_, store, d, nodes := lab(t)
	decl := *nodes[1].Declarations
	decl.Shares = slices.Clone(decl.Shares)
	for i, sh := range decl.Shares {
		sh.Key = slices.DeleteFunc(slices.Clone(sh.Key), func(name string) bool { return name == materials.NodeCA })
		decl.Shares[i] = sh
	}
	nodes[1].Declarations = &decl
	_, err := d.Step(context.Background(), store, nodes, rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetNodeCA}, Begin: true})
	if want := "cp2 holds the node CA, but the materials its image declares give it no nodeCA"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
	if store.Secrets().Rotating() {
		t.Error("the rotation began")
	}
}

// A control plane whose granted units stay pending after its share holds back the next control
// plane's turn, and the wait names the units.
func TestStepWaitsForPendingUnitsBeforeTheNextTurn(t *testing.T) {
	c, store, d, nodes := lab(t)
	ctx := context.Background()
	req := rotation.Request{Declarations: secretstest.KubernetesDeclarations(), Target: clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, Begin: true}
	if _, err := d.Step(ctx, store, nodes, req); err != nil {
		t.Fatal(err)
	}
	cp1 := c.Nodes["cp1"].Node
	cp1.Mu.Lock()
	cp1.Stuck = []string{"backup.service"}
	cp1.Mu.Unlock()
	c.TakeEvents()
	var p rotation.Progress
	for range 4 {
		var err error
		if p, err = d.Step(ctx, store, nodes, req); err != nil {
			t.Fatal(err)
		}
	}
	if events := c.TakeEvents(); !slices.Contains(events, "cp1 share") || slices.Contains(events, "cp2 share") {
		t.Errorf("events %v, want cp1's share and not cp2's while backup.service on cp1 is pending", events)
	}
	if w := p.WaitingFor.Nodes; len(w) != 1 || w[0].Node != "cp1" || !strings.Contains(w[0].Err.Error(), "backup.service failed or did not restart") {
		t.Errorf("waiting for %+v, want cp1's pending backup.service", w)
	}
}

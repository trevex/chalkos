package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	korch "github.com/trevex/chalkos/pkg/kubernetes/orchestration"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk/hookcall"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
	"github.com/trevex/chalkos/pkg/strs"
)

// ClockSkew is how far the clocks of the control planes and of the caller may differ: the finish
// of the service-account key waits that much longer than the token lifetime.
const ClockSkew = time.Minute

// OldTokensExpired is when every token the old service-account key signed has expired, the switch
// at switched given: maxTokenExpiration plus ClockSkew after it.
func OldTokensExpired(switched time.Time, nodes []rotation.Node) (time.Time, error) {
	lifetime, err := maxTokenExpiration(nodes)
	if err != nil {
		return time.Time{}, err
	}
	return switched.Add(lifetime + ClockSkew), nil
}

// maxTokenExpiration is the longest lifetime of a service-account token the nodes' Cluster
// documents allow, the longest any node names: the API server caps every token at it and extends
// none past it. A node whose documents name none counts with the Cluster kind's default.
func maxTokenExpiration(nodes []rotation.Node) (time.Duration, error) {
	var longest time.Duration
	for _, n := range nodes {
		d, err := translate.MaxTokenExpiration(n.Documents)
		if err != nil {
			return 0, fmt.Errorf("node %s: %w", n.Name, err)
		}
		longest = max(longest, d)
	}
	return longest, nil
}

// The targets the Kubernetes flavor rotates itself: its CAs' group, the service-account key and
// the encryption key, as its images declare them.
const (
	TargetCAs               = k8s.RotationTargetCAs
	TargetServiceAccountKey = "serviceAccountKey"
	TargetEncryptionKey     = "encryptionKey"
)

// targetNames name what each target rotates, in prose.
var targetNames = map[string]string{
	TargetCAs:               "Kubernetes CAs",
	TargetServiceAccountKey: "service-account key",
	TargetEncryptionKey:     "encryption key",
}

// targetMaterials are the materials each target rotates, as the Kubernetes images group them.
var targetMaterials = map[string][]string{
	TargetCAs:               {"ca", "etcdCA", "frontProxyCA", "kubeletServingCA"},
	TargetServiceAccountKey: {"serviceAccountKey"},
	TargetEncryptionKey:     {"encryptionKey"},
}

// Rotates claims the targets of a cluster whose images are of the Kubernetes flavor that rotate
// any of its materials: its CAs' group, the service-account key and the encryption key, and any
// other grouping of them, which CheckStart refuses, as the generic rotation would drop an old
// encryption key with Secrets still under it. The driver rotates other materials, and a material
// of the same name another flavor declares, generically.
func (f Flavor) Rotates(t clustersecrets.Target, d *materials.Declarations) bool {
	if t.Cluster == "" || d == nil || d.Flavor != f.Name() {
		return false
	}
	names, err := t.Materials(d)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(names, func(m string) bool {
		for _, ms := range targetMaterials {
			if slices.Contains(ms, m) {
				return true
			}
		}
		return false
	})
}

// nodesOfKind are the names of the nodes of a Kubernetes kind, in the order given.
func nodesOfKind(nodes []rotation.Node, kind string) []string {
	var names []string
	for _, n := range nodes {
		if translate.NodeType(n.Documents) == kind {
			names = append(names, n.Name)
		}
	}
	return names
}

func controlPlanes(r *rotation.Run) []string { return nodesOfKind(r.Nodes(), k8s.KindControlPlane) }
func workers(r *rotation.Run) []string       { return nodesOfKind(r.Nodes(), k8s.KindWorker) }

// statusVia reads the nodes' Kubernetes state through the run.
func statusVia(ctx context.Context, r *rotation.Run) StatusFunc {
	return StatusVia(r.Call)
}

// CheckStart refuses a target that rotates the Kubernetes materials otherwise than in the groups
// the Kubernetes flavor rotates, and a rotation without a control-plane node, through which every
// step of the Kubernetes rotations runs.
func (Flavor) CheckStart(_ context.Context, r *rotation.Run) error {
	rot := r.Rotation()
	if want, ok := targetMaterials[rot.Target]; !ok || !slices.Equal(rot.Materials, want) {
		return fmt.Errorf("the images of cluster %s group the Kubernetes materials otherwise than the Kubernetes flavor rotates them: %s rotates %s; it rotates cas (%s), serviceAccountKey and encryptionKey",
			r.Cluster().Name(), rot.Target, strings.Join(rot.Materials, ", "), strings.Join(targetMaterials[TargetCAs], ", "))
	}
	if len(controlPlanes(r)) == 0 {
		return fmt.Errorf("the cluster has no control-plane node, through which the rotation of the %s runs", targetNames[r.Rotation().Target])
	}
	return nil
}

// PausesAfter stops every rotation after its refresh, and the Kubernetes CAs' after their accept
// phase too, so kubeconfigs and workloads trust the new CAs before they issue the servers'
// certificates.
func (Flavor) PausesAfter(t clustersecrets.Target, phase clustersecrets.Phase) bool {
	return phase == clustersecrets.PhaseRefresh || phase == clustersecrets.PhaseAccept && t.Name == TargetCAs
}

// Finished advises issuing kubeconfigs again after the Kubernetes CAs' rotation: what a kubeconfig
// trusts is in its file, which the finish cannot reach.
func (Flavor) Finished(t clustersecrets.Target) (string, string) {
	if t.Name == TargetCAs {
		return "every node trusts the new value alone", "Kubeconfigs issued during the rotation still trust the old Kubernetes CA besides the new one when they verify the API server, so whoever holds the old CA's key could pose as the API server to them; issue them again."
	}
	return "every node trusts the new value alone", ""
}

// Converge runs a phase on the nodes, each brought up to everything the rotation established so
// far before it counts: control planes take every phase one at a time, each confirming that it
// runs on its new files with a healthy etcd before the next one restarts, so one first passed at
// the refresh gets the switch then; workers follow for the Kubernetes CAs, but at the switch, which
// matters to control planes alone. The Kubernetes CAs' refresh, and their finish for a node first
// passed then, gives workers kubelet client certificates of the new CA and every kubelet a serving
// certificate of the new kubelet serving CA.
func (Flavor) Converge(ctx context.Context, r *rotation.Run) ([]rotation.NodeWait, error) {
	rot := r.Rotation()
	if waits, err := controlPlanesInTurn(ctx, r); err != nil || len(waits) > 0 {
		return waits, err
	}
	if rot.Target != TargetCAs || rot.Phase == clustersecrets.PhaseSwitch {
		return nil, nil
	}
	if waits, err := workersTrust(ctx, r); err != nil || len(waits) > 0 || rot.Phase == clustersecrets.PhaseAccept {
		return waits, err
	}
	return refreshKubernetesCA(ctx, r, rot.Phase == clustersecrets.PhaseRefresh)
}

// Complete restarts chalkos's addons once every node trusts both Kubernetes CAs, and once the
// service-account key's refresh starts, so they get tokens of the new key at once; kubelets renew
// the tokens of other pods within the cluster's token lifetime. It rewrites the encrypted objects
// at the encryption key's refresh.
func (Flavor) Complete(ctx context.Context, r *rotation.Run) error {
	switch rot := r.Rotation(); {
	case rot.Target == TargetCAs && rot.Phase == clustersecrets.PhaseAccept,
		rot.Target == TargetServiceAccountKey && rot.Phase == clustersecrets.PhaseRefresh:
		return restartAddons(ctx, r)
	case rot.Target == TargetEncryptionKey && rot.Phase == clustersecrets.PhaseRefresh:
		return rewriteEncrypted(ctx, r)
	}
	return nil
}

// expectation is what a node's status reports once it applied a phase: an entry of its trust,
// with the value that issues on control planes.
type expectation struct {
	name    string
	values  []string
	issuing string
}

// expectations are the trust entries a node of the Kubernetes kind confirms a phase of the
// rotation of the target kind by, as the cluster's materials in the secrets have them now.
func expectations(s clustersecrets.Secrets, cluster string, kind string, nodeKind string) ([]expectation, error) {
	k, err := s.KubernetesOf(cluster)
	if err != nil {
		return nil, err
	}
	controlPlane := nodeKind == k8s.KindControlPlane
	var list []expectation
	switch kind {
	case TargetCAs:
		cas := []struct{ name, bundle, issuing string }{{kpki.NameKubernetesCA, k.CABundle(), k.CA.Certificate}}
		if controlPlane {
			cas = append(cas,
				struct{ name, bundle, issuing string }{kpki.NameFrontProxyCA, k.FrontProxyCABundle(), k.FrontProxyCA.Certificate},
				struct{ name, bundle, issuing string }{kpki.NameEtcdCA, k.EtcdCABundle(), k.EtcdCA.Certificate},
				struct{ name, bundle, issuing string }{kpki.NameKubeletServingCA, k.KubeletServingCABundle(), k.KubeletServingCA.Certificate})
		}
		for _, ca := range cas {
			values, err := pki.Fingerprints(ca.bundle)
			if err != nil {
				return nil, err
			}
			e := expectation{name: ca.name, values: values}
			if controlPlane {
				if e.issuing, err = rotation.FingerprintOf(ca.issuing); err != nil {
					return nil, err
				}
			}
			list = append(list, e)
		}
	case TargetServiceAccountKey:
		pubs, err := k.ServiceAccountPublicKeys()
		if err != nil {
			return nil, err
		}
		e := expectation{name: kpki.NameServiceAccountKeys}
		for _, pub := range pubs {
			fp, err := pki.PublicKeyFingerprint(pub)
			if err != nil {
				return nil, err
			}
			e.values = append(e.values, fp)
		}
		e.issuing = e.values[0]
		list = append(list, e)
	case TargetEncryptionKey:
		e := expectation{name: kpki.NameEncryptionKeys}
		for _, key := range k.EncryptionKeys() {
			e.values = append(e.values, key.Fingerprint())
		}
		e.issuing = e.values[0]
		list = append(list, e)
	}
	return list, nil
}

// applied checks a node's status against the expectations.
func applied(st *nodev1.StatusResponse, want []expectation) error {
	for _, e := range want {
		if err := rotation.Trusts(st, e.name, e.values, e.issuing); err != nil {
			return err
		}
	}
	return nil
}

// restartAddons has a control plane restart chalkos's addons and the cluster's other workloads
// its manifests define.
func restartAddons(ctx context.Context, r *rotation.Run) error {
	return rotationThroughControlPlane(ctx, r, func(ctx context.Context, conn *client.Conn) error {
		resp, err := Client(conn).RotationStep(ctx, &kubernetesv1.RotationStepRequest{Step: kubernetesv1.RotationStep_ROTATION_STEP_RESTART_ADDONS})
		if err == nil {
			r.Say("  restarted %s", strings.Join(resp.Restarted, ", "))
			if len(resp.NotWaited) > 0 {
				r.Say("  their rollout does not complete by itself (OnDelete, a partition, paused), so it was not waited for: %s", strings.Join(resp.NotWaited, ", "))
			}
		}
		return err
	})
}

// controlPlanesInTurn delivers the current share to each control-plane node in turn. Each
// restarts its static pods on the new files, so the next one waits until the one before runs on
// them, answers ready, and etcd has every member healthy again: two control planes restarting at
// once could take etcd's quorum. After the switch, the current share is the switch's until the
// finish, so a control plane first passed then is named and sent the switch, which moves the
// rotation's switch time to when it confirms it.
func controlPlanesInTurn(ctx context.Context, r *rotation.Run) ([]rotation.NodeWait, error) {
	rot := r.Rotation()
	want, err := expectations(r.Secrets(), r.Cluster().Name(), rot.Target, k8s.KindControlPlane)
	if err != nil {
		return nil, err
	}
	c := rotation.Convergence{
		What:    "to run on its new files",
		Done:    "%s runs on its new files",
		Deliver: r.DeliverMaterials,
		Check:   runsOn(want, statusVia(ctx, r)),
	}
	if rot.Phase == clustersecrets.PhaseRefresh {
		c.Done, c.Switches = "", true
		c.Deliver = func(ctx context.Context, name string) error {
			r.SayOnce("  %s does not run on the switch's files yet; sending it its share", name)
			return r.DeliverMaterials(ctx, name)
		}
	}
	return r.ConvergeInTurn(ctx, controlPlanes(r), c, func(ctx context.Context, name string) *rotation.NodeWait { return quorum(ctx, r, name) }), nil
}

// runsOn is the check that a control plane's status reports the expectations, and that its
// static pods run on the files it holds: chalkd's ControlPlaneCurrent says so once the API server
// and etcd serve the certificates of those files and each static pod's mirror pod carries the hash
// of the files in PKI that pod mounts now, and is Ready. A node that still prepares confirms
// nothing.
func runsOn(want []expectation, status StatusFunc) func(ctx context.Context, name string, st *nodev1.StatusResponse) error {
	return func(ctx context.Context, name string, st *nodev1.StatusResponse) error {
		if err := applied(st, want); err != nil {
			return err
		}
		if err := rotation.UnitsRestarted(name, st); err != nil {
			return err
		}
		k, err := status(ctx, name)
		if err != nil {
			return err
		}
		switch {
		case k.GetPhase() == kubernetesv1.Phase_PHASE_PREPARING:
			// A node that prepares holds no files its static pods run on yet.
			return fmt.Errorf("Kubernetes: %s", k.State)
		case k.GetPhase() == kubernetesv1.Phase_PHASE_BOOTSTRAPPED && !k.ControlPlaneCurrent:
			return fmt.Errorf("control plane: %s", k.ControlPlane)
		}
		return nil
	}
}

// quorum looks once at whether every etcd member the node sees is a healthy voter; nil when it
// is, or when the node is no etcd member yet. A node whose chalkd does not answer is Unanswered:
// it is down or addressed wrongly, which waiting may not fix. So is one that does not answer
// within the Run's LookTimeout: the call ends with a deadline exceeded, here or on the node, which
// learns the deadline.
func quorum(ctx context.Context, r *rotation.Run, name string) *rotation.NodeWait {
	ctx, cancel := context.WithTimeout(ctx, r.LookTimeout())
	defer cancel()
	wait := func(err error) *rotation.NodeWait {
		return &rotation.NodeWait{Node: name, What: "etcd's members to be healthy", Err: err}
	}
	var members []korch.Member
	var answer error
	err := r.Call(ctx, name, func(conn *client.Conn) error {
		m, err := EtcdMembers(ctx, conn)
		members, answer = m.Members, err
		return err
	})
	_, retry := errors.AsType[*hookcall.Retry](answer)
	_, denied := errors.AsType[*hookcall.Denied](answer)
	switch {
	case NotEtcdMember(answer):
		return nil
	case retry || denied:
		return wait(err)
	case err != nil && (answer == nil || !client.FromNode(answer) || connect.CodeOf(answer) == connect.CodeDeadlineExceeded):
		w := wait(err)
		w.Unanswered = true
		return w
	case err != nil:
		return wait(err)
	}
	for _, m := range members {
		switch {
		case m.Unhealthy != "":
			return wait(fmt.Errorf("member %s is unhealthy: %s", m.Name, m.Unhealthy))
		case m.Learner:
			return wait(fmt.Errorf("member %s is a learner", m.Name))
		}
	}
	return nil
}

// workersTrust delivers the workers their shares until their kubelets trust the CAs.
func workersTrust(ctx context.Context, r *rotation.Run) ([]rotation.NodeWait, error) {
	want, err := expectations(r.Secrets(), r.Cluster().Name(), TargetCAs, k8s.KindWorker)
	if err != nil {
		return nil, err
	}
	return r.Converge(ctx, workers(r), rotation.Convergence{
		What:    "to trust the Kubernetes CAs",
		Done:    "%s trusts the Kubernetes CAs",
		Deliver: r.DeliverMaterials,
		Check: func(_ context.Context, name string, st *nodev1.StatusResponse) error {
			if err := applied(st, want); err != nil {
				return err
			}
			return rotation.UnitsRestarted(name, st)
		},
	}), nil
}

// refreshKubernetesCA gives workers kubelet client certificates of the new Kubernetes CA, which
// control planes issued themselves at the switch, and then has every kubelet request a serving
// certificate, which the controller-manager signs with the new kubelet serving CA now that every
// control plane switched. At the refresh it names each kubelet; at the finish, which checks a node
// first passed then, it names only those it renews.
func refreshKubernetesCA(ctx context.Context, r *rotation.Run, refresh bool) ([]rotation.NodeWait, error) {
	k, err := kubernetesOf(r)
	if err != nil {
		return nil, err
	}
	ca, err := rotation.FingerprintOf(k.CA.Certificate)
	if err != nil {
		return nil, err
	}
	servingCA, err := rotation.FingerprintOf(k.KubeletServingCA.Certificate)
	if err != nil {
		return nil, err
	}
	if waits := r.Converge(ctx, workers(r), rotation.Convergence{
		What:    "to use a kubelet client certificate of the new CA",
		Deliver: r.DeliverMaterials,
		Check: func(_ context.Context, name string, st *nodev1.StatusResponse) error {
			if err := rotation.IssuedBy(st, kpki.NameKubeletClient, ca); err != nil {
				return err
			}
			return rotation.UnitsRestarted(name, st)
		},
	}); len(waits) > 0 {
		return waits, nil
	}
	renew := func(ctx context.Context, name string) error {
		ctx, cancel := context.WithTimeout(ctx, r.Timeout())
		defer cancel()
		return r.Call(ctx, name, func(conn *client.Conn) error {
			_, err := Client(conn).RotationStep(ctx, &kubernetesv1.RotationStepRequest{Step: kubernetesv1.RotationStep_ROTATION_STEP_RENEW_KUBELET_SERVING})
			return err
		})
	}
	c := rotation.Convergence{
		What:    "for a kubelet serving certificate of the new CA",
		Done:    "%s's kubelet serves a certificate of the new CA",
		Already: "%s's kubelet serves a certificate of the new CA already",
		Deliver: renew,
		Check: func(_ context.Context, _ string, st *nodev1.StatusResponse) error {
			return rotation.IssuedBy(st, kpki.NameKubeletServing, servingCA)
		},
	}
	if !refresh {
		c.Done, c.Already = "", ""
		c.Deliver = func(ctx context.Context, name string) error {
			r.SayOnce("  %s's kubelet does not serve a certificate of the new CA yet; renewing it", name)
			return renew(ctx, name)
		}
	}
	return r.Converge(ctx, append(controlPlanes(r), workers(r)...), c), nil
}

// kubernetesOf is the Kubernetes view of the materials of the run's cluster.
func kubernetesOf(r *rotation.Run) (clustersecrets.KubernetesSecrets, error) {
	return r.Secrets().KubernetesOf(r.Cluster().Name())
}

// oldEncryptionKey is the name of the one old encryption key the secrets accept.
func oldEncryptionKey(r *rotation.Run) (string, error) {
	k, err := kubernetesOf(r)
	if err != nil {
		return "", err
	}
	old := k.Accepted.EncryptionKeys
	if len(old) != 1 {
		return "", errors.New("the secrets accept no single old encryption key")
	}
	return old[0].Name, nil
}

// RewriteTimeoutError is the error of a rewrite of the encrypted objects that took longer than
// the Driver's Timeout allows, as on a cluster with many Secrets. A later Step with a longer
// Timeout repeats the rewrite safely: it writes every object back unchanged, those rewritten
// already included.
type RewriteTimeoutError struct {
	Timeout time.Duration
	Err     error
}

func (e *RewriteTimeoutError) Error() string {
	return fmt.Sprintf("%v; the rewrite of the encrypted objects took longer than the timeout of %v", e.Err, e.Timeout)
}

func (e *RewriteTimeoutError) Unwrap() error { return e.Err }

// rewriteEncrypted has a control plane rewrite every encrypted object and checks that etcd
// holds none under the old key afterwards.
func rewriteEncrypted(ctx context.Context, r *rotation.Run) error {
	old, left, err := rewrite(ctx, r)
	if err == nil && left > 0 {
		return fmt.Errorf("etcd still holds %s under the old key %s", strs.Count(left, "object"), old)
	}
	return err
}

// rewrite has a control plane rewrite every encrypted object and returns the old key's name and
// how many objects etcd still holds under it afterwards.
func rewrite(ctx context.Context, r *rotation.Run) (old string, left uint64, err error) {
	if old, err = oldEncryptionKey(r); err != nil {
		return "", 0, err
	}
	deadline := time.Now().Add(r.Timeout())
	counts, err := encryptedCounts(ctx, r, kubernetesv1.RotationStep_ROTATION_STEP_REWRITE_ENCRYPTED)
	// Whatever stopped once the time was up, the node's error or the call's own, the time is the
	// cause.
	if err != nil && (connect.CodeOf(err) == connect.CodeDeadlineExceeded || !time.Now().Before(deadline)) {
		return old, 0, &RewriteTimeoutError{Timeout: r.Timeout(), Err: err}
	}
	if err != nil {
		return old, 0, err
	}
	return old, counts[old], nil
}

// FinishGuard holds back the removal of an old key until every control plane confirms again, as
// at the switch, that its static pods run on the files that use the new key first, so none signs
// or encrypts with the old one any more; Now does not override that. The removal of an old
// service-account key then waits, unless now, until OldTokensExpired: the cluster's token lifetime
// plus ClockSkew after every control plane last applied the switch, Switched. No token outlives
// that cap, and a kubelet renews a token at 80 % of its lifetime, so by then every token the old
// key signed before the switch has expired, and the kubelets have replaced those of their pods.
// etcd is counted for an old encryption key only once every control plane confirms: an old key
// under which etcd still holds objects, as ones a control plane wrote with it before,
// is rewritten again first, at most once per the Driver's Timeout, and the guard holds back its
// removal only while objects stay under it after that.
func (Flavor) FinishGuard(ctx context.Context, r *rotation.Run, now bool) (*rotation.Guard, error) {
	kind := r.Rotation().Target
	if kind != TargetServiceAccountKey && kind != TargetEncryptionKey {
		return nil, nil
	}
	if g, err := usingTheNewKey(ctx, r); g != nil || err != nil {
		return g, err
	}
	switch kind {
	case TargetServiceAccountKey:
		if now {
			return nil, nil
		}
		at, err := OldTokensExpired(r.Rotation().Switched, r.Nodes())
		if err != nil {
			return nil, err
		}
		if time.Now().Before(at) {
			return &rotation.Guard{Overridable: true, Until: at, Reason: fmt.Sprintf("tokens signed with the old service-account key are valid until %s, the cluster's longest token lifetime and a minute for clock skew after every control plane applied the switch; finishing earlier refuses the tokens not renewed yet", at.UTC().Format(time.RFC3339))}, nil
		}
	case TargetEncryptionKey:
		old, err := oldEncryptionKey(r)
		if err != nil {
			return nil, err
		}
		counts, err := encryptedCounts(ctx, r, kubernetesv1.RotationStep_ROTATION_STEP_COUNT_ENCRYPTED)
		if err != nil || counts[old] == 0 {
			return nil, err
		}
		left := counts[old]
		if time.Since(r.Last(finishRewrite)) >= r.Timeout() {
			if _, left, err = rewrite(ctx, r); err != nil || left == 0 {
				return nil, err
			}
			r.Done(finishRewrite)
		}
		return &rotation.Guard{Reason: fmt.Sprintf("etcd still holds %s encrypted with the old key %s after a rewrite, which removing it would lose", strs.Count(left, "object"), old)}, nil
	}
	return nil, nil
}

// usingTheNewKey is the guard on the removal of the old service-account or encryption key while a
// control plane does not confirm the switch's expectation, the new key first in the files its
// static pods run on; nil once every one does.
func usingTheNewKey(ctx context.Context, r *rotation.Run) (*rotation.Guard, error) {
	kind := r.Rotation().Target
	want, err := expectations(r.Secrets(), r.Cluster().Name(), kind, k8s.KindControlPlane)
	if err != nil {
		return nil, err
	}
	check := runsOn(want, statusVia(ctx, r))
	for _, name := range controlPlanes(r) {
		st, err := r.Status(ctx, name)
		if err == nil {
			err = check(ctx, name, st)
		}
		if err != nil {
			return &rotation.Guard{Reason: notUsingTheNewKey(name, targetNames[kind], err)}, nil
		}
	}
	return nil, nil
}

// notUsingTheNewKey is the reason of usingTheNewKey's guard while the control plane name does not
// confirm the new key, err saying why: a pending granted unit is named as such.
func notUsingTheNewKey(name, key string, err error) string {
	if pe, ok := errors.AsType[*rotation.PendingUnitsError](err); ok {
		return fmt.Sprintf("%s holds the new %s, but %v; the old one is removed only once every control plane runs with the new one", name, key, pe)
	}
	return fmt.Sprintf("%s does not confirm that it uses the new %s: %v; the old one is removed only once every control plane does, so none signs or encrypts with it any more", name, key, err)
}

// finishRewrite is what FinishGuard records as done with Run.Done once it rewrote the encrypted
// objects.
const finishRewrite = "the finish's rewrite of the encrypted objects"

// Paused notes, at the pause after the service-account key's refresh, the Secrets of type
// kubernetes.io/service-account-token that hold tokens of the old key: nothing signs them again,
// and they are refused after the finish. The other pauses find nothing on the nodes.
func (Flavor) Paused(ctx context.Context, r *rotation.Run) ([]string, error) {
	if r.Rotation().Target != TargetServiceAccountKey {
		return nil, nil
	}
	var secrets []string
	err := rotationThroughControlPlane(ctx, r, func(ctx context.Context, conn *client.Conn) error {
		resp, err := Client(conn).RotationStep(ctx, &kubernetesv1.RotationStepRequest{Step: kubernetesv1.RotationStep_ROTATION_STEP_LIST_TOKEN_SECRETS})
		if err == nil {
			secrets = resp.TokenSecrets
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("list the Secrets of service-account tokens: %w", err)
	}
	if len(secrets) == 0 {
		return nil, nil
	}
	return []string{"These Secrets of type kubernetes.io/service-account-token hold tokens of the old key, which nothing signs again and which are refused after the finish; recreate them: " + strings.Join(secrets, ", ")}, nil
}

// rotationThroughControlPlane calls fn on the first control-plane node that answers as an etcd
// member. A step waits on the node for what it needs, up to the timeout.
func rotationThroughControlPlane(ctx context.Context, r *rotation.Run, fn func(ctx context.Context, conn *client.Conn) error) error {
	ctx, cancel := context.WithTimeout(ctx, r.Timeout())
	defer cancel()
	names := controlPlanes(r)
	if len(names) == 0 {
		return errors.New("the cluster has no control-plane node to ask")
	}
	_, err := r.ViaFirst(ctx, names, TryNextControlPlane, func(conn *client.Conn) error { return fn(ctx, conn) })
	return err
}

// encryptedCounts runs a rotation step that counts the objects etcd holds and returns them by key
// name, "" for those stored unencrypted. Only the rewrite says what it did and what etcd holds
// after it: a count alone, as a guard repeats on every Step, says nothing.
func encryptedCounts(ctx context.Context, r *rotation.Run, step kubernetesv1.RotationStep) (map[string]uint64, error) {
	counts := map[string]uint64{}
	err := rotationThroughControlPlane(ctx, r, func(ctx context.Context, conn *client.Conn) error {
		resp, err := Client(conn).RotationStep(ctx, &kubernetesv1.RotationStepRequest{Step: step})
		if err != nil {
			return err
		}
		if resp.Rewritten > 0 {
			r.Say("  rewrote %s unchanged", strs.Count(resp.Rewritten, "encrypted object"))
		}
		for _, e := range resp.Encrypted {
			counts[e.Key] += e.Objects
			if step != kubernetesv1.RotationStep_ROTATION_STEP_REWRITE_ENCRYPTED {
				continue
			}
			key := e.Key
			if key == "" {
				key = "no key"
			}
			r.Say("  etcd holds %d of the %s under %s", e.Objects, e.Resource, key)
		}
		return nil
	})
	return counts, err
}

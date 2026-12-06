package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/hook"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/kubernetes/revoked"
	"github.com/trevex/chalkos/pkg/testwait"
)

// revokeLab is a bootstrapped control plane whose API server is a fake holding w1's and w7's
// Nodes.
type revokeLab struct {
	s  *Plugin
	cs *fake.Clientset
}

func newRevokeLab(t *testing.T) *revokeLab {
	t.Helper()
	s, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	write(t, s.k.state.BootstrappedMarker(), "")
	l := &revokeLab{s: s, cs: fake.NewClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "w1"}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "w7"}},
	)}
	s.k.hooks.APIClient = func(k8s.Cluster, kpki.Secrets) (kubernetes.Interface, error) { return l.cs, nil }
	return l
}

// runRevoke calls the plugin's revoke hook as chalkd runs a built-in hook.
func runRevoke(t *testing.T, p *Plugin, node string, retired bool) *hookv1.RunResponse {
	t.Helper()
	i := slices.IndexFunc(p.Hooks(), func(h hook.Handler) bool { return h.Name() == k8s.RevokeHook })
	if i < 0 {
		t.Fatal("no revoke hook")
	}
	args, err := structpb.NewStruct(map[string]any{"node": node, "retired": retired})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := p.Hooks()[i].Run(context.Background(), hook.Call{Hook: k8s.RevokeHook}, args)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (l *revokeLab) list(t *testing.T) revoked.List {
	t.Helper()
	list, err := revoked.Load(context.Background(), l.cs)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// policyNames is the list of retired names the applied admission policy names.
func (l *revokeLab) policyNames(t *testing.T) string {
	t.Helper()
	p, err := l.cs.AdmissionregistrationV1().ValidatingAdmissionPolicies().Get(context.Background(), revoked.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return p.Spec.Variables[0].Expression
}

func wantResult(t *testing.T, what string, resp *hookv1.RunResponse, result hookv1.RunResponse_Result, reason, message string) {
	t.Helper()
	if resp.Result != result || resp.GetReason().GetReason() != reason || resp.Message != message {
		t.Errorf("%s: %v %s %q; want %v %s %q", what, resp.Result, resp.GetReason().GetReason(), resp.Message, result, reason, message)
	}
}

// TestRevokeHookRetires adds a retired name to the ConfigMap, applies the admission policy with it
// and deletes its Node; a second call changes nothing; a cutoff touches nothing.
func TestRevokeHookRetires(t *testing.T) {
	l := newRevokeLab(t)
	ok := hookv1.RunResponse_RESULT_OK
	wantResult(t, "retire w7", runRevoke(t, l.s, "w7", true), ok, "", "w7 added to the admission-policy list; its Node deleted")
	cm, err := l.cs.CoreV1().ConfigMaps(revoked.Namespace).Get(context.Background(), revoked.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := cm.Data[revoked.Key]; got != `{"names":["w7"]}` {
		t.Errorf("the ConfigMap holds %q", got)
	}
	if got := l.policyNames(t); got != `["w7"]` {
		t.Errorf("the policy names %s", got)
	}
	if _, err := l.cs.CoreV1().Nodes().Get(context.Background(), "w7", metav1.GetOptions{}); err == nil {
		t.Error("w7's Node is still there")
	}
	version := cm.ResourceVersion
	wantResult(t, "retire w7 again", runRevoke(t, l.s, "w7", true), ok, "", "w7 is in the admission-policy list already")
	if cm, _ := l.cs.CoreV1().ConfigMaps(revoked.Namespace).Get(context.Background(), revoked.Name, metav1.GetOptions{}); cm.ResourceVersion != version {
		t.Error("retiring w7 again wrote the list")
	}

	before := len(l.cs.Actions())
	wantResult(t, "a cutoff", runRevoke(t, l.s, "w1", false), ok, "", "a cutoff needs nothing from Kubernetes")
	if len(l.cs.Actions()) != before {
		t.Errorf("a cutoff called the API server: %v", l.cs.Actions()[before:])
	}
	if _, err := l.cs.CoreV1().Nodes().Get(context.Background(), "w1", metav1.GetOptions{}); err != nil {
		t.Errorf("a cutoff deleted w1's Node: %v", err)
	}

	for _, name := range []string{"", "W1", "w_1", "w1/x"} {
		resp := runRevoke(t, l.s, name, true)
		if resp.Result != hookv1.RunResponse_RESULT_DENIED || resp.GetReason().GetReason() != "BAD_NODE_NAME" {
			t.Errorf("retiring %q: %v", name, resp)
		}
	}
}

// TestRevokeHookOnControlPlanesOnly denies the hook on a worker and on a control plane that was
// never bootstrapped, which keep no list.
func TestRevokeHookOnControlPlanesOnly(t *testing.T) {
	worker, _ := kubernetesNode(t, k8s.KindWorker, true)
	unbootstrapped, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	for name, p := range map[string]*Plugin{"a worker": worker, "an unbootstrapped control plane": unbootstrapped} {
		resp := runRevoke(t, p, "w1", true)
		if resp.Result != hookv1.RunResponse_RESULT_DENIED || resp.GetReason().GetReason() != "NOT_A_CONTROL_PLANE" {
			t.Errorf("%s: %v", name, resp)
		}
	}
}

// TestRevokeHookRepairs: a call whose policy or Node deletion failed keeps the name listed and
// asks again; the next call applies the policy.
func TestRevokeHookRepairs(t *testing.T) {
	l := newRevokeLab(t)
	failing := true
	l.cs.PrependReactor("patch", "validatingadmissionpolicies", func(k8stesting.Action) (bool, runtime.Object, error) {
		if failing {
			return true, nil, errors.New("connection reset")
		}
		return false, nil, nil
	})
	resp := runRevoke(t, l.s, "w7", true)
	if resp.Result != hookv1.RunResponse_RESULT_RETRY || !strings.Contains(resp.Message, "connection reset") || !strings.Contains(resp.Message, "w7 is listed") {
		t.Errorf("with the policy failing: %v", resp)
	}
	if !l.list(t).Has("w7") {
		t.Error("w7 is not listed")
	}
	failing = false
	wantResult(t, "again", runRevoke(t, l.s, "w7", true), hookv1.RunResponse_RESULT_OK, "", "w7 is in the admission-policy list already; its Node deleted")
	if got := l.policyNames(t); got != `["w7"]` {
		t.Errorf("the policy names %s", got)
	}
}

// TestRevokeHookRefusesPastThePolicysLimit: a name that would make the admission policy's list
// longer than the API server compiles is denied before it is listed; one already listed is
// retired again.
func TestRevokeHookRefusesPastThePolicysLimit(t *testing.T) {
	l := newRevokeLab(t)
	var names revoked.List
	for i := 0; revoked.LiteralLength(names) <= revoked.MaxLiteralLength-200; i++ {
		names = append(names, fmt.Sprintf("node-%05d-%s", i, strings.Repeat("x", 40)))
	}
	if _, err := l.cs.CoreV1().ConfigMaps(revoked.Namespace).Create(context.Background(), &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: revoked.Namespace, Name: revoked.Name},
		Data:       map[string]string{revoked.Key: `{"names":["` + strings.Join(names, `","`) + `"]}`},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// A name of 246 characters, which alone takes the room left.
	long := "w1." + strings.Repeat(strings.Repeat("x", 59)+".", 4) + "end"
	resp := runRevoke(t, l.s, long, true)
	if resp.Result != hookv1.RunResponse_RESULT_DENIED || resp.GetReason().GetReason() != "REVOKED_LIST_FULL" || resp.GetReason().GetDomain() != k8s.Group ||
		!strings.Contains(resp.Message, fmt.Sprintf("past the %d chalkos allows", revoked.MaxLiteralLength)) {
		t.Errorf("retiring the long name: %v", resp)
	}
	if l.list(t).Has(long) {
		t.Error("the refusal listed the long name")
	}
	if resp := runRevoke(t, l.s, "w1", true); resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Errorf("retiring a short name within the limit: %v", resp)
	}
	if resp := runRevoke(t, l.s, names[0], true); resp.Result != hookv1.RunResponse_RESULT_OK {
		t.Errorf("retiring %s again: %v", names[0], resp)
	}
}

// TestStatusListsRevokedNodes lists the retired names in a bootstrapped control plane's status,
// and why they could not be read in place of failing the status.
func TestStatusListsRevokedNodes(t *testing.T) {
	l := newRevokeLab(t)
	for _, name := range []string{"w7", "w1"} {
		if _, err := revoked.Add(context.Background(), l.cs, name, nil); err != nil {
			t.Fatal(err)
		}
	}
	st, err := l.s.k.status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := st.RevokedNodes
	if len(got) != 2 || got[0].Name != "w1" || got[1].Name != "w7" || st.RevokedNodesError != "" {
		t.Errorf("retired names %v, error %q; want w1 and w7", got, st.RevokedNodesError)
	}
	if want := uint32(revoked.LiteralLength(l.list(t))); st.RevokedListLength != want || st.RevokedListCapacity != revoked.MaxLiteralLength {
		t.Errorf("status list %d of %d, want %d of %d", st.RevokedListLength, st.RevokedListCapacity, want, revoked.MaxLiteralLength)
	}

	l.s.k.hooks.APIClient = func(k8s.Cluster, kpki.Secrets) (kubernetes.Interface, error) {
		return nil, errors.New("connection refused")
	}
	if st, err = l.s.k.status(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(st.RevokedNodes) != 0 || !strings.Contains(st.RevokedNodesError, "connection refused") || !strings.HasPrefix(st.State, "bootstrapped") {
		t.Errorf("without the API server: retired names %v, error %q, state %q", st.RevokedNodes, st.RevokedNodesError, st.State)
	}
	if st.RevokedListLength != 0 || st.RevokedListCapacity != revoked.MaxLiteralLength {
		t.Errorf("without the API server: list %d of %d, want 0 of %d", st.RevokedListLength, st.RevokedListCapacity, revoked.MaxLiteralLength)
	}

	worker, _ := kubernetesNode(t, k8s.KindWorker, true)
	if st, err := worker.k.status(context.Background()); err != nil || st.RevokedNodes != nil || st.RevokedNodesError != "" || st.RevokedListCapacity != 0 {
		t.Errorf("a worker's status: %v, %v", st, err)
	}
}

// TestStatusReadsTheNodeWhileTheListHangs bounds the read of the retired names and that of the
// Node apart, so a read that hangs leaves the other its time.
func TestStatusReadsTheNodeWhileTheListHangs(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		l := newRevokeLab(t)
		k := l.s.k
		l.cs.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
			time.Sleep(statusTimeout)
			return true, nil, context.DeadlineExceeded
		})
		k.hooks.Node = func(ctx context.Context) (*corev1.Node, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return kubernetestest.ReadyNode(), nil
		}
		st, err := k.status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if st.NodeReady != "True" || st.RevokedNodesError == "" {
			t.Errorf("node ready %q, retired names error %q; want the Node read and the list's error", st.NodeReady, st.RevokedNodesError)
		}
	})
}

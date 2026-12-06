package kubernetes

import (
	"context"
	"crypto/x509"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavors/kubernetes/kubernetestest"
	"github.com/trevex/chalkos/pkg/hook"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/pki"
)

// TestIssueNodeCertificateHookSchema checks the hook's interface: it reads alone, and declares
// every reason it denies with.
func TestIssueNodeCertificateHookSchema(t *testing.T) {
	p, _ := kubernetesNode(t, k8s.KindWorker, true)
	d := hook.Describe(p.Hooks()...)
	if len(d.Hooks) != 2 || d.Hooks[0].Name != IssueNodeCertificateHook || d.Hooks[0].Effect != hookv1.HookSchema_EFFECT_READ {
		t.Fatalf("hooks %v", d.Hooks)
	}
	want := []string{"kubernetes.chalkos.dev/NOT_A_CONTROL_PLANE", "kubernetes.chalkos.dev/NOT_ISSUABLE", "kubernetes.chalkos.dev/BAD_CERTIFICATE_REQUEST"}
	for i, r := range d.Hooks[0].Reasons {
		if i >= len(want) || r != want[i] {
			t.Errorf("reasons %v, want %v", d.Hooks[0].Reasons, want)
			break
		}
	}
}

// TestIssueNodeCertificateHookDenies checks that a worker denies the hook, and that a call without
// the caller's certificate, as on the console, is denied too.
func TestIssueNodeCertificateHookDenies(t *testing.T) {
	p, _ := kubernetesNode(t, k8s.KindWorker, true)
	nodeCA := kubernetestest.NodeCA(t)
	ck, err := pki.IssueNode(nodeCA, pki.NodeNames{CommonName: "w1", DNSNames: []string{"w1"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w1, _ := pki.ParseCertificate([]byte(ck.Certificate))
	args, _ := structpb.NewStruct(map[string]any{"certificateRequest": ""})
	h := p.Hooks()[0]
	for name, tc := range map[string]struct {
		peer            *x509.Certificate
		reason, message string
	}{
		"a worker": {w1, "NOT_A_CONTROL_PLANE", "the node is not a control plane; control-plane nodes renew node certificates"},
		"no peer":  {nil, "BAD_CERTIFICATE_REQUEST", "the hook issues a certificate for the names of the calling node's, and the call presents none"},
	} {
		resp, err := h.Run(context.Background(), hook.Call{Hook: h.Name(), Peer: tc.peer}, args)
		if err != nil || resp.Result != hookv1.RunResponse_RESULT_DENIED || resp.Reason.Reason != tc.reason || resp.Message != tc.message {
			t.Errorf("%s: %v %v", name, resp, err)
		}
	}
}

// TestRevokeHookSchema checks the revoke hook's interface: it writes, takes the node and whether
// it is retired, and declares every reason it denies with.
func TestRevokeHookSchema(t *testing.T) {
	p, _ := kubernetesNode(t, k8s.KindControlPlane, true)
	d := hook.Describe(p.Hooks()...)
	i := slices.IndexFunc(d.Hooks, func(h *hookv1.HookSchema) bool { return h.Name == "revoke" })
	if i < 0 || d.Hooks[i].Effect != hookv1.HookSchema_EFFECT_WRITE {
		t.Fatalf("hooks %v", d.Hooks)
	}
	props := d.Hooks[i].Args.AsMap()["properties"].(map[string]any)
	if _, ok := props["node"]; !ok {
		t.Errorf("args %v", props)
	}
	if _, ok := props["retired"]; !ok {
		t.Errorf("args %v", props)
	}
	want := []string{"kubernetes.chalkos.dev/NOT_A_CONTROL_PLANE", "kubernetes.chalkos.dev/REVOKED_LIST_FULL", "kubernetes.chalkos.dev/BAD_NODE_NAME"}
	if !slices.Equal(d.Hooks[i].Reasons, want) {
		t.Errorf("reasons %v, want %v", d.Hooks[i].Reasons, want)
	}
}

package kubernetes_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/console"
	"github.com/trevex/chalkos/pkg/console/consoletest"
	"github.com/trevex/chalkos/pkg/console/flavors/kubernetes"
	"github.com/trevex/chalkos/pkg/flavor"
)

// statusOf is a Kubernetes flavor that reports st.
type statusOf struct{ st *kubernetesv1.StatusResponse }

func (s statusOf) Status(context.Context, *kubernetesv1.StatusRequest) (*kubernetesv1.StatusResponse, error) {
	return s.st, nil
}

func (statusOf) BGPStatus(context.Context, *kubernetesv1.BGPStatusRequest) (*kubernetesv1.BGPStatusResponse, error) {
	return &kubernetesv1.BGPStatusResponse{Bgp: &nodev1.BGPStatus{Peers: []*nodev1.BGPPeerStatus{{Name: "tor"}}}}, nil
}

// controlPlane is a bootstrapped control plane with 23 pods that do not run, of which its status
// lists two.
var controlPlane = &kubernetesv1.StatusResponse{Kind: "controlplane", State: "bootstrapped", NodeReady: "True", Vip: "holder",
	ControlPlane: "current", ApiServerVersion: "1.37.1", KubeletVersion: "1.37.1", ControlPlanePods: "current",
	PodsNotRunning: []*kubernetesv1.NodePod{
		{Namespace: "apps", Name: "migrate-7c2b", Phase: "Pending"},
		{Namespace: "web", Name: "crash-5d9f", Phase: "Running", Reason: "CrashLoopBackOff"},
	}, PodsNotRunningTotal: 23}

func kubernetesNode() *consoletest.Client {
	c := consoletest.Normal()
	c.InfoResp.Flavor = flavor.Kubernetes
	return c
}

// The tab shows the flavor's status section, the Ready condition and the pods that do not run.
func TestKubernetesTab(t *testing.T) {
	o := consoletest.Options()
	o.Tabs = []console.Tab{kubernetes.New(statusOf{controlPlane})}
	tm := consoletest.Start(t, console.New(kubernetesNode(), o))
	consoletest.WaitFor(t, tm, "5 Kubernetes")
	consoletest.Press(tm, "5")
	consoletest.WaitFor(t, tm, "CrashLoopBackOff")
	consoletest.Snapshot(t, tm)
}

// A Ready condition that is not True shows its reason, and text from the node shows its control
// characters escaped.
func TestKubernetesTabNotReady(t *testing.T) {
	st := &kubernetesv1.StatusResponse{Kind: "worker", State: "joined", NodeReady: "False", NodeReadyReason: "KubeletNotReady",
		NodeReadyMessage: "container runtime network not ready", ApiServerVersion: "1.37.1", KubeletVersion: "1.37.1",
		PodsError: "forbidden\x1b[2J"}
	o := consoletest.Options()
	o.Tabs = []console.Tab{kubernetes.New(statusOf{st})}
	tm := consoletest.Start(t, console.New(kubernetesNode(), o))
	consoletest.WaitFor(t, tm, "5 Kubernetes")
	consoletest.Press(tm, "5")
	consoletest.WaitFor(t, tm, "pods unknown")
	if screen := consoletest.Snapshot(t, tm); !strings.Contains(screen, `forbidden\x1b[2J`) {
		t.Errorf("the error is not escaped:\n%s", screen)
	}
}

// On a control plane, a reboot from the console warns that it skips chalkctl's drain and quorum
// check.
func TestKubernetesWarnsBeforeReboot(t *testing.T) {
	o := consoletest.Options()
	o.Actions = true
	o.Tabs = []console.Tab{kubernetes.New(statusOf{controlPlane})}
	tm := consoletest.Start(t, console.New(kubernetesNode(), o))
	// The tab reads the status after the node's, so the warning holds before it is shown.
	consoletest.WaitFor(t, tm, "5 Kubernetes")
	consoletest.Press(tm, "5")
	consoletest.WaitFor(t, tm, "CrashLoopBackOff")
	consoletest.Press(tm, "a")
	consoletest.Press(tm, "r")
	consoletest.WaitFor(t, tm, "quorum")
	consoletest.Snapshot(t, tm)
}

// A rollback of the image reboots the node, so it warns as a reboot does.
func TestKubernetesWarnsBeforeImageRollback(t *testing.T) {
	o := consoletest.Options()
	o.Actions = true
	o.Tabs = []console.Tab{kubernetes.New(statusOf{controlPlane})}
	tm := consoletest.Start(t, console.New(kubernetesNode(), o))
	consoletest.WaitFor(t, tm, "5 Kubernetes")
	consoletest.Press(tm, "5")
	consoletest.WaitFor(t, tm, "CrashLoopBackOff")
	consoletest.Press(tm, "a")
	consoletest.Press(tm, "i")
	consoletest.WaitFor(t, tm, "quorum")
}

// The tab shows only on images with the Kubernetes flavor.
func TestKubernetesTabNeedsTheFlavor(t *testing.T) {
	if kubernetes.New(statusOf{controlPlane}).Applies(consoletest.Normal().InfoResp) {
		t.Error("the tab applies to an image without the flavor")
	}
}

// The tab reads the status after the node's first read, then every 5 seconds while shown and
// every 30 while hidden, and none while the console is idle.
func TestKubernetesTabReads(t *testing.T) {
	tab := kubernetes.New(statusOf{controlPlane})
	node := console.NodeMsg{Info: console.Source[*nodev1.InfoResponse]{Value: kubernetesNode().InfoResp, At: consoletest.Now}}
	_, cmd := tab.Update(node)
	if cmd == nil {
		t.Fatal("no read after the node's")
	}
	tab.Update(cmd())
	if _, cmd := tab.Update(node); cmd != nil {
		t.Error("a second read after the node's")
	}
	for _, tc := range []struct {
		tick console.TickMsg
		read bool
	}{
		{console.TickMsg{Shown: true, Now: consoletest.Now.Add(4 * time.Second)}, false},
		{console.TickMsg{Shown: false, Now: consoletest.Now.Add(29 * time.Second)}, false},
		{console.TickMsg{Shown: true, Idle: true, Now: consoletest.Now.Add(time.Hour)}, false},
		{console.TickMsg{Shown: true, Now: consoletest.Now.Add(5 * time.Second)}, true},
	} {
		if _, cmd := tab.Update(tc.tick); (cmd != nil) != tc.read {
			t.Errorf("%+v: read %v, want %v", tc.tick, cmd != nil, tc.read)
		}
	}
}

// statusFails is a Kubernetes flavor whose status cannot be read.
type statusFails struct{}

func (statusFails) Status(context.Context, *kubernetesv1.StatusRequest) (*kubernetesv1.StatusResponse, error) {
	return nil, connect.NewError(connect.CodeUnavailable, "the API server does not answer")
}

func (statusFails) BGPStatus(context.Context, *kubernetesv1.BGPStatusRequest) (*kubernetesv1.BGPStatusResponse, error) {
	return nil, connect.NewError(connect.CodeUnavailable, "the speaker does not answer")
}

// The tab reads the speaker's BGP for the Network tab, and passes on an error to read it.
func TestKubernetesNetworkBGP(t *testing.T) {
	bgp, err := kubernetes.New(statusOf{}).NetworkBGP(context.Background())
	if err != nil || len(bgp.GetPeers()) != 1 || bgp.Peers[0].Name != "tor" {
		t.Errorf("NetworkBGP = %v, %v", bgp, err)
	}
	if _, err := kubernetes.New(statusFails{}).NetworkBGP(context.Background()); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("NetworkBGP of a speaker that does not answer: %v", err)
	}
}

// The power warning names etcd's quorum on a control plane and on a node whose status cannot be
// read, which may be one, and only the drain on a worker.
func TestKubernetesPowerWarning(t *testing.T) {
	worker := &kubernetesv1.StatusResponse{Kind: "worker", State: "joined", NodeReady: "True"}
	node := console.NodeMsg{Info: console.Source[*nodev1.InfoResponse]{Value: kubernetesNode().InfoResp, At: consoletest.Now}}
	for _, tc := range []struct {
		name   string
		client kubernetes.StatusClient
		want   string
		quorum bool
	}{
		{"worker", statusOf{worker}, "the console does not.", false},
		{"control plane", statusOf{controlPlane}, "check etcd's quorum", true},
		{"unreadable status", statusFails{}, "The node may be a control plane", true},
	} {
		tab := kubernetes.New(tc.client)
		_, cmd := tab.Update(node)
		tab.Update(cmd())
		if got := tab.PowerWarning(); !strings.Contains(got, tc.want) || strings.Contains(got, "quorum") != tc.quorum {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

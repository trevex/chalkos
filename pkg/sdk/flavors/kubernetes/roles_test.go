package kubernetes_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/trevex/chalkos/pkg/config"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/kubetest"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
)

// docCluster is a cluster whose nodes' documents are given as YAML.
type docCluster map[string]string

func (c docCluster) Name() string  { return "lab" }
func (c docCluster) Partial() bool { return false }

func (c docCluster) NodeNames() []string {
	var names []string
	for n := range c {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func (c docCluster) Documents(node string) ([]config.Document, error) {
	return config.Parse(strings.NewReader(c[node]))
}

// A control plane is declared a coordinator, a worker is not, and a node without a Node document
// has no part.
func TestDeclaredRole(t *testing.T) {
	var _ sdkflavor.Roles = sdkkubernetes.Flavor{}
	c := docCluster{
		"cp1": kubetest.NodeDoc("cp1", "{type: "+k8s.KindControlPlane+"}"),
		"w1":  kubetest.NodeDoc("w1", "{type: "+k8s.KindWorker+"}"),
		"r1":  "",
	}
	for node, want := range map[string]sdkflavor.Role{
		"cp1": {Names: []string{k8s.KindControlPlane}, Coordinator: true},
		"w1":  {Names: []string{k8s.KindWorker}},
		"r1":  {},
	} {
		got, err := sdkkubernetes.Flavor{}.DeclaredRole(c, node)
		if err != nil || got.Coordinator != want.Coordinator || !slices.Equal(got.Names, want.Names) || got.Member || got.Held != "" {
			t.Errorf("%s: %+v, %v; want %+v", node, got, err, want)
		}
	}
}

// The control plane observes itself as a coordinator, a member while it is in its cluster, held
// by a cordon.
func TestObservedRole(t *testing.T) {
	conn := controlPlane(t, nil, nil)
	role, err := sdkkubernetes.Flavor{}.ObservedRole(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	k, err := sdkkubernetes.Status(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if !role.Coordinator || !slices.Equal(role.Names, []string{k8s.KindControlPlane}) || role.Held != "cordoned" || role.Member != sdkkubernetes.InCluster(k) {
		t.Errorf("ObservedRole = %+v for %v", role, k.GetPhase())
	}
}

// NodesOf lists nodes by the type their Node documents give them.
func TestNodesOf(t *testing.T) {
	c := docCluster{
		"cp3": kubetest.NodeDoc("cp3", "{type: "+k8s.KindControlPlane+"}"),
		"cp1": kubetest.NodeDoc("cp1", "{type: "+k8s.KindControlPlane+"}"),
		"w1":  kubetest.NodeDoc("w1", "{type: "+k8s.KindWorker+"}"),
		"n1":  "",
	}
	if got, err := sdkkubernetes.NodesOf(c, k8s.KindControlPlane, "cp3"); err != nil || !slices.Equal(got, []string{"cp1"}) {
		t.Errorf("control planes but cp3 = %q, %v", got, err)
	}
	if got, err := sdkkubernetes.NodesOf(c, "", ""); err != nil || !slices.Equal(got, []string{"n1"}) {
		t.Errorf("nodes without Kubernetes = %q, %v", got, err)
	}
	if kind, err := sdkkubernetes.KindOf(c, "w1"); err != nil || kind != k8s.KindWorker {
		t.Errorf("kind of w1 = %q, %v", kind, err)
	}
}

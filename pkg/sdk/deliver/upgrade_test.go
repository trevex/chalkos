package deliver_test

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// fakeImage is an image an upgrade's Open gives.
type fakeImage struct{ name string }

func (f fakeImage) Name() string                         { return f.name }
func (fakeImage) Header() *nodev1.ImageHeader            { return &nodev1.ImageHeader{} }
func (fakeImage) Source() *nodev1.ImageSource            { return nil }
func (fakeImage) Size() uint64                           { return 0 }
func (fakeImage) Stream() (io.Reader, func(), error)     { return nil, nil, errors.New("not sent") }
func (fakeImage) Facts() []byte                          { return nil }
func (fakeImage) Bundle() (*orchestration.Bundle, error) { return nil, nil }
func (f fakeImage) Origin() string                       { return f.name }
func (fakeImage) Contract() sdk.Contract                 { return sdk.Contract{} }
func (f fakeImage) Label() string                        { return f.name }
func (fakeImage) Close() error                           { return nil }

// upgradeOf is an Upgrade of the cluster lab with the nodes named, each simulated, which opens
// the image directory through open.
func upgradeOf(t *testing.T, open func(ctx context.Context, node, dir string) (deliver.Image, error), nodes ...string) (*deliver.Upgrade, *out) {
	t.Helper()
	var sims []*simnode.Node
	for _, n := range nodes {
		sims = append(sims, &simnode.Node{Name: n})
	}
	sim := simnode.New("lab", nil, nil, sims...)
	o := &out{}
	u := &deliver.Upgrade{Cluster: delivertest.Cluster(t, nodes...), Nodes: sim, Output: o.output(), Open: open}
	u.Engine = &engine.Engine{Nodes: sim, FrontEnd: u}
	return u, o
}

// TestFindGroupsNodesByTheirPoolsImage checks that the nodes of a pool get its image, opened once
// from its directory for the first of them.
func TestFindGroupsNodesByTheirPoolsImage(t *testing.T) {
	var opened []string
	u, o := upgradeOf(t, func(_ context.Context, node, dir string) (deliver.Image, error) {
		opened = append(opened, node+" "+filepath.Base(dir))
		return fakeImage{name: "test-metal"}, nil
	}, "n1", "n2")
	nodes, observed, err := u.Find(t.Context(), nil, []string{"n1", "n2"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(nodes, []string{"n1", "n2"}) || len(observed) != 2 {
		t.Errorf("nodes %q, observed %d", nodes, len(observed))
	}
	if want := []string{"n1 test-metal"}; !slices.Equal(opened, want) {
		t.Errorf("opened %q, want %q", opened, want)
	}
	g := u.Groups()
	if len(g) != 1 || g[0].Name != "test-metal" || g[0].Platform != "metal" || !slices.Equal(g[0].Nodes, []string{"n1", "n2"}) {
		t.Errorf("groups = %+v", g)
	}
	if u.Images()["n2"].Name() != "test-metal" || len(o.said) != 0 {
		t.Errorf("images %v, said %q", u.Images(), o.said)
	}
}

// TestFindRefusesDirectoryImagesWithoutOpen checks that a caller that opens no image directory,
// as a controller, is told to push the image.
func TestFindRefusesDirectoryImagesWithoutOpen(t *testing.T) {
	u, _ := upgradeOf(t, nil, "n1")
	if _, _, err := u.Find(t.Context(), nil, []string{"n1"}); err == nil || !strings.Contains(err.Error(), "push it to a registry") {
		t.Errorf("Find = %v", err)
	}
}

// TestFindRefusesANodeTheClusterLacks names the cluster's nodes before it asks any node.
func TestFindRefusesANodeTheClusterLacks(t *testing.T) {
	u, _ := upgradeOf(t, nil, "n1")
	if _, _, err := u.Find(t.Context(), []string{"n9"}, []string{"n9"}); err == nil || err.Error() != "the cluster lab has no node n9; its nodes are n1" {
		t.Errorf("Find = %v", err)
	}
}

// TestRoleLabel names a client file's role that names none.
func TestRoleLabel(t *testing.T) {
	if deliver.RoleLabel("") != "client file's" || deliver.RoleLabel("operator") != "operator" {
		t.Error("RoleLabel")
	}
}

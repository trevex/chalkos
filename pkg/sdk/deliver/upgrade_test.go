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
	"github.com/chalkos-dev/chalkos/pkg/pki"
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
	o := &out{}
	u := upgradeOn(delivertest.Cluster(t, nodes...), nodes...)
	u.Output, u.Open = o.output(), open
	return u, o
}

// upgradeOn is an Upgrade of the cluster with the nodes named, each simulated, as a controller
// builds one: it opens no image directory and says nothing.
func upgradeOn(cluster *deliver.Cluster, nodes ...string) *deliver.Upgrade {
	var sims []*simnode.Node
	for _, n := range nodes {
		sims = append(sims, &simnode.Node{Name: n})
	}
	sim := simnode.New("lab", nil, nil, sims...)
	u := &deliver.Upgrade{Cluster: cluster, Nodes: sim}
	u.Engine = &engine.Engine{Nodes: sim, FrontEnd: u}
	return u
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

// fakeGiven is an image a caller gives, built for platform.
type fakeGiven struct {
	fakeImage
	platform string
}

func (f fakeGiven) ImageName() string { return f.name }
func (f fakeGiven) Platform() string  { return f.platform }

// TestFindSkipsANodeOfAnotherPlatformThanItsPoolsImage checks that, with an image of Pools and no
// Given, a node of another platform than that image is skipped and named with the image's
// platform.
func TestFindSkipsANodeOfAnotherPlatformThanItsPoolsImage(t *testing.T) {
	u, o := upgradeOf(t, nil, "n1")
	u.Pools = map[string]deliver.Given{"lab": fakeGiven{fakeImage{name: "test-kvm"}, "kvm"}}
	if _, _, err := u.Find(t.Context(), nil, []string{"n1"}); err == nil || err.Error() != "the cluster has no node to upgrade" {
		t.Errorf("Find = %v", err)
	}
	if want := []string{"skipping n1 (metal): the image is built for kvm"}; !slices.Equal(o.said, want) {
		t.Errorf("said %q, want %q", o.said, want)
	}
}

// TestFindTwiceStartsOver checks that a second Find chooses the nodes afresh rather than adding
// to the groups of the first, and closes the images the first opened.
func TestFindTwiceStartsOver(t *testing.T) {
	var opened, closed int
	u, _ := upgradeOf(t, func(context.Context, string, string) (deliver.Image, error) {
		opened++
		return closingImage{fakeImage{name: "test-metal"}, &closed}, nil
	}, "n1", "n2")
	for range 2 {
		if _, _, err := u.Find(t.Context(), nil, []string{"n1", "n2"}); err != nil {
			t.Fatal(err)
		}
	}
	g := u.Groups()
	if len(g) != 1 || !slices.Equal(g[0].Nodes, []string{"n1", "n2"}) || len(u.Images()) != 2 {
		t.Errorf("groups %+v, images %v", g, u.Images())
	}
	if opened != 2 || closed != 1 {
		t.Errorf("opened %d, closed %d; want 2, 1", opened, closed)
	}
}

// closingImage counts its Close calls.
type closingImage struct {
	fakeImage
	closed *int
}

func (c closingImage) Close() error { *c.closed++; return nil }

// TestUpgradeFromRegistry runs the front end of an upgrade as a controller does: the pool's
// image is in a registry, nothing opens image directories, and nothing hears what it says. The
// image is the pool's, given as an image of Pools, or given in place of the pool's.
func TestUpgradeFromRegistry(t *testing.T) {
	path, ref := registryLab(t, "n1", "n2")
	nodes := []string{"n1", "n2"}
	for _, tc := range []struct {
		name  string
		named []string
		give  func(u *deliver.Upgrade, img *deliver.RegistryImage)
	}{
		{name: "pool", give: func(*deliver.Upgrade, *deliver.RegistryImage) {}},
		{name: "pools", give: func(u *deliver.Upgrade, img *deliver.RegistryImage) {
			u.Pools = map[string]deliver.Given{"lab": img}
		}},
		// A node runs no image of the given name, so the nodes are named.
		{name: "given", named: nodes, give: func(u *deliver.Upgrade, img *deliver.RegistryImage) { u.Given = img }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set, fc := delivertest.Load(t, path)
			cluster := deliver.NewCluster(set, fc, nil, nil)
			u := upgradeOn(cluster, nodes...)
			u.Role = pki.RoleAdmin
			// The lab's config adds an encrypted volume, whose fallback secret the run gets.
			var asked []string
			u.Fallback = func(_ context.Context, node, _ string) (string, error) {
				asked = append(asked, node)
				return "secret", nil
			}
			tc.give(u, openRegistryImage(t, cluster, "n1"))
			got, observed, err := u.Find(t.Context(), tc.named, nodes)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, nodes) || len(observed) != 2 {
				t.Errorf("nodes %q, observed %d", got, len(observed))
			}
			g := u.Groups()
			if len(g) != 1 || g[0].Name != "test-metal" || g[0].Platform != "metal" || !slices.Equal(g[0].Nodes, nodes) {
				t.Fatalf("groups = %+v", g)
			}
			if o := g[0].Image.Origin(); !strings.HasPrefix(o, strings.TrimSuffix(ref, ":v1")+"@") {
				t.Errorf("origin %q, want the reference %s by digest", o, ref)
			}
			images := map[string]engine.Image{}
			for n, img := range u.Images() {
				images[n] = img
			}
			req := engine.Request{Kind: engine.KindUpgrade, All: nodes, Named: tc.named, Nodes: got, Observed: observed, Images: images, MaxUnavailable: 1}
			if _, err := u.Engine.Plan(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			if err := u.ChooseConfig(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			for _, n := range nodes {
				if u.Engine.Delivery(n) == nil {
					t.Errorf("%s: no config to deliver", n)
				}
			}
			if err := u.CheckChanges(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := u.Fallbacks(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(asked, nodes) {
				t.Errorf("fallback secrets asked for %q, want %q", asked, nodes)
			}
			u.Close()
		})
	}
}

// TestRoleLabel names a client file's role that names none.
func TestRoleLabel(t *testing.T) {
	if deliver.RoleLabel("") != "client file's" || deliver.RoleLabel("operator") != "operator" {
		t.Error("RoleLabel")
	}
}

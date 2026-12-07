package deliver_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver/delivertest"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
)

// TestImageContractIsReadOnce checks that each node's image contract is read once, and Read
// hears each read.
func TestImageContractIsReadOnce(t *testing.T) {
	set, fc := delivertest.Load(t, delivertest.Lab(t, "n1", "n2"))
	c := deliver.NewCluster(set, fc, nil, nil)
	var read []string
	c.Read = func(src fleet.ImageSource, _ sdk.Contract) { read = append(read, filepath.Base(src.Directory)) }
	for _, name := range []string{"n1", "n2", "n1"} {
		ct, err := c.ImageContract(name)
		if err != nil || ct.Platform != "metal" {
			t.Fatalf("ImageContract(%s) = %+v, %v", name, ct, err)
		}
	}
	if want := []string{"test-metal", "test-metal"}; !slices.Equal(read, want) {
		t.Errorf("read = %q, want %q", read, want)
	}
}

// TestSamePlatformRefusesAnotherPlatform checks the refusal of a node that runs an image of
// another platform than its pool's.
func TestSamePlatformRefusesAnotherPlatform(t *testing.T) {
	c := delivertest.Cluster(t, "n1")
	if err := c.SamePlatform("n1", "metal"); err != nil {
		t.Fatal(err)
	}
	want := "n1 runs an image built for rpi, but its image test-metal is built for metal; changing a node's platform is a reinstall"
	if err := c.SamePlatform("n1", "rpi"); err == nil || err.Error() != want {
		t.Errorf("SamePlatform = %v, want %q", err, want)
	}
}

// TestDeliveryRefusesInvalidConfig checks that a config its image refuses is a refusal that
// names the node.
func TestDeliveryRefusesInvalidConfig(t *testing.T) {
	path := delivertest.Lab(t, "n1")
	delivertest.WriteFile(t, filepath.Join(filepath.Dir(path), "nodes", "n1.yaml"), delivertest.SystemDisk+"---\napiVersion: networkd.chalkos.dev/v1alpha1\nkind: Network\nmetadata: {name: 10-uplink}\nspec: {network: {gatway: 10.0.0.1}}\n")
	set, fc := delivertest.Load(t, path)
	c := deliver.NewCluster(set, fc, nil, nil)
	ct, err := c.ImageContract("n1")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.Delivery(t.Context(), "n1", ct)
	e, ok := errors.AsType[*flavor.NodeError](err)
	if !ok || e.Node != "n1" || !e.Refused || !strings.HasPrefix(err.Error(), "the config of n1: ") {
		t.Errorf("Delivery = %v, want a refusal of n1's config", err)
	}
}

// TestDesiredConfigResolvesSources checks that a node's desired config takes its Secrets' values
// from the cluster's Resolver, and that without one it is refused.
func TestDesiredConfigResolvesSources(t *testing.T) {
	path := delivertest.Lab(t, "n1")
	delivertest.WriteFile(t, filepath.Join(filepath.Dir(path), "nodes", "n1.yaml"), delivertest.SystemDisk+"---\n"+delivertest.Network("10.0.0.11")+"---\napiVersion: chalkos.dev/v1alpha1\nkind: Secret\nmetadata: {name: bgp}\nspec: {sources: {password: 'k8s://ns/s#p'}}\n")
	set, fc := delivertest.Load(t, path)
	if _, err := deliver.NewCluster(set, fc, nil, nil).DesiredConfig("n1"); !errors.Is(err, secretsource.ErrNoResolver) {
		t.Errorf("DesiredConfig without a resolver = %v", err)
	}
	nc, err := deliver.NewCluster(set, fc, nil, staticResolver{"k8s://ns/s#p": "s3cret"}).DesiredConfig("n1")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(nc.Documents, func(d config.Document) bool { return d.IsSecret() })
	if i < 0 {
		t.Fatalf("no Secret in %v", nc.Documents)
	}
	data := nc.Documents[i].Object["spec"].(map[string]any)["data"].(map[string]any)
	if data["password"] != "s3cret" {
		t.Errorf("data = %v", data)
	}
}

// staticResolver reads values from a map and takes no placeholders.
type staticResolver map[string]string

func (r staticResolver) Value(uri, _ string) (string, error) { return r[uri], nil }
func (staticResolver) Placeholder(string) bool               { return false }

// TestPartialCluster checks the cluster without fleet documents: nameless, without nodes, and
// with every node a command names.
func TestPartialCluster(t *testing.T) {
	c := deliver.NewCluster(nil, nil, nil, nil)
	docs, err := c.Documents("n1")
	if !c.Partial() || c.Name() != "" || c.NodeNames() != nil || docs != nil || err != nil || c.Node("n1") != nil {
		t.Errorf("partial cluster = %q %v %v %v", c.Name(), c.NodeNames(), docs, err)
	}
}

// TestNodeRefusesANodeTheClusterLacks names the cluster's nodes.
func TestNodeRefusesANodeTheClusterLacks(t *testing.T) {
	c := delivertest.Cluster(t, "n1", "n2")
	if err := c.Node("n9"); err == nil || err.Error() != "the cluster lab has no node n9; its nodes are n1, n2" {
		t.Errorf("Node = %v", err)
	}
}

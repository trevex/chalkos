package chalkctl

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/fencefile"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// node state writes a container node's installed state from the cluster files and the secrets
// file, without the node, and names what it wrote. The node starts with the cluster's last fence.
func TestNodeState(t *testing.T) {
	ta := newTestApp(t)
	// A container node's SystemDisk encrypts nothing: it names a disk the container has none of.
	writeFleet(t, ta.dir, "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {disk: {path: /dev/null}, encryption: {mode: none, fallback: none}}\n", n1Network)
	writeImageDir(t, filepath.Join(ta.dir, "images", "test-metal"), "test-metal", "container", testRootHash, false)
	saveRecord(t, ta, &engine.Record{APIVersion: engine.APIVersion, Cluster: "lab", Fence: engine.RecordFence{Cluster: "lab", Generation: 7}})
	out := filepath.Join(ta.dir, "state", "n1")
	if err := ta.run(context.Background(), []string{"node", "state", "n1", "--file", ta.fleetFile, "--out", out}); err != nil {
		t.Fatal(err)
	}
	if want := "n1: wrote an installed state for image test-metal (container, root hash abababababab), config "; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout = %q, want %q", ta.stdout, want)
	}
	if installed, err := installstate.Installed(out); err != nil || !installed {
		t.Errorf("Installed = %v, %v", installed, err)
	}
	if fence, err := fencefile.Read(out); err != nil || fence == nil || fence.Token() != "lab/7" || fence.Executor != ta.app.executor {
		t.Errorf("STATE's fence is %+v, %v", fence, err)
	}
}

// node state writes no state for a node whose image an install reaches.
func TestNodeStateRefusesOtherPlatforms(t *testing.T) {
	ta := newTestApp(t)
	err := ta.run(context.Background(), []string{"node", "state", "n1", "--file", ta.fleetFile, "--out", filepath.Join(ta.dir, "state")})
	if err == nil || !strings.Contains(err.Error(), "built for metal: node state writes the state of container nodes alone") {
		t.Errorf("node state = %v", err)
	}
}

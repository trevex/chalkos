package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
)

// config apply --dry-run prints the diff and the node's plan of the delivery, and the node
// changes nothing: it restarts no unit and keeps its config.
func TestApplyConfigDryRun(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	ta.writeNode(t, n1SystemDisk, n1Network, n1TimeSync)
	if err := ta.run(context.Background(), ta.args([]string{"config", "apply", "--dry-run", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	want := "n1: config 4 added, 0 removed, 0 changed\n" +
		"+ Endpoint \"api\"\n+ Network \"10-uplink\"\n+ SystemDisk \"system\"\n+ TimeSync \"default\"\n" +
		"n1: config none → " + ta.configVersion(t) + "\n" +
		"  outputs:  none\n" +
		"  effects:  chrony-dhcp: restart chalkos-chrony-dhcp.service (rule)\n" +
		"  storage:  none\n"
	if ta.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", ta.stdout, want)
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "systemctl restart") || strings.HasPrefix(c, "systemctl show") {
			t.Errorf("node ran %s", c)
		}
	}
	if v, err := slot.Version(slotOf(t, s)); err != nil || v != "" {
		t.Errorf("config version on the node = %q, %v; want none", v, err)
	}
}

// --dry-run checks the nodes named one after the other: a node it cannot check does not stop the
// others, and the command fails naming it apart from the nodes whose config is refused.
func TestApplyConfigDryRunOfSeveralNodes(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	writeFile(t, ta.fleetFile, strings.Replace(testFleetYAML, "10.0.0.11", addr, 1))
	err := ta.run(context.Background(), []string{"config", "apply", "--dry-run", "n9", "n1", "--file", ta.fleetFile})
	if err == nil || err.Error() != "the dry run failed on 1 node: n9" {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(ta.stderr.String(), "chalkctl: n9: ") || !strings.Contains(ta.stdout.String(), "n1: config none → "+ta.configVersion(t)) {
		t.Errorf("stdout = %q, stderr = %q", ta.stdout, ta.stderr)
	}
}

// --dry-run without a node checks every node a delivery without one takes: each unlocked node of
// the cluster, one after the other.
func TestApplyConfigDryRunOfEveryNode(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	fleet := strings.Replace(testFleetYAML, "10.0.0.11", addr, 1) +
		"    n8: {address: 127.0.0.1, files: [nodes/n1.yaml], locked: true}\n" +
		"    n9: {address: 127.0.0.1, files: [nodes/n1.yaml]}\n"
	writeFile(t, ta.fleetFile, fleet)
	err := ta.run(context.Background(), []string{"config", "apply", "--dry-run", "--file", ta.fleetFile})
	if err == nil || err.Error() != "the dry run failed on 1 node: n9" {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(ta.stdout.String(), "n1: config none → "+ta.configVersion(t)) {
		t.Errorf("stdout = %q", ta.stdout)
	}
	if !strings.Contains(ta.stderr.String(), "n8 is locked by MachinePool lab") || !strings.Contains(ta.stderr.String(), "chalkctl: n9: ") {
		t.Errorf("stderr = %q", ta.stderr)
	}
}

// A config the node refuses on a dry run is refused, and a dry run of it named alone exits with the
// node's refusal; one of several nodes, or of a dry run without a node, is counted apart from a
// node the dry run failed on. A
// config chalkctl refuses itself, against the image's schemas, is counted as refused too.
func TestApplyConfigDryRunRefused(t *testing.T) {
	ta := newTestApp(t)
	s, r := installedNode(t, ta, []byte(`{}`))
	// The node recorded VAR as xfs, so the cluster files' ext4 takes a reinstall, which the node
	// refuses.
	recordVarFormat(t, ta, s, "xfs")
	addr := ta.startNode(t, s)
	writeFile(t, ta.fleetFile, strings.Replace(testFleetYAML, "10.0.0.11", addr, 1))

	err := ta.run(context.Background(), []string{"config", "apply", "--dry-run", "n1", "--file", ta.fleetFile})
	if err == nil || !strings.Contains(err.Error(), "only a reinstall of n1 carries it out") || strings.Contains(err.Error(), "is refused: n1") {
		t.Errorf("err = %v, want the node's refusal", err)
	}
	// Without a node, the dry run counts the nodes it checked, though n1 is the only one.
	err = ta.run(context.Background(), []string{"config", "apply", "--dry-run", "--file", ta.fleetFile})
	if err == nil || err.Error() != "the config of 1 node is refused: n1" {
		t.Errorf("err = %v, want the count", err)
	}
	err = ta.run(context.Background(), []string{"config", "apply", "--dry-run", "n1", "n9", "--file", ta.fleetFile})
	if err == nil || err.Error() != "the config of 1 node is refused: n1; the dry run failed on 1 node: n9" {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(ta.stderr.String(), "chalkctl: n1: ") || strings.Contains(ta.stderr.String(), "n1: n1") {
		t.Errorf("stderr = %q", ta.stderr)
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "systemctl restart") || strings.HasPrefix(c, "mkfs") {
			t.Errorf("node ran %s", c)
		}
	}

	// A SystemDisk without a disk fails the image's schema before the node is asked.
	ta.stderr.Reset()
	writeFile(t, filepath.Join(filepath.Dir(ta.fleetFile), "nodes", "n1.yaml"), "apiVersion: storage.chalkos.dev/v1alpha1\nkind: SystemDisk\nmetadata: {name: system}\nspec: {}\n---\n"+n1Network)
	err = ta.run(context.Background(), []string{"config", "apply", "--dry-run", "n1", "n9", "--file", ta.fleetFile})
	if err == nil || err.Error() != "the config of 1 node is refused: n1; the dry run failed on 1 node: n9" {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(ta.stderr.String(), "chalkctl: the config of n1: ") {
		t.Errorf("stderr = %q", ta.stderr)
	}
}

// A dry run refuses a node whose certificate its cutoff revokes as a delivery does, before the
// node gets the config: named alone it fails with the refusal, without a node it counts it.
func TestApplyConfigDryRunRevoked(t *testing.T) {
	ta := newTestApp(t)
	s, _ := installedNode(t, ta, []byte(`{}`))
	addr := ta.startNode(t, s)
	writeFile(t, ta.fleetFile, strings.Replace(testFleetYAML, "10.0.0.11", addr, 1))
	ta.changeSecrets(t, func(s *clustersecrets.Secrets) error {
		_, err := s.Revoke("n1", "", time.Now().Add(time.Hour))
		return err
	})
	err := ta.run(context.Background(), []string{"config", "apply", "--dry-run", "n1", "--file", ta.fleetFile})
	if err == nil || !strings.Contains(err.Error(), "n1 is revoked: its certificate was issued ") {
		t.Errorf("err = %v, want the revocation", err)
	}
	err = ta.run(context.Background(), []string{"config", "apply", "--dry-run", "--file", ta.fleetFile})
	if err == nil || err.Error() != "the dry run failed on 1 node: n1" || !strings.Contains(ta.stderr.String(), "n1 is revoked: ") {
		t.Errorf("err = %v, stderr = %q", err, ta.stderr)
	}
	// The config's diff is said before the request goes out: no diff, no request.
	if ta.stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", ta.stdout)
	}
}

// Several nodes take a delivery and a dry run alone, each with its address as NODE=ADDR, and
// --dry-run goes without what applies or tries config.
func TestApplyConfigDryRunUsage(t *testing.T) {
	ta := newTestApp(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"n1", "n2", "--staged"}, "--staged and --diff take one node"},
		{[]string{"n1", "n2", "--try", "1m", "--no-confirm"}, "--no-confirm leaves one node's trial open; with several nodes, --until deliver does"},
		{[]string{"n1", "--until", "deliver", "--dry-run"}, "--until deliver delivers the config on trial"},
		{[]string{"n1", "--dry-run", "--diff"}, "[diff dry-run] were all set"},
		{[]string{"n1", "--dry-run", "--try", "1m"}, "[dry-run try] were all set"},
		{[]string{"n1", "--dry-run", "--no-confirm"}, "--no-confirm goes with --try"},
		{[]string{"n1", "--dry-run", "--materials"}, "[dry-run materials] were all set"},
		{[]string{"n1", "n2", "--dry-run", "--address", "127.0.0.1:1"}, "with several nodes, give each node's address as NODE=ADDR"},
	} {
		err := ta.run(context.Background(), append(append([]string{"config", "apply"}, tc.args...), "--file", ta.fleetFile))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("config apply %v: %v, want %q", tc.args, err, tc.want)
		}
	}
}

// --no-confirm without a node is refused when the run selects several nodes of the cluster,
// before its run opens; of documents of two clusters, without --cluster, the command is refused.
func TestApplyConfigNoConfirmOfSeveralNodes(t *testing.T) {
	ta := newTestApp(t)
	docs := testFleetYAML + otherCluster(t, testFleetYAML, "edge", "") +
		"---\napiVersion: fleet.chalkos.dev/v1alpha1\nkind: MachinePool\nmetadata: {name: edge}\nspec:\n  clusterRef: {name: edge}\n  imageName: test-metal\n  machines:\n" +
		"    router: {address: 127.0.0.1:1, files: [nodes/n1.yaml]}\n    router2: {address: 127.0.0.1:1, files: [nodes/n1.yaml]}\n"
	writeFile(t, ta.fleetFile, docs)
	for _, tc := range []struct {
		cluster []string
		want    string
	}{
		{nil, "the documents hold the clusters edge and lab; name one with --cluster"},
		{[]string{"--cluster", "edge"}, "--no-confirm leaves one node's trial open; with several nodes, --until deliver does"},
	} {
		err := ta.run(context.Background(), append([]string{"config", "apply", "--try", "1m", "--no-confirm", "--file", ta.fleetFile}, tc.cluster...))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("config apply %v: %v, want %q", tc.cluster, err, tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(ta.dir, "runs")); err == nil {
		t.Error("a run opened before the refusal")
	}
	// The cluster of one node leaves one trial open.
	err := ta.run(context.Background(), []string{"config", "apply", "--try", "1m", "--no-confirm", "--file", ta.fleetFile, "--cluster", "lab"})
	if err != nil && strings.Contains(err.Error(), "--no-confirm") {
		t.Errorf("config apply --cluster lab: %v", err)
	}
}

// A refusal of a node's config is one, also wrapped further or within another error about the
// node, and no other error about the node is.
func TestRefusesConfig(t *testing.T) {
	refusal := &flavor.NodeError{Node: "r1", Err: errors.New("the config of r1: x"), Named: true, Refused: true}
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{refusal, true},
		{fmt.Errorf("wrapped: %w", refusal), true},
		{&flavor.NodeError{Node: "r1", Err: refusal}, true},
		{flavor.Named("r1", errors.New("dial tcp: no route")), false},
		{errors.New("r1 is not in the cluster files"), false},
	} {
		if got := refusesConfig(tc.err); got != tc.want {
			t.Errorf("refusesConfig(%q) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

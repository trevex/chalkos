package chalkctl

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// bootstrapPhase is a chalktest descriptor that bootstraps the cluster on the first coordinator
// and has the coordinators join one at a time, then the other nodes.
const bootstrapPhase = `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest",
	"facts": {"hook": "facts"},
	"roles": {"coordinator": "node.name.startsWith('cp')"},
	"bootstrap": {"select": "role.coordinator", "actions": [{"hook": "bootstrap", "on": "target"}],
		"clusterId": "string(steps.bootstrap.facts.id)", "clusterIdOf": "node.status.chalktest.id"},
	"join": {"order": [{"select": "role.coordinator", "maxParallel": 1}, {"select": "!role.coordinator"}],
		"joined": "node.status.chalktest.joined", "timeout": "1ns"%s}}`

type chalktestFacts struct {
	ID     string `json:"id"`
	Joined bool   `json:"joined"`
}

// bootstrapLab is a rotation lab whose images carry bootstrapPhase, with extra join fields, and
// whose nodes answer facts of the cluster c1, joined.
func bootstrapLab(t *testing.T, join string) *rotationLab {
	t.Helper()
	l := newRotationLab(t)
	table := simnode.Table(t, secretstest.Flavor,
		hook.Read("facts", func(context.Context, hook.Call, hook.None) hook.Result[chalktestFacts] {
			return hook.OK(chalktestFacts{}, "")
		}),
		hook.Write("bootstrap", func(context.Context, hook.Call, hook.None) hook.Result[chalktestFacts] {
			return hook.OK(chalktestFacts{}, "")
		}, hook.Reasons("BOOTSTRAPPED")))
	for _, image := range []string{"cp-metal", "w-metal", "n-metal"} {
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "orchestration.json"), strings.Replace(bootstrapPhase, "%s", join, 1))
		writeFile(t, filepath.Join(l.ta.dir, "images", image, "hooks.json"), string(table))
	}
	l.Flavor, l.Writes = secretstest.Flavor, map[string]bool{"bootstrap": true}
	for _, n := range l.Nodes {
		n.HookFacts = map[string]map[string]any{"facts": {"id": "c1", "joined": true}, "bootstrap": {"id": "c1"}}
	}
	return l
}

// config apply of an uninitialized cluster bootstraps it on the first coordinator, which gets its
// materials first, records the cluster's ID, and has the nodes without materials join wave by
// wave; on an initialized cluster it checks the ID the nodes report.
func TestConfigApplyBootstrapsAndJoins(t *testing.T) {
	l := bootstrapLab(t, "")
	// The delivery of config after the bring-up is the engine's, which the lab's nodes do not
	// serve: the test looks at what came before it.
	_ = l.run("config", "apply")
	out := l.ta.stdout.String()
	for _, want := range []string{"bootstrap lab on cp1\n  materials cp1\n  bootstrap on cp1: OK", "store     lab initialized, cluster ID c1",
		"  materials cp2\njoin cp2: joined\n", "join n1: joined\n", "join w1: joined\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "join cp1") {
		t.Errorf("cp1, which bootstrapped, joined too:\n%s", out)
	}
	if i := l.secrets().InitializedOf("lab"); i == nil || i.ID != "c1" {
		t.Fatalf("initialized %+v", i)
	}
	for name, n := range l.Nodes {
		if n.Materials == nil {
			t.Errorf("%s holds no materials", name)
		}
	}
	// Initialized, and the nodes report c1: nothing bootstraps or joins again.
	l.ta.stdout.Reset()
	_ = l.run("config", "apply")
	if out := l.ta.stdout.String(); strings.Contains(out, "bootstrap") || strings.Contains(out, "join ") {
		t.Errorf("a second apply:\n%s", out)
	}
	// A cluster created again behind the secrets file's back stops the apply.
	for _, n := range l.Nodes {
		n.HookFacts["facts"] = map[string]any{"id": "c2", "joined": true}
	}
	if err := l.run("config", "apply"); err == nil || !strings.Contains(err.Error(), "reports the cluster ID c2, but the secrets file records c1") {
		t.Errorf("another cluster ID: %v", err)
	}
}

// A node that does not join within join.timeout stops the apply; an endpoint join.endpoints names
// that no Endpoint document is stops it before any node joins.
func TestConfigApplyJoinFails(t *testing.T) {
	l := bootstrapLab(t, "")
	l.Nodes["cp2"].HookFacts["facts"] = map[string]any{"id": "c1", "joined": false}
	if err := l.run("config", "apply"); err == nil || !strings.Contains(err.Error(), `cp2 did not join within 1ns: joined "node.status.chalktest.joined" does not hold`) {
		t.Errorf("a node that does not join: %v", err)
	}
	l = bootstrapLab(t, `, "endpoints": "['nope']"`)
	if err := l.run("config", "apply"); err == nil || !strings.Contains(err.Error(), "join.endpoints names nope, which no Endpoint document of cluster lab is") {
		t.Errorf("an unknown endpoint: %v", err)
	}
	if l.Nodes["cp2"].Materials != nil {
		t.Error("cp2 got its materials before the endpoints answered")
	}
}

// Without a flavor chalkctl knows that declares roles, as for a flavor out of tree, the bring-up
// cuts each node's materials by the roles of its image's descriptor: a coordinator gets the
// cluster's CA with its key, the others its certificate alone.
func TestConfigApplyCutsByTheDescriptorsRoles(t *testing.T) {
	l := bootstrapLab(t, "")
	l.ta.setFlavors(nil)
	_ = l.run("config", "apply")
	for name, coordinator := range map[string]bool{"cp1": true, "cp2": true, "w1": false, "n1": false} {
		ms := l.Nodes[name].Materials
		if ms == nil {
			t.Fatalf("%s holds no materials:\n%s", name, l.ta.stdout.String())
		}
		var ca *nodev1.Material
		for _, m := range ms.GetMaterials() {
			if m.Name == "ca" {
				ca = m
			}
		}
		if ca == nil {
			t.Fatalf("%s holds no ca", name)
		}
		if withKey := strings.Contains(string(ca.Current), "PRIVATE KEY"); withKey != coordinator {
			t.Errorf("%s holds the ca with its key %v, want %v", name, withKey, coordinator)
		}
	}
}

// A node installed just before may still be booting into its installed system: the bring-up
// waits for it to answer, rather than stop at its first connection that is closed.
func TestConfigApplyWaitsForANodeThatDoesNotAnswerYet(t *testing.T) {
	l := bootstrapLab(t, "")
	// The wait for a node to answer is bounded by the join's timeout, which the lab's descriptor
	// gives a minute here.
	for _, image := range []string{"cp-metal", "w-metal", "n-metal"} {
		path := filepath.Join(l.ta.dir, "images", image, "orchestration.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, strings.Replace(string(data), `"timeout": "1ns"`, `"timeout": "1m"`, 1))
	}
	l.Addrs["w1"] = closedFirst(t, l.Addrs["w1"], 3)
	if err := l.run("config", "apply"); err != nil && !strings.Contains(l.ta.stdout.String(), "join w1: joined") {
		t.Fatalf("%v\nstdout:\n%s\nstderr:\n%s", err, l.ta.stdout.String(), l.ta.stderr.String())
	}
	out := l.ta.stdout.String()
	if !strings.Contains(out, "join w1: joined") || !strings.Contains(out, "  w1 does not answer yet: ") {
		t.Errorf("output:\n%s", out)
	}
}

// closedFirst is the address of a proxy to addr that closes its first n connections at once, as a
// node does while it boots, and passes the others on.
func closedFirst(t *testing.T, addr string, n int) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for i := 0; ; i++ {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if i < n {
				c.(*net.TCPConn).SetLinger(0)
				c.Close()
				continue
			}
			go func() {
				defer c.Close()
				up, err := net.Dial("tcp", addr)
				if err != nil {
					return
				}
				defer up.Close()
				go io.Copy(up, c)
				io.Copy(c, up)
			}()
		}
	}()
	return ln.Addr().String()
}

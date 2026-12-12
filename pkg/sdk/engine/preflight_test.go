package engine

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/testwait"
)

// Each refusal of preflight names what it refuses, before anything is sent.
func TestPreflightRefusals(t *testing.T) {
	flags := `"flags": {"maxLag": {"type": "int", "default": 5, "help": "lag"}, "deleteEmptyDir": {"type": "bool", "default": false, "help": "pods"}}`
	for _, tc := range []struct {
		name, fields string
		set          Options
		want         string
	}{
		{"unknown flag", flags, Options{"acmedb": {"maxLg": "3"}}, "--set acmedb.maxLg: the acmedb flavor has no flag maxLg (it has: deleteEmptyDir, maxLag)"},
		{"bad value", flags, Options{"acmedb": {"maxLag": "much"}}, `--set acmedb.maxLag: "much" is no int`},
		{"flavor not run", flags, Options{"router": {"x": "1"}}, "--set router.x: no node of the run carries the router flavor"},
		{
			"consistency", `"consistency": [{"name": "one-leader", "rule": "cluster.nodes.filter(n, n.role.leader).size() == 2", "message": "'there are ' + string(cluster.nodes.filter(n, n.role.leader).size()) + ' leaders'"}]`,
			nil, "consistency one-leader: there are 1 leaders",
		},
		{
			"constraint", `"constraints": [{"name": "same-version", "rule": "cluster.nodes.all(n, n.after.image == cluster.nodes[0].after.image)", "message": "'the nodes would run different images'"}]`,
			nil, "constraint same-version: the nodes would run different images",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				d := acmeDescriptor(t, tc.fields)
				c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
				req := acmeUpgrade(c, acmeImage(t, d), "db-1")
				req.Set = tc.set
				if tc.name == "constraint" {
					// db-1's image carries other facts than the others run.
					req.Images["db-1"] = factsImage{acmeImage(t, d), map[string]any{"version": "2"}}
				}
				_, err := e.Plan(t.Context(), req)
				if err == nil || err.Error() != tc.want {
					t.Errorf("err = %v, want %s", err, tc.want)
				}
			})
		})
	}
}

// A consistency rule over specs equal on every node lets the run go ahead.
func TestPreflightConsistencyHolds(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"consistency": [{"name": "same-db", "rule": "cluster.nodes.all(n, n.desired.config.documents.filter(d, d.kind == 'Database') == cluster.nodes[0].desired.config.documents.filter(d, d.kind == 'Database'))", "message": "'the nodes describe the database differently'"}]`)
		nodes := acmeNodes(3, "")
		for _, n := range nodes {
			n.Config = "apiVersion: acme.dev/v1\nkind: Database\nname: main\nspec:\n  size: 3\n"
		}
		c, e, _ := acmeLab(t, d, nodes...)
		if _, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d), "db-1")); err != nil {
			t.Fatal(err)
		}
		nodes[2].Desired = "apiVersion: acme.dev/v1\nkind: Database\nname: main\nspec:\n  size: 5\n"
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial = c, c.Dial
		if _, err := e2.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d), "db-1")); err == nil || err.Error() != "consistency same-db: the nodes describe the database differently" {
			t.Errorf("err = %v", err)
		}
	})
}

// A disruptive gate whose condition holds refuses the run, naming its reason, unless the run
// allows disruption: then its reason is said and the gate passes without its hook.
func TestDisruptiveGate(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "quorum", "on": {"anyOf": "role.voter && node.name != target.name"}, "args": {"excluding": "target.name"},
			"disruptive": {"when": "cluster.nodes.filter(n, n.role.voter).size() < 3", "reason": "'the database loses its quorum while ' + target.name + ' reboots'"}}]}}`)
		c, e, _ := acmeLab(t, d, acmeNodes(2, "")...)
		_, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d), "db-1"))
		if _, ok := errors.AsType[*DisruptionError](err); !ok || err.Error() != "the database loses its quorum while db-1 reboots" {
			t.Fatalf("err = %v, want a DisruptionError naming the quorum", err)
		}
		_, e2, out := acmeLab(t, d)
		e2.Nodes, e2.Dial = c, c.Dial
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.AllowDisruption = true
		rec, err := runAll(t, e2, req)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := callsOf(c, "quorum"); len(got) != 0 {
			t.Errorf("the disruptive gate's hook was called: %q", got)
		}
		if !out.has(`db-1: beforeReboot gate quorum: disruptive, allowed: "the database loses its quorum while db-1 reboots"`) || !rec.Inputs.AllowDisruption {
			t.Errorf("record inputs %+v, lines:\n%s", rec.Inputs, out)
		}
	})
}

// A resume checks no disruptive gate of a node the resumed run finished, which it holds no more.
func TestDisruptiveGateOfAFinishedNode(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "quorum", "on": {"anyOf": "role.voter && node.name != target.name"}, "args": {"excluding": "target.name"},
			"disruptive": {"when": "target.name == 'db-1'", "reason": "'db-1 is special'"}}]}}`)
		c, e, _ := acmeLab(t, d, acmeNodes(3, "")...)
		req := acmeUpgrade(c, acmeImage(t, d), "db-1", "db-2")
		req.Resume = &Record{ID: "lab-1", Plan: []Stage{{Nodes: map[string]*NodeRecord{"db-1": {State: Done}, "db-2": {State: Pending}}}}}
		if _, err := e.Plan(t.Context(), req); err != nil {
			t.Errorf("the resume was refused for the finished db-1: %v", err)
		}
	})
}

// factsImage is an image with flavor facts of its own.
type factsImage struct {
	Image
	facts map[string]any
}

func (i factsImage) Facts() []byte {
	data, err := json.Marshal(i.facts)
	if err != nil {
		panic(err)
	}
	return data
}

// A disruptive gate whose condition holds refuses the run also when its reason is empty.
func TestDisruptiveGateWithoutReason(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeReboot": {"gates": [{"hook": "gate", "on": "target", "disruptive": {"when": "true", "reason": "''"}}]}}`)
		c, e, _ := acmeLab(t, d, acmeNodes(2, "")...)
		if _, err := e.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, d), "db-1")); !isDisruption(err) {
			t.Errorf("err = %v", err)
		}
	})
}

// A delivery checks the disruptive beforeDelivery gates of every node it gives its config before
// it gives any.
func TestDisruptiveDeliveryGateOfEveryNode(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"phases": {"beforeDelivery": {"gates": [{"hook": "gate", "on": "target", "disruptive": {"when": "target.name == 'db-2'", "reason": "target.name + ' restarts the database'"}}]}}`)
		c, e, _ := acmeLab(t, d, acmeNodes(2, "")...)
		names := c.Cluster().NodeNames()
		if _, err := e.Plan(t.Context(), Request{Kind: KindDeliver, Nodes: names, Named: names, All: names}); !isDisruption(err) || err.Error() != "db-2 restarts the database" {
			t.Errorf("err = %v", err)
		}
	})
}

// Constraints check the image and the config each node runs once the run ends: a run that stops
// before the reboot leaves the image a node runs, and a reboot delivers no config.
func TestConstraintsCheckWhatTheRunInstalls(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"constraints": [
			{"name": "same-image", "rule": "cluster.nodes.all(n, n.after.image == cluster.nodes[0].after.image)", "message": "'the nodes would run different images'"},
			{"name": "same-config", "rule": "cluster.nodes.all(n, n.after.config.documents == cluster.nodes[0].after.config.documents)", "message": "'the nodes would run different config'"}]`)
		nodes := acmeNodes(3, "")
		for _, n := range nodes {
			n.Config = databaseDoc(3)
		}
		nodes[0].Desired = databaseDoc(5)
		c, e, _ := acmeLab(t, d, nodes...)
		if _, err := e.Plan(t.Context(), Request{Kind: KindReboot, Nodes: []string{"db-1"}, All: c.Cluster().NodeNames()}); err != nil {
			t.Errorf("reboot: %v", err)
		}
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial = c, c.Dial
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.Images["db-1"] = factsImage{acmeImage(t, d), map[string]any{"version": "2"}}
		req.Until = UntilStage
		if _, err := e2.Plan(t.Context(), req); err != nil {
			t.Errorf("upgrade until stage: %v", err)
		}
	})
}

// A resumed upgrade that withheld config is checked with the config the nodes run, which it does
// not replace.
func TestConstraintsOfAWithheldUpgrade(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		d := acmeDescriptor(t, `"constraints": [{"name": "same-config", "rule": "cluster.nodes.all(n, n.after.config.documents == cluster.nodes[0].after.config.documents)", "message": "'the nodes would run different config'"}]`)
		nodes := acmeNodes(3, "")
		for _, n := range nodes {
			n.Config = databaseDoc(3)
		}
		nodes[0].Desired = databaseDoc(5)
		c, e, _ := acmeLab(t, d, nodes...)
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		if _, err := e.Plan(t.Context(), req); err == nil {
			t.Error("an upgrade that delivers db-1 other config passed its constraint")
		}
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial = c, c.Dial
		req.Resume = &Record{ID: "lab-1", Inputs: Inputs{ConfigWithheld: true}, Plan: []Stage{{Nodes: map[string]*NodeRecord{"db-1": {State: Pending}}}}}
		if _, err := e2.Plan(t.Context(), req); err != nil {
			t.Errorf("the resume of an upgrade that withholds config: %v", err)
		}
	})
}

// Constraints see the config an upgrade gives a node that runs its image already, and the
// documents a reboot leaves as they are; preflight checks such a node's disruptive
// beforeDelivery gates.
func TestPreflightOfConfigWithoutAnImage(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		sameConfig := `"constraints": [{"name": "same-config", "rule": "cluster.nodes.all(n, n.after.config.documents == cluster.nodes[0].after.config.documents)", "message": "'the nodes would run different config'"},
			{"name": "no-documents", "rule": "cluster.nodes.all(n, n.after.change.documents.size() == 0) || false", "message": "'documents change'"}]`
		nodes := acmeNodes(3, "")
		for _, n := range nodes {
			n.Config = databaseDoc(3)
		}
		nodes[0].Desired = databaseDoc(5)
		nodes[0].Running = root(2)
		d := acmeDescriptor(t, sameConfig)
		c, e, _ := acmeLab(t, d, nodes...)
		if _, err := e.Plan(t.Context(), Request{Kind: KindReboot, Nodes: []string{"db-1"}, All: c.Cluster().NodeNames()}); err != nil {
			t.Errorf("reboot: %v", err)
		}
		_, e2, _ := acmeLab(t, d)
		e2.Nodes, e2.Dial = c, c.Dial
		req := acmeUpgrade(c, acmeImage(t, d), "db-1")
		req.Until = UntilActivate
		if _, err := e2.Plan(t.Context(), req); err == nil || err.Error() != "constraint same-config: the nodes would run different config" {
			t.Errorf("upgrade until activate: %v", err)
		}
		gate := acmeDescriptor(t, `"phases": {"beforeDelivery": {"gates": [{"hook": "gate", "on": "target", "disruptive": {"when": "true", "reason": "'restarts the database'"}}]}}`)
		_, e3, _ := acmeLab(t, gate)
		e3.Nodes, e3.Dial = c, c.Dial
		if _, err := e3.Plan(t.Context(), acmeUpgrade(c, acmeImage(t, gate), "db-1")); !isDisruption(err) || err.Error() != "restarts the database" {
			t.Errorf("upgrade with a disruptive delivery gate: %v", err)
		}
	})
}

// isDisruption reports whether err is a run's refusal for a disruptive gate.
func isDisruption(err error) bool {
	_, ok := errors.AsType[*DisruptionError](err)
	return ok
}

// A run that reboots a node of the container platform is refused before its beforeReboot hooks
// drain it, with chalkd's reason; a metal node reboots through them.
func TestPreflightRefusesContainerReboot(t *testing.T) {
	for _, tc := range []struct {
		platform, want string
	}{
		{"container", "db-1 runs on the container platform, which cannot reboot: restart its container instead"},
		{"metal", ""},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			testwait.Bubble(t, func(t *testing.T) {
				nodes := acmeNodes(1, "db-1")
				nodes[0].Platform = tc.platform
				c, e, out := acmeLab(t, acmeDescriptor(t, drainAndUncordon), nodes...)
				_, err := runAll(t, e, Request{Kind: KindReboot, Nodes: []string{"db-1"}, All: c.Cluster().NodeNames()})
				if tc.want == "" {
					if err != nil {
						t.Fatalf("%v\n%s", err, out)
					}
					if got := callsOf(c, "drain"); len(got) != 1 || !slices.Equal(reboots(c), []string{"db-1"}) {
						t.Errorf("drain calls %q, reboots %q: want db-1 drained and rebooted", got, reboots(c))
					}
					return
				}
				if err == nil || err.Error() != tc.want {
					t.Fatalf("err = %v, want %s", err, tc.want)
				}
				if !client.IsReason(err, reason.UnsupportedOnPlatform) {
					t.Errorf("reason = %v, want %s", err, reason.UnsupportedOnPlatform)
				}
				if got := callsOf(c, "drain"); len(got) != 0 || len(reboots(c)) != 0 {
					t.Errorf("drain calls %q, reboots %q: want none", got, reboots(c))
				}
			})
		})
	}
}

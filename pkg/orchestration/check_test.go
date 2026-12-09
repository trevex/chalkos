package orchestration

import (
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/materials"
)

// validDescriptor is the descriptor of testdata/orchestration.json, which checks clean.
func validDescriptor(t *testing.T) *Descriptor {
	t.Helper()
	d, err := Decode(descriptorJSON(t))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCheck(t *testing.T) {
	type (
		withInt struct {
			Away int64 `json:"away"`
		}
		withBytes struct {
			Away []byte `json:"away"`
		}
		leaderFacts struct {
			Leader string `json:"leader"`
		}
	)
	const gate = "chalkos.orchestration.phases.beforeReboot.gates[0]"
	for name, tc := range map[string]struct {
		edit  func(d *Descriptor, hs map[string]hook.Handler)
		wants []string
	}{
		"valid": {func(*Descriptor, map[string]hook.Handler) {}, nil},
		"unknown hook": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["beforeReboot"].Gates[0].Hook = "qorum"
		}, []string{gate + ": no hook qorum in chalkos.hooks (it has: caught-up, facts, leader-transfer, local-ready, quorum, replication)"}},
		"unknown argument": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["beforeReboot"].Gates[0].Args = map[string]string{"exclude": "target.name"}
		}, []string{
			gate + `: hook quorum needs the argument "excluding"`,
			gate + `: hook quorum takes no argument "exclude" (it takes: excluding)`,
		}},
		"missing argument": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["beforeReboot"].Gates[0].Args = nil
		}, []string{gate + `: hook quorum needs the argument "excluding"`}},
		"write gate": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["beforeReboot"].Gates[0] = Step{Hook: "leader-transfer", On: On{Target: true}, Args: map[string]string{"away": "target.name"}}
		}, []string{gate + ": hook leader-transfer is a write hook; gates are read hooks"}},
		"write facts, plan and health": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Facts.Hook, d.Plan = "leader-transfer", &HookRef{Hook: "leader-transfer"}
			d.Health.Node[0].Hook = "leader-transfer"
			d.Health.Node[0].Args = map[string]string{"away": "'x'"}
		}, []string{
			"chalkos.orchestration.facts: hook leader-transfer is a write hook; facts hooks are read hooks",
			"chalkos.orchestration.health.node[0]: hook leader-transfer is a write hook; health hooks are read hooks",
			"chalkos.orchestration.plan: hook leader-transfer is a write hook; plan hooks are read hooks",
			// The facts hook gives none, so roles over facts fail.
			"chalkos.orchestration.roles.leader: ERROR: <input>:1:19: undefined field 'leader'",
			"chalkos.orchestration.roles.voter: ERROR: <input>:1:19: undefined field 'member'",
		}},
		"undefined fact": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Health.Expect = "facts.voters.all(v, v.lag < 1048576)"
		}, []string{"chalkos.orchestration.health.expect: ERROR: <input>:1:22: undefined field 'lag'\n | facts.voters.all(v, v.lag < 1048576)\n | .....................^"}},
		"role of a string": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Roles["voter"] = "node.name"
		}, []string{"chalkos.orchestration.roles.voter: gives string; it must give bool"}},
		"argument type": {func(_ *Descriptor, hs map[string]hook.Handler) {
			hs["leader-transfer"] = write[withInt, hook.None]("leader-transfer")
		}, []string{"chalkos.orchestration.phases.beforeReboot.actions[0].args.away: gives string; hook leader-transfer takes integer"}},
		"null argument": {func(d *Descriptor, hs map[string]hook.Handler) {
			hs["leader-transfer"] = write[withBytes, hook.None]("leader-transfer")
			d.Phases["beforeReboot"].Actions[0].Args["away"] = "null"
		}, nil},
		"null argument of a type without null": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["beforeReboot"].Actions[0].Args["away"] = "null"
		}, []string{"chalkos.orchestration.phases.beforeReboot.actions[0].args.away: gives null_type; hook leader-transfer takes string"}},
		"empty expressions": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Roles["voter"] = ""
			d.Order[0].Select = ""
			d.Phases["beforeReboot"].Gates[0].Args["excluding"] = ""
			d.Phases["beforeReboot"].Gates[0].When = ""
			d.Constraints = []Rule{{Name: "guard", Rule: "", Message: "'blocked'"}}
		}, []string{
			"chalkos.orchestration.constraints[0].rule: the expression is empty",
			"chalkos.orchestration.order[0].select: the expression is empty",
			"chalkos.orchestration.phases.beforeReboot.gates[0].args.excluding: the expression is empty",
			"chalkos.orchestration.roles.voter: the expression is empty",
		}},
		"done reason": {func(d *Descriptor, _ map[string]hook.Handler) {
			p := d.Phases["ready"]
			p.Gates[0].Done = []string{"NOPE"}
		}, []string{"chalkos.orchestration.phases.ready.gates[0].done[0]: hook caught-up gives no reason NOPE (it gives: LAGGING)"}},
		"changes cycle": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Changes = map[string]string{"a": "change.acmedb.b", "b": "change.acmedb.a", "c": "change.acmedb.a"}
		}, []string{"chalkos.orchestration.changes: a and b read each other"}},
		"phase name": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["beforeReboots"] = d.Phases["beforeReboot"]
			delete(d.Phases, "beforeReboot")
		}, []string{"chalkos.orchestration.phases.beforeReboots: no such phase (they are: afterReboot, beforeDelivery, beforeReboot, delivered, ready, remove, revoke)"}},
		"onTimeout": {func(d *Descriptor, _ map[string]hook.Handler) {
			p := d.Phases["beforeReboot"]
			p.OnTimeout = "wait"
			d.Phases["beforeReboot"] = p
		}, []string{`chalkos.orchestration.phases.beforeReboot.onTimeout: "wait"; it is pause or fail`}},
		"completion": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["beforeReboot"].Actions[0].Completion = true
		}, []string{"chalkos.orchestration.phases.beforeReboot.actions[0].completion: only afterReboot actions complete"}},
		"disruptive action": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["beforeReboot"].Actions[0].Disruptive = &Disruptive{When: "true", Reason: "'x'"}
		}, []string{"chalkos.orchestration.phases.beforeReboot.actions[0].disruptive: only gates are disruptive"}},
		"coordinator": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Coordinator = "boss"
		}, []string{"chalkos.orchestration.coordinator: no role boss (roles: leader, voter)"}},
		"facts clash": {func(d *Descriptor, hs map[string]hook.Handler) {
			hs["leader"] = read[hook.None, leaderFacts]("leader")
			d.Health.Cluster = append(d.Health.Cluster, Step{Hook: "leader", On: On{AnyOf: "role.leader"}})
		}, []string{"chalkos.orchestration.health.cluster: hooks replication and leader both give facts.leader"}},
		"flag type": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Flags = map[string]Flag{"x": {Type: "float", Default: 1.5}}
		}, []string{"chalkos.orchestration.flags.x.type: float; it is bool, int or string"}},
		"flag default": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Flags = map[string]Flag{"x": {Type: "bool", Default: "yes"}}
		}, []string{"chalkos.orchestration.flags.x.default: gives string; the flag is bool"}},
		"gate without on": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["ready"].Gates[0].On = On{}
		}, []string{"chalkos.orchestration.phases.ready.gates[0].on: a step of hook caught-up runs on.target, on.anyOf or on.each"}},
		"action without on": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Phases["beforeReboot"].Actions[0].On = On{}
		}, []string{"chalkos.orchestration.phases.beforeReboot.actions[0].on: a step of hook leader-transfer runs on.target, on.anyOf or on.each"}},
		"node health hook with a place": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Health.Node[0].On = On{Target: true}
			d.Health.Node[0].When = "role.voter"
		}, []string{
			"chalkos.orchestration.health.node[0].on: node health hooks run on the booting node; they take no on",
			"chalkos.orchestration.health.node[0].when: node health hooks run on the booting node; they take no when",
		}},
		"node health hook arguments of the booting node": {func(d *Descriptor, hs map[string]hook.Handler) {
			hs["local-ready"] = read[quorumArgs, hook.None]("local-ready")
			d.Health.Node[0].Args = map[string]string{"excluding": "node.name + target.name"}
		}, nil},
		"node health hook arguments of the cluster": {func(d *Descriptor, hs map[string]hook.Handler) {
			hs["local-ready"] = read[quorumArgs, hook.None]("local-ready")
			d.Health.Node[0].Args = map[string]string{"excluding": "node.config.version"}
		}, []string{"chalkos.orchestration.health.node[0].args.excluding: ERROR: <input>:1:5: undefined field 'config'\n | node.config.version\n | ....^"}},
		"cluster health without on": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Health.Cluster[0].On = On{}
		}, []string{"chalkos.orchestration.health.cluster[0].on: a step of hook replication runs on.target, on.anyOf or on.each"}},
		// The ready gates pause the run once they outlast the timeout they name.
		"ready pauses on its timeout": {func(d *Descriptor, _ map[string]hook.Handler) {
			p := d.Phases["ready"]
			p.OnTimeout, p.Timeout = "pause", Duration(10*time.Minute)
			d.Phases["ready"] = p
		}, nil},
		"ready pauses without a timeout": {func(d *Descriptor, _ map[string]hook.Handler) {
			p := d.Phases["ready"]
			p.OnTimeout = "pause"
			d.Phases["ready"] = p
		}, []string{"chalkos.orchestration.phases.ready.timeout: ready pauses on a timeout it names; give its gates a positive timeout"}},
		"ready pauses on a negative timeout": {func(d *Descriptor, _ map[string]hook.Handler) {
			p := d.Phases["ready"]
			p.OnTimeout, p.Timeout = "pause", Duration(-time.Minute)
			d.Phases["ready"] = p
		}, []string{"chalkos.orchestration.phases.ready.timeout: ready pauses on a timeout it names; give its gates a positive timeout"}},
		"pause after the hold": {func(d *Descriptor, _ map[string]hook.Handler) {
			p := d.Phases["delivered"]
			p.OnTimeout = "pause"
			d.Phases["delivered"] = p
		}, []string{"chalkos.orchestration.phases.delivered.onTimeout: only beforeReboot, beforeDelivery and ready pause on a timeout"}},
		"cluster health on target": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Health.Cluster[0].On = On{Target: true}
		}, []string{"chalkos.orchestration.health.cluster[0].on: a cluster health hook runs on.anyOf or on.each"}},
		"cost": {func(d *Descriptor, _ map[string]hook.Handler) {
			d.Constraints = []Rule{{Name: "n3", Rule: "cluster.nodes.all(a, cluster.nodes.all(b, cluster.nodes.all(c, a.name != c.name)))", Message: "'no'"}}
		}, []string{"chalkos.orchestration.constraints[0].rule: its cost reaches "}},
	} {
		t.Run(name, func(t *testing.T) {
			d, hs := validDescriptor(t), acmeHandlers()
			tc.edit(d, hs)
			table, err := hook.ParseTable(tableOf(t, hs))
			if err != nil {
				t.Fatal(err)
			}
			got := Check(&Bundle{Descriptor: d, Hooks: table}, nil)
			if len(got) != len(tc.wants) {
				t.Fatalf("got %q, want %q", got, tc.wants)
			}
			for i, want := range tc.wants {
				if !strings.HasPrefix(string(got[i]), want) {
					t.Errorf("problem %d: got %q, want %q", i, got[i], want)
				}
			}
		})
	}
}

func TestCheckCostNamesNodes(t *testing.T) {
	d := validDescriptor(t)
	d.Constraints = []Rule{{Name: "n3", Rule: "cluster.nodes.all(a, cluster.nodes.all(b, cluster.nodes.all(c, a.name != c.name)))", Message: "'no'"}}
	table, err := hook.ParseTable(tableOf(t, acmeHandlers()))
	if err != nil {
		t.Fatal(err)
	}
	got := Check(&Bundle{Descriptor: d, Hooks: table}, nil)
	if len(got) != 1 || !strings.Contains(string(got[0]), "with 100 nodes, more than 1000000; simplify it or lower maxNodes") {
		t.Errorf("got %q", got)
	}
	d.MaxNodes = 5
	if got := Check(&Bundle{Descriptor: d, Hooks: table}, nil); len(got) != 0 {
		t.Errorf("5 nodes: %q", got)
	}
}

// A descriptor reads the documents of a node's running config when an expression reads them, a
// change's documents, or gives or compares a value that carries a config whole, as a node, a
// list of nodes or a change; of its desired config when one reads those.
func TestReadsConfig(t *testing.T) {
	for expr, want := range map[string]configReads{
		"node.name == 'db-1'":         {},
		"node.config.version == 'v2'": {},
		"cluster.nodes.size() > 2 && cluster.nodes.all(n, n.name != '')": {},
		"cluster.nodes.filter(n, n.role.voter).size()":                   {},
		"['a', 'b'].exists(k, k == node.name)":                           {},
		"node.status.acmedb.member == true":                              {},
		"change.image":                                                   {},
		"node.desired.config.documents.size() > 0":                       {desired: true},
		"node.desired.config.documents.exists(d, d.kind == 'X')":         {desired: true},
		"node.config.documents.size() > 0":                               {running: true},
		"change.documents.size() == 0":                                   {running: true},
		"node.config == target.config":                                   {running: true},
		"node.desired.config == target.desired.config":                   {desired: true},
		"cluster.nodes":                                                  {running: true, desired: true},
		"cluster.nodes.map(n, n)":                                        {running: true, desired: true},
		"cluster.nodes.filter(n, n.role.voter)":                          {running: true, desired: true},
		"cluster.nodes[0]":                                               {running: true, desired: true},
		"change":                                                         {running: true, desired: true},
		"node == target":                                                 {running: true, desired: true},
		"target.config in cluster.nodes.map(n, n.config)":                {running: true},
	} {
		d := `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "acmedb", "facts": {"hook": "facts"}, "roles": {"voter": "true"},
			"phases": {"beforeReboot": {"gates": [{"hook": "caught-up", "on": "target", "args": {"x": ` + strconv.Quote(expr) + `}}]}}}`
		b, err := Load([]byte(d), tableOf(t, acmeHandlers()))
		if err != nil {
			t.Fatal(err)
		}
		c, err := Compile(b)
		if err != nil {
			t.Errorf("%s: %v", expr, err)
			continue
		}
		if got := (configReads{c.ReadsConfig, c.ReadsDesiredConfig}); got != want {
			t.Errorf("%s: reads %+v, want %+v", expr, got, want)
		}
	}
}

// A bundle of a hook table alone compiles, with nothing to read.
func TestCompileHooksAlone(t *testing.T) {
	b, err := Load(nil, tableOf(t, acmeHandlers()))
	if err != nil {
		t.Fatal(err)
	}
	if c, err := Compile(b); err != nil || c.ReadsConfig || len(c.ChangeOrder) != 0 {
		t.Errorf("Compile: %+v, %v", c, err)
	}
}

// The status hooks read alone, need no argument, answer the display schema, and take the reader
// and the admin role.
func TestCheckStatus(t *testing.T) {
	type nodeArgs struct {
		Node string `json:"node"`
	}
	type optionalArgs struct {
		Verbose bool `json:"verbose,omitempty"`
	}
	statusHook := func(name string) hook.Handler { return read[hook.None, display.Status](name) }
	for name, tc := range map[string]struct {
		status Status
		hooks  []hook.Handler
		roles  map[string]string
		wants  []string
	}{
		"valid":              {Status{Hook: "status", Admin: "status-admin"}, []hook.Handler{statusHook("status"), statusHook("status-admin")}, map[string]string{"status": "reader", "status-admin": "admin"}, nil},
		"optional arguments": {Status{Hook: "status"}, []hook.Handler{read[optionalArgs, display.Status]("status")}, map[string]string{"status": "reader"}, nil},
		"unknown":            {Status{Hook: "status"}, nil, nil, []string{"chalkos.orchestration.status.hook: no hook status in chalkos.hooks"}},
		"write hook": {Status{Hook: "status"}, []hook.Handler{write[hook.None, display.Status]("status")}, map[string]string{"status": "reader"}, []string{
			"chalkos.orchestration.status.hook: hook status is a write hook; status hooks are read hooks",
		}},
		"other facts": {Status{Hook: "status"}, []hook.Handler{read[hook.None, acmeFacts]("status")}, map[string]string{"status": "reader"}, []string{
			"chalkos.orchestration.status.hook: hook status gives facts that are not of the display schema status.chalkos.dev/v1",
		}},
		"required argument": {Status{Hook: "status"}, []hook.Handler{read[nodeArgs, display.Status]("status")}, map[string]string{"status": "reader"}, []string{
			`chalkos.orchestration.status.hook: hook status needs the argument "node"; status hooks are called without arguments`,
		}},
		"roles": {Status{Hook: "status", Admin: "status-admin"}, []hook.Handler{statusHook("status"), statusHook("status-admin")}, map[string]string{"status": "operator", "status-admin": "reader"}, []string{
			"chalkos.orchestration.status.admin: hook status-admin takes the reader role; status.admin takes the admin role",
			"chalkos.orchestration.status.hook: hook status takes the operator role; status.hook takes the reader role",
		}},
		"admin alone": {Status{Admin: "status-admin"}, []hook.Handler{statusHook("status-admin")}, map[string]string{"status-admin": "admin"}, []string{
			"chalkos.orchestration.status.admin: status.admin adds to status.hook, which is not set",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			d, hs := validDescriptor(t), acmeHandlers()
			d.Status.Hook, d.Status.Admin = tc.status.Hook, tc.status.Admin
			for _, h := range tc.hooks {
				hs[h.Name()] = h
			}
			table, err := hook.ParseTable(tableOfRoles(t, hs, tc.roles))
			if err != nil {
				t.Fatal(err)
			}
			got := Check(&Bundle{Descriptor: d, Hooks: table}, nil)
			if len(got) != len(tc.wants) {
				t.Fatalf("got %q, want %q", got, tc.wants)
			}
			for i, want := range tc.wants {
				if !strings.HasPrefix(string(got[i]), want) {
					t.Errorf("problem %d: got %q, want %q", i, got[i], want)
				}
			}
		})
	}
}

// A rotation names a material without a group or a group of the image's secrets.json; before,
// gate and finishGuards call read hooks; before, gate and hooks run on the node in turn, the
// others on.anyOf or on.each; finishAfter gives a duration. A finish guard has a name in camel
// case, positive durations, and refreshOnRetry only where the rotation has a refresh; its
// expressions read the rotation's switch and refresh times.
func TestCheckRotations(t *testing.T) {
	decl := &materials.Declarations{Materials: map[string]materials.Material{
		"ca": {Type: materials.X509CA, Group: "cas"}, "proxyCA": {Type: materials.X509CA, Group: "cas"},
		"tokenKey": {Type: materials.SigningKey},
	}}
	valid := Rotation{
		Each:        "role.voter",
		Before:      &Step{Hook: "caught-up"},
		Gate:        &Step{Hook: "local-ready", On: On{Target: true}},
		Hooks:       []Step{{Hook: "leader-transfer", Args: map[string]string{"away": "target.name + rotation.phase"}}},
		Refresh:     &Step{Hook: "leader-transfer", On: On{AnyOf: "role.leader"}, Args: map[string]string{"away": "rotation.target"}},
		FinishAfter: "duration(string(cluster.nodes.size()) + 'm')",
		FinishGuards: map[string]FinishGuard{
			"caughtUp": {Step: Step{Hook: "caught-up", On: On{AnyOf: "role.leader"}, When: "rotation.refreshed > rotation.switched"},
				ExpectWithin: Duration(30 * time.Minute), Timeout: Duration(5 * time.Minute), RefreshOnRetry: true, Overridable: ptr(false)},
			"ready": {Step: Step{Hook: "local-ready", On: On{Each: "true"}}},
		},
	}
	const at = "chalkos.orchestration.rotations."
	for name, tc := range map[string]struct {
		key   string
		edit  func(r *Rotation)
		decl  *materials.Declarations
		wants []string
	}{
		"valid group":    {"cas", func(*Rotation) {}, decl, nil},
		"valid material": {"tokenKey", func(*Rotation) {}, decl, nil},
		"grouped material": {"ca", func(*Rotation) {}, decl, []string{
			at + "ca: ca rotates with its group cas; name the entry cas",
		}},
		"undeclared": {"secret", func(*Rotation) {}, decl, []string{
			at + "secret: no material or group secret in the image's secrets.json (it has: cas, tokenKey)",
		}},
		"no declarations": {"cas", func(*Rotation) {}, nil, []string{
			at + "cas: the image's secrets.json declares no materials, so it has no cas to rotate",
		}},
		"write gates": {"cas", func(r *Rotation) {
			r.Before = &Step{Hook: "leader-transfer", Args: map[string]string{"away": "'x'"}}
			r.FinishGuards["caughtUp"] = FinishGuard{Step: Step{Hook: "leader-transfer", On: On{AnyOf: "true"}, Args: map[string]string{"away": "'x'"}}}
		}, decl, []string{
			at + "cas.before: hook leader-transfer is a write hook; a rotation's before, gate and finishGuards are read hooks",
			at + "cas.finishGuards.caughtUp: hook leader-transfer is a write hook; a rotation's before, gate and finishGuards are read hooks",
		}},
		"places": {"cas", func(r *Rotation) {
			r.Gate.On, r.Refresh.On = On{AnyOf: "true"}, On{Target: true}
			r.FinishGuards["ready"] = FinishGuard{Step: Step{Hook: "local-ready", On: On{Target: true}}}
		}, decl, []string{
			at + "cas.finishGuards.ready.on: finishGuards.ready runs on.anyOf or on.each",
			at + "cas.gate.on: gate runs on the node in turn; it takes on.target or no on",
			at + "cas.refresh.on: refresh runs on.anyOf or on.each",
		}},
		"completion and disruptive": {"cas", func(r *Rotation) {
			r.Hooks[0].Completion, r.Gate.Disruptive = true, &Disruptive{When: "true", Reason: "'x'"}
		}, decl, []string{
			at + "cas.gate.disruptive: only a phase's gates are disruptive",
			at + "cas.hooks[0].completion: only afterReboot actions complete",
		}},
		"guard name": {"cas", func(r *Rotation) {
			r.FinishGuards["Ready-1"] = r.FinishGuards["ready"]
		}, decl, []string{
			at + `cas.finishGuards.Ready-1: "Ready-1" is no name in camel case, such as tokensCurrent`,
		}},
		"guard durations": {"cas", func(r *Rotation) {
			g := r.FinishGuards["ready"]
			g.ExpectWithin, g.Timeout = Duration(-time.Minute), Duration(-time.Second)
			r.FinishGuards["ready"] = g
		}, decl, []string{
			at + "cas.finishGuards.ready.expectWithin: a duration is positive",
			at + "cas.finishGuards.ready.timeout: a duration is positive",
		}},
		"refreshOnRetry without refresh": {"cas", func(r *Rotation) { r.Refresh = nil }, decl, []string{
			at + "cas.finishGuards.caughtUp.refreshOnRetry: the rotation has no refresh to run again",
		}},
		"guard when of a timestamp": {"cas", func(r *Rotation) {
			g := r.FinishGuards["ready"]
			g.When = "rotation.refreshed"
			r.FinishGuards["ready"] = g
		}, decl, []string{
			at + "cas.finishGuards.ready.when: gives google.protobuf.Timestamp",
		}},
		"finishAfter of a string": {"cas", func(r *Rotation) { r.FinishAfter = "'1h'" }, decl, []string{
			at + "cas.finishAfter: gives string; it must give google.protobuf.Duration",
		}},
		"finishAfter reads no node": {"cas", func(r *Rotation) { r.FinishAfter = "duration(node.name)" }, decl, []string{
			at + "cas.finishAfter: ERROR: <input>:1:10: undeclared reference to 'node'",
		}},
		"unknown argument": {"cas", func(r *Rotation) { r.Hooks[0].Args = map[string]string{"to": "'x'"} }, decl, []string{
			at + `cas.hooks[0]: hook leader-transfer needs the argument "away"`,
			at + `cas.hooks[0]: hook leader-transfer takes no argument "to" (it takes: away)`,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			d, r := validDescriptor(t), valid
			r.Before, r.Gate, r.Refresh, r.FinishGuards = ptr(*valid.Before), ptr(*valid.Gate), ptr(*valid.Refresh), maps.Clone(valid.FinishGuards)
			r.Hooks = []Step{valid.Hooks[0]}
			tc.edit(&r)
			d.Rotations = map[string]Rotation{tc.key: r}
			table, err := hook.ParseTable(tableOf(t, acmeHandlers()))
			if err != nil {
				t.Fatal(err)
			}
			got := Check(&Bundle{Descriptor: d, Hooks: table}, tc.decl)
			if len(got) != len(tc.wants) {
				t.Fatalf("got %q, want %q", got, tc.wants)
			}
			for i, want := range tc.wants {
				if !strings.HasPrefix(string(got[i]), want) {
					t.Errorf("problem %d: got %q, want %q", i, got[i], want)
				}
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// bootstrap and join go together; bootstrap's actions run somewhere and its done reasons are its
// hooks'; clusterId reads steps and gives a string, joined reads node and role; the remove and
// revoke phases have actions alone, and only revoke's see entry.
func TestCheckBootstrapJoinRemoveRevoke(t *testing.T) {
	const at = "chalkos.orchestration."
	valid := func(d *Descriptor) {
		d.Bootstrap = &Bootstrap{Select: "role.voter", Actions: []Step{{Hook: "caught-up", On: On{Target: true}}}, Done: []string{"LAGGING"},
			ClusterID: "string(steps.bootstrap.facts.id)", ClusterIDOf: "node.status.acmedb.leader ? node.name : ''"}
		d.Join = &Join{Order: []Wave{{Select: "role.voter", MaxParallel: 1}}, Joined: "node.status.acmedb.member", CountsForQuorum: "role.voter",
			Endpoints: "['api']"}
		d.Phases["remove"] = Phase{Actions: []Step{{Hook: "leader-transfer", On: On{AnyOf: "node.name != target.name"}, Args: map[string]string{"away": "target.name"}}}}
		d.Phases["revoke"] = Phase{Actions: []Step{{Hook: "leader-transfer", On: On{AnyOf: "role.voter"}, Args: map[string]string{"away": "entry.retired ? entry.name : ''"}}}}
	}
	for name, tc := range map[string]struct {
		edit  func(d *Descriptor)
		wants []string
	}{
		"valid":          {func(*Descriptor) {}, nil},
		"bootstrap only": {func(d *Descriptor) { d.Join = nil }, []string{at + "bootstrap: bootstrap and join go together"}},
		"done reason":    {func(d *Descriptor) { d.Bootstrap.Done = []string{"NOPE"} }, []string{at + "bootstrap.done[0]: no action of bootstrap gives the reason NOPE"}},
		"action without on": {func(d *Descriptor) { d.Bootstrap.Actions[0].On = On{} }, []string{
			at + "bootstrap.actions[0].on: a step of hook caught-up runs on.target, on.anyOf or on.each",
		}},
		"clusterId of a bool": {func(d *Descriptor) { d.Bootstrap.ClusterID = "true" }, []string{at + "bootstrap.clusterId: gives bool; it must give string"}},
		"joined reads facts of the cluster": {func(d *Descriptor) { d.Join.Joined = "cluster.nodes.size() > 0" }, []string{
			at + "join.joined: ERROR: <input>:1:1: undeclared reference to 'cluster'",
		}},
		"gates in remove": {func(d *Descriptor) {
			p := d.Phases["remove"]
			p.Gates = []Step{{Hook: "caught-up", On: On{Target: true}}}
			d.Phases["remove"] = p
		}, []string{at + "phases.remove: the remove phase has actions alone"}},
		"entry outside revoke": {func(d *Descriptor) { d.Phases["remove"].Actions[0].Args["away"] = "entry.name" }, []string{
			at + "phases.remove.actions[0].args.away: ERROR: <input>:1:1: undeclared reference to 'entry'",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			d := validDescriptor(t)
			valid(d)
			tc.edit(d)
			table, err := hook.ParseTable(tableOf(t, acmeHandlers()))
			if err != nil {
				t.Fatal(err)
			}
			got := Check(&Bundle{Descriptor: d, Hooks: table}, nil)
			if len(got) != len(tc.wants) {
				t.Fatalf("got %q, want %q", got, tc.wants)
			}
			for i, want := range tc.wants {
				if !strings.HasPrefix(string(got[i]), want) {
					t.Errorf("problem %d: got %q, want %q", i, got[i], want)
				}
			}
		})
	}
}

---
title: "Orchestrate a flavor"
description: "Tell the engine how to upgrade and reconfigure a flavor's nodes: roles, waves, phases, health and constraints, written in Nix and checked when the image builds"
---

# Orchestrate a flavor

This page is for a flavor author who has written hooks, as [Write a hook](write-a-hook.md) shows,
and now tells chalkctl and the chalkos controller when to call them. At the end the flavor's image carries an
orchestration descriptor: which roles its nodes have, in which waves they change, which gates and
actions run around a reboot, and which rules a change must keep. The image's build checks the
descriptor against the hooks' own descriptions, so a misspelt argument or a fact a hook does not
give fails the image's build, before any run.

The examples use the database flavor `acmedb` again, whose nodes run one leader and voters.

!!! note "What this release does with a descriptor"

    This release checks a descriptor when the image builds, ships it in the image's contract, and
    runs it in `chalkctl upgrade`, `chalkctl node reboot` and `chalkctl config apply`: facts,
    changes, roles, order, phases, constraints, consistency, flags, disruption gates, cluster
    health and `expectDegraded`. chalkd runs the node health hooks in each boot's health check, and
    `chalkctl status` and the console run the status hooks. The plan hook and status columns are
    declared and checked; the engine runs them from a later release on. `chalkctl node hook` runs
    each hook by hand.

## Declare the hooks and the descriptor

A flavor's module names its hooks in `chalkos.hooks` and its descriptor in
`chalkos.orchestration`:

```nix title="modules/acmedb.nix"
{ chalkosLib, config, pkgs, ... }:
let
  inherit (chalkosLib) cel on;
  hooks = config.chalkos.hooks;
  program = pkgs.callPackage ./hooks { };   # a Go program built with pkg/hook
in
{
  chalkos.flavor = "acmedb";

  chalkos.hooks = {
    # Names, programs, roles and sandboxes only; schemas and effects come from Describe.
    facts           = chalkosLib.hook { inherit program; role = "reader"; };
    quorum          = chalkosLib.hook { inherit program; role = "reader"; };
    leader-transfer = chalkosLib.hook { inherit program; };
    caught-up       = chalkosLib.hook { inherit program; role = "reader"; };
    local-ready     = chalkosLib.hook { inherit program; role = "reader"; };
    replication     = chalkosLib.hook { inherit program; role = "reader"; };
  };

  chalkos.orchestration = {
    facts = hooks.facts;                       # node.status.acmedb
    roles = {
      voter  = cel "node.status.acmedb.member";
      leader = cel "node.status.acmedb.leader";
    };
    order = [
      { select = cel "role.voter && !role.leader"; maxParallel = 1; }
      { select = cel "role.leader"; maxParallel = 1; }
    ];
    health = {
      node = [ hooks.local-ready ];
      cluster = [ (hooks.replication.on (on.anyOf (cel "role.leader")) { }) ];
      expect = cel "facts.voters.all(v, v.lagBytes < 1048576) && facts.leader != ''";
      settle = "2m";
    };
    phases = {
      beforeReboot = {
        gates = [ (hooks.quorum.on (on.anyOf (cel "role.voter && node.name != target.name")) {
          args.excluding = cel "target.name";
        }) ];
        actions = [ (hooks.leader-transfer.on on.target {
          when = cel "role.leader";
          args.away = cel "target.name";
        }) ];
        timeout = "10m";
        onTimeout = "pause";
      };
      ready.gates = [ (hooks.caught-up.on on.target { }) ];
    };
  };
}
```

`chalkosLib.hook` takes the `program` and the `role` a caller needs: `reader`, `operator` (the
default), `admin`, or `node` for a hook the cluster's other nodes call, which reads the calling
node from the call's `peer`.

`hooks.<name>.on <where> <step>` builds a step that calls the hook. A step names its hook through
the attribute, so a misspelt name fails the evaluation. `<where>` is one of:

| Where | The step runs |
| --- | --- |
| `on.target` | on the node the step is about |
| `on.anyOf (cel "…")` | on one node the expression selects, which the engine picks and keeps for the run |
| `on.each (cel "…")` | on every node the expression selects, at most `maxParallel` at once |

`cel "…"` marks a CEL expression. A step's argument given as `cel "target.name"` is evaluated; an
argument given as a Nix value, as `reboot = true`, reaches the hook as that value.

Setting `chalkos.hooks` or `chalkos.orchestration` on an image without `chalkos.flavor` fails the
evaluation:

```text
error: chalkos.orchestration is set, but the image acme-metal carries no flavor; set
  chalkos.flavor in the flavor's module
```

### The hook's sandbox

A hook program runs in a transient unit. chalkd starts every hook unit without capabilities and
devices, with a private `/tmp`, and with STATE hidden behind an empty read-only tmpfs. The hook's
`sandbox`, `chalkosLib.sandbox.hardened` unless the hook sets one, comes on top and may widen it:

| Setting | Widens the unit with |
| --- | --- |
| `CapabilityBoundingSet = [ "CAP_NET_ADMIN" ]` | the capabilities named |
| `DeviceAllow = [ "/dev/watchdog rw" ]` | the devices named |
| `PrivateTmp = false` | the host's `/tmp` |
| `BindReadOnlyPaths = [ "/state/acmedb" ]` | a directory of STATE, read-only; `BindPaths` to write it |
| `RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ]` | network sockets, which `hardened` refuses |

```nix
quorum = chalkosLib.hook {
  inherit program;
  role = "reader";
  sandbox = chalkosLib.sandbox.hardened // {
    RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ];
    BindReadOnlyPaths = [ "/state/acmedb/peers.json" ];
  };
};
```

## Elements

| Element | Meaning |
| --- | --- |
| `facts` | the facts hook, polled on each node once per engine step: `node.status.<flavor>` |
| `changes` | fields over the running and desired config and image: `change.<flavor>.<field>` |
| `roles` | CEL over a node's facts and config; each true expression is a role name |
| `coordinator`, `member` | the roles the engine treats as coordinator and member; `coordinator` and `member` when unset |
| `order` | waves: `select`, `maxParallel` (the run's `--max-unavailable` when unset), an optional `when` over `change` |
| `health.node` | hooks chalkd runs on the booting node during its boot health check |
| `health.cluster`, `expect`, `settle`, `interval`, `tolerate` | the cluster's health: hooks whose facts `expect` reads |
| `phases.<phase>` | `gates`, `actions`, `timeout`, `onTimeout` (`pause` or `fail`; `pause` only for `beforeReboot`, `beforeDelivery` and `ready`, which then needs a `timeout`) and `expectDegraded` |
| `constraints` | CEL rules with messages over the state a change leaves |
| `consistency` | CEL rules over every node's desired documents of a cluster |
| `plan` | the hook that splits a change into stages |
| `flags` | typed run flags, set with `--set <flavor>.<flag>=<value>` |
| `status.columns` | columns of `chalkctl status`, each CEL over `node` |
| `status.hook`, `status.admin` | the read hooks whose facts are the flavor's section of `chalkctl status` and its tab on the console, as [Status](#status) describes |
| `bootstrap`, `join` | how a cluster the secrets file does not record as initialized is initialized on one node, and how the other nodes join it in waves; they go together |
| `rotations.<target>` | what `chalkctl rotate` does in each phase of a rotation of a material or group, through the flavor's hooks |

The phases are `beforeReboot` and `ready` around a reboot, `afterReboot` with actions that complete
it, and `beforeDelivery` and `delivered` around a delivery without a reboot. Two phases have actions
alone: `remove`, which `chalkctl node remove` runs about the node before it retires the name, and
`revoke`, which runs for each revocation of a name the cluster lists, with `entry.name`,
`entry.issuedBefore` and `entry.retired`. A gate calls a read
hook; an action may call a read or a write hook. `done` lists reasons a `DENIED` answer counts as
`OK` with, and `completion = true` marks an `afterReboot` action that runs also after a run stopped
or failed.

## What a run does with each element

[Runs from a descriptor](../how-it-works/node/upgrades.md#runs-from-a-descriptor) describes the
run as a whole. Element by element:

| Element | What the engine does with it |
| --- | --- |
| `facts` | calls the hook on every node of the cluster when the run plans and before each wave |
| `changes` | evaluates the fields per node, in the order they read each other |
| `roles`, `coordinator`, `member` | names each node's roles; `coordinator` and `member` decide the record's role column, and a coordinator found in the cluster files' declared roles counts too |
| `order` | makes the waves, entry by entry; an entry of `maxParallel: 1` puts a delivery's nodes on trial one at a time |
| `beforeDelivery`, `delivered` | runs for every node a delivery gives its config: the gates of `delivered` until the trial's deadline, or until `timeout` for a delivery for good |
| `phases.<phase>` | runs the gates, then the actions, then the gates again once an action ran; `DENIED` retries a gate until `timeout` and fails an action |
| `done` | counts a `DENIED` with one of its reasons as `OK` |
| `completion` | runs the action also after a stop, or after a hold that failed once its first action started |
| `disruptive` | refuses the run in preflight while the condition holds, unless `--allow-disruption`, which lets the gate pass without its hook |
| `constraints`, `consistency` | checked in preflight; a false rule refuses the run with its message |
| `flags` | typed from `--set <flavor>.<flag>=<value>`, refused when the descriptor has no such flag |
| `health.cluster`, `expect`, `tolerate` | looked at in preflight and every `interval`; a degraded cluster refuses the run, unless `--allow-degraded`, and pauses it at its next safe point |
| `settle` | waited for before the run's first wave and after each: health OK for that long; a delivery waits before the first node it changes and after a wave that changed a node |
| `onTimeout = "pause"` | pauses the run before the node's hold at a gate's timeout, and runs the phase again once health settled; in `ready`, pauses the run at the rebooted node's ready gate, with the node held on its new image, and asks the gates again once health settled |
| `expectDegraded` | keeps a degradation its `when` matches from pausing the run, for at most `for` |

## The descriptor

The options evaluate to JSON. The image carries it as `/etc/chalkos/orchestration.json` only once
every check passed:

```json
{
  "apiVersion": "orchestration.chalkos.dev/v1alpha1",
  "flavor": "acmedb",
  "facts": {"hook": "facts"},
  "roles": {"voter": "node.status.acmedb.member", "leader": "node.status.acmedb.leader"},
  "order": [
    {"select": "role.voter && !role.leader", "maxParallel": 1},
    {"select": "role.leader", "maxParallel": 1}
  ],
  "health": {
    "node": [{"hook": "local-ready"}],
    "cluster": [{"hook": "replication", "on": {"anyOf": "role.leader"}}],
    "expect": "facts.voters.all(v, v.lagBytes < 1048576) && facts.leader != ''",
    "settle": "2m0s"
  },
  "phases": {
    "beforeReboot": {
      "gates": [{"hook": "quorum", "on": {"anyOf": "role.voter && node.name != target.name"},
                 "args": {"excluding": "target.name"}}],
      "actions": [{"hook": "leader-transfer", "on": "target", "when": "role.leader",
                   "args": {"away": "target.name"}}],
      "timeout": "10m0s", "onTimeout": "pause"
    },
    "ready": {"gates": [{"hook": "caught-up", "on": "target"}]}
  }
}
```

Beside it the image carries `/etc/chalkos/hooks.json`, the hook table: each hook's program or
`builtin`, its role, its sandbox and the schema its program described. Both files are in the image
directory and the OCI image's contract layer too, so tools plan from an image without a node.
`NodeService.Contract` serves them with `descriptorDigest`, the SHA-256 of both files, and with
`staged: true` serves those of the image staged in the node's inactive slot.

## Checks at build

| Check | When |
| --- | --- |
| option types, enums, required fields; hook names by attribute | Nix evaluation |
| a flavor is set; each hook is a program or built in | Nix evaluation |
| the arguments each step gives are the ones the hook takes, and it gets every one it needs | image build |
| gates, facts, health and plan hooks are read hooks | image build |
| a node health hook gives `args` alone, no `on`, `when`, `done`, `completion`, `disruptive` or `maxParallel` | image build |
| every CEL expression compiles and type-checks in its place, with the facts' schema, roles and flags | image build |
| `done` reasons are reasons the hook declares | image build |
| `changes` do not read each other in a cycle | image build |
| an expression's cost stays bounded for `maxNodes` nodes, 100 when unset | image build |
| `status.hook` and `status.admin` are read hooks that need no argument, give facts of the display schema and take the reader and the admin role; `status.admin` comes with `status.hook` | image build |
| `bootstrap` and `join` go together; bootstrap's actions name a place to run and its `done` reasons are reasons one of them gives; `clusterId` gives a string; the `remove` and `revoke` phases have actions alone, and only `revoke` sees `entry` | image build |
| a rotation names a material without a group, or a group, of the image's `secrets.json`; its `before`, `gate` and `finishGuards` are read hooks; `before`, `gate` and `hooks` run on the node in turn, `refresh` and `finishGuards` on `on.anyOf` or `on.each`; a guard's name is in camel case, its `expectWithin` and `timeout` are positive, and `refreshOnRetry` needs a `refresh`; `finishAfter` gives a duration | image build |
| an operation's `derivesFrom` names `x509-ca` or `signing-key` materials of the image, lists every material its steps issue from or read, and comes with no write hook | image build |

The image's build runs each hook program's `Describe` in the build sandbox, then
`chalkd orchestration check`. Nothing it builds is read back into
the evaluation, so the evaluation never waits for a program's build. A problem fails the build and
names the option:

```text
$ nix build .#images.db-metal
error: builder for '/nix/store/…-chalkos-orchestration.drv' failed with exit code 1;
  chalkos.orchestration.health.expect: ERROR: <input>:1:22: undefined field 'lag'
   | facts.voters.all(v, v.lag < 1048576)
   | .....................^
  chalkos.orchestration.phases.beforeReboot.gates[0]: hook quorum takes no argument "exclude"
    (it takes: excluding)
```

## Facts and changes

The facts hook answers on each node with the flavor's view of it, typed by the facts schema its
program describes. The descriptor reads it as `node.status.<flavor>`:

```json
{"member": true, "leader": false, "lagBytes": 0}
```

`changes` derives fields from the running and the desired config and image, read as
`change.<flavor>.<field>`. A field may read earlier fields; the build refuses a cycle.

```nix
chalkos.orchestration.changes = {
  version = cel ''desired.config.documents.filter(d, d.kind == "Database")[0].spec.version'';
  majorUpgrade = cel ''
    version(running.config.documents.filter(d, d.kind == "Database")[0].spec.version).major
      != version(change.acmedb.version).major'';
};
```

## The CEL environment

Each expression sees the variables of its place:

| Variable | Content | In |
| --- | --- | --- |
| `node.name` | the node's name | everywhere |
| `node.image` | the running image's facts | everywhere |
| `node.config` | the running config: `version`, `documents` | everywhere |
| `node.desired.image`, `node.desired.config` | the run's target for the node, same shapes | everywhere |
| `node.status.<flavor>` | the facts hook's answer | everywhere but `changes` |
| `node.materials` | the materials the node holds, as its status reports them: `cluster`, `storeVersion` and `materials` by name, empty while it holds none (below) | everywhere but `changes` |
| `running`, `desired` | the running and desired image and config | `changes` |
| `role.<name>` | the node's roles | `order`, phases, `status`, `health.cluster` `on.anyOf`, a stage's `select`, `rotations` |
| `target` | the node a step is about; in `on.target` steps `node == target` | `order`, phases, `expectDegraded`, `rotations` |
| `change.<flavor>.<field>`, `change.image`, `change.documents` | the derived fields; whether the run boots the node into another image, false for `--until stage` and `--until activate`; the changed documents | `order`, phases, `constraints` |
| `cluster.name`, `cluster.nodes` | every node of the cluster with `node`'s fields, `role`, and in `constraints` `after` | everywhere but `roles`, `changes` and `status` |
| `facts` | the `health.cluster` hooks' facts, merged by top-level field | `health.expect`, `expectDegraded` |
| `stage.name`, `stage.versions` | the stage and the values its plan gave it | a stage's `select`, `requires` and `done` |
| `rotation.target`, `rotation.phase`, `rotation.materials`, `rotation.switched`, `rotation.refreshed` | the material or group that rotates, the phase it is in, the materials it changes, and when the switch and the refresh were applied, timestamps | `rotations` |
| `flags` | the run's flags of the descriptor | everywhere but `status` |

Two `health.cluster` hooks that give the same top-level fact fail the build.

A stage's `requires` and `done` are about the whole cluster, so they see `cluster`, `stage` and
`flags` alone; `node` and `role` are for its `select`.

The arguments of a node health hook see `node.name` and `target.name` alone, both the booting
node's name: chalkd evaluates them at boot, when the node knows nothing of its cluster.

`node.materials` describes each material a node holds without its secret bytes, as the
[materials fact](../reference/extension-runtime.md#materials-fact) of change rules does: its
`type`, `digest` and `accepted` count, whether the node holds its `key` (an `x509-ca`, a
`signing-key` or a `leaf`), its `notBefore` and `notAfter` (an `x509-ca` or a `leaf`), and its
`keyName` (a `named-symmetric-key`). The times are timestamps here. A field a material's type
lacks is absent, so `has()` tells. `storeVersion` is the generation of the secrets file the
materials were cut from. A role can follow the materials a node was given rather than what its
facts hook reports:

```nix
chalkos.orchestration.roles.issuer = cel ''
  "nodeIssuer" in node.materials.materials && node.materials.materials.nodeIssuer.key'';
```

`join.joined` can read it too, as a node that holds materials and answers:

```nix
chalkos.orchestration.join.joined = cel ''
  size(node.materials.materials) > 0 && node.status.acmedb.member'';
```

Besides CEL's standard functions and chalkos's own, as `cidr()` and `ip()`, descriptors have
versions:

| Helper | Gives |
| --- | --- |
| `imageVersion(ref)` | the version of an image reference's tag: `imageVersion("ghcr.io/example/acmedb:v1.37.3")` |
| `version(s)` | a version string as facts report it: `version("1.37.3")` |
| `v.major`, `v.minor`, `v.patch` | its parts, integers |
| `a < b`, `a == b`, … | comparisons by major, minor and patch: `version("1.37.3") < version("1.37.10")` |
| `a.minorsTo(b)` | how many minors `b` is newer than `a`, within one major |
| `string(v)` | the version without its leading `v` |

## Pause at the ready gate

A ready gate checks a rebooted node before the run takes the next one. When the node's boot is
healthy but its service waits on something outside the cluster, such as a router whose upstream
peer is down, a failed run would leave the operator to find out why. With `onTimeout = "pause"`,
the run pauses at the node's ready gate instead: the node stays held on its new image, the record
says Paused with the reason `GateTimeout` and the gate's last answer, and the gates are asked again
once the cluster's health settled. A `ready` phase that pauses names its `timeout`:

```nix
phases.ready = {
  gates = [ (hooks.routing.on on.target { }) ];
  timeout = "10m";
  onTimeout = "pause";
};
```

```text
r1: ready gate routing on r1: RETRY 5s "sessions not established: fabric (eth1) Idle"
run: paused: GateTimeout at a safe point (at r1's ready gate); resumes 30s after the cluster is healthy
```

Pauses longer than `--max-pause` stop the run Paused there, and `chalkctl upgrade --resume` waits
for the node's ready gates again, without another reboot.

## Disruption gates and flags

A gate may be `disruptive`: when its condition holds, it passes only with `--allow-disruption`, and
its reason says why:

```nix
phases.beforeReboot.gates = [
  (hooks.quorum.on (on.anyOf (cel "role.voter && node.name != target.name")) {
    args.excluding = cel "target.name";
    disruptive = {
      when = cel "cluster.nodes.filter(n, n.role.voter).size() < 3";
      reason = cel ''"acmedb loses its quorum while " + target.name + " reboots"'';
    };
  })
];
```

Only gates are disruptive; the build refuses `disruptive` on an action.

Flags are typed values a run sets with `--set`:

```nix
chalkos.orchestration.flags = {
  skipVacuum = { type = "bool"; default = false; help = "upgrade without vacuuming each database first"; };
};
```

```text
$ chalkctl upgrade --set acmedb.skipVacuum=true
```

A flag's `type` is `bool`, `int` or `string`, and its `default` must be of it. Expressions read it
as `flags.skipVacuum`.

## Node health hooks

`health.node` names hooks that chalkd runs on the booting node in the boot's health check. Each
look checks, in this order, that chalkd serves with the node's certificate, then the Go check of
the flavor's plugin; while the plugin has not decided, the node's config must be applied and no
unit of the boot failed instead. The node health hooks run last, one after the other. A hook's
answer decides the check:

| Answer | What the health check does |
| --- | --- |
| `OK` | passes; the next node health hook runs |
| `RETRY` | looks again after the hook's delay, until the boot's health deadline |
| `DENIED` | fails at once; the boot falls back as any unhealthy boot does |

A hook that fails or runs out of time leaves the boot not healthy yet, and the next look asks it
again. A hook has what is left of the boot's health deadline, or its own timeout when that is
shorter.

With a hook `wal-check` that takes the argument `member`:

```nix
chalkos.orchestration.health.node = [
  hooks.local-ready
  { hook = "wal-check"; args.member = cel "node.name"; }
];
```

A hook given alone is a step without arguments. The hooks run before chalkctl or the controller can reach the
node, so they run on the booting node alone: the build refuses an `on` or a `when`. chalkd runs
each as `HookService.Run` runs it for a caller, logging to the journal under the run
`boot-<boot ID>` and the step `health/<node>/<hook>`. The boot health that the node's status
reports may show the hooks' answer of up to 10 seconds ago; the boot's health check and a
config's trial always ask them again.

A `DENIED` answer is the last line of the failed boot's record, which `chalkctl status` shows once
the node fell back:

```text
$ chalkctl status db-2
…
image 5d01a7c3e9b2 (v1.4.0), booted from chalkos_4.efi
upgrade to 9f3e1b0c2d4a (v1.5.0) failed: rolled back to 5d01a7c3e9b2 (v1.4.0)
  …
  health check acmedb/local-ready DENIED acmedb/WAL_CORRUPT "wal segment 0000000A unreadable"
```

## The delivery check

`chalkos.nodeHooks.deliveryCheck` names a hook that chalkd itself calls before a delivery changes
the node. It sees what the node would run and refuses what the flavor must never run with, such
as materials of another kind of node than the config gives it, or a delivery while the flavor's
service is in the middle of a membership change.

```nix
chalkos.hooks.check-delivery = chalkosLib.hook { inherit program; };
chalkos.nodeHooks.deliveryCheck = config.chalkos.hooks.check-delivery;
```

chalkd calls it for each of these, before the image's rules:

| Delivery | `phase` | Hook run from |
| --- | --- | --- |
| `ApplyConfig` to the running image, and its dry run (`dryRun` set) | `apply` | the running image |
| config for the image staged in the inactive slot, and for the image an upgrade writes | `staged` | that image's store |
| an install, from the installer or in place | `install` | the installed image's store |

The hook gets the delivery as its arguments, in the fixed shape of `delivery.chalkos.dev/v1`:
the config the node runs once it is applied and the one it runs now, each with its version and
its documents with their defaults, redacted as the rules see them; the materials the delivery
carries, without keys or secret values; what the node trusts; and whether the node certificate
is replaced. In Go, `hook.DeliveryCheck` declares it, and `hook.Delivery` holds the arguments:

```go
hook.DeliveryCheck("check-delivery", func(ctx context.Context, c hook.Call, d hook.Delivery) hook.Result[hook.DeliveryFacts] {
	if d.Materials != nil && kindOf(d.Materials) != nodeType(d.Config, c.Self) {
		return hook.Denied[hook.DeliveryFacts]("MATERIALS_KIND", "the materials are a %s's", kindOf(d.Materials))
	}
	if busy := agentBusy(ctx); busy != "" {
		return hook.Retry[hook.DeliveryFacts](5*time.Second, "%s", busy)
	}
	return hook.OK(hook.DeliveryFacts{}, "")
}, hook.Reasons("MATERIALS_KIND"))
```

The answer decides the delivery:

| Answer | What chalkd does |
| --- | --- |
| `OK` | goes on; `facts.warnings` join the delivery's warnings |
| `DENIED` | refuses it as a failed precondition with the hook's reason; nothing changed |
| `RETRY` | refuses it with `chalkos.dev/DELIVERY_BUSY` and the delay; chalkctl delivers again after it, for up to 2 minutes |
| the hook fails | refuses it with `chalkos.dev/HOOK_FAILED` |

```text
$ chalkctl config apply db-2
db-2: waiting: acmedb/check-delivery: member db-3 is joining (retry in 5s)
db-2 runs config sha256:4b1f…
```

chalkd holds the node's change lock while the check runs, so the build refuses a delivery check
that writes, takes other arguments than `hook.DeliveryCheck` gives it, or may run longer than 2
minutes.

## Cluster health

`health.cluster` names the hooks that judge the whole cluster. Each runs `on.anyOf`, on the node
the engine picks and pins, or `on.each`, on every node it selects; a cluster health hook has no
target of its own, so the build refuses `on.target`. `expect` is CEL over `facts`, the hooks'
facts merged by top-level field, where the lists of an `on.each` hook's nodes are joined into one:

```nix
chalkos.orchestration.health = {
  cluster = [ (hooks.replication.on (on.anyOf (cel "role.leader")) { }) ];
  expect = cel "facts.voters.all(v, v.lagBytes < 1048576) && facts.leader != ''";
  settle = "2m";
  interval = "10s";
  tolerate.maxUnhealthyNodes = 0;
};
```

A look at health is unhealthy when a hook answers `RETRY` or `DENIED` or fails, when `expect`
does not hold, which gives the reason `chalkos.dev/EXPECT_FAILED`, or when more nodes outside the
run's current wave than `tolerate.maxUnhealthyNodes` are unreachable or run a boot that was not
found healthy, which gives `chalkos.dev/NODES_UNHEALTHY`. `interval` is 10s when unset; `settle`
is how long health must stay OK before the run takes the next node.

A phase declares the degradation it causes with `expectDegraded`: a condition over `facts` and
`target`, and how long it may last. From the phase's start until the cluster settled after the
node, an unhealthy look whose `when` holds does not pause the run:

```nix
chalkos.orchestration.phases.beforeReboot.expectDegraded = {
  when = cel "facts.voters.filter(v, !v.healthy).map(v, v.name) == [target.name]";
  for = "15m";
};
```

The trail says each use, as `db-2: expected degradation: db-2 is not replicating, 2m14s of
15m`. Past `for`, or once `when` no longer holds, the degradation pauses the run as any other.

## Constraints and consistency

A constraint is a CEL rule over `cluster.nodes[i].after`, the image and config each node runs once
the run ends, and its `change`, with a message that says why a run is refused. Nodes outside the
run get `changes` computed from their running state:

```nix
chalkos.orchestration.constraints = [
  {
    name = "one-major-at-a-time";
    rule = cel ''cluster.nodes.all(a, cluster.nodes.all(b,
      version(a.after.change.acmedb.version).major - version(b.after.change.acmedb.version).major <= 1))'';
    message = cel ''"acmedb nodes may differ by one major version at most"'';
  }
];
```

`after.image` and `after.config` follow how far the run goes: `upgrade --until stage` leaves each
node's image and config as they run. A run's node's `after.change.<flavor>` fields compare its
running state with its desired image and config all the same, so the rule above checks the version
an upgrade aims for, and may refuse `--until stage` for a version that no node runs during that
run. A delivery counts every node it names as getting the config, also with `config apply --until
deliver`, which stops after the first node that gets it, so there `after.config` does not promise
what the later nodes run.

Reading a node's running config documents takes the admin role: a status column, a change or any
other expression that reads them, or passes a node whole, makes every run of the descriptor need
it, a reboot included. A config's version does not, as it comes from the node's status.

A consistency rule is a CEL rule over every node's desired documents of a cluster, as that every
node holds the same `Database` spec:

```nix
chalkos.orchestration.consistency = [
  {
    name = "same-database";
    rule = cel ''cluster.nodes.all(n, n.desired.config.documents.filter(d, d.kind == "Database")
      == cluster.nodes[0].desired.config.documents.filter(d, d.kind == "Database"))'';
    message = cel ''"every acmedb node holds the same Database"'';
  }
];
```

## Commands and operations

A flavor's operations are chalkctl commands its images describe, such as writing a kubeconfig or
rebalancing shards. `chalkos.orchestration.commands.names` names the flavor's command, the
first name canonical and the others aliases, and `chalkos.orchestration.operations` holds one
subcommand per operation. chalkctl reads them from the descriptor of the cluster files' images,
so a flavor adds commands without a chalkctl release.

The test images' `chalktest` flavor has one operation, `greet`, which calls the hook `echo` on a
node and prints its message:

```nix
chalkos.orchestration = {
  commands.names = [ "chalktest" "ct" ];
  operations.greet = chalkosLib.operation {
    help = "Echo a greeting on a node of the cluster";
    args.text = lib.mkOption {
      type = lib.types.str;
      default = "hello";
      description = "The greeting.";
    };
    steps = [
      (config.chalkos.hooks.echo.on (chalkosLib.on.anyOf (chalkosLib.cel "true")) {
        args.message = chalkosLib.cel "args.text";
        output = { name = "greeting"; type = "text"; };
      })
    ];
  };
};
```

```text
$ chalkctl run chalktest greet --text hi
hook    echo on n1                                          OK
echoed "hi"
```

`chalkctl chalktest greet` and `chalkctl ct greet` run the same operation; `chalkctl run` is the
form for scripts, since a later chalkctl command of the same name would take the short form over.
The trail lines go to standard error and the outputs to standard output. A trail line names a
hook step by `hook` and the step, as it names an engine step by `issue` or `render`. A hook step's
message follows its `OK` unless the step's text output goes to standard output, which prints the
message instead, once for the step or, for `on.each`, once per node as `<node>: <message>`.

### Arguments and steps

An operation's `args` are `lib.mkOption`s of type `bool`, `int`, `str`, `listOf str` or
`chalkosLib.types.duration`, and each becomes a flag: the argument `maxMoves` is `--max-moves`, and
CEL reads it as `args.maxMoves`. Its default and description are the flag's. Every operation also
takes chalkctl's node flags, `--timeout` and `--overwrite`, so no argument or output may take one
of those names.

The steps run in order, and a later step reads an earlier one as `steps.<name>`. A step has one of
three kinds:

- A hook step, `hooks.<name>.on (on.anyOf …) { … }`, calls a hook on the first node, by name, that
  its CEL selects and that answers, or with `on.each` on every node it selects. `on` sees each
  node's desired documents and the roles they declare, with empty status: an operation runs
  without a facts sweep. `steps.<name>` is the hook's facts. A `RETRY` asks again after the hook's
  delay; a `DENIED` ends the operation. `--timeout`, 10 minutes by default, bounds the whole
  operation, every step included.
- `on.engine.issue` issues a leaf from a managed `x509-ca` material of the cluster, from the
  material's new value once every node accepts it during a rotation. `steps.<name>` holds `cert`,
  `key` and `ca`, each PEM.
- `on.engine.render` renders a Go `text/template`, which the descriptor carries as text, with
  values given by CEL. `steps.<name>` is the text. Besides `text/template`'s own functions, the
  template has `base64`, which encodes a value as standard base64, as a kubeconfig's
  `certificate-authority-data`, `client-certificate-data` and `client-key-data` take PEM:
  `{{ base64 .credential.cert }}`.

The CEL of an operation's steps sees `args`, `steps` (each by its name, as `steps.credential`),
`materials.<name>` (an `x509-ca`'s `cert` and `trust`, a `signing-key`'s `publicKey`),
`config.documents` (the first node's desired documents by kind, a kind that appears once as its
document), `cluster.name`, `endpoints` (the `Endpoint` documents by name, each with `urls` by port
name) and `flags`. `chalkosLib.cel.endpointURL` gives the URL of an `endpointRef`. `trust` holds
every certificate the cluster trusts for the CA: during a rotation, once every node accepts the new
one, the new one beside the old, so a file rendered then keeps trusting servers through the switch
and the finish. `cert` is the current certificate alone, which a rotation replaces at the switch,
so a file that should outlast a rotation renders `trust`. A hook step's `on` sees
`node` and `role` besides. An operation that calls a write hook raises the cluster's fence before
its first call, as `chalkctl node hook` does.

An operation with an `issue` step needs the secrets file. The others run with a client file too,
of the highest role their hooks need, as the operation's help says, and the node checks each
hook's role.

### Outputs

A step's `output` gives what it holds as `credential`, `table`, `text` or `json`: a hook step's
message is its text and its facts its table or JSON, a render step's text all of them. A table is
a list of objects, or an object of one list, as a hook's facts give one. Its columns keep the
order of the fields of the hook's rows, which the facts' schema names in `x-chalkos-order`; a
property the schema does not order follows them, sorted. An output with `file` is
written to the file's default path, or to the path of its flag, `--<name>`, with the file's mode,
0600 for a credential and 0644 for another output when the descriptor gives none. Without
`--overwrite` the file is created anew, so an existing one stays, also one another run created
meanwhile. `-` writes it to standard output.

The output of an `issue` step, and of a `render` step whose values read an issued leaf or a
render of one, is of type `credential`, which the build checks. A credential is written to a file
only, unless the operator names `-`, and never reaches the trail: the trail holds the SHA-256 of
an issued certificate, and a hook step whose output is a credential leaves its message out.

```nix
chalkos.orchestration.operations.kubeconfig = chalkosLib.operation {
  help = "Write an admin kubeconfig";
  args = {
    user = lib.mkOption { type = lib.types.str; default = "admin"; };
    validity = lib.mkOption { type = chalkosLib.types.duration; default = "8h"; };
  };
  steps = [
    (chalkosLib.on.engine.issue {
      name = "credential";
      from = "ca";
      subject.commonName = chalkosLib.cel "args.user";
      validity = chalkosLib.cel "args.validity";
    })
    (chalkosLib.on.engine.render {
      template = ./kubeconfig.tmpl;
      values = {
        endpoint = chalkosLib.cel.endpointURL "config.documents.Cluster.spec.endpoint";
        ca = chalkosLib.cel "materials.ca.trust";
        credential = chalkosLib.cel "steps.credential";
      };
      output = { name = "kubeconfig"; type = "credential"; file = { default = "kubeconfig"; mode = "0600"; }; };
    })
  ];
};
```

```text
$ chalkctl run acmedb kubeconfig --user alice --secrets lab.age
issue   credential from lab/ca, CN=alice, 8h                OK  sha256:0c4e5a71d2f3… (credential, redacted)
render  kubeconfig                                          OK
wrote kubeconfig (mode 0600)
```

### Outputs that derive from materials

An operation's `derivesFrom` names the managed materials its outputs are made from: an `x509-ca`
it issues from or whose certificates it renders, a `signing-key` whose public key it renders. A
rotation of one of them makes the outputs stale, so the caller that keeps them runs the operation
again: chalkctl from its outputs record, the chalkos controller from the `Operation` that ran it.
`chalkosLib.operation` fills `derivesFrom` with the `from` of every `issue` step when it is left
out, so the kubeconfig above derives from `ca` without saying so. A list given replaces the
computed one, and may name more materials than the steps read, as one a hook step renders a file
from:

```nix
chalkos.orchestration.operations.kubeconfig = chalkosLib.operation {
  help = "Write an admin kubeconfig";
  # The client certificate is issued from ca and the file trusts ca's certificates, so a
  # rotation of ca makes the kubeconfig stale.
  derivesFrom = [ "ca" ];
  args = { /* as above */ };
  steps = [ /* as above */ ];
};
```

The descriptor carries the list beside the steps:

```json
"kubeconfig": {
  "help": "Write an admin kubeconfig",
  "args": { … },
  "derivesFrom": ["ca"],
  "steps": [ … ]
}
```

Each run records the versions of these materials it read: the SHA-256 fingerprint of the value that
issues, and those of the values trusted for it. An output is stale when the versions its last
successful run recorded differ from the secrets'. The versions change twice in a rotation: when
every node applied the accept phase, from which the new value issues and `trust` holds both, and at
the finish, which drops the old value from `trust`. Only the first makes a rotation's finish wait,
because an output issued by the old value stops working there. The second is cleanup: the output
works, and trusts a value the cluster no longer uses.

The image's build refuses an operation whose `derivesFrom` cannot be kept:

| Check | Message |
| --- | --- |
| each name is an `x509-ca` or `signing-key` material the image declares | `operations.kubeconfig.derivesFrom[0]: "kubeCA" is no x509-ca or signing-key material of the image` |
| every `issue` step's `from` is listed | `operations.kubeconfig.steps[0].issue.from: "ca" is not in derivesFrom` |
| every `materials.<name>` a step's CEL reads is listed | `operations.kubeconfig.steps[1].render.values.ca: reads materials.ca, which derivesFrom does not list` |
| no step calls a write hook | `operations.rotate-ingress.derivesFrom: the operation calls ingress-reload, a hook that writes; an operation with derivesFrom is run again on its own and must only read` |

The third check applies to every operation, with or without `derivesFrom`, so an operation that
reads a material always says so. The fourth keeps a refresh safe: a caller runs the operation again
whenever a rotation makes its outputs stale, outside any run of the cluster, so it may only read.
An operation that installs what it issues on the nodes belongs in a rotation's hooks instead.

### How chalkctl finds a flavor's commands

chalkctl resolves `chalkctl <word> <operation>` in this order:

1. A chalkctl command of the name wins. A descriptor whose `commands.names` holds one of
   `apply`, `client`, `completion`, `config`, `disks`, `gen`, `help`, `image`, `install`, `logs`,
   `node`, `recovery-key`, `rotate`, `run`, `runs`, `secrets`, `secureboot`, `status`, `storage`,
   `upgrade`, `validate` or `version` fails the image's build.
2. A name of a flavor of the cluster files' images, of the cluster `-c` or `$CHALKOSCLUSTER`
   names when several clusters carry the flavor. A name two flavors claim is dropped for both,
   with a warning; their other names still work. `chalkctl run <flavor>` takes a flavor's name also when
   it is a chalkctl command's.
3. Without such a flavor, and with `--address NODE=ADDR`, the descriptor of the image that node
   runs. An operation of it that issues from the cluster's CA is refused: a node never decides
   what chalkctl issues.
4. Otherwise `unknown command`, which names the flavors chalkctl found, after a warning for each
   cluster file or image chalkctl could not read.

chalkctl keeps every descriptor it reads under `$XDG_CACHE_HOME/chalkos/descriptors`, by digest.
The help and completion list the flavors under "Flavors (from the cluster's images)" from an image
directory, or from the cache for an image in a registry or a directory that is gone, so they read
no registry and dial no node. A command line that names a flavor or `run` reads an image a tag
names from its registry first, since the tag may have moved, and falls back to the cache when the
registry fails. An image a digest pins is read once, also when it carries no descriptor. The root command takes no `--file`: its help finds the cluster files through
`$CHALKOSFILE` or `chalkos.yaml` in the current directory.

The build checks an operation as it checks the rest of the descriptor: its hooks and their
arguments, that an `issue` step names an `x509-ca` material of the image's `secrets.json`, the
names of arguments and outputs, the output types, `derivesFrom`, and every expression's type,
including that `steps.<name>` names an earlier step.

## Remove, revoke, bootstrap and join

The `remove` and `revoke` phases let the flavor's own software follow chalkos's: a node leaves the
cluster's membership before its name is retired, and a retired name is refused by the cluster as
well as by chalkd. Both run their actions as a phase's: `on.target` (the node removed),
`on.anyOf` or `on.each`, a `RETRY` asked again after its delay, a `DENIED` of a `done` reason
counted as `OK`, and any other `DENIED` or a failed hook stopping the command.

```nix
chalkos.orchestration.phases = {
  remove.actions = [
    (hooks.drain.on (on.anyOf (cel "role.coordinator && node.name != target.name")) { args.node = cel "target.name"; })
    (hooks.leave.on on.target { when = cel "role.coordinator"; })
  ];
  revoke.actions = [
    (hooks.refuse-name.on (on.anyOf (cel "role.coordinator")) {
      when = cel "entry.retired";
      args.node = cel "entry.name";
    })
  ];
};
```

A revoke phase that fails leaves the revocation pending in the secrets file, and the cluster's next
command runs it again first.

`bootstrap` and `join` describe how the cluster comes up from nothing: `bootstrap.select` picks the
node that initializes it, the first by name, its `actions` run there, `done` names the reasons of
a `DENIED` that counts as initialized already, and `clusterId`, CEL over `steps`, gives the ID the
secrets file records as the cluster's `initialized`. `clusterIdOf`, CEL over a running `node`, gives
the ID a node reports. `join.order` lists the waves in which the other nodes get their materials,
`join.joined` holds once a node joined, within `join.timeout` (20 minutes), `countsForQuorum` says
whether a joining node counts, `expectDegraded` is the degradation a join causes, and `endpoints`
names the Endpoint documents that must answer before a wave's materials go out. The build checks
them.

`chalkctl config apply` of a cluster runs them before it delivers config, under the cluster's run
lock and a fence of its own:

1. A cluster the secrets file does not record as initialized is bootstrapped: the first node by
   name that `select` takes gets its materials, the `actions` run on it, and the ID `clusterId`
   gives is recorded as `clusters.<cluster>.initialized`. A `DENIED` of a `done` reason counts as
   bootstrapped.
2. A cluster recorded as initialized is checked: the first node whose facts give an ID through
   `clusterIdOf` must give the recorded one. Another ID stops the command, as a cluster created
   again behind the secrets file's back, and so does a cluster none of whose nodes answers.
   chalkctl never bootstraps an initialized cluster again.
3. Every node that holds no materials joins, wave by wave: once the endpoints answer, each node
   of the wave gets its materials, at most `maxParallel` at once, and the next one goes once
   `joined` holds for it, within `timeout`. A node that does not answer yet, as one installed just
   before that still boots into its installed system, is waited for, within `timeout` too.

```text
$ chalkctl config apply --cluster lab
bootstrap lab on node1
  materials node1
  bootstrap on node1: OK "etcd cluster 8f3a1c62d0e94b17"
  store     lab initialized, cluster ID 8f3a1c62d0e94b17
endpoint  api answers
  materials node2
join node2: joined
  materials node3
join node3: joined
```

`joined` and `clusterIdOf` read `node.status.<flavor>`, the answer of the descriptor's `facts`
hook. `chalkctl install` delivers no materials, so a node installed into such a cluster waits
for its join. A simulation scenario with a run of `kind: bring-up` runs the bring-up against
simulated nodes. Its trail names, before each delivery, the materials the node receives with
their keys as the descriptor's roles cut them, so a share that goes to the wrong role shows; the
trail of the `chalktest` image's:

```text
bootstrap lab on node-1
  keys      node-1: chalktestToken, fixtureCA, fixtureKey
  materials node-1
  echo on node-1: OK ""
  store     lab initialized, cluster ID node-1
  keys      node-2: chalktestToken, fixtureCA, fixtureKey
  materials node-2
join node-2: joined
bring-up done
```

## Rotations

`chalkctl rotate <cluster>/<target>` rotates a material, or a group of materials, that the
flavor's images declare in `chalkos.secrets`. Without an entry in `rotations`, the target rotates
generically: each phase delivers every holder its materials, one node at a time, and the finish
waits only for stale outputs. An entry says what else each phase does, through the flavor's hooks,
and what the finish waits for:

| Field | Meaning |
| --- | --- |
| `each` | CEL over `node` and `role`: the nodes that take each phase one at a time, in the order chalkctl passes them, coordinators first; every node when unset |
| `before` | a read hook that must answer `OK` on a node before its turn |
| `hooks` | hooks that run on a node in its turn, after its materials are delivered; a `RETRY` is asked again after its delay |
| `gate` | a read hook that must answer `OK` on a node before it counts and the next node's turn comes |
| `refresh` | a hook on `on.anyOf` or `on.each` that runs once every node applied the refresh |
| `finishAfter` | CEL over `cluster` and `rotation` giving a duration: the finish waits that long after the switch |
| `finishGuards.<name>` | a read hook on `on.anyOf` or `on.each` that the finish waits for until it answers `OK`, with `expectWithin`, `timeout`, `refreshOnRetry` and `overridable` |

The nodes `each` leaves out still get their materials in every phase, side by side, once the nodes
in turn are through. A node's hooks run only when its materials change, so in the accept, the
switch and the finish; the refresh, which delivers no new value, runs `refresh` instead. `gate`
and `before` answering `RETRY` or `DENIED` keep the rotation waiting for the node, until
`chalkctl rotate --timeout`. A hook of `hooks` that answers `DENIED`, or fails, stops the rotation
at the node; `chalkctl rotate <target> --resume` continues it. `done` works as in phases.

A rotation runs every phase and stops only at a node that stops it or at the guards of its finish.
What has to happen before the old value goes, such as replacing files it issued or restarting what
holds it, is a guard that holds the finish until it is done.

### Finish guards

A guard is a condition the finish waits for, because the finish removes the old value. The driver
asks every guard at once and reports each one that holds. A guard is of one of three kinds:

| Kind | Name | Comes from | Passes |
| --- | --- | --- | --- |
| Time | `clientCertificates` (the cluster CA's), `finishAfter` | the switch's time plus a duration | at that time |
| Hook | the key under `finishGuards` | a read hook on the nodes | once the hook answers `OK`, on every node for `on.each` |
| Outputs | `outputs` | the caller's tracked outputs of the rotated materials | once none of them is stale |

`finishAfter` is evaluated at each call, over the documents of the nodes as they are then, so a
token lifetime raised after the switch counts. The Outputs guard needs no entry: the driver adds it
for every rotation of materials, and it holds while an output of an operation whose
[`derivesFrom`](#outputs-that-derive-from-materials) names a rotated material is stale.

A Hook guard's hook answers one of three ways, and a hook that does not answer counts as a fourth.
None of them fails the rotation: a guard reports a state, where a phase's `gate` that answers
`DENIED` stops the phase.

| Answer | Meaning | The guard | chalkctl prints |
| --- | --- | --- | --- |
| `OK` | the condition holds | passes | nothing |
| `RETRY` | the cluster gets there on its own: pods restart, clients renew tokens | holds, asked again after the hook's delay | `tokensCurrent (tokens-current on cp1): RETRY "…"` |
| `DENIED` with a reason | someone must act first, as the message says | holds | `podsRestarted (pods-restarted on cp1): DENIED NEEDS_RESTART "…"` |
| the hook failed, ran out of time, or reached no node | unknown | holds as `UNANSWERED` | `encryptedCurrent (encrypted-current on cp1): UNANSWERED: cp1: hook failed: …` |

Four settings shape a guard:

- `expectWithin`, a duration, is how long after the refresh was applied the guard usually passes.
  Past it the guard is reported overdue, and still holds.
- `timeout` bounds one call of the hook, one minute when unset and at most `chalkctl rotate
  --timeout`. A call that runs out of time holds the guard as `UNANSWERED`.
- `refreshOnRetry` runs the rotation's `refresh` again after a `RETRY`, at most once per
  `--timeout`, for a guard that waits for what the refresh started.
- `overridable`, true by default, says whether `--finish-now` and an `Operation`'s
  `spec.rotate.finishNow` pass the guard. Set it to false for a guard that keeps data readable:
  `--finish-now` then asks it like any other, and the finish waits until it answers `OK`.

The guard's hook sees the CEL of the rotation's steps. `rotation.switched` and
`rotation.refreshed` are when the switch and the refresh were applied, so a hook can tell what
started before the switch. A flavor whose kubelets renew service-account tokens, and whose
encryption key protects stored objects, declares:

```nix
chalkos.orchestration.rotations = {
  serviceAccountKey = {
    each = cel "role.coordinator";
    refresh = hooks.restart-addons.on (on.anyOf (cel "role.coordinator")) { };
    finishAfter = cel "duration('1h')";
    finishGuards.tokensCurrent =
      hooks.tokens-current.on (on.anyOf (cel "role.coordinator")) {
        args.since = cel "string(rotation.switched)";
      }
      // {
        expectWithin = "2h";
      };
  };
  encryptionKey = {
    refresh = hooks.reencrypt.on (on.anyOf (cel "role.coordinator")) { };
    finishGuards.encryptedCurrent = hooks.encrypted-current.on (on.anyOf (cel "role.coordinator")) { } // {
      refreshOnRetry = true;
      overridable = false;
      timeout = "5m";
    };
  };
};
```

The descriptor carries each guard as a step with its settings:

```json
"finishGuards": {
  "tokensCurrent": {
    "hook": "tokens-current",
    "on": { "anyOf": "role.coordinator" },
    "args": { "since": "string(rotation.switched)" },
    "expectWithin": "2h"
  }
}
```

A guard's hook is an ordinary read hook, as [Write a hook](write-a-hook.md) describes. It answers
`DENIED` for what only someone can fix and `RETRY` for what passes on its own:

```go
type tokensArgs struct {
	Since time.Time `json:"since"`
}

// tokensCurrent answers whether every client holds a token of the new key: a token Secret that
// nothing signs again needs someone; a pod's projected token is renewed by its kubelet.
func tokensCurrent(ctx context.Context, _ hook.Call, a tokensArgs) hook.Result[hook.None] {
	t, err := client.Tokens(ctx, a.Since)
	if err != nil {
		return hook.Retry[hook.None](30*time.Second, "tokens: %v", err)
	}
	switch {
	case len(t.Secrets) > 0:
		return hook.Denied[hook.None]("RECREATE", "%d Secrets hold tokens of the old key that nothing signs again; recreate them: %s",
			len(t.Secrets), strings.Join(t.Secrets, ", "))
	case len(t.Pods) > 0:
		return hook.Retry[hook.None](max(time.Until(t.RenewedBy), time.Second), "%d pods may hold tokens of the old key until %s, when their kubelets renew them",
			len(t.Pods), t.RenewedBy.UTC().Format(time.RFC3339))
	}
	return hook.OK(hook.None{}, "every pod's token and every token Secret is of the new key")
}
```

It is served with `hook.Read("tokens-current", tokensCurrent, hook.Reasons("RECREATE"))`.

### What chalkctl does at the guards

chalkctl keeps asking while every guard that holds can pass on its own within `--timeout`: a Hook
guard that answered `RETRY`, or a Time guard whose time comes sooner. Otherwise it prints each guard
and how to go on, and exits with status 0:

```text
$ chalkctl rotate lab/tokenKey
…
lab/tokenKey: every node applied the refresh phase
rotation lab/tokenKey: the finish waits for 4 guards:
  finishAfter: the old value is in use until 2026-12-09T11:16:13Z, 1h0m0s after the switch
  encryptedCurrent (encrypted-current on cp1): UNANSWERED: cp1: hook failed: etcd is unreachable
  podsRestarted (pods-restarted on cp1): DENIED NEEDS_RESTART "1 pod started before the switch: default/report-7c9f5d-x2lq"
  tokensCurrent (tokens-current on cp1): RETRY "14 pods may hold projected tokens of the old key until their kubelets renew them"
chalkctl rotate lab/tokenKey --resume finishes the rotation once they pass; --finish-now finishes it now.
```

`--finish-now` passes the overridable guards without asking them and names them; it asks the others,
which still hold:

```text
$ chalkctl rotate lab/tokenKey --finish-now
rotation lab/tokenKey: the finish waits for 1 guard:
  encryptedCurrent (encrypted-current on cp1): UNANSWERED: cp1: hook failed: etcd is unreachable
encryptedCurrent cannot be overridden. chalkctl rotate lab/tokenKey --resume finishes the rotation once they pass.

$ chalkctl rotate lab/tokenKey --finish-now
rotation lab/tokenKey: --finish-now passes 3 guards without waiting for them:
  finishAfter: the old value is in use until 2026-12-09T11:16:13Z, 1h0m0s after the switch
  podsRestarted: not asked
  tokensCurrent: not asked
lab/tokenKey: the finish phase
…
rotation lab/tokenKey is finished: every holder has the new value only; …
```

[What does the finish wait for?](../operate/secrets.md#what-does-the-finish-wait-for) shows the
operator's side, the Outputs guard's refresh commands included.

### How the controller reports guards and stale outputs

The chalkos controller runs a rotation as an `Operation` of `spec.rotate`, and a flavor operation as
one of `spec.run`. While a rotation waits at its guards, the Operation is `Paused` and holds no
Lease, and its status lists every guard that holds, with `asked`, when the guards were last asked:

```yaml
# An Operation of fleet.chalkos.dev/v1alpha1
metadata: {name: prod-cas-2026-12, namespace: site}
spec:
  clusterRef: {name: prod}
  rotate: {target: cas}
status:
  phase: Paused
  operation: rotate prod/cas
  rotation:
    target: prod/cas
    begun: "2026-12-09T10:14:02Z"
    phase: refresh
    applied: true
    asked: "2026-12-09T10:31:40Z"
    guards:
      - kind: Outputs
        name: outputs
        reason: 1 output derived from ca was issued by the old value, which the finish stops trusting
        overridable: true
        outputs: [Operation site/alice-kubeconfig]
      - kind: Hook
        name: podsRestarted
        reason: '1 pod started before the switch: default/report-7c9f5d-x2lq'
        answer: DENIED NEEDS_RESTART
        overridable: true
        overdue: true
```

A Time guard carries `until`. Setting `spec.rotate.finishNow` passes the overridable guards, as
`--finish-now` does, also when the Operation is created; once set it stays set.

A run Operation of an operation with `derivesFrom` records what its last successful run read:
`materials`, the versions, `expires`, when the first certificate it issued expires, and
`refreshed`, when the controller last ran it again for stale outputs. The condition `Stale` turns
`True` once a rotation changed one of the materials, and the controller runs the operation again.
The phase stays `Succeeded` throughout:

```yaml
status:
  phase: Succeeded
  operation: run acmedb/kubeconfig on prod
  outputs:
    kubeconfig: {secretRef: {name: alice-kubeconfig}}
  materials:
    - name: ca
      issuer: sha256:5b1d0e2a9c41
      trust: [sha256:5b1d0e2a9c41]
  expires: "2026-12-20T09:00:00Z"
  conditions:
    - type: Stale
      status: "True"
```

### The fixture's rotation

The test images' `chalktest` flavor declares the group `fixture` and its rotation:

```nix
chalkos.secrets = {
  materials = {
    fixtureCA = { type = "x509-ca"; subject.commonName = "chalktest fixture"; group = "fixture"; };
    fixtureKey = { type = "random"; group = "fixture"; };
  };
  shares = [ { to = cel "true"; key = [ "fixtureCA" "fixtureKey" ]; } ];
};

chalkos.orchestration.rotations.fixture = {
  hooks = [ hooks.settle ];
  gate = hooks.echo.on on.target { args.message = cel "rotation.phase"; };
  finishAfter = cel "duration('10m')";
  finishGuards.echoed = hooks.echo.on (on.anyOf (cel "true")) { args.message = cel "'finish'"; } // {
    expectWithin = "10m";
  };
};
```

`chalkctl rotate lab/fixture` then runs `settle` on each node after its delivery and waits for
`echo` on it, and finishes ten minutes after the switch, once `echo` answers `OK` on a node. The
ten minutes end within the default `--timeout`, so chalkctl waits for them and finishes in the same
command. Each hook call names the rotation's run, `rotate-<cluster>-<target>-<begin>`, and its
step, `<phase>/<field>`, so a write hook called again in the same phase gets the answer it gave,
replayed.

A rotation the descriptor of a running rotation no longer matches, as one whose materials an image
change regrouped since it began, continues generically. A cluster whose nodes run images with
different descriptors does not rotate a material until they run one image.

## Plan hooks

A `plan` hook splits an upgrade or a delivery into stages. The engine calls it for each flavor of
the run whose descriptor names one, after the run took its fence, and again when `--resume`
continues the run; a `RETRY` answer is asked again after its delay. For an upgrade it runs on the
first coordinator, by name, whose running image carries the descriptor the run follows: the same
descriptor and hook table, compared by digest, though the image's root hash may differ from the
target's. Without one, it runs on the first coordinator the run upgrades, where the engine staged
the target image first, with `staged: true`. A delivery's runs from the running image of the first
coordinator, by name.
[Upgrades](../how-it-works/node/upgrades.md#stages-from-a-plan-hook) says which node it runs on.

```nix
chalkos.hooks.plan = chalkosLib.hook { inherit program; role = "reader"; };
chalkos.orchestration.plan = hooks.plan;
```

The hook gets every node of the flavor that the run read, by name, with what it runs, what the
run gives it, and its facts hook's answer, and the run's `flags`: the descriptor's flags, at the
values `--set` gave them or else their defaults, as the descriptor's expressions read them as
`flags`:

```json
{"nodes": {
  "db-1": {
    "running": {"config": {"version": "4f1c…", "documents": []}, "image": {}},
    "desired": {"config": {"version": "", "documents": [{"apiVersion": "acme.dev/v1", "kind": "Database", "name": "main", "spec": {"version": "2.4.0"}}]}, "image": {}},
    "status": {"member": true, "leader": true, "lagBytes": 0}
  }
},
"flags": {"allowDowngrade": false}}
```

The desired documents come from the cluster files chalkctl reads. The running config is its
version alone, from the node's status, unless an expression of the descriptor reads the running
documents: reading them takes the admin role, and the run then gives them to the hook too.

A Go hook types the documents' `spec` as `any`, which `pkg/hook` accepts as any JSON value. The
hook answers `OK` with the stages as its facts:

```json
{"stages": [
  {"name": "wal-format", "select": "true", "image": "running",
   "config": {"patches": [{"kind": "Database", "name": "main", "patch": {"spec": {"walFormat": 7}}}]},
   "versions": {"wal": 7}, "done": "cluster.nodes.all(n, n.status.acmedb.walVersion == stage.versions.wal)"},
  {"name": "replicas", "select": "!role.leader", "image": "desired", "config": "desired",
   "versions": {"wal": 7}, "requires": "cluster.nodes.all(n, n.status.acmedb.member)"},
  {"name": "leader", "select": "role.leader", "image": "desired", "config": "desired",
   "versions": {"wal": 7}, "done": "cluster.nodes.all(n, n.status.acmedb.walVersion == stage.versions.wal)"}
]}
```

| Field | Meaning |
| --- | --- |
| `name` | the stage's name in the record and the trail; `rest` is the engine's |
| `select` | CEL: the run's nodes the stage takes; a node may be in several stages |
| `order` | the stage's waves, as the descriptor's `order`; the descriptor's when unset |
| `image` | `desired`, which only an upgrade gives, or `running` |
| `config` | `desired`, or `{"patches": [{kind, name, patch}]}`: RFC 7386 merge patches on the node's running documents; a stage on the running image needs one |
| `requires` | CEL that must hold when the stage starts, else the run fails |
| `done` | CEL that, when it holds as the stage starts, skips the stage; its nodes go through the rest stage |
| `versions` | values `requires` and `done` read as `stage.versions` |

The engine checks the answer as it reads it. An unknown field, a stage without a name, `select` or
`image`, or an expression that does not compile fails the run and names the stage. So does a stage
the engine doesn't deliver:

- a desired image in a delivery: `chalkctl upgrade` installs images;
- a desired image with merge patches: give the image with the desired config;
- the running image without config, which changes nothing;
- config alone in an upgrade that withholds config, as below the admin role.

A stage with merge patches gives each node the documents it runs, with each patch merged into the
document of its kind and name. Documents whose values the node doesn't show, as a `Secret`, come
from the cluster files, and a patch of one, or of a document the node doesn't run, fails the
node's delivery. The node checks the result like any config. A stage on the running image delivers
config without a reboot, through the `beforeDelivery` and `delivered` phases; one with the desired
image upgrades its nodes.

A `DENIED` refuses the run with the hook's reason and message before any node changes, except
that a node the engine staged the target image on for planning keeps it staged. A downgrade the
flavor doesn't support is refused so:

```go
func plan(ctx context.Context, c hook.Call, a planArgs) hook.Result[planFacts] {
	if downgrade(a) {
		return hook.Denied[planFacts]("DOWNGRADE_UNSUPPORTED", "acmedb 2.4 → 2.3 is a downgrade, which the WAL format does not allow")
	}
	return hook.OK(stagesFor(a), "")
}
```

## Status

A flavor's section of `chalkctl status`, and its tab on the console, come from a read hook the
descriptor names as `status.hook`. The hook answers facts of the display schema
`status.chalkos.dev/v1`, which chalkos owns: a list of blocks, each a line with an optional table
under it and a `problem` flag. chalkctl and the console render the blocks of every flavor the same
way, so a flavor ships no rendering code.

What readers must not see goes into a second hook of the admin role, named as `status.admin`.
chalkctl calls it only with an admin certificate, such as the one it issues from the secrets file,
and adds its blocks after those of `status.hook`. The console runs as root and always calls it.

```nix title="modules/acmedb.nix"
{ chalkosLib, config, pkgs, ... }:
let
  hooks = config.chalkos.hooks;
  program = pkgs.callPackage ./hooks { };
in
{
  chalkos.hooks = {
    status = chalkosLib.hook { inherit program; role = "reader"; };
    status-admin = chalkosLib.hook { inherit program; role = "admin"; };
  };
  chalkos.orchestration.status = {
    hook = hooks.status;
    admin = hooks.status-admin;
  };
}
```

A hook written in Go answers a `display.Status` of `pkg/hook/display`, whose schema `Describe`
derives:

```go
hook.Read("status", func(ctx context.Context, c hook.Call, _ hook.None) hook.Result[display.Status] {
	voters, err := readVoters(ctx)
	if err != nil {
		return hook.OK(display.Status{Blocks: []display.Block{
			{Line: "replication: unknown: " + err.Error(), Problem: true},
		}}, "")
	}
	s := display.Status{Blocks: []display.Block{{Line: "leader: " + voters.Leader}}}
	table := &display.Table{Columns: []string{"VOTER", "LAG"}}
	for _, v := range voters.List {
		table.Rows = append(table.Rows, []string{v.Name, strconv.FormatInt(v.LagBytes, 10)})
	}
	s.Blocks = append(s.Blocks, display.Block{Line: "replication:", Table: table, Problem: voters.Lagging()})
	return hook.OK(s, "")
}),
```

Its facts on a node whose voter `db3` lags:

```json
{"blocks": [
  {"line": "leader: db1"},
  {"line": "replication:",
   "table": {"columns": ["VOTER", "LAG"], "rows": [["db1", "0"], ["db2", "0"], ["db3", "73400320"]]},
   "problem": true}
]}
```

`chalkctl status` prints the blocks after the output table, each table under its line and
indented, and names each problem block in the summary line by its line, without the colon that
ends it:

```text
$ chalkctl status db3
db3: 1 problem: replication
...
leader: db1
replication:
  VOTER  LAG
  db1    0
  db2    0
  db3    73400320
certificates:
...
```

A status hook that fails, answers `RETRY` or `DENIED`, or gives facts that are not of the display
schema shows as `<flavor> unknown: <error>` after the blocks read before it, and counts as the
problem `<flavor> unknown`. `chalkctl status -o json` prints the blocks as `flavorStatus`.

A hook in another language declares the display schema as its facts schema, word for word but
for `x-chalkos-order`, which the image's build leaves out when it compares the two:

```json
{"type": "object", "additionalProperties": false, "required": ["blocks"],
 "properties": {"blocks": {"type": ["array", "null"], "items": {
   "type": "object", "additionalProperties": false, "required": ["line"],
   "properties": {
     "line": {"type": "string"},
     "problem": {"type": "boolean"},
     "table": {"type": "object", "additionalProperties": false, "required": ["columns", "rows"],
       "properties": {
         "columns": {"type": ["array", "null"], "items": {"type": "string"}},
         "rows": {"type": ["array", "null"], "items": {"type": ["array", "null"], "items": {"type": "string"}}}}}}}}}}
```

The `chalktest` fixture flavor of chalkos's test images declares both hooks, in
`modules/testing/hooks.nix` and `test/fixtures/hooks/fixture`.

## Next steps

- [Write a hook](write-a-hook.md) shows the hooks this page orchestrates, and how to run one on a
  node with `chalkctl node hook`.
- [Test orchestration](test-an-extension.md#test-orchestration) runs a descriptor and its hooks
  against a fake cluster and compares the run's trail with a golden file.
- The [extension API](../reference/extension-api.md#orchestration) lists every option.

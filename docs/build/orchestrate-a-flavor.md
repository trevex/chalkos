---
title: "Orchestrate a flavor"
description: "Tell the engine how to upgrade and reconfigure a flavor's nodes: roles, waves, phases, health and constraints, written in Nix and checked when the image builds"
---

# Orchestrate a flavor

This tutorial is for a flavor author who has written hooks, as [Write a hook](write-a-hook.md)
shows, and now tells chalkctl and the chalkos controller when to call them. At the end the flavor's image carries an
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

## Read the descriptor

The descriptor above says, element by element:

| Element | What it says for acmedb |
| --- | --- |
| `facts` | the `facts` hook tells, on each node, whether it is a voter and whether it leads; CEL reads it as `node.status.acmedb` |
| `roles` | a node whose facts say `member` is a `voter`, and the one that leads is the `leader` |
| `order` | the voters that do not lead change first, one at a time, and the leader last |
| `health` | a booting node is healthy once `local-ready` answers OK; the cluster is healthy while every voter lags less than 1 MiB behind the leader, and a run waits 2 minutes of health before each wave |
| `phases.beforeReboot` | before a node reboots, another voter's `quorum` hook confirms the cluster keeps its quorum, and a leader hands its role to another voter; a gate that keeps refusing for 10 minutes pauses the run |
| `phases.ready` | after the reboot, the node's `caught-up` hook confirms it caught up before the next node goes |

[Orchestration descriptor](../reference/orchestration.md) lists every element, what a run does with
each, and the CEL each expression sees.

## Build the image

The image carries the descriptor as `/etc/chalkos/orchestration.json`, and its hooks as
`/etc/chalkos/hooks.json`, once every check passed. The image's build runs each hook program's
`Describe` in the build sandbox, then `chalkd orchestration check`. A misspelt argument or a fact a
hook does not give fails the build and names the option:

```text
$ nix build .#images.db-metal
error: builder for '/nix/store/…-chalkos-orchestration.drv' failed with exit code 1;
  chalkos.orchestration.health.expect: ERROR: <input>:1:22: undefined field 'lag'
   | facts.voters.all(v, v.lag < 1048576)
   | .....................^
  chalkos.orchestration.phases.beforeReboot.gates[0]: hook quorum takes no argument "exclude"
    (it takes: excluding)
```

[Checks at build](../reference/orchestration.md#checks-at-build) lists every check.

## Watch a run

`chalkctl upgrade` plans from the descriptor of the images the nodes get. The three voters change
one at a time, the leader `db-3` last:

```console
$ chalkctl upgrade --secrets=db.json
upgrading acmedb-metal on metal to <new>: db-1, db-2, db-3
db-1: installing <new>
db-1: installed <new>, staged as .staged-chalkos_2.efi
db-1: beforeReboot gate quorum on db-2: OK "2 of 3 voters stay up"
db-1: activated <new>, which boots next as chalkos_2+3.efi
db-1: rebooting into <new>
db-1: ready gate caught-up on db-1: RETRY 5s "behind by 2 MiB"
db-1: ready gate caught-up on db-1: OK ""
db-1: runs <new>, found healthy
...
db-3: beforeReboot gate quorum on db-1: OK "2 of 3 voters stay up"
db-3: beforeReboot action leader-transfer on db-3: OK "leader moved to db-1"
db-3: rebooting into <new>
...
upgraded 3 nodes to <new>
```

`<new>` stands for the new image's name, and `...` for the lines of the nodes in between. Each
line of a step names the phase, the gate or action, the hook, the node it ran on and the hook's
answer. A gate that answers `RETRY` or `DENIED` is asked again, and a gate that keeps refusing past
the phase's `timeout` pauses the run, because `onTimeout` is `pause`.
[Runs and the run lock](../operate/runs.md) shows the run record, a paused run and `--resume`.

!!! info "The secrets file is in plain text"

    This guide keeps the secrets file, `db.json`, in plain text for simplicity. The file holds the
    cluster's private keys, so a real deployment encrypts it with age or SOPS, as
    [Manage secrets](../operate/secrets.md) describes.

## Add an operation

An operation is a chalkctl command the flavor adds, such as listing the database's members. The
test images' `chalktest` flavor has one, `greet`, which calls the hook `echo` on a node and prints
its message:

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

`chalkctl run chalktest greet`, `chalkctl chalktest greet` and `chalkctl ct greet` run it.
[Commands and operations](../reference/orchestration.md#commands-and-operations) describes the
steps an operation runs, and [Flavor operations](../operate/operations.md) the operator's side.

## Test the descriptor

`chalkosLib.simulation` runs the engine against simulated clusters of nodes that run the image, in
virtual time, without a node or a VM:

```nix
chalkos.tests.orchestration = chalkosLib.simulation { scenarios = ./sim; };
```

A scenario scripts the hooks' answers and states what the run must show, such as the order of the
waves. [Test orchestration](test-an-extension.md#test-orchestration) writes one.

## Next steps

- [Orchestration descriptor](../reference/orchestration.md) lists every element: delivery checks,
  constraints, disruption gates and flags, bootstrap and join, plan hooks and status.
- [Rotations in a flavor](flavor-rotations.md) says what a rotation of the flavor's materials does.
- [Materials and stale outputs](materials.md) declares the flavor's CAs and keys.
- [Flavor repositories](write-a-flavor.md) puts the flavor in a repository of its own.

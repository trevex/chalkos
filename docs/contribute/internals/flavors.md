---
title: "Flavors"
description: "The flavor contract in pkg/sdk/flavor, the adapters of chalkd, chalkctl, the console and the status view, and the hooks each one implements"
---

# Flavors

[An image carries the base and at most one flavor](../../how-it-works/node/architecture.md#an-image-carries-the-base-and-at-most-one-flavor) explains flavors; this page maps a flavor's Go side to the code.

A flavor's Nix side is a predefined set of NixOS modules, `chalkos.nixosModules.kubernetes` or
`chalkos.nixosModules.router`. An image lists it in its modules like any other module, and it
enables the flavor's modules in `modules/node`. The flavor's module sets `chalkos.flavor`, the
image holds the flavor's name in `/etc/chalkos/flavor`, and a node's Info names it.

A flavor's Go side has two parts. What every program needs of the flavor is declared once, in the
flavor's SDK package `pkg/sdk/flavors/<flavor>`, against the contract in `pkg/sdk/flavor`. What
needs one program's runtime lives in that program's adapter: a plugin chalkd is built with, a
plugin chalkctl is built with, and a console tab. A program takes its flavors as a value, so a
third party builds chalkd, chalkctl and the console with a flavor of its own, as
[Build programs with a flavor of your own](#build-programs-with-a-flavor-of-your-own) shows.

## The flavor contract

`pkg/sdk/flavor` declares what a flavor offers every program. A `Flavor` has a name, the one
`/etc/chalkos/flavor` and a node's Info give. Every other part is an optional interface, which a
program finds by type assertion on the `Flavor`. A `Set` is the flavors a program knows: `Check`
refuses two of one name, and `Hooks[T]` lists those that implement the part `T`. The package
imports only low-level packages, so `pkg/sdk`, `pkg/sdk/rotation` and each flavor's SDK package
import it without cycles.

| Part | What the flavor declares | Who asks for it |
| --- | --- | --- |
| `ImageFacts` | The facts its images carry, and the translator config is translated with for an image of those facts. | `sdk.Contract` for chalkctl and other clients, and chalkd for the image an upgrade or an install writes, through `Set.ContractFacts` and `Set.Target`. |
| `Validators` | The validators it links, which run in-process wherever config is checked against a node's image. | The SDK's check of a node's config. The router's table of validators lives in `router/derive`: chalkos-render runs it, and the router flavor's `Linked` links it. |
| `Documents` | The filter of the documents each node of a cluster gets. | `fleet.Load`, through `Set.NodeDocuments`. |
| `CAs` | When the CAs of its secrets expire, as `Expiry` values. | `sdk.Expiries`. |
| `Status` | Its part of a node's status, read as a `Section`: the message of its service and the problems it shows. | `chalkctl status`. |
| `Roles` | A node's part in its cluster, as a `Role`: declared from the cluster's documents, or observed by asking the node. | `chalkctl upgrade`, `chalkctl node reboot` and `chalkctl rotate`, which take coordinators first. |
| `Revocation` | Its list of revoked nodes: which nodes it lists, the refusal to hand one anything, the refresh of a revocation, the nodes that hold the node CA, and the prune after a rotation. | chalkctl's deliveries, installs and renewals; the rotation driver. |
| `ClusterChecks` | The checks of a cluster's nodes together, and the warnings their documents warrant. | chalkctl, on every fleet documents it loads, and `chalkctl validate`. |

Two more interfaces describe what a program gives a flavor. A `Cluster` is what the program knows of
a cluster: its name, its nodes and their documents, or no documents at all for a partial cluster,
such as chalkctl's without fleet documents. `Nodes` reaches a cluster's nodes with one set of
credentials: `Call` runs a function on a connection to one node, `ViaFirst` on the first of several
that answers, and `Cluster` returns the cluster the nodes are of. chalkctl's fleet documents and
node set implement them, and so does the rotation driver's `Run`; each implements `ViaFirst` with
the package's `ViaFirst` on top of its `Call`. An error about one node is a `NodeError`, which
`Named` makes and which names the node once.

The contract names no program's commands. A `Revocation` refuses a node with typed errors:
`RevokedError` while the flavor lists the node as revoked, `UnknownRevokedError` while no node
says which nodes are, `NotRefreshedError` for the revocations a refresh left, and
`PartialClusterError` when the call needs documents the cluster lacks. A `Revoked` carries
`Since`, when the node was revoked, which the rotation driver prints. `Refresh` returns a
`Refreshed` for each revocation it refreshed, with `Again` set for a node it revoked again, rather
than text. Each program words these errors and results itself, and `RevokedSince` words a time of
revocation for all of them.

## Where each concept lives

The rule for the adapters is that a part belongs to a program when it needs that program's
runtime, such as chalkd's `Node`, chalkctl's cobra commands and terminal, or the console's TUI,
and to the SDK otherwise.

| Concept | In the contract | In the adapters |
| --- | --- | --- |
| Name | `Flavor.Name`; the names in `pkg/flavor` | chalkd's and chalkctl's `Plugin.Flavor` return the SDK flavor. |
| Image facts | `ImageFacts` | chalkd's `NodeFacts`: the facts of the running image and of an image's files. |
| Validators | `Validators`; the router's `Linked`, from the table in `router/derive` that chalkos-render runs | Nix declares the validator program in the image. |
| Status | `Status` reads the section | chalkctl's `StatusWriter` prints it; the console's tab reads and shows it itself. |
| Roles | `Roles`, for the rotation driver; a descriptor's `roles` for runs | The engine holds and orders the nodes by the roles of their flavor's descriptor. |
| Revocation | `Revocation` | chalkctl's `RevocationAdvice` words its errors and what its `Refresh` did; chalkctl keeps `--ignore-revoked` and the secrets file's record of revocations not refreshed. |
| Cluster checks | `ClusterChecks` | none |
| Node access | `Cluster`, `Nodes` | chalkctl's `Host` keeps what a command needs, such as `Confirm`, `Table` and the streams. |
| Deliveries | none: chalkctl cuts every node's materials from the image's declarations | chalkd's `Delivery` checks a delivery and the materials it carries. |
| Rotations | `rotation.Rotations` in `pkg/sdk/rotation` | chalkctl's `RotationAdvice` words the pauses and the finish. |
| Upgrade and rollout | the image's orchestration descriptor, which `pkg/sdk/engine` follows | chalkd's built-in hooks; `--set` gives the descriptor's flags. |

## chalkd's plugins

`pkg/chalkd/flavor` declares chalkd's side. A `Plugin` returns its SDK flavor from `Flavor`, which
gives its name, and has its API's handler, the permissions of its methods and the background loops
it starts in normal mode. Optional hooks add what else the flavor does. chalkd finds them by type
assertion. `pkg/chalkd/rpc` holds what the plugins share with chalkd's own API: the permissions,
the peer of a call and the RPC errors.

chalkd reads only the name and the `ImageFacts` of an SDK flavor, so a plugin may return a part of
it that holds no more. The Kubernetes plugin returns `kubefacts.Flavor`, from
`pkg/sdk/flavors/kubernetes/kubefacts`, which the SDK's `kubernetes.Flavor` embeds. Go links whole
packages, and the rest of the Kubernetes SDK flavor imports `pkg/sdk` and `pkg/sdk/rotation`, so
chalkd links neither. Keep it that way: `go list -deps ./cmd/chalkd` lists no package of `pkg/sdk`
but `pkg/sdk/flavor` and the flavor packages that `nix/packages/chalkd.nix` names.

| Hook | What the flavor adds |
| --- | --- |
| `Health` | Its check of a new boot's health. |
| `Certificates` | Its certificates and trusted CAs in Status. |
| `Delivery` | Its check of a delivery and of the materials it carries, what applying it writes, and its part of the identity. |
| `nodeconfig.Writer` | What it writes from the running slot's documents, at boot and after each delivery. |
| `Issuer` | The issuing of node certificates on renewal. |
| `NodeFacts` | The facts of the running image and of an image's files; the SDK flavor's `ImageFacts` reads an image's contract and adds the translator. |
| `Commands` | Cobra subcommands, run as `chalkd <flavor> <command>`. |
| `Actions` | Actions on what the running chalkd holds, which effects name as `<flavor>:<action>`. |
| `Hooks` | Built-in hooks, which `HookService.Run` runs in chalkd's process. |

`daemon.Main` in `pkg/chalkd/daemon` runs chalkd with the flavors it is passed, each a
`flavor.Factory` that binds the plugin to the node; `Builtin` in `pkg/chalkd/flavors` returns
chalkos's own. `flavor.Registry` holds the plugins and the active one, the plugin of the flavor
the image carries:

- chalkd mounts the API of every plugin it is built with, so the authoriser can answer for a
  flavor the image lacks. It also runs the commands of every plugin.
- It starts only the active plugin and asks it for most hooks.
- For what may belong to another image, it asks every plugin: the facts of the image an
  upgrade or an install writes, the identity an upgrade's slot keeps, and the check of the
  materials an install carries.

An image carries one flavor at most: the evaluation of an image that lists two fails on the merge
of `chalkos.flavor` in `modules/node/flavor.nix`. So a node has one active plugin at most. The
hooks chalkd asks of every plugin concern another image, which carries one flavor at
most as well.

The comment of each hook in `pkg/chalkd/flavor/flavor.go` names the plugins chalkd asks. The
plugins live in `pkg/chalkd/flavors/kubernetes` and `pkg/chalkd/flavors/router`.

### Built-in hooks

A plugin that implements `flavor.Hooks` returns hooks written with `pkg/hook`, the package hook
programs use. chalkd runs them in its own process when the image's `hooks.json` marks them
`builtin`. A built-in hook logs through `c.Log`, whose lines go to the call's journal entries as a
program's standard error does:

```go
type quorumArgs struct {
	Leaving string `json:"leaving"`
}

type membersFacts struct {
	Members []string `json:"members"`
}

func (p *Plugin) Hooks() []hook.Handler {
	return []hook.Handler{
		hook.Read("members", func(ctx context.Context, c hook.Call, _ hook.None) hook.Result[membersFacts] {
			members, err := p.members(ctx)
			c.Log.Info("listed the members", "count", len(members))
			if err != nil {
				return hook.Retry[membersFacts](5*time.Second, "list the members: %v", err)
			}
			return hook.OK(membersFacts{Members: members}, "%d members", len(members))
		}),
		hook.Read("quorum-safe", func(ctx context.Context, _ hook.Call, a quorumArgs) hook.Result[hook.None] {
			if !p.quorumWithout(ctx, a.Leaving) {
				return hook.Denied[hook.None]("acmedb.example.com/QUORUM_AT_RISK", "%s leaving loses quorum", a.Leaving)
			}
			return hook.OK(hook.None{}, "quorum holds without %s", a.Leaving)
		}, hook.Reasons("acmedb.example.com/QUORUM_AT_RISK")),
	}
}
```

Two chalkd commands serve a flavor's built-in hooks outside the running chalkd. Both take the
flavor with `--flavor`, because they run where `/etc/chalkos/flavor` names none. chalkd refuses a
flavor named like one of its own commands, such as `hooks` or `check`:

- `chalkd hooks describe --flavor <flavor>` prints the hooks' `Description` as JSON: their names,
  effects, schemas and reasons.
- `chalkd hooks run --flavor <flavor>` answers one `ProgramRequest` on standard input as a hook
  program does. `HookService` runs a staged image's built-in hooks this way, with that image's
  chalkd. The plugin does not start, so only hooks that read their arguments alone work there.

```console
$ chalkd hooks describe --flavor acmedb
{
  "apiVersions": ["hook.chalkos.dev/v1"],
  "hooks": [
    {"name": "members", "effect": "EFFECT_READ", "args": {"type": "object", "additionalProperties": false}, ...},
    {"name": "quorum-safe", "effect": "EFFECT_READ", "reasons": ["acmedb.example.com/QUORUM_AT_RISK"], ...}
  ]
}
```

## chalkctl's plugins

`pkg/chalkctl/flavor` declares chalkctl's side in the same way. A `Plugin` returns its SDK flavor
from `Flavor`, and chalkctl passes the SDK flavors of every plugin it knows to `pkg/sdk` and
`pkg/sdk/rotation`, and their `Documents` filter to `fleet.Load`. The plugin's optional hooks
add what needs chalkctl's commands or terminal:

- `Commands` adds commands, titled in chalkctl's help.
- `StatusWriter` prints the section the SDK flavor's `Status` reads.
- `RevocationAdvice` words the SDK flavor's revocation errors, and the line of each revocation
  its `Refresh` refreshed, with chalkctl's commands, such as `chalkctl node unrevoke`.
- `RotationAdvice` adds what `chalkctl rotate` prints of the rotations a flavor runs.

chalkctl refuses to hand a node materials or certificates while the SDK flavor's
`Revocation.Admit` refuses it, or while the secrets file records the node's revocation as not
refreshed. With `--ignore-revoked` it hands them out anyway and has the SDK flavor `Refresh` the
revocations after, so no prune drops a node while what it got is valid.

`pkg/sdk/rotation` adds one interface of its own: `Rotations`, for the targets a flavor rotates
itself; the driver rotates the materials no flavor claims generically. The driver leaves out of every rotation the nodes a flavor's `Revocation` lists as revoked,
delivers the node CA to the nodes its `NodeCAHolders` names, and has it `Prune` the revoked nodes
when a rotation ends. With `Request.IgnoreRevoked` the driver asks no flavor which nodes are
revoked: every node passed takes part, and refreshing the revocations of the revoked ones it
handed something is the caller's job, as `Driver.BeforePhase` lets it find them and
`Request.KeepRevoked` keeps the prune from dropping them when that fails.

The rotation driver in `pkg/sdk/rotation` runs the rotations of the OS CA and the node CA itself,
since every node takes part in them, and asks the flavors it is passed for the other kinds.
`Driver.Step` does one bounded unit of a rotation per call. It converges a batch of nodes, or one
node in turn where a flavor asks for it, as the Kubernetes flavor does for control planes, and saves
at most one phase change through a `Store`. A flavor's rotation gets a `Run`, which reaches the
nodes with the secrets' credentials, and converges a phase with `Run.Converge` or
`Run.ConvergeInTurn`. A caller passes the nodes in the same order on every Step, as chalkctl passes
the fleet documents', coordinators first, and a provider sorts them by name: the control planes take
a phase in turn in that order. A phase checks each node against everything the rotation established
so far, not only against its own step, so a node first passed in a later phase, such as a control
plane added after the switch, gets what it missed before it counts. A phase applied that sends such
a node anything is recorded applied again once the node confirms; a switch sent in a later phase
moves the rotation's switch time with it (`Convergence.Switches`). chalkctl wraps `Step` in a loop
that waits for the nodes and stops at the pauses; a Cluster API provider calls it once per
reconcile.

The SDK's texts name no command, so a plugin's `RotationAdvice` adds what `chalkctl rotate` prints
of its kinds: the lines at a pause, the refusal of a held-back finish, the advice after the finish
and of an error.

Which plugins chalkctl asks depends on where the answer comes from:

- For what the fleet documents and the secrets file drive, such as commands, revocations,
  roles declared in the documents, cluster checks and rotations, it asks every plugin it knows.
- It asks each plugin it knows for the validators that an image of the node's schemas runs.
- For what it reads from a node's flavor service, such as the node's status section and its
  observed role in an upgrade, it asks only the plugin of the flavor the node's Info names.

A plugin reaches the cluster and its nodes through the `Host` chalkctl gives it. `chalkctl.New`
takes the plugins in `Options.Flavors`; `Builtin` in `pkg/chalkctl/flavors` returns chalkos's own,
which live in `pkg/chalkctl/flavors/kubernetes` and `pkg/chalkctl/flavors/router`.

## The engine follows the descriptors

`chalkctl upgrade`, `chalkctl node reboot` and the deliveries of `chalkctl config apply` run on
the orchestration engine in `pkg/sdk/engine`. A flavor takes part in a run through the
orchestration descriptor its images carry, `orchestration.json` beside `hooks.json`; [Orchestrate
a flavor](../../build/orchestrate-a-flavor.md) describes the format. A node whose image carries
none has no role: the engine neither holds nor checks it, and puts it in a batch by name.

The Kubernetes flavor's descriptor is `modules/node/kubernetes/orchestration.nix`. Its steps call
hooks built into chalkd's Kubernetes plugin, in `pkg/chalkd/flavors/kubernetes/hooks.go`, and the
decisions those hooks make, such as etcd's quorum and the stages of a new API server, live in
`pkg/kubernetes/orchestration`, which chalkctl's test fakes call too. The `beforeReboot` phase,
for example:

```nix
beforeReboot = {
  gates = [
    (hooks.etcd-quorum.on anyOtherControlPlane {
      when = cel "role.coordinator";
      args = {
        node = cel "target.name";
        reboot = true;
      };
      disruptive = {
        when = cel "target.status.kubernetes.etcd.voter && ${voters} < 3";
        reason = cel ''"etcd loses its quorum while " + target.name + " reboots, and the cluster's API is down meanwhile"'';
      };
    })
  ];
  actions = [
    (hooks.drain.on anyControlPlane {
      when = cel "role.member";
      args = {
        node = cel "target.name";
        deleteEmptyDir = cel "flags.deleteEmptyDir";
      };
    })
  ];
  timeout = "1m";
  onTimeout = "fail";
};
```

A gate that answers `RETRY` is asked again until the phase's timeout; one that answers `DENIED`
stops the run. The `disruptive` condition refuses the run before it starts, unless
`--allow-disruption` accepts the reason. The uncordon in `afterReboot` is a completion action: it
runs after a stop request or another node's failure too, but not after another executor took the
cluster over.

A descriptor's `flags` are the run's options, which `--set <flavor>.<flag>=<value>` sets and the
run's record keeps for `--resume`. The Kubernetes descriptor declares two:

```nix
flags = {
  deleteEmptyDir = {
    type = "bool";
    default = false;
    help = "evict pods with emptyDir volumes too, deleting their data";
  };
  allowDowngrade = {
    type = "bool";
    default = false;
    help = "deliver an API server one minor older than the newest the control planes run, to undo an upgrade that some control planes have not reached";
  };
};
```

The descriptor's `plan` hook holds a change of the API server to Kubernetes's version skew policy
and answers its stages, the control planes before the other nodes. Its `status.columns`, the API
server and the kubelet each node runs, are what a delivery that stopped in order prints of the
run's nodes.

## The console's and the status view's plugins

A flavor's section of a node's status is written once, in `pkg/statusview/flavors/<flavor>`.
chalkctl reads it through the SDK flavor's `Status` and its plugin prints it for `chalkctl status`;
the console's tab asks the node's flavor service itself and shows it. The console's
side is a `console.Tab` in `pkg/console/flavors/<flavor>`, which shows only when the node's Info
passes its `Applies`. `console.Options.Tabs` takes the tabs; `Builtin(conn)` in
`pkg/console/flavors` returns chalkos's own. A tab that implements `console.NetworkSection` adds
BGP to the Network tab, as the Kubernetes tab does with its speaker's sessions: the console asks
the first tab that applies to the node.

## Build programs with a flavor of your own

chalkd, chalkctl and the console take their flavors as values, so a flavor outside chalkos needs no
change to chalkos: a third party writes its plugins and builds each program from a `main` that
appends them to chalkos's own. chalkd and chalkctl refuse two flavors of one name: chalkd exits
with an error, and `chalkctl.New` panics. The console's tabs carry no flavor name, so the console
has nothing to compare.

chalkd's `main` calls `daemon.Main` with a `flavor.Factory` for each flavor. A factory is
`func(flavor.Node) flavor.Plugin`, which binds a plugin to the node the way `Builtin` binds
`kubernetes.New(n, kubernetes.Options{})`:

```go
// Command acme-chalkd is chalkd with chalkos's flavors and the acmedb flavor.
package main

import (
	"github.com/trevex/chalkos/pkg/chalkd/daemon"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/flavors"

	"example.com/acmedb/chalkdplugin"
)

func main() {
	acme := func(n flavor.Node) flavor.Plugin { return chalkdplugin.New(n) }
	daemon.Main(daemon.Options{Flavors: append(flavors.Builtin(), acme)})
}
```

chalkos's modules run chalkd as `pkgs.chalkos.chalkd`, and the console as
`pkgs.chalkos.chalkos-console`, both from the package scope that mkImage adds to the image's
nixpkgs. The scope comes before the image's own overlays, so the flavor's NixOS module replaces
both with `overrideScope`, and every unit of the image then runs the replacements. The module also
sets `chalkos.flavor`, which writes the flavor's name to `/etc/chalkos/flavor`:

```nix
# The acmedb flavor's module: the image carries the flavor and runs acmedb's chalkd and console.
{ ... }:
{
  chalkos.flavor = "acmedb";
  nixpkgs.overlays = [
    (final: prev: {
      chalkos = prev.chalkos.overrideScope (
        _: _: {
          chalkd = final.callPackage ./acme-chalkd.nix { };
          chalkos-console = final.callPackage ./acme-console.nix { };
        }
      );
    })
  ];
}
```

The modules start each program with `lib.getExe`, so each package sets `meta.mainProgram` to
`chalkd` or `chalkos-console`. chalkctl runs on the operator's machine and is no part of the image.

A chalkd that lacks the flavor an image's `/etc/chalkos/flavor` names refuses to start, unless the
image declares hooks, whose programs then make up the flavor's part on the node. Otherwise it says
how to build one:

```text
chalkd: the image carries the acmedb flavor, which this chalkd was not built with; build chalkd with daemon.Main and the acmedb flavor's plugin (docs/contribute/internals/flavors.md)
```

chalkctl's `main` passes its plugins to `chalkctl.New`. A plugin's `Commands` at the root form a
group in the help, titled by the plugin's `Title`:

```go
// Command acmectl is chalkctl with chalkos's flavors and the acmedb flavor.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/trevex/chalkos/pkg/chalkctl"
	"github.com/trevex/chalkos/pkg/chalkctl/flavors"

	"example.com/acmedb/acmectl"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	root := chalkctl.New(chalkctl.Options{Flavors: append(flavors.Builtin(), &acmectl.Plugin{})})
	status := chalkctl.Execute(ctx, root)
	stop()
	os.Exit(status)
}
```

The console takes its tabs in `console.Options.Tabs`, chalkos's from `flavors.Builtin(conn)` of
`pkg/console/flavors` with the flavor's tab appended. A tool on the SDK alone, such as a Cluster
API provider, passes `append(sdkflavors.Builtin(), acmesdk.Flavor{})` wherever the SDK takes a
`flavor.Set`, such as `sdk.ArtifactContract(set, artifact)`. No function of `pkg/sdk`,
`pkg/chalkd`, `pkg/chalkctl` or `pkg/console` calls a `Builtin` itself, so only the `main`
decides which flavors a program knows.

Tests build the programs with a flavor named `acmedb`. `pkg/chalkctl/thirdparty_test.go` builds
chalkctl with `chalkctl.New`, checks the help group of its command and that two flavors of one name
panic. `pkg/chalkd/daemon/flavors_test.go` builds chalkd's command tree from chalkos's factories and
acmedb's, and runs `chalkd acmedb backup` with the plugin bound to the node.
`pkg/chalkd/thirdparty_test.go` serves acmedb's API from a registry with its plugin, and refuses it
on a plain image. `pkg/flavor/builtin_test.go` checks that chalkd's, chalkctl's and the SDK's
`Builtin` name the same flavors in the same order.

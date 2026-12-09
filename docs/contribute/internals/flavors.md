---
title: "Flavors"
description: "The flavor contract in pkg/sdk/flavor, a flavor's part on the node, chalkctl's plugins, and how a flavor builds chalkctl with its own"
---

# Flavors

[An image carries the base and at most one flavor](../../how-it-works/node/architecture.md#an-image-carries-the-base-and-at-most-one-flavor) explains flavors; this page maps a flavor's Go side to the code.

A flavor is what an image's own modules add beside what every image has. A module of the image sets
`chalkos.flavor = "<name>"`, declares the flavor's hooks in `chalkos.hooks` and its orchestration
descriptor in `chalkos.orchestration`. The image then holds the flavor's name in
`/etc/chalkos/flavor`, and a node's Info names it. chalkos ships no flavor of its own. The test
images carry the example flavor `chalktest` from `modules/testing/hooks.nix`, and [Orchestrate a
flavor](../../build/orchestrate-a-flavor.md) builds one. The Kubernetes and router distributions
built with chalkos live out of tree: [chalkos-router](https://github.com/chalkos-dev/chalkos-router)
is rebuilt on current chalkos, and [chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) is
being rebuilt there.

A flavor needs no Go code in chalkd: chalkd runs the flavor's hook programs, and the engine follows
its descriptor. What the flavor does on a node beyond hooks runs in its own units and its own
binary, as [The flavor's part on the node](#the-flavors-part-on-the-node) describes. A flavor that
needs more in chalkctl, such as commands compiled in, adds a Go side with two parts: what every
program needs of the flavor is declared once, in an SDK flavor against the contract in
`pkg/sdk/flavor`, and what needs chalkctl's runtime lives in chalkctl's plugin. A flavor's status
needs neither: its status hooks answer it, and chalkctl and the console render it, as
[The flavor's status](#the-flavors-status) describes.

## The flavor contract

`pkg/sdk/flavor` declares what a flavor offers every program. A `Flavor` has a name, the one
`/etc/chalkos/flavor` and a node's Info give. Every other part is an optional interface, which a
program finds by type assertion on the `Flavor`. A `Set` is the flavors a program knows: `Check`
refuses two of one name, and `Hooks[T]` lists those that implement the part `T`. The package
imports only low-level packages, so `pkg/sdk`, `pkg/sdk/rotation` and a flavor's SDK package
import it without cycles.

| Part | What the flavor declares | Who asks for it |
| --- | --- | --- |
| `Validators` | The validators it links, which run in-process wherever config is checked against a node's image. | The SDK's check of a node's config. |
| `Documents` | The filter of the documents each node of a cluster gets. | `fleet.Load`, through `Set.NodeDocuments`. |
| `CAs` | When the CAs of its secrets expire, as `Expiry` values. | `sdk.Expiries`. |
| `Status` | Its part of a node's status, read as a `Section`: the message of its service and the problems it shows. | `chalkctl status`. |
| `Roles` | A node's part in its cluster, as a `Role`: declared from the cluster's documents, or observed by asking the node. | `chalkctl upgrade`, `chalkctl node reboot` and `chalkctl rotate`, which take coordinators first. |
| `Revoker` | Its part of a revocation list's entry: what the cluster's own software refuses beyond chalkd, such as a cluster API server that admits a node by its name. | `chalkctl node revoke`, and every command of the cluster that runs its pending revocations first. |
| `NodeIssuerHolders` | The nodes that hold the cluster's node issuer and renew node certificates with it, such as a cluster's control-plane nodes. | The engine's renewal, which leaves such clusters to the flavor; the rotation driver, which delivers them the node issuer. |
| `ClusterChecks` | The checks of a cluster's nodes together, and the warnings their documents warrant. | chalkctl, on every cluster files it loads, and `chalkctl validate`. |

Two more interfaces describe what a program gives a flavor. A `Cluster` is what the program knows of
a cluster: its name, its nodes and their documents, or no documents at all for a partial cluster,
such as chalkctl's without cluster files. `Nodes` reaches a cluster's nodes with one set of
credentials: `Call` runs a function on a connection to one node, `ViaFirst` on the first of several
that answers, and `Cluster` returns the cluster the nodes are of. chalkctl's cluster files and
node set implement them, and so does the rotation driver's `Run`; each implements `ViaFirst` with
the package's `ViaFirst` on top of its `Call`. An error about one node is a `NodeError`, which
`Named` makes and which names the node once.

The contract names no program's commands. The revocation lists are core: the secrets file holds
them, chalkd enforces them, and chalkctl's `node revoke`, `unrevoke` and `prune-revoked` change
them. A `Revoker` gets each entry as an `Entry`, a name with its cutoff or `Retired` set, through
`Nodes` under the command's fence, and returns a line that says what it did, or `""` for an entry
it needs nothing for. A flavor whose cluster admits nodes by name, for example, calls a hook on its
coordinators for a retired name and does nothing for a cutoff. When `Revoke` fails, chalkctl
records the entry in the cluster's `pendingRevocations` and runs it again before the cluster's next
command.

## Where each concept lives

The rule for the plugins is that a part belongs to a program when it needs that program's
runtime, such as chalkd's `Node` or chalkctl's cobra commands and terminal, and to the SDK
otherwise.

| Concept | In the contract | In the plugins |
| --- | --- | --- |
| Name | `Flavor.Name`; the image's `/etc/chalkos/flavor`, read by `pkg/flavor` | chalkctl's `Plugin.Flavor` returns the SDK flavor; chalkd reads the name alone. |
| Image facts | none: the image carries them as `flavor-facts.json` (`chalkos.flavorFacts`), which chalkd and chalkctl read alike | none |
| Validators | `Validators` | Nix declares the validator program in the image. |
| Status | none: the descriptor's `status.hook` and `status.admin` answer it | none: chalkctl and the console render the hooks' blocks. |
| Roles | `Roles` | The engine's policies hold and order the nodes by the observed `Role`. |
| Revocation | `Revoker`; the lists themselves are core, in `pkg/clustersecrets` | chalkctl's `CutoffWarning` says what a cutoff leaves valid in the cluster's own software; chalkctl keeps `--ignore-revoked` and the secrets file's pending revocations. |
| Cluster checks | `ClusterChecks` | none |
| Node access | `Cluster`, `Nodes` | chalkctl's `Host` keeps what a command needs, such as `Confirm`, `Table` and the streams. |
| Deliveries | none: chalkctl cuts every node's materials from the image's declarations | none: the image's delivery check, a hook of `chalkos.nodeHooks.deliveryCheck`, checks a delivery and the materials it carries. |
| Rotations | none: the descriptor's `rotations`, which `pkg/sdk/rotation` runs | chalkctl prints the finish guards and the outputs record's refresh commands for every flavor alike. |
| Upgrade and rollout | `engine.Orchestrated` in `pkg/sdk/engine`, or the image's descriptor | chalkctl's `Options` registers the policy's flags of `upgrade`, `node reboot` and `config apply`. |

## The flavor's part on the node

chalkd carries no flavor's code: `cmd/chalkd` is the one chalkd of every image. It reads the
flavor's name from `/etc/chalkos/flavor` and serves the node API and `HookService` alone. A flavor
reaches the node through what its NixOS module declares:

| Need | Declared with |
| --- | --- |
| Answers to the engine and to chalkctl | hook programs in `chalkos.hooks`, built with `pkg/hook` |
| A check of each delivery | `chalkos.nodeHooks.deliveryCheck` |
| Files from the config | `chalkos.outputs`, written at boot and at each delivery |
| Reactions to a change | `chalkos.effects` on the flavor's units and programs |
| Background work | the flavor's own systemd units, which run its own binary |
| Materials and the node credential | `chalkos.secrets.grantTo`, as systemd credentials of a unit |
| A healthy boot | `chalkos.health.units`, and node health hooks in the descriptor |
| Facts of the image | `chalkos.flavorFacts`, as `flavor-facts.json` |

`go list -deps ./cmd/chalkd` lists no package of `pkg/sdk`; keep it so.

## chalkctl's plugins

`pkg/chalkctl/flavor` declares chalkctl's side in the same way. A `Plugin` returns its SDK flavor
from `Flavor`, and chalkctl passes the SDK flavors of every plugin it knows to `pkg/sdk` and
`pkg/sdk/rotation`, and their `Documents` filter to `fleet.Load`. The plugin's optional hooks
add what needs chalkctl's commands or terminal:

- `Commands` adds commands, titled in chalkctl's help.
- `CutoffWarning` warns, after `chalkctl node revoke` sets a cutoff, of what the cluster's own
  software still accepts, such as client certificates that a cluster API server checks itself.
- `Options` registers the flags of `chalkctl upgrade` and `chalkctl node reboot`
  (`UpgradeOptions`) and of `chalkctl config apply` (`ApplyOptions`) that fill the run's options
  of the SDK flavor's policy.

chalkctl refuses to reach a node whose certificate its name's cutoff revokes, and to deliver to a
cluster whose cluster files list a retired name. With `--ignore-revoked`, `node renew` and
`install` hand the node a certificate anyway and move its cutoff past it, so it stays revoked.

`pkg/sdk/rotation` runs a flavor's rotations from its descriptor's `rotations`, and rotates the
materials without an entry generically. A caller passes `Request.Outputs`, the outputs it tracks,
for the finish's Outputs guard: chalkctl its outputs record, the controller its run Operations.
The driver leaves out of every rotation the nodes whose names are retired, or whose node
certificates their names' cutoffs revoke, and delivers the node issuer to the nodes a flavor's `NodeIssuerHolders` names. With
`Request.IgnoreRevoked` every node passed takes part.

The rotation driver in `pkg/sdk/rotation` runs the rotations of the cluster CA and the node issuer itself,
since every node takes part in them, and asks the flavors it is passed for the other kinds.
`Driver.Step` does one bounded unit of a rotation per call. It converges a batch of nodes, or one
node in turn where a flavor asks for it, such as for the nodes that hold the node issuer, and saves
at most one phase change through a `Store`. A flavor's rotation gets a `Run`, which reaches the
nodes with the secrets' credentials, and converges a phase with `Run.Converge` or
`Run.ConvergeInTurn`. A caller passes the nodes in the same order on every Step, as chalkctl passes
the cluster files', coordinators first, and another client sorts them by name: the coordinators
take a phase in turn in that order. A phase checks each node against everything the rotation
established so far, not only against its own step, so a node first passed in a later phase, such
as a coordinator added after the switch, gets what it missed before it counts. A phase applied that
sends such a node anything is recorded applied again once the node confirms; a switch sent in a
later phase moves the rotation's switch time with it (`Convergence.Switches`). chalkctl wraps
`Step` in a loop that waits for the nodes and for guards that pass on their own, and stops at the
others; a client that reconciles calls it once per reconcile. At the finish, `WaitingFor.Guards`
lists every guard that holds, and `Progress.Passed` the guards `Request.FinishNow` passed.

The SDK's texts name no command, so chalkctl words what `chalkctl rotate` prints: the guard lines,
the refresh commands of stale outputs, and the advice after the finish.

Which plugins chalkctl asks depends on where the answer comes from:

- For what the cluster files and the secrets file drive, such as commands, revocations,
  roles declared in the documents, cluster checks and rotations, it asks every plugin it knows.
- It asks each plugin it knows for the validators that an image of the node's schemas runs.
- For what it reads from a node's flavor service, such as the node's status section and its
  observed role in an upgrade, it asks only the plugin of the flavor the node's Info names.

A plugin reaches the cluster and its nodes through the `Host` chalkctl gives it. `chalkctl.New`
takes the plugins in `Options.Flavors`; `cmd/chalkctl` passes none.

## The engine's policies

`chalkctl upgrade`, `chalkctl node reboot` and the deliveries of `chalkctl config apply` run on
the orchestration engine in `pkg/sdk/engine`. A flavor takes part in a run through the
orchestration descriptor its images carry, which the engine follows in place of a Go policy, or
through an SDK flavor that implements `engine.Orchestrated`. [Orchestrate a
flavor](../../build/orchestrate-a-flavor.md) describes the descriptor. `Orchestrated`'s `Policy`
returns the flavor's `engine.Policy` for the run's `PolicyParams`: its options, its timeout and
how long gates are retried. A node whose flavor has neither has no role. The engine neither holds
nor checks it, and puts it in a batch by name.

A policy gives each phase of a node's steps its hooks. Gates are retried until the phase's timeout
and must all pass, and actions then run once each. A hook's `When` selects the nodes it runs for,
by the role the flavor's `Roles` observes. A hook reaches the cluster through `engine.Exec`. Its
`Call` calls a node and its `Via` calls a coordinator, which the engine pins in the run's record
before the call. A policy of the acmedb flavor, a replicated database whose primary coordinates:

```go
func (p policy) Phase(ph engine.Phase) engine.PhaseSpec {
	switch ph {
	case engine.BeforeReboot:
		return engine.PhaseSpec{
			Gates:   []engine.Hook{{Name: "quorum-safe", When: coordinator, Run: p.quorum(true)}},
			Actions: []engine.Hook{{Name: "step-down", When: member, Run: p.stepDown}},
			Timeout: p.GateWait,
		}
	case engine.Ready:
		return engine.PhaseSpec{Gates: []engine.Hook{{Name: "replica-caught-up", When: member, Run: caughtUp}}}
	case engine.AfterReboot:
		return engine.PhaseSpec{Actions: []engine.Hook{{Name: "rejoin", When: member, Completion: true, Run: rejoin}}}
	case engine.BeforeDelivery:
		return engine.PhaseSpec{
			Gates:   []engine.Hook{{Name: "quorum-safe", When: coordinator, Run: p.quorum(false)}},
			Timeout: p.GateWait,
		}
	case engine.Delivered:
		return engine.PhaseSpec{Gates: []engine.Hook{{Name: "serving", Run: serving}}}
	}
	return engine.PhaseSpec{}
}
```

`Completion` marks the rejoin as an action that releases a node. It runs after a stop request
or another node's failure too, but not after another executor took the cluster over. A gate
denies at once with a `poll.Permanent` error, such as the quorum gate when the cluster would lose
its quorum and the run's options allow no downtime. Any other error is retried.

The delivery phases hold a live delivery of config. `beforeDelivery` holds a coordinator before
an ordered delivery changes what it runs, and `delivered` checks that a node serves its cluster
with the config on trial; the engine retries it until the trial's deadline, and confirms the trial
only once it passes.

A policy's `Constraints` bound how far apart the versions the cluster's nodes run may be. An
`engine.Constraint` reads the nodes through `Exec.Each` and checks the cluster against the bound.
`Changes` says what a node's config changes of the bounded versions, `CheckConfig` refuses a
delivery that breaks the bound, `CheckImages` refuses an upgrade's images that would, and `Summary`
says what the nodes run once a delivery stopped. A delivery whose config a constraint's `Changes`
reports goes to the coordinators first, one at a time, and `chalkctl upgrade` refuses such config.
acmedb's constraint holds its replicas within one minor release of the primary:

```go
func (p policy) Constraints() []engine.Constraint { return []engine.Constraint{skew{p}} }

func (skew) Name() string { return "version-skew" }

// readVersions reads, through x, the versions the nodes named run, or with nil every node's.
func readVersions(ctx context.Context, x engine.Exec, names []string) []engine.NodeResult {
	return x.Each(ctx, names, func(ctx context.Context, conn *client.Conn) (any, error) {
		s, err := Status(ctx, conn)
		if err != nil {
			return nil, err
		}
		return versionsOf(s)
	})
}
```

chalkctl's `Options` fills the policy's options from flags. acmedb's plugin registers
`--allow-downtime`, and the policy reads it as `allowDowntime`, `"true"` or `"false"`:

```go
func (p *Plugin) UpgradeOptions(fs *pflag.FlagSet) func() map[string]string {
	var allowDowntime bool
	fs.BoolVar(&allowDowntime, "allow-downtime", false, "...")
	return func() map[string]string {
		return map[string]string{"allowDowntime": strconv.FormatBool(allowDowntime)}
	}
}
```

`ApplyOptions` does the same for `chalkctl config apply`.

## The flavor's status

A flavor's section of a node's status comes from the read hooks its descriptor names as
`status.hook` and `status.admin`, whose facts follow the display schema `status.chalkos.dev/v1` of
`pkg/hook/display`. `pkg/chalkctl` reads the image's descriptor through `NodeService.Contract`,
calls the hooks through `pkg/sdk/hookcall` and passes the blocks to `pkg/statusview` as a
`statusview.Flavor`, which `chalkctl status` prints after the outputs and whose problem blocks
`statusview.Problems` counts. The console's flavor tab in `pkg/console/flavor.go` reads the same
hooks over its socket and renders the blocks with `statusview.WriteBlocks`. Neither program links
flavor code. [Orchestrate a flavor](../../build/orchestrate-a-flavor.md#status) shows the hooks.

## Build chalkctl with a flavor of your own

chalkctl takes its plugins as a value, so a flavor outside chalkos needs no change to chalkos to
add compiled commands: its authors write the plugin and build chalkctl from a `main` that passes
it. `chalkctl.New` panics on two flavors of one name. chalkctl runs on the operator's machine and
is no part of the image.

chalkctl's `main` passes its plugins to `chalkctl.New`. A plugin's `Commands` at the root form a
group in the help, titled by the plugin's `Title`:

```go
// Command acmectl is chalkctl with the acmedb flavor.
package main

import (
	"context"
	"os"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"

	"example.com/acmedb/acmectl"
)

func main() {
	ctx, stop := chalkctl.NotifyContext(context.Background(), os.Stderr)
	root := chalkctl.New(chalkctl.Options{
		Args:    os.Args[1:],
		Flavors: []flavor.Plugin{&acmectl.Plugin{}},
	})
	status := chalkctl.Execute(ctx, root)
	stop()
	os.Exit(status)
}
```

A tool on the SDK alone passes a `flavor.Set` of its SDK flavors, such as
`flavor.Set{acmesdk.Flavor{}}`, wherever the SDK takes one, such as
`sdk.ArtifactContract(set, artifact)`. No function of `pkg/sdk`, `pkg/chalkd`, `pkg/chalkctl` or
`pkg/console` names a flavor itself, so only the `main` decides which flavors a program knows.

Tests build chalkctl with a flavor named `acmedb`. `pkg/chalkctl/thirdparty_test.go` builds
chalkctl with `chalkctl.New`, checks the help group of its command and that two flavors of one name
panic.

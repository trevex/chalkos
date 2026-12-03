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
needs one program's runtime lives in that program's adapter: a plugin compiled into chalkd, a
plugin compiled into chalkctl, and a console tab.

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
| `Documents` | The filter of the documents each node of a cluster gets. | `inventory.Load`, through `Set.NodeDocuments`. |
| `Payloads` | The payloads it issues a node from the cluster's secrets, such as the Kubernetes share. | `chalkctl config apply`, which calls each requested flavor's `Payloads`; the install in place and the rotation driver, through `Set.Payloads`. |
| `CAs` | When the CAs of its secrets expire, as `Expiry` values. | `sdk.Expiries`. |
| `Status` | Its part of a node's status, read as a `Section`: the message of its service and the problems it shows. | `chalkctl status`. |
| `Roles` | A node's part in its cluster, as a `Role`: declared from the cluster's documents, or observed by asking the node. | `chalkctl upgrade`, `chalkctl node reboot` and `chalkctl rotate`, which take coordinators first. |
| `Revocation` | Its list of revoked nodes: which nodes it lists, the refusal to hand one anything, the refresh of a revocation, the nodes that hold the node CA, and the prune after a rotation. | chalkctl's deliveries, installs and renewals; the rotation driver. |
| `ClusterChecks` | The checks of a cluster's nodes together, and the warnings their documents warrant. | chalkctl, on every inventory it loads, and `chalkctl validate`. |

Two more interfaces describe what a program gives a flavor. A `Cluster` is what the program knows
of a cluster: its name, its nodes and their documents, or no documents at all for a partial
cluster, such as chalkctl's without an inventory. `Nodes` reaches a cluster's nodes with one set
of credentials: `Call` runs a function on a connection to one node, `ViaFirst` on the first of
several that answers, and `Cluster` returns the cluster the nodes are of. chalkctl's inventory and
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
| Roles | `Roles` | chalkctl's `Upgrade` hooks take the observed `Role`. |
| Revocation | `Revocation` | chalkctl's `RevocationAdvice` words its errors and what its `Refresh` did; chalkctl keeps `--ignore-revoked` and the secrets file's record of revocations not refreshed. |
| Cluster checks | `ClusterChecks` | none |
| Node access | `Cluster`, `Nodes` | chalkctl's `Host` keeps what a command needs, such as `Confirm`, `Table` and the streams. |
| Payloads | `Payloads` issues them | chalkd's `Delivery` takes them; chalkctl's `Delivery` registers the flags that ask for them. |
| Rotations | `rotation.Rotations` in `pkg/sdk/rotation` | chalkctl's `RotationAdvice` words the pauses and the finish. |
| Upgrade and rollout | none yet | chalkctl's `Upgrade`, `UpgradeFlags` and `Rollout`. |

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
| `Delivery` | The payloads it takes with a delivery and its part of the identity. |
| `nodeconfig.Writer` | What it writes from the running slot's documents, at boot and after each delivery. |
| `Issuer` | The issuing of node certificates on renewal. |
| `NodeFacts` | The facts of the running image and of an image's files; the SDK flavor's `ImageFacts` reads an image's contract and adds the translator. |
| `Commands` | Cobra subcommands, run as `chalkd <flavor> <command>`. |
| `Actions` | Actions on what the running chalkd holds, which effects name as `<flavor>:<action>`. |

`cmd/chalkd/plugins.go` lists the compiled plugins. `flavor.Registry` holds them and the active
one, the plugin of the flavor the image carries:

- chalkd mounts the API of every compiled plugin, so the authoriser can answer for a flavor the
  image lacks. It also runs the commands of every compiled plugin.
- It starts only the active plugin and asks it for most hooks.
- For what may belong to another image, it asks every compiled plugin: the facts of the image an
  upgrade or an install writes, the identity an upgrade's slot keeps, and the payloads the
  installer takes.

An image carries one flavor at most: the evaluation of an image that lists two fails on the merge
of `chalkos.flavor` in `modules/node/flavor.nix`. So a node has one active plugin at most. The
hooks chalkd asks of every compiled plugin concern another image, which carries one flavor at
most as well.

The comment of each hook in `pkg/chalkd/flavor/flavor.go` names the plugins chalkd asks. The
plugins live in `pkg/chalkd/flavors/kubernetes` and `pkg/chalkd/flavors/router`.

## chalkctl's plugins

`pkg/chalkctl/flavor` declares chalkctl's side in the same way. A `Plugin` returns its SDK flavor
from `Flavor`, and chalkctl passes the SDK flavors of every compiled plugin to `pkg/sdk` and
`pkg/sdk/rotation`, and their `Documents` filter to `inventory.Load`. The plugin's optional hooks
add what needs chalkctl's commands or terminal:

- `Commands` adds commands, titled in chalkctl's help.
- `StatusWriter` prints the section the SDK flavor's `Status` reads.
- `Delivery` registers the `config apply` flags that ask for the SDK flavor's payloads.
- `RevocationAdvice` words the SDK flavor's revocation errors, and the line of each revocation
  its `Refresh` refreshed, with chalkctl's commands, such as `chalkctl node unrevoke`.
- `Upgrade`, `UpgradeFlags` and `Rollout` take part in `chalkctl upgrade`, `chalkctl node reboot`
  and `config apply`, such as the Kubernetes plugin's drain and its `--allow-downtime` flag.
- `RotationAdvice` adds what `chalkctl rotate` prints of the rotations a flavor runs.

chalkctl refuses to hand a node a flavor's payloads or certificates while the SDK flavor's
`Revocation.Admit` refuses it, or while the secrets file records the node's revocation as not
refreshed. With `--ignore-revoked` it hands them out anyway and has the SDK flavor `Refresh` the
revocations after, so no prune drops a node while what it got is valid.

`pkg/sdk/rotation` adds one interface of its own: `Rotations`, for the kinds of rotation a flavor
runs. The driver leaves out of every rotation the nodes a flavor's `Revocation` lists as revoked,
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
`Run.ConvergeInTurn`. A caller passes the nodes in the same order on every Step, as chalkctl
passes the inventory's, coordinators first, and a provider sorts them by name: the control planes
take a phase in turn in that order. A phase checks each node against everything the rotation
established so far, not only against its own step, so a node first passed in a later phase, such
as a control plane added after the switch, gets what it missed before it counts. A phase applied
that sends such a node anything is recorded applied again once the node confirms; a switch sent in
a later phase moves the rotation's switch time with it (`Convergence.Switches`). chalkctl wraps
`Step` in a loop that waits for the nodes and stops at the pauses; a Cluster API provider calls it
once per reconcile.

The SDK's texts name no command, so a plugin's `RotationAdvice` adds what `chalkctl rotate` prints
of its kinds: the lines at a pause, the refusal of a held-back finish, the advice after the finish
and of an error.

Which plugins chalkctl asks depends on where the answer comes from:

- For what the inventory and the secrets file drive, such as commands, payloads, revocations,
  roles declared in the documents, cluster checks and rotations, it asks every compiled plugin.
- It asks each compiled plugin for the validators that an image of the node's schemas runs.
- For what it reads from a node's flavor service, such as the node's status section and its
  observed role in an upgrade, it asks only the plugin of the flavor the node's Info names.

A plugin reaches the cluster and its nodes through the `Host` chalkctl gives it.
`pkg/chalkctl/flavors.go` lists the plugins, which live in `pkg/chalkctl/flavors/kubernetes` and
`pkg/chalkctl/flavors/router`.

## The console's and the status view's plugins

A flavor's section of a node's status is written once, in `pkg/statusview/flavors/<flavor>`.
chalkctl reads it through the SDK flavor's `Status` and its plugin prints it for `chalkctl status`;
the console's tab asks the node's flavor service itself and shows it. The console's
side is a `console.Tab` in `pkg/console/flavors/<flavor>`, which shows only when the node's Info
passes its `Applies`. `cmd/chalkos-console/flavors.go` lists the tabs compiled into the console.

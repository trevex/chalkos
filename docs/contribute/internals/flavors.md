---
title: "Flavors"
description: "The Go plugins of a flavor in chalkd, chalkctl, the console and the status view, and the hooks each one implements"
---

# Flavors

[An image carries the base and at most one flavor](../../how-it-works/node/architecture.md#an-image-carries-the-base-and-at-most-one-flavor) explains flavors; this page maps a flavor's Go side to the code.

A flavor's Nix side is a predefined set of NixOS modules, `chalkos.nixosModules.kubernetes` or
`chalkos.nixosModules.router`. An image lists it in its modules like any other module, and it
enables the flavor's modules in `modules/node`. Its Go side is a plugin compiled into chalkd and
chalkctl, plus a console tab and a status section. The flavor's module sets `chalkos.flavor`,
the image holds the flavor's name in `/etc/chalkos/flavor`, and a node's Info names it.

## chalkd's plugins

`pkg/chalkd/flavor` declares chalkd's side. A `Plugin` has a name, its API's handler, the
permissions of its methods and the background loops it starts in normal mode. Optional hooks add
what else the flavor does. chalkd finds them by type assertion. `pkg/chalkd/rpc` holds what the
plugins share with chalkd's own API: the permissions, the peer of a call and the RPC errors.

| Hook | What the flavor adds |
| --- | --- |
| `Health` | Its check of a new boot's health. |
| `Certificates` | Its certificates and trusted CAs in Status. |
| `Delivery` | The payloads it takes with a delivery and its part of the identity. |
| `nodeconfig.Writer` | What it writes from the running slot's documents, at boot and after each delivery. |
| `Issuer` | The issuing of node certificates on renewal. |
| `ImageFacts` | The facts of its images, from which it adds its translator to the target that config is translated for. |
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

`pkg/chalkctl/flavor` declares chalkctl's side in the same way. A `Plugin` has hooks for:

- commands;
- a node's status section;
- the admission of a delivery's payloads;
- the coordinators that upgrade and rotate take first;
- an upgrade's checks;
- what `chalkctl rotate` prints of the rotations a flavor runs.

What other clients of chalkd need too lives in the flavor's part of the SDK,
`pkg/sdk/flavors/<flavor>`, which the chalkctl plugin embeds. `pkg/sdk` declares its hooks:
`ImageFacts` for the facts of the flavor's images, `Validators` for the validators it links,
`Documents` for the filter of the documents each node of an inventory gets, `Payloads` for the
payloads of a delivery, and `CAs` for the CAs the flavor's secrets hold, which `sdk.Expiries`
reports. `pkg/sdk/rotation` adds two: `Rotations` for the kinds of rotation a flavor runs, and
`Revoking` for the nodes a flavor lists as revoked, which every rotation leaves out, the nodes that
hold the node CA, and the prune of the revoked nodes when a rotation ends. With
`Request.IgnoreRevoked` the driver asks no flavor which nodes are revoked: every node passed takes
part, and refreshing the revocations of the revoked ones it handed something is the caller's job,
as `Driver.BeforePhase` lets it find them and `Request.KeepRevoked` keeps the prune from dropping
them when that fails. chalkctl passes every
compiled plugin to `pkg/sdk` and `pkg/sdk/rotation`, and the filter to `inventory.Load`.

`Inventory` checks the inventory's nodes together; chalkctl runs the check on every inventory it
loads. `UpgradeFlags` adds a flavor's flags to `chalkctl upgrade` and `chalkctl node reboot`,
such as the Kubernetes plugin's `--allow-downtime`. The flavor's hooks of the reboot step read them
back.

The rotation driver in `pkg/sdk/rotation` runs the rotations of the OS CA and the node CA itself,
since every node takes part in them, and asks the flavors it is passed for the other kinds.
`Driver.Step` does one bounded unit of a rotation per call. It converges a batch of nodes, or one
node in turn where a flavor asks for it, as the Kubernetes flavor does for control planes, and saves
at most one phase change through a `Store`. A flavor's rotation gets a `Run`, which reaches the
nodes with the secrets' credentials, and converges a phase with `Run.Converge` or
`Run.ConvergeInTurn`. A caller passes the nodes in the same order on every Step, as chalkctl
passes the inventory's, coordinators first, and a provider sorts them by name: the control planes
take a phase in turn in that order. A phase checks each node against everything the rotation established so far,
not only against its own step, so a node first passed in a later phase, such as a control plane
added after the switch, gets what it missed before it counts. A phase applied that sends such a
node anything is recorded applied again once the node confirms; a switch sent in a later phase
moves the rotation's switch time with it (`Convergence.Switches`). chalkctl wraps `Step` in a loop that waits for the nodes and stops at the
pauses; a Cluster API provider calls it once per reconcile.

The SDK's texts name no command, so a plugin's `RotationAdvice` adds what `chalkctl rotate` prints
of its kinds: the lines at a pause, the refusal of a held-back finish, the advice after the finish
and of an error.

Which plugins chalkctl asks depends on where the answer comes from:

- For what the inventory and the secrets file drive, such as commands, payloads and rotations, it
  asks every compiled plugin.
- It asks each compiled plugin for the validators that an image of the node's schemas runs.
- For what it reads from a node's flavor service, such as the node's status section and its part
  in an upgrade, it asks only the plugin of the flavor the node's Info names.

A plugin reaches the cluster and its nodes through the `Host` chalkctl gives it.
`pkg/chalkctl/flavors.go` lists the plugins, which live in `pkg/chalkctl/flavors/kubernetes` and
`pkg/chalkctl/flavors/router`.

## The console's and the status view's plugins

A flavor's section of a node's status is written once, in `pkg/statusview/flavors/<flavor>`.
chalkctl's plugin prints it for `chalkctl status`, and the console's tab shows it. The console's
side is a `console.Tab` in `pkg/console/flavors/<flavor>`, which shows only when the node's Info
passes its `Applies`. `cmd/chalkos-console/flavors.go` lists the tabs compiled into the console.

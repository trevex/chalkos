---
title: "Architecture for developers"
description: "Where Nix and Go meet, how a flavor splits across the code, and where to make each kind of change"
---

# Architecture for developers

chalkos is two halves: Nix modules that build a cluster's images, and Go programs that read the
cluster's YAML and install and operate the nodes. This page shows where the halves meet, how a
flavor spreads across both and where each kind of change goes.
[Architecture](../how-it-works/node/architecture.md) explains the system as a user sees it.

## Nix and Go meet at the image and the node's config

Go code never evaluates Nix. Nix builds images, and everything about a cluster or a node is YAML
that Go reads. They meet in three places:

- The image directory. `chalkos.lib.mkImage` (`lib/images.nix`) builds one per image from the node
  modules (`modules/node`). Beside the raw image it holds `metadata.json`, `facts/` and `schemas/`,
  the JSON Schemas of the config kinds the image accepts. chalkctl and chalklab read them there,
  or from a running node through the Contract method.
- The files the image carries in `/etc/chalkos`, which the node modules write, and its
  `/etc/os-release`. `pkg/contract` loads the schemas and the definition files as one contract.
  chalkd loads the running image's contract once as it starts. For an image it checks config
  for, it loads the contract from that image's own `/etc/chalkos`.
- A node's config. chalkctl reads the documents the fleet documents give the node (`pkg/fleet`)
  and checks them against the schemas of the image its pool names. `pkg/config` translates them
  into the identity the node applies. A flavor with a Go side adds its part through a
  translator of its SDK flavor, which stores it in the identity under the flavor's name.
  chalkd checks the documents again against its own image's schemas, keeps them on STATE and
  translates them the same way.

[Outputs of an image build](../reference/image-layout.md#outputs-of-an-image-build) and
[Paths on a running node](../reference/image-layout.md#paths-on-a-running-node) list the files.
The diagram follows an image and a node's YAML to a running node.

```mermaid
flowchart LR
    modules["node modules<br/>modules/node"] -->|mkImages, nix build| image["image directory<br/>schemas/, facts/, metadata.json"]
    yaml["fleet documents and YAML documents"] -->|reads| chalkctl["chalkctl<br/>pkg/fleet, pkg/config"]
    image -->|schemas, facts| chalkctl
    chalkctl -->|install, config over the node API| chalkd["chalkd<br/>pkg/chalkd"]
    image -->|/etc/chalkos, os-release| chalkd
    chalkd -->|config| state["STATE"]
```

## A flavor spans an image's modules and, optionally, Go plugins

A flavor is what an image's own modules add beside what every image has: a module sets
`chalkos.flavor`, which writes the flavor's name to `/etc/chalkos/flavor`, and declares the
flavor's hooks and orchestration descriptor. chalkos ships no flavor. The test images carry the
example flavor `chalktest` (`modules/testing/hooks.nix`), and the Kubernetes and router
distributions built with chalkos live in [chalk8s](https://github.com/chalkos-dev/chalk8s) and
[chalknos](https://github.com/chalkos-dev/chalknos), which stay on chalkos v0.15 until they are
rebuilt on chalkos's coming format release.

A flavor that needs more than hooks and a descriptor adds a Go plugin to each program that serves
it, and its part in the SDK, which chalkctl and other clients of chalkd share. Each program takes
the plugins from its `main`, and chalkos's own mains pass none:

| Program | The flavor's plugin | Passed to |
| --- | --- | --- |
| chalkd | a `pkg/chalkd/flavor` plugin: the flavor's API, loops, hooks, commands and actions | `daemon.Main` in the flavor's chalkd `main` |
| chalkctl | a `pkg/chalkctl/flavor` plugin: commands, status, delivery and upgrade hooks, and what `chalkctl rotate` prints of its rotations | `chalkctl.New` in the flavor's chalkctl `main` |
| SDK | a `pkg/sdk/flavor` flavor: the facts of its images, its linked validators, the documents a node gets, its rotations, its part of a revocation and the expiry of its CAs | embedded by the chalkctl plugin; passed by other clients to `pkg/sdk` |
| Console | a `console.Tab`: the flavor's tab | `console.Options.Tabs` in the flavor's console `main` |

Common code names no flavor. `pkg/sdk` asks the flavors its caller passes, `pkg/fleet` takes its
filters from chalkctl's plugins through `pkg/sdk`, and `pkg/identity` keeps each flavor's part
without interpreting it.
[Flavors](internals/flavors.md) describes the hooks.

## Layout rules

The layout follows these rules, so each change has one place to go:

- An extension is a NixOS module in an image's `modules`: its kinds, its units, their outputs and
  their effects, together.
- The node modules declare the image options; `lib/images-arguments.nix` declares the arguments
  of `mkImage` and `mkImages`. Everything about a cluster or a node is a config kind, not an
  option.
- Go code reads a node's config documents and the image's files alone.
- `nix/` holds how the repository builds and checks chalkos: the packages, the overlay, the flake
  outputs, the docs build, the checks and the test images.
- `nix/overlay/default.nix` adds `pkgs.chalkos`, the scope of chalkos's programs and Go
  toolchain. The flake exports it as `overlays.default`, and mkImage applies it to the images'
  nixpkgs. The node modules take chalkos's programs and scripts from that scope and decide where
  and with which arguments an image runs them.
- A script a module builds from its config sits next to that module.
- `cmd/` holds the mains, which wire packages up; logic worth testing lives in `pkg/`.

## Where to change what

Each row names where a change goes and the checks that cover it. `nix build
.#checks.x86_64-linux.<check>` runs one check.

| To change | Edit | Check with |
| --- | --- | --- |
| A NodeService method | `api/chalkos/node/v1/node.proto`, then `buf generate`; the handler and its `permissions` entry in `pkg/chalkd` | `api-generated`, `docs-generated`, `go-unit`, `go-lint` |
| A flavor plugin's interface | `pkg/sdk/flavor`, `pkg/chalkd/flavor`, `pkg/chalkctl/flavor`, and the third-party tests beside them | `go-unit`, `go-lint` |
| A chalkctl command or flag | `pkg/chalkctl` and its `help.go`, then `nix run .#docgen` | `go-unit`, `docs-generated`, `docs` |
| A chalklab or chalkbuild command | `pkg/chalklab` or `pkg/chalkbuild` and its `help.go`, then `nix run .#docgen` | `go-unit`, `docs-generated` |
| Parsing or translating config | `pkg/config`, `pkg/identity` | `go-unit`, `go-lint` |
| A kind every image accepts | `modules/node/kinds/` | `eval-kinds`, `eval`, `image-tests`, `docs-generated` |
| The CEL functions of change rules | `pkg/rules` | `go-unit`, `rules` |
| How a delivery is checked and applied | `pkg/check`, `pkg/outputs`, `pkg/effects`, `pkg/chalkd/apply.go` | `go-unit`, `image-tests` |
| An image's checker | `pkg/imagecheck`, `chalkd check` in `pkg/chalkd/daemon`, `pkg/chalkd/imagecheck.go` | `image-checker`, `go-unit`, `e2e-upgrade` |
| The install | `pkg/install`, `pkg/chalkd/install.go` | `go-unit`, `e2e-install`, `e2e-installer` |
| Staging, activation or an upgrade | `pkg/upgrade`, `pkg/chalkd/staged.go`, `pkg/chalkctl/upgrade.go` | `go-unit`, `e2e-upgrade` |
| Disks, STATE, VAR or volumes | `pkg/storage` and its subpackages, `pkg/config/storage.go`, `cmd/chalkos-storage` | `go-unit`, `e2e-image` |
| Secure Boot checks or signing | `pkg/secureboot`, `pkg/imagesign` | `go-unit`, `e2e-secureboot` |
| OCI images | `pkg/ociimage`, `pkg/chalkbuild` | `go-unit`, `image-oci` |
| The node's clock | `modules/node/time.nix` | `chrony-dhcp`, `image-tests` |
| Status or the console | `pkg/statusview`, `pkg/console` | `go-unit`, `e2e-image` |
| The arguments of mkImage and mkImages | `lib/images.nix`, `lib/images-arguments.nix` | `eval`, `image-tests`, `docs-generated` |
| Kernel modules or the closure | `modules/node/kernel.nix`, `modules/node/base/closure.nix` | `kernel-modules`, `image-size`, `bootspec` |
| The flavor of the test images | `modules/testing/hooks.nix`, `modules/testing/orchestration.nix` | `image-tests`, `e2e-upgrade` |
| A documentation page | `docs/` | `docs` |

[Testing](testing.md#flake-checks) maps more parts to their checks.

## Read further

- [Packages and programs](packages.md) lists every directory of `cmd/` and `pkg/`.
- [Nix code](nix.md) describes the modules and `lib/`.
- [Internals](internals/index.md) maps the node API, flavor plugins, config redaction, chalkd's
  sandbox, the install, staging and storage matching to their code.
- [Development setup](development.md) lists the commands of a development loop.

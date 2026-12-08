# chalkos

[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/chalkos-dev/chalkos/badge)](https://scorecard.dev/viewer/?uri=github.com/chalkos-dev/chalkos)

chalkos builds API-driven, immutable Linux distributions from NixOS modules. It follows the
operating model of [Talos Linux](https://www.talos.dev/): nodes boot a read-only image, have no
logins, and are managed through an API over mutual TLS. Where Talos is one distribution, chalkos
is the toolkit that builds such a distribution for a purpose, with Nix and the NixOS module
system. An image's own modules give it its purpose, and a flavor when its nodes act as one
cluster: a module names the flavor and declares the hooks that fleet tools run around each change.

A Nix flake calls `chalkos.lib.mkImages` with a list of images, each a platform and NixOS modules.
Each image is a disk image with an erofs Nix store on dm-verity and a unified kernel image that
Secure Boot verifies. Nodes keep their state on encrypted partitions sealed to the TPM, upgrade
between A/B slots and fall back to the image before when a new one does not boot healthy. chalkd on
each node serves the node API, and chalkctl installs, configures and upgrades the nodes.

chalkos adds two things to that model, both about config:

- The image carries the schemas of its config. A NixOS module declares a config kind, much as a
  CustomResourceDefinition declares one in Kubernetes, with its fields, defaults and CEL rules.
  The build turns the kinds into JSON Schemas inside the image, so chalkctl checks a node's YAML
  against the exact image the node runs before it sends anything, and the node checks it again.
- A node keeps one config slot per image. An upgrade delivers the config for the new image, which
  that image checks with its own schemas, rules and renderers before the node installs it, while
  the image before keeps the config it ran. A kind can change incompatibly between two images, and
  a fallback still boots with config its image understands.

Outside containers, nodes also run nothing the image did not bring. They carry no shell, every
writable file system is mounted noexec except the directories the image's modules run programs
from, such as a container runtime's root, and with Secure Boot on and the module policy left on, as it is by default, the
kernel loads modules only from the signed image. The
[security model](https://chalkos.dev/how-it-works/node/security/) lists what each
attacker position reaches.

The rest of the toolkit serves the same workflow: an extension API to declare kinds, render config
files, react to changes and add diagnostics; tests of what an image renders, refuses and reloads,
run by `nix flake check`; chalklab, which runs a fleet's nodes as QEMU virtual machines; and chalkbuild,
which signs images and publishes them to OCI registries.

chalkos is before 1.0; its options, commands and node API still change between releases.

Documentation: https://chalkos.dev/

## Kubernetes and routers

The Kubernetes and router flavors live out of tree, in distributions built with chalkos:
[chalkos-router](https://github.com/chalkos-dev/chalkos-router) is rebuilt on current chalkos, and
[chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) is being rebuilt there, with bring-up
working and operations, the rollout and the rest following.

## Quick start

A flake builds an image with `chalkos.lib.mkImages`, and chalklab installs it on a QEMU virtual
machine with Secure Boot and a TPM. It needs an x86-64 Linux machine with Nix and flakes, access to
`/dev/kvm` and about 2 GiB of free memory:

<!-- x-release-please-start-version -->
```nix title="flake.nix"
{
  inputs.chalkos.url = "github:chalkos-dev/chalkos/v0.23.0";
  outputs = { self, chalkos, ... }: {
    packages.x86_64-linux.node-kvm = (chalkos.lib.mkImages {
      bootstrapCA = ./bootstrap-ca.pem;
      images = [ { name = "node-kvm"; platform = "kvm"; } ];
    }).node-kvm;
  };
}
```
<!-- x-release-please-end -->

In a git repository with the cluster files `chalkos.yaml`, a node's config and the lab file
`chalklab.yaml` beside the flake, as the quick start writes them:

<!-- x-release-please-start-version -->
```sh
nix shell github:chalkos-dev/chalkos/v0.23.0#chalkctl \
  github:chalkos-dev/chalkos/v0.23.0#chalklab nixpkgs#jq
chalkctl gen secrets --cluster quickstart --plaintext
jq -r '.ca[0]' quickstart.pub.json > bootstrap-ca.pem
git add flake.nix quickstart.pub.json bootstrap-ca.pem && nix build .#node-kvm -o images/node-kvm
chalklab create --secrets=quickstart.json
```
<!-- x-release-please-end -->

`chalklab create` starts the virtual machine, installs the node with `chalkctl install` and prints
how to reach it with chalkctl. `chalklab destroy` removes the lab. The
[quick start](https://chalkos.dev/get-started/quick-start/) walks through every
file and step.

## Development

[CONTRIBUTING.md](CONTRIBUTING.md) sets up the development shell, runs the tests and says how to
commit a change.

## Security

Report a vulnerability privately, as [SECURITY.md](SECURITY.md) describes, never in a public issue.

## Licence

chalkos is licensed under the [Apache License 2.0](LICENSE). The images and the installer of a
release also contain third-party software, each component under its own licence; [NOTICE](NOTICE)
says where to get their source.

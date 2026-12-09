---
title: "What is chalkos"
description: "What chalkos builds, what sets it apart, and the model of a cluster from images and config to an upgrade"
---

# What is chalkos

chalkos is a toolkit that builds API-driven, immutable Linux distributions from NixOS modules. It
takes its operating model from [Talos Linux](https://www.talos.dev/): nodes boot a read-only
image, have no logins, and change only through an API. Talos is one distribution, made for
Kubernetes. chalkos lets an image author build the distribution a set of machines needs, from the
modules and packages of the NixOS ecosystem. The kinds of an image's config live in the image, and
each node's config is checked against the image that runs it.

A release of chalkos publishes chalkctl, chalkbuild and the installer, and no node images. A fleet
builds its images with Nix from the chalkos of a release and hands them to its nodes from a
directory or from a registry of its own. [Releases](releases.md) lists what a release publishes,
and [Release your own images](../guides/release-your-images.md) publishes a fleet's images.

A chalkos cluster's nodes boot read-only images that Nix builds, take every setting of the
cluster from YAML documents, run a node agent instead of logins, and are upgraded by replacing the
whole image. Nix builds the images and nothing else; chalkctl delivers the documents to the
nodes, and the images too unless the nodes pull them from a registry. chalkctl never runs Nix.
Most sections below link the How chalkos works page
that explains their part, and the glossary defines the terms.

The flowchart shows how the parts connect, from the flake and the YAML files to a running node.

```mermaid
flowchart LR
    flake["flake with mkImages"] -->|nix build| images["image directories"]
    yaml["YAML files and chalkos.yaml"] --> chalkctl
    secrets["secrets file"] --> chalkctl
    images --> chalkctl
    chalkctl -->|"node API, mutual TLS"| chalkd["chalkd on the node"]
    chalkd -->|writes| disk["slots, STATE, VAR"]
```

## Nix builds images

A flake calls `chalkos.lib.mkImages` with a list of images. Each has a name, such as the quick
start's `node-kvm`, a platform and NixOS modules: the software its nodes run, such as drivers, the
services of extensions and a flavor. A platform, `metal` or `kvm`, adds the console, agents and
drivers of a kind of machine. Each build is an image directory holding the raw disk image and the
JSON Schemas of the config the image accepts. Every node that runs an image boots the same bytes,
so an image holds nothing about a particular cluster or node. An image has no version: its store's
root hash identifies it, and the git revision the flake passes to `mkImages` says which commit it
was built from. The flake's `flake.lock` pins the chalkos version. See
[Your first image flake](../build/first-image.md) and [The image](../how-it-works/node/image.md).

## YAML documents configure the nodes

Everything that differs between clusters and nodes is a node's config: config documents in the style
of Kubernetes objects, each of a kind such as `Network`, `SystemDisk`, `TimeSync`, `Host` or an
extension's own. The cluster files, `chalkos.yaml`, name each cluster and each node, the address
chalkctl reaches it at, the image it runs and the files of its documents: files every node gets,
files of its cluster, of its pool and its own. Each Cluster's `images` name the image directories or
registry references, and a pool's `imageName` the image its nodes run. A node's name in the cluster
files goes into its node certificate at install and stays its name: its partition UUIDs, its recovery key and by default its hostname derive from it. `chalkctl
validate` checks every node's documents against its image's schemas without reaching a node;
chalkctl delivers them at install and with `chalkctl config apply`, and chalkd applies them at every
boot. See [Config and cluster files](../how-it-works/node/config.md).

## Flavors make the distribution

The node OS alone boots, takes its network, disks and time servers from config, and serves the
node API. An image without a flavor is a minimal appliance for whatever its own modules run. A
flavor gives the nodes of a cluster a shared purpose, such as a replicated database, and is
something the image's own modules add: a module sets `chalkos.flavor` to the flavor's name, such as
`"acmedb"`, and declares the flavor's hooks in `chalkos.hooks` and its orchestration descriptor in
`chalkos.orchestration`. The hooks are the checks and actions a flavor needs around a change, such
as draining a node before its reboot. The descriptor tells chalkctl in which order the cluster's
nodes change and which hooks run around each step. An image carries one flavor at most, and the
cluster files' `Cluster` names the flavor its images carry. See
[How a node works](../how-it-works/node/overview.md) and
[Orchestrate a flavor](../build/orchestrate-a-flavor.md).

Kubernetes and router distributions built with chalkos live in
[chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) and
[chalkos-router](https://github.com/chalkos-dev/chalkos-router). chalkos-router is rebuilt on
current chalkos, and chalkos-k8s is being rebuilt there, with bring-up working and operations, the
rollout and the rest following.

## The image carries the schemas of its config

Each kind is declared in a NixOS module of the image, much as a CustomResourceDefinition declares
a resource in Kubernetes: its fields as NixOS options with types and defaults, and CEL rules that
compare a document with the one the node runs. chalkos declares its own kinds this way, and an
extension declares more beside them. The image build turns every kind into a JSON Schema and puts
the schemas into the image and its image directory.

The schemas travel with the image, so config is always checked against the image that will run
it. `chalkctl validate` checks each node's documents against the schemas of the node's image,
without reaching a node. A delivery checks them again on the node, where the image's validators
and renderers also run, before anything changes. A misspelled field, a value a service cannot
read, or a change a kind forbids is refused with the document and field it concerns. See
[Declare a config kind](../build/declare-a-kind.md).

## A node keeps config per image

A node keeps one config slot for each image it holds, named by the image's root hash. An upgrade
delivers the documents for the new image with it, and the new image checks them with its own
schemas, rules and renderers before the node writes anything to its inactive slot. The image
before keeps the slot it ran with.

A kind can therefore change incompatibly from one image to the next, such as a new required field
or a new API version. The upgrade carries documents of the new form to the new image, and a
rollback boots the image before with documents of the old form, which it still understands. An
operator can also stage config for an image that is not running yet, with
`chalkctl config apply --staged`. See
[A node keeps one config slot per image](../how-it-works/node/config.md#a-node-keeps-one-config-slot-per-image), and
[Change a kind incompatibly](../build/change-a-kind.md) for a rollout of such a change.

## The secrets file stays with the operator

`chalkctl gen secrets` writes every secret of a cluster once into the cluster's secrets file: the
cluster CA that the node API trusts, the cluster's node issuer, the materials its images declare, such
as a flavor's CAs and keys, and the secret that recovery keys derive from. `chalkctl secrets sync`
adds what images built later declare. It is `<cluster>.age`, encrypted with age, or `<cluster>.json`
in plain text with `--plaintext`. Images carry at most its cluster CA's certificate, as their
Bootstrap CA, and the cluster files name no secrets: chalkctl reads the file only where `--secrets`
names it. People who operate nodes without the whole file get a client file, a certificate of the
client role reader, operator or admin. See [Security model](../how-it-works/node/security.md).

## A node starts in maintenance mode

`mkImages` also builds the installer. A machine booted from the installer, or from a disk written
with a node's image, comes up in maintenance mode and waits for `chalkctl install`, which makes it
a node of the cluster. From then on the node runs in normal mode until it is reinstalled.
[How a node works](../how-it-works/node/overview.md) follows a node through the install, its boots,
upgrades and recoveries.

## The disk holds two slots and encrypted state

A system disk holds the ESP, two
slots for the read-only store,
STATE with the node's config and certificates, and VAR for
everything the node writes, such as its services' data and its logs. By default STATE and VAR are LUKS2
volumes whose keys the TPM unseals only under the same Secure
Boot state. See [Storage and
encryption](../how-it-works/node/storage.md).

## chalkd is the only way in

Nodes have no SSH and no login. chalkd serves the
[node API](../reference/api.md) on TCP port 50000 over mutual TLS and accepts only clients whose
certificate chains to the cluster CA; the client role in the certificate decides which methods it may
call. Status, logs, config, reboots, upgrades, a flavor's hooks and certificate rotation all go
through it. See [Architecture](../how-it-works/node/architecture.md) and
[Security model](../how-it-works/node/security.md).

## Outside containers, nothing runs that the image did not bring

A node runs programs from its store alone, which dm-verity checks against the signed UKI. Node
images carry no shell: the build fails when a shell is in the image's system. Every writable
file system, from `/tmp` to STATE and VAR, is mounted noexec, so a file written on the node does
not run as a program. The only exceptions are the directories the image's modules name, such as
a container runtime's root. With Secure Boot on, the kernel loads modules only from
the signed image, under an IPE policy that the db key signs. An image built with
[`chalkos.kernel.modulePolicy.enable`](../reference/image-options.md#chalkoskernelmodulepolicyenable)
set to false leaves the policy out. See
[Programs run from the store alone](../how-it-works/node/security.md#programs-run-from-the-store-alone)
and [Kernel modules load from the image alone](../how-it-works/node/security.md#kernel-modules-load-from-the-image-alone).

## Upgrades replace the whole image

An upgrade starts with a new build: `nix build` writes a new image directory where the cluster
files' images point. `chalkctl upgrade` gives each node the image the cluster files name for
it. The node writes the image into its inactive slot and boots it on trial: a boot that passes the
health check is blessed, and a node whose new image never passes falls back to the image before.
chalkctl upgrades the nodes in the order the image's flavor describes, one at a time without a
flavor, and stops at the first rollback. See
[Upgrades](../how-it-works/node/upgrades.md).

## Certificates renew, CAs rotate on command

A node reports in its status when its node certificate needs `chalkctl node renew`, unless its
image's flavor renews it on the node. A CA or key changes only when an operator runs
`chalkctl rotate`. `chalkctl node revoke` refuses a node's or a client file's certificates by name,
on every node of the fleet. See [Certificates](../how-it-works/node/certificates.md).

## Where chalkos fits

chalkos suits machines that should run as appliances, on bare metal or as virtual machines under
KVM. Every node that runs an image boots the same verified bytes, and nobody logs in to change it.
An upgrade either becomes healthy or rolls back by itself. An image author adds the services of an
appliance as NixOS modules, with config kinds of their own, and a flavor when its nodes act as one
cluster. It suits teams that already describe systems in Nix, because an
image can use any NixOS module and any package of nixpkgs. Only the images need Nix. chalkctl
reads the YAML files and the image directories a build produced, so the machine that installs and
operates the nodes needs no Nix, an air-gapped one included.

chalkos is a poor fit where a node needs hand changes or interactive logins. Today it is also a
poor fit for machines that are neither x86-64 bare metal nor KVM virtual machines. Debugging goes
through the node API: its status, logs and the diagnostics an image declares.

## Compared with Talos

chalkos follows the operating model of Talos Linux: an immutable OS without logins, managed
through a mutual-TLS API with a client file of a client role (reader, operator or admin), A/B
upgrades. Talos is a distribution for Kubernetes; chalkos builds distributions. It differs where that and Nix change the trade-offs:

| Topic | Talos | chalkos |
| --- | --- | --- |
| Purpose | A distribution for Kubernetes nodes. | A toolkit that builds distributions from an image's own modules, such as [chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) for Kubernetes nodes. |
| Configuration | One machine configuration per node in Talos's own YAML schema, applied through the API. | YAML documents in the style of Kubernetes objects, one kind per concern, such as `Network`, `SystemDisk` and `TimeSync`, which cluster files assign to nodes. chalkctl and chalkd check them against the JSON Schemas the image carries, and a NixOS module in the image can declare a kind of its own. |
| Config across upgrades | One machine configuration per node, which the node keeps across upgrades. | One config slot per image on each node. An upgrade brings the config for the new image, which that image checks, and a rollback boots the image before with its own config, so a kind can change incompatibly between images. |
| Images | One image for every node, extended with signed system extensions. | One image per kind of node and platform, built from NixOS modules, so a GPU image carries the GPU drivers and the others do not. The kernel is nixpkgs's, with its modules filtered per image, so the binary cache keeps working. |
| Node certificates | Control planes hold the root CA's key. | Each cluster has a node issuer, an intermediate that may issue only server and client certificates. The cluster CA's key stays in the secrets file and never reaches a node. |
| Upgrades | The node pulls an installer image from a registry. | chalkctl streams an image Nix built to chalkd, or chalkd pulls it from a registry by the digest chalkctl names, and writes it into the inactive slot. |
| Maturity | Released, with images for many clouds, hypervisors and boards. | Before 1.0; bare metal and KVM on x86-64. |

## Compared with NixOS

A NixOS machine changes in place: `nixos-rebuild` builds a new generation into the writable
`/nix/store` on the machine and switches to it. A chalkos node has neither a Nix daemon nor
`switch-to-configuration`. Its store is a read-only erofs file system that dm-verity checks block
by block. Its root is a tmpfs and its `/etc` is read-only, so the running system is exactly the
image that was built and signed. A change to its software becomes a new image. chalkd writes it
into the inactive slot and boots it with boot counting, and a boot that does not become healthy
returns to the image before without anyone at the console.

The module system stays from NixOS. An image's modules are ordinary NixOS modules, so services,
kernel settings and packages are declared as on any NixOS machine. The cost is that every change
to a node's software is an image upgrade with a reboot. Only a node's config changes without one:
hostname, network, storage, time servers and extension documents.

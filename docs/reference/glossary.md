---
title: "Glossary"
description: "The terms of the chalkos documentation, each with a short definition and the page that explains it"
---

# Glossary

Each entry defines a term the documentation uses repeatedly and links to the page that explains
it. The first sentence of an entry is a short definition, which every page shows as a tooltip on
the term. Option, command and API names link to the generated reference.

## A/B { #a-b }

The update scheme of a node's disk, with two [slots](#slot), A and B, that each hold an
[image](#image). The node boots one slot while an [upgrade](#upgrade) writes the other, so the
image it ran before stays on disk for a [rollback](#rollback). See
[The image](../how-it-works/node/image.md).

## Admin { #admin }
<!-- abbr: none -->

The [client role](#client-role) that may call almost every method of the node API. It may call
every method but the hooks of the role `node`, through which a flavor may let nodes renew their
certificates: install, config changes, volume resets and rotations among them. See [Security model](../how-it-works/node/security.md).

## Blessed boot { #blessed-boot }

A boot that the [health check](#health-check) found healthy. After it,
`systemd-bless-boot` removes the boot counter from the [UKI](#uki)'s file name. Nothing rolls a
blessed image back on its own. See [Boot, health and rollback](../how-it-works/node/boot-and-rollback.md).

## Boot counting { #boot-counting }

systemd-boot's count of the tries a newly installed image has left. The count is kept in its
UKI's file name (`chalkos_<generation>+3.efi`). Each boot that is not [blessed](#blessed-boot)
uses a try; with none left, systemd-boot boots the previous image. The number of tries is
[`chalkos.upgrade.bootTries`](image-options.md#chalkosupgradeboottries). See
[Boot, health and rollback](../how-it-works/node/boot-and-rollback.md).

## Bootstrap CA { #bootstrap-ca }

The CA whose clients an image or installer built with
[`bootstrapCA`](mkimages.md#bootstrapca) accepts in [maintenance mode](#maintenance-mode), before a node is
installed. It is a CA of its own, which
[`chalkbuild bootstrap-ca new`](cli/chalkbuild_bootstrap-ca_new.md) creates, or the
[cluster CA](#cluster-ca). An installed node trusts its cluster CA instead, so the Bootstrap CA
plays no part after the install. An image without one accepts any client in maintenance mode. See
[Bootstrap CA](../operate/bootstrap-ca.md).

## chalkbuild { #chalkbuild }

The command that prepares the images Nix builds for a cluster's nodes. `chalkbuild sign` signs
a copy of an [image directory](#image-directory) with the Secure Boot [db](#db-and-dbx) key, on
the machine that holds the key, and checks the copy against the db certificate. It never talks
to nodes. See [its commands](cli/chalkbuild.md) and
[Sign images for Secure Boot](../build/sign-images.md).

## chalkcfg { #chalkcfg }

The command on every node that prints the node's [config documents](#config-document). It reads them
from `/run/chalkos/config` and prints them by kind and name, as names, JSON, YAML, a jsonpath
expression or a Go template. It has no network access and never prints `Secret`s or the documents of
withheld kinds. An image's NixOS modules build its commands with
[`chalkos.kinds.<Kind>.get`](extension-api.md#chalkoskindsget), which checks a path against the
kind's options when the image is evaluated. See [its commands](cli/chalkcfg.md).

## chalkctl { #chalkctl }

The command-line client of chalkos. It reads clusters from [cluster files](#cluster-files) and
the [image directories](#image-directory) it names for the nodes, installs, upgrades and operates
nodes through [chalkd](#chalkd), and issues certificates from the [secrets file](#secrets-file). It
never builds or signs images or runs Nix. See [its commands](cli/chalkctl.md) and
[Architecture](../how-it-works/node/architecture.md).

## chalkd { #chalkd }

The agent on every node. It serves the [node API](api.md) on TCP port 50000 over mutual TLS,
installs and upgrades the node, applies its [config](#config), runs the hooks of its image's
[flavor](#flavor) and decides whether a boot is healthy. See
[Architecture](../how-it-works/node/architecture.md).

## chalklab { #chalklab }

The command that runs the `kvm` nodes of one or more clusters as QEMU virtual machines on one
machine. Each virtual machine has Secure Boot and a TPM, and `chalklab create` installs the nodes
and writes a client file per cluster. See [its commands](cli/chalklab.md) and the
[quick start](../get-started/quick-start.md).

## Change rule { #change-rule }
<!-- abbr: change rules, Change rules -->

A CEL expression that a config must make true for the image to accept it. An image's schemas
declare it on a [kind](#kind) or on one of its fields. A rule that is false refuses the config,
or says it takes [`chalkctl storage reset`](cli/chalkctl_storage_reset.md) or a reinstall. See
[Guard changes with rules and facts](../build/guard-changes.md).

## Client file { #client-file }
<!-- abbr: client files, Client files -->

A JSON file that lets someone operate nodes without the [secrets file](#secrets-file). It holds a
client certificate of one [client role](#client-role), its key, its cluster and the cluster CA
certificate, and [`chalkctl client new`](cli/chalkctl_client_new.md) issues it. A command on
another cluster refuses it, and a node of another cluster fails the TLS handshake with it. See
[Set up your workstation](../operate/workstation.md) and
[Security model](../how-it-works/node/security.md).

## Client role { #client-role }
<!-- abbr: client roles, Client roles -->

The permission a client certificate grants on the node API: [reader](#reader),
[operator](#operator) or [admin](#admin). The role is taken from the certificate's Organization,
and each role is allowed what the roles before it are. A certificate issued through the
[node issuer](#node-issuer) has the role `node`, which may only renew its node certificate. See
[Security model](../how-it-works/node/security.md).

## Cluster CA { #cluster-ca }

The root certificate authority of a cluster's node API: chalkd and chalkctl trust only
certificates that chain to it. It lives in the [secrets file](#secrets-file), is valid for ten
years and signs the [node issuer](#node-issuer) and client certificates.
`chalkctl rotate <cluster>/ca` replaces it. See
[Certificates](../how-it-works/node/certificates.md).

## Cluster files { #cluster-files }

The files that tell chalkctl about a site's clusters and nodes: `Cluster`s, their `MachinePool`s
and the pools' `Machine`s. A Cluster names its [flavor](#flavor), each [image](#image) of its nodes
by its [image directory](#image-directory) or its reference in a registry, the files its nodes get
and its [secrets file](#secrets-file). Documents may hold several Clusters, and each command works
on one: the one `-c` or the [context](#context) names, else the only one. A [pool](#pool) names its cluster, the image its nodes run, and each machine
with the address chalkctl reaches it at and its own files; a `Machine` document can declare a
machine of a pool instead. Paths are relative to the file that names
them. chalkctl reads the file or directory `--file` names, else the one the
[context](#context) names, else `chalkos.yaml` in the current directory. They stay on the operator's machine. The keys of a
pool's `machines` and the names of `Machine` documents are the [node names](#node-name). See [Cluster files](cluster-files.md) and
[Config and cluster
files](../how-it-works/node/config.md#cluster-files-give-each-node-a-set-of-files).

## Config { #config }
<!-- abbr: none -->

A node's configuration at runtime: a set of [config documents](#config-document). Each document is
of a [kind](#kind) its image accepts, such as `Host`, `Network`, `SystemDisk`, `TimeSync` or an
extension's own. The [cluster files](#cluster-files) name the YAML files whose documents form a
node's set. chalkctl checks the set against the schemas of the node's image and delivers it at
install and with [`chalkctl config apply`](cli/chalkctl_config_apply.md); chalkd checks it again,
keeps it on [STATE](#state) and applies it at every boot. A new set replaces the node's previous one
as a whole. Secrets travel as `Secret` documents and reach only the services that read the kinds
referencing them. See [Config and cluster files](../how-it-works/node/config.md).

## Config document { #config-document }
<!-- abbr: config documents, Config documents -->

One object of a node's [config](#config), written in YAML like a Kubernetes object. It has an
`apiVersion` of a group and a version, a `kind`, a `metadata.name` and a `spec`. The schema of its
[kind](#kind) defines the `spec`; [Config kinds](kinds.md) lists the fields of the built-in kinds.
On the node, chalkd writes each document except `Secret`s and those of withheld kinds to `/run/chalkos/config/<group>/<Kind>/<name>.json`. See [Config and cluster
files](../how-it-works/node/config.md#a-config-document-is-an-object-of-one-kind).

## Config slot { #config-slot }
<!-- abbr: config slots, Config slots -->

The directory on STATE that holds a node's config for one image, named by the image's root hash.
It is `/state/config/<root-hash>` on [STATE](#state), and holds the documents as delivered, the
same documents with the schemas' defaults filled in, the config's version and the node's
[identity](#identity). Each image's boot loads its own slot, so a [rollback](#rollback) boots the
previous image with the config it ran. An install or an [upgrade](#upgrade) writes the slot of the
image it writes, and `chalkctl config apply` that of the running image. An upgrade removes the
slots of images no UKI on the ESP boots any more, so a node holds at most two. See
[Config and cluster files](../how-it-works/node/config.md#a-node-keeps-one-config-slot-per-image).

## Context { #context }
<!-- abbr: none -->

A named entry of chalkctl's config file, `~/.config/chalkos/config.yaml`, that names the
[cluster files](#cluster-files), a cluster of them and the [client file](#client-file) or
[secrets file](#secrets-file) of commands on that cluster. `--context` or `$CHALKOSCONTEXT` names
one, else chalkctl takes the current one, unless `chalkos.yaml` in the current directory is other
cluster files. [`chalkctl client new`](cli/chalkctl_client_new.md) writes one, and `chalklab
create` registers one per lab cluster. A context names no nodes or addresses. See
[Contexts](../operate/contexts.md).

## Contract { #contract }

What an image accepts as [config](#config) and declares about itself: its name, platform,
flavor, kind schemas and its flavor's facts, hooks, orchestration descriptor and materials. The
name and platform are the ones the image was built with, and the schemas are the JSON Schemas of
its [kinds](#kind). The image carries them below `/etc/chalkos`, and its
[image directory](#image-directory) has them as `metadata.json`, `schemas/`, `facts/` and the
flavor's JSON files. chalkctl reads the contract from the image directory when it validates
config, installs from the [installer](#installer) or upgrades a node, and from the running node
with the [Contract](api.md#method-contract) method when it applies config. On an upgrade, the node
reads it from the image it wrote. See [Image and partition layout](image-layout.md).

## Cutoff { #cutoff }
<!-- abbr: cutoffs, Cutoffs -->

The time on the [revocation list](#revocation-list) before which every node and client
certificate of a name is refused. [`chalkctl node revoke`](cli/chalkctl_node_revoke.md) sets it,
so a certificate issued later for the same name passes. See
[Chain of trust](../how-it-works/node/trust.md#revocation-lists-refuse-certificates-by-name).

## db and dbx { #db-and-dbx }

The UEFI firmware's Secure Boot databases: db lists what the firmware boots, dbx what it
refuses. Both hold certificates and hashes of binaries. A chalkos image boots under Secure Boot
when its signer's certificate is in db and nothing of it is in dbx. See
[The image](../how-it-works/node/image.md#the-uki-is-checked-against-db-and-dbx-before-anything-runs-it).

## Delivery { #delivery }
<!-- abbr: deliveries, Deliveries -->

The transfer of a node's whole [config](#config) to its chalkd, which checks it and applies it or
refuses it as one. [`chalkctl config apply`](cli/chalkctl_config_apply.md) delivers a config, and
so does an upgrade with the secrets file or an admin client file. A delivery passes the change
rules, the [validators](#validator), the [outputs](#output) and the [effects](#effect) in that
order. See [The config pipeline](../how-it-works/node/config-pipeline.md).

## Diagnostic { #diagnostic }
<!-- abbr: Diagnostics, diagnostics -->

A read-only command of an image that chalkd runs on a node for a client, such as `ip route get`.
Its image declares it in [`chalkos.diagnostics`](extension-api.md#chalkosdiagnostics), with typed
parameters and the least [client role](#client-role) that runs it, and chalkd runs it in a
transient systemd unit with a sandbox of its own. See
[`chalkctl node diag`](cli/chalkctl_node_diag.md).

## dm-verity { #dm-verity }

The kernel's block-level integrity check, which makes a modified block of the store fail to
read. Each block of the [store](#store) is hashed into a hash tree whose top is the
[root hash](#root-hash), and a block that does not match its hash fails to read. See
[The image](../how-it-works/node/image.md).

## Effect { #effect }
<!-- abbr: nolower, Effects, effects -->

An action on the node's services after a delivery is applied, such as a unit restart. An effect
restarts or reloads units, runs a command or runs a flavor's action in chalkd, as
[`chalkos.effects`](extension-api.md#chalkoseffects) declares it. It fires when one of its
[outputs](#output) or the documents of one of its kinds changed, or when its CEL rule, like a
[change rule](#change-rule), holds. See
[React to changes](../build/react-to-changes.md).

## ESP { #esp }

The EFI system partition, a FAT file system at the start of the system disk. It holds
systemd-boot and the [UKIs](#uki) of both [slots](#slot), and is 1 GiB by default. See
[Image and partition layout](image-layout.md).

## Exec path { #exec-path }
<!-- abbr: exec paths, Exec paths -->

A directory that a [flavor](#flavor) lets programs run from, although its file system is mounted
`noexec`, such as the state directory of a container runtime the flavor runs. Apart from the store, the exec
paths and [volumes](#volume) with `spec.exec`, a node runs no program from any file system. See
[Programs run from the store alone](../how-it-works/node/security.md#programs-run-from-the-store-alone).

## Extension { #extension }
<!-- abbr: extensions, Extensions -->

NixOS modules outside chalkos that add services to an image and may declare config
kinds. An extension sits in an [image](#image)'s modules and declares its [kinds](#kind) under
[`chalkos.kinds`](extension-api.md#chalkoskinds), whose documents a node's YAML files then carry. The
services read those documents through a [grant](#grant) or as [outputs](#output) rendered from
them, and [effects](#effect) restart them when they change. A [flavor](#flavor) declares its
kinds and effects the same way. See
[Declare a config kind](../build/declare-a-kind.md).

## Fact { #fact }
<!-- abbr: facts, Facts -->

Node state that a [change rule](#change-rule) reads. Facts are declared in
[`chalkos.facts`](extension-api.md#chalkosfacts): the JSON of a file, such as one a
service writes on [STATE](#state), or of a program of the image's store, which chalkd runs in
a sandbox. See
[Guard changes with rules and facts](../build/guard-changes.md#read-node-state-from-a-fact).

## Fallback keyslot { #fallback-keyslot }

The second keyslot of every encrypted partition, which unlocks it when the [TPM](#tpm) does not.
It holds the node's [recovery key](#recovery-key) by default, or a password, or the partition has
none, as `spec.encryption.fallback` of the node's [`SystemDisk`](kinds.md#systemdisk) chooses.
See
[Storage and encryption](../how-it-works/node/storage.md).

## Fencing token { #fencing-token }
<!-- abbr: fencing tokens, Fencing tokens -->

A cluster's name and a generation, such as `db/43`, that every chalkctl command which changes
nodes takes and sends with each call. A node keeps the newest token it accepted and refuses calls
with an older one, so of two [runs](#run) on one cluster the newer one wins. See
[Runs, fencing and resuming](../operate/runs.md#what-are-fencing-tokens).

## Finish guard { #finish-guard }
<!-- abbr: finish guards, Finish guards -->

A condition the finish of a [rotation](#rotation) waits for before it removes the old value: a
time, a read hook of the flavor's descriptor, or the caller's [stale outputs](#stale-output).
`chalkctl rotate --finish-now` finishes without waiting for the guards that allow it. See
[Orchestrate a flavor](../build/flavor-rotations.md#finish-guards).

## Flavor { #flavor }
<!-- abbr: nolower, Flavors -->

The role an [image](#image)'s own modules give it, named by the image option
[`chalkos.flavor`](extension-api.md#chalkosflavor). A flavor's module sets the name, declares the
flavor's hooks and [orchestration descriptor](extension-api.md#chalkosorchestration), and adds the
services and [kinds](#kind) of the role. An image carries one flavor at most, and an image without
one runs chalkos's base alone. The image holds the name in `/etc/chalkos/flavor`, a cluster of the
[cluster files](#cluster-files) names it, and chalkd and chalkctl run the flavor's hooks and
operations for it. chalkos's test images carry the flavor `chalktest`. See
[mkImages](mkimages.md#flavors).

## Generation { #generation }

The number in a UKI's file name that orders a node's boot entries, the highest first. A node
counts it itself: the file name of a [UKI](#uki) on the [ESP](#esp) is `chalkos_<generation>.efi`.
The image and an install write
generation 1; each [upgrade](#upgrade) writes the one above the highest on the ESP, so
systemd-boot, which orders a node's UKIs by file name, boots the image installed last first,
older or newer. See
[Boot and the image](boot.md#systemd-boot-sort-rules).

## Grant { #grant }
<!-- abbr: grants, Grants -->

The [config](#config) kinds a unit may read at runtime. A unit's grant is declared in
[`systemd.services.<unit>.chalkos.kinds`](extension-api.md#systemdserviceschalkoskinds): chalkd writes
the documents of those kinds below `/run/chalkos/config` and the values their
`secretRef` fields name into the unit's credentials. A grant restarts nothing; an
[effect](#effect) does. See
[Read config in a service](../build/read-config.md).

## Health check { #health-check }

The check that decides whether a counted boot is healthy. `chalkos-health.service` runs it.
chalkd must serve on every node. Then the image's [flavor](#flavor) decides once it runs; until it
does, and on an image without a flavor, the node's config must be applied and no unit of the boot
failed. The node health hooks of the flavor's orchestration descriptor decide last. A boot that
passes within [`chalkos.upgrade.healthTimeout`](image-options.md#chalkosupgradehealthtimeout) is
[blessed](#blessed-boot). See [Boot, health and rollback](../how-it-works/node/boot-and-rollback.md).

## Hook { #hook }
<!-- abbr: hooks, Hooks -->

A step of an image's [flavor](#flavor) that chalkd runs on a node: a gate, an action, a facts or
health check, or a plan step of the [orchestration descriptor](#orchestration-descriptor). A hook
is Go code built into chalkd's flavor plugin or a program the image ships, and chalkctl and the
chalkos controller call it through the node API's `HookService`. See
[Write a hook](../build/write-a-hook.md).

## Identity { #identity }
<!-- abbr: none -->

The secret-free form that chalkd translates a node's [config](#config) into before applying it.
It holds the node's hostname, platform, network, storage and the part its
[flavor](#flavor) adds. chalkd keeps it on [STATE](#state) in each image's config slot, translated with
that image's schemas, and the image's boot applies it. `chalkctl validate` translates a set the
same way to check it. See [Image and partition layout](image-layout.md#files-on-state).

## Image { #image }
<!-- abbr: none -->

The whole operating system of a node as one unsigned raw disk image. It has the ESP and slot A
filled and is built by `chalkos.lib.mkImage`, or `chalkos.lib.mkImages` for a list of images, from a
name, a [platform](#platform) and NixOS modules, a [flavor](#flavor) among them. Its name is
`CHALKOS_IMAGE` in its os-release and `name` in its `metadata.json`, and `chalkctl upgrade --image`
gives it to the nodes that run an image of that name. Every node that runs it boots the same bytes;
what differs between nodes travels in their [config](#config). Its build output is an [image
directory](#image-directory). See [The image](../how-it-works/node/image.md).

## Image directory { #image-directory }
<!-- abbr: image directories, Image directories -->

The build output of an [image](#image): the raw disk image with its metadata and config schemas. It
is what `chalkos.lib.mkImage` returns, such as `images.node-metal` of `chalkos.lib.mkImages`, and
holds the raw image, systemd-repart's report of its partitions, the definitions of the system
region, `metadata.json`, which names the image's name, platform, [root hash](#root-hash),
[provenance](#provenance), [cluster CA](#cluster-ca) and kinds, the kinds' JSON Schemas in `schemas/` and the
facts of its flavor in `facts/`, and its flavor's hooks, orchestration descriptor and materials
as JSON files. The [cluster files](#cluster-files) name the
image directory in an image's `source.directory`, [chalkbuild](#chalkbuild) signs a copy of it, and
chalkctl reads it to validate config, install and upgrade. See [Image and partition
layout](image-layout.md#outputs-of-an-image-build).

## Installer { #installer }

An image that always boots into [maintenance mode](#maintenance-mode) and writes a node's image to a
disk of the machine. `chalkos.lib.mkImages` builds one, as a raw image and a hybrid ISO, with
[`installer.modules`](mkimages.md#installermodules); it installs images of every platform. See
[Architecture](../how-it-works/node/architecture.md).

## Kind { #kind }
<!-- abbr: none -->

The type of a [config document](#config-document), named by its `kind` and its `apiVersion`'s group
and version. chalkos declares its own kinds in `chalkos.dev`, `oci.chalkos.dev`,
`storage.chalkos.dev`, `time.chalkos.dev` and `networkd.chalkos.dev`, which it reserves; an
[extension](#extension) declares more under [`chalkos.kinds`](extension-api.md#chalkoskinds) in an
image's NixOS modules, with a group of its own. An image accepts the kinds its modules declare and
refuses any other. A unit reads the documents of the kinds it is [granted](#grant). See [Config and
cluster files](../how-it-works/node/config.md#chalkoss-kinds-live-in-the-group-chalkosdev) and
[Config kinds](kinds.md).

## Lab { #lab }
<!-- abbr: none -->

A cluster that [chalklab](#chalklab) runs as virtual machines, described by a lab file. The lab
file, `chalklab.yaml`, names the [cluster files](#cluster-files) and each VM's MAC address,
memory, CPUs, disks and forwarded ports. The lab's state (disks, firmware variables, TPM state,
keys, logs, client file and cluster files that reach the nodes at forwarded ports) lives in
`$XDG_STATE_HOME/chalklab/<name>`, after the lab file's `metadata.name`. See the
[quick start](../get-started/quick-start.md) and [Config kinds](kinds.md#lab).

## Maintenance mode { #maintenance-mode }

The mode chalkd runs in on a node that is not installed. In it, chalkd serves a self-signed
certificate, shows its fingerprint and the node's addresses on the console, and accepts only
reads, diagnostics, a reboot, a shutdown, the enrolment of Secure Boot keys and an install. See [Architecture](../how-it-works/node/architecture.md#maintenance-mode-serves-a-node-that-is-not-installed).

## Material { #material }
<!-- abbr: materials, Materials -->

A CA, key or random value of a cluster that a [flavor](#flavor) declares in
[`chalkos.secrets`](extension-api.md#managed-secrets). chalkctl generates it into the
[secrets file](#secrets-file) with `chalkctl secrets sync`, delivers it to the nodes of the roles
the declaration names, and replaces it with `chalkctl rotate <cluster>/<material>`. chalkd keeps a
node's materials on [STATE](#state) below `/state/materials`. See
[Image and partition layout](image-layout.md#files-on-state).

## Module group { #module-group }
<!-- abbr: module groups, Module groups -->

A named set of kernel modules an [image](#image) carries. Modules declare groups in
[`chalkos.kernel.groups`](image-options.md#chalkoskernelgroups), and an image's groups are listed
in [`chalkos.kernel.moduleGroups`](image-options.md#chalkoskernelmodulegroups). Every image
carries the base groups `storage`, `network`, `virtualisation`, `filesystems`, `firewall` and
`platform`. `gpu`, `sound`, `media`, `wireless`, `infiniband`, `can` and `industrial` are added
in an image's modules, and a [flavor](#flavor)'s module may declare groups of its own. See
[The image](../how-it-works/node/image.md).

## Module policy { #module-policy }
<!-- abbr: module policies -->

The IPE policy each [image](#image) carries, which lets the kernel load modules from the image's
[store](#store) and initrd alone. `chalkbuild sign` signs it with the [db](#db-and-dbx) key, and a
node that enforces [Secure Boot](#secure-boot) loads it in the initrd. `chalkctl status` reports
whether the kernel enforces it. See
[Kernel modules load from the image alone](../how-it-works/node/security.md#kernel-modules-load-from-the-image-alone).

## Node { #node }
<!-- abbr: none -->

A machine of a cluster, named in a [pool](#pool) of the [cluster files](#cluster-files), which
also name the [image](#image) it runs. It is installed from that image's
[image directory](#image-directory), and its [config](#config) is the documents of the files the
cluster files give it. See [Config and cluster
files](../how-it-works/node/config.md).

## Node certificate { #node-certificate }
<!-- abbr: node certificates, Node certificates -->

The certificate chalkd serves and authenticates with. The [node issuer](#node-issuer) issues it for the
node's name, host name and addresses, valid for one year. chalkd takes the node's name from its
subject. Once two thirds of its lifetime have passed, a chalkctl run with the secrets file renews
it; a node whose [flavor](#flavor) issues node certificates renews it itself, and any other node
reports that `chalkctl node renew` is due. See
[Certificates](../how-it-works/node/certificates.md).

## Node issuer { #node-issuer }

An intermediate CA under the [cluster CA](#cluster-ca) that may issue only server and client certificates,
one per cluster. chalkctl issues the [node certificates](#node-certificate) with it from the
[secrets file](#secrets-file); a [flavor](#flavor) may share it, key and all, with nodes of the
cluster, which then renew every node's certificate with it, so they never hold the cluster CA's key.
`chalkctl rotate <cluster>/node-issuer` replaces it. See
[Certificates](../how-it-works/node/certificates.md).

## Node name { #node-name }
<!-- abbr: node names, Node names -->

A [node](#node)'s key in its [pool](#pool)'s `machines`, such as `cp1`, or the name of its `Machine`
document. chalkctl puts it into the [node
certificate](#node-certificate) at install, and chalkd reads it from there. The hostname defaults to
it unless a `Host` document gives another, and the seed of the partition UUIDs and the
[recovery key](#recovery-key) derive from it, so renaming a node
takes a reinstall. See [Config and cluster
files](../how-it-works/node/config.md#a-nodes-name-is-its-machines-name).

## Normal mode { #normal-mode }

The mode chalkd runs in on an installed node. In it, chalkd serves its node certificate and
accepts only clients with a certificate from the [cluster CA](#cluster-ca). See
[Architecture](../how-it-works/node/architecture.md#normal-mode-serves-an-installed-node).

## OCI image { #oci-image }

A chalkos image published to a registry as one OCI artifact. chalkctl reads its header and contract
from the registry when the [cluster files](#cluster-files) name the image by reference, and
nodes pull it in an install from the [installer](#installer) or an [upgrade](#upgrade). See [Publish
images to a registry](../build/publish-images.md).

## Operation { #operation }
<!-- abbr: none -->

A chalkctl command that a flavor's images describe, such as writing a kubeconfig, run as
`chalkctl run <flavor> <operation>` or under the flavor's own command. chalkctl reads it from the
[orchestration descriptor](#orchestration-descriptor) of the cluster's images, so a flavor adds
operations without a chalkctl release. See
[Orchestrate a flavor](orchestration.md#commands-and-operations).

## Operator { #operator }
<!-- abbr: none -->

The [client role](#client-role) that may do what a [reader](#reader) may, and also reboot,
shut down and upgrade nodes and activate staged images. An upgrade that delivers config
needs an [admin](#admin). See [Security model](../how-it-works/node/security.md).

## Orchestration descriptor { #orchestration-descriptor }
<!-- abbr: orchestration descriptors -->

The part of a flavor's image that tells chalkctl and the chalkos controller how to change the
flavor's nodes: their roles, the waves they change in, the [hooks](#hook) around each change, the
rules a change keeps, the [operations](#operation) and the rotations. The image option
[`chalkos.orchestration`](extension-api.md#chalkosorchestration) declares it. See
[Orchestrate a flavor](../build/orchestrate-a-flavor.md).

## Output { #output }
<!-- abbr: none -->

A set of config files for a service, rendered from config documents. A program of the image's
store renders them, and they are checked before a delivery changes the node, as
[`chalkos.outputs`](extension-api.md#chalkosoutputs) declares it. chalkd renders every output again at
boot. See
[Render config files](../build/render-config.md).

## PCR 7 { #pcr-7 }

The TPM register that measures the Secure Boot state. It measures whether Secure Boot is on, the
PK, KEK, db and dbx contents, and the db certificate that verified the boot binaries. chalkos
seals the keys of encrypted partitions to it, so they unseal after an upgrade signed with the
same key and not after a change to Secure Boot. See
[Storage and encryption](../how-it-works/node/storage.md#the-tpm-seals-the-disk-keys-to-pcr-7).

## Pool { #pool }
<!-- abbr: none -->

A `MachinePool` of the [cluster files](#cluster-files): machines of one cluster that run one
[image](#image), with the files they share and the documents its `nodeTemplate` renders for each. A
node belongs to one pool; `chalkctl upgrade --pool`
gives a pool's nodes an image of their own. See [Cluster files](cluster-files.md).

## Platform { #platform }
<!-- abbr: platforms, Platforms -->

The kind of machine an image is built for, such as `metal` or `kvm`, which each [image](#image)
names in its [`platform`](mkimages.md#imagesplatform). chalkos has NixOS modules of its own for
`metal` and `kvm`, which only that platform's images carry, with its drivers and agents. A node
refuses an image of another platform than the one it runs. See [Images and platforms](../build/images-and-platforms.md#build-an-image-per-kind-of-machine).

## Previous config { #previous-config }

The config the running [image](#image) ran before the last delivery, which the node keeps beside the
image's [config slot](#config-slot), one level deep. [`chalkctl config
rollback`](cli/chalkctl_config_rollback.md) delivers it again, and the config it replaces becomes
the previous one. An install or an upgrade writes a slot without one. See [Config and cluster
files](../how-it-works/node/config.md#a-node-keeps-one-config-slot-per-image).

## Provenance { #provenance }

The git revision and tag an image was built from. `chalkos.lib.mkImages` takes them as `revision`
and `tag` and writes them into the [image](#image)'s `metadata.json`. chalkctl shows them beside
the [root hash](#root-hash), as in `3fa9c1e2b7d0 (v1.5.0, a1b2c3d4e5f6)`, and a node keeps them in
`/state/chalkd/images.json`. They never reach the store, and nothing orders or refuses an image by
them. See [The image](../how-it-works/node/image.md#the-root-hash-identifies-an-image).

## Reader { #reader }
<!-- abbr: none -->

The [client role](#client-role) that may read node information, disks, status and logs, and run
the diagnostics and hooks of readers. See [Security model](../how-it-works/node/security.md).

## Recovery key { #recovery-key }
<!-- abbr: recovery keys, Recovery keys -->

The default [fallback keyslot](#fallback-keyslot) of every encrypted partition, used when the TPM
does not unseal. chalkos derives it from the
[secrets file](#secrets-file) and the [node name](#node-name), so the file never changes, and
[`chalkctl recovery-key`](cli/chalkctl_recovery-key.md) prints it. See
[Storage and encryption](../how-it-works/node/storage.md).

## Retired name { #retired-name }
<!-- abbr: retired names, Retired names -->

A node name on the secrets file's retired list, set with
[`chalkctl node revoke --retire`](cli/chalkctl_node_revoke.md). No certificate is ever issued for
it again, and chalkd on every node refuses every certificate of it. A retired name is never
dropped. See
[Chain of trust](../how-it-works/node/trust.md#revocation-lists-refuse-certificates-by-name).

## Revocation list { #revocation-list }

The secrets file's list of cutoffs, one per name, signed with the cluster CA's key and pushed to every
node by [`chalkctl node revoke`](cli/chalkctl_node_revoke.md). chalkd refuses a node or client
certificate of a listed name issued before its cutoff; a certificate issued later passes. See
[Chain of trust](../how-it-works/node/trust.md#revocation-lists-refuse-certificates-by-name).

## Rollback { #rollback }

The return to the previous image after a new one used up its boot tries without a
[blessed boot](#blessed-boot). chalkd reports it in status
with the failed boot's last log lines, and `chalkctl upgrade` stops. Two more rollbacks run on
request: [`chalkctl upgrade --rollback`](cli/chalkctl_upgrade.md) boots the image the inactive
[slot](#slot) still holds, and [`chalkctl config rollback`](cli/chalkctl_config_rollback.md)
delivers the [previous config](#previous-config) again, as the node does by itself at the end of an
unconfirmed [trial](#trial). See
[Boot, health and rollback](../how-it-works/node/boot-and-rollback.md).

## Root hash { #root-hash }

The top hash of the [store](#store)'s dm-verity hash tree. The UKI carries it on the kernel command line (`usrhash=`), so the UKI's signature covers
every byte of the store. It identifies an image: chalkd and chalkctl tell images apart by it
alone, and chalkctl shows its first 12 hex characters. See
[The image](../how-it-works/node/image.md#the-root-hash-identifies-an-image).

## Rotation { #rotation }
<!-- abbr: rotations, Rotations -->

The replacement of a CA or key, in phases, with [`chalkctl rotate`](cli/chalkctl_rotate.md). The
phases first trust the new value everywhere, then use it,
then re-issue, and last remove the old value. Rotation also revokes what the old value issued.
See
[Certificates](../how-it-works/node/certificates.md).

## Run { #run }
<!-- abbr: none -->

One `chalkctl upgrade`, `chalkctl node reboot` or `chalkctl config apply` of several nodes.
chalkctl keeps its [run record](#run-record) and takes a [fencing token](#fencing-token) for it,
so a run that stopped continues with `--resume`. See
[Runs, fencing and resuming](../operate/runs.md).

## Run lock { #run-lock }
<!-- abbr: run locks -->

The file `<cluster>.lock` in the run directory, which a chalkctl command holds while it changes
the cluster's nodes, so two commands on one machine do not change them at once. Across machines,
[fencing tokens](#fencing-token) do the same. See
[Runs, fencing and resuming](../operate/runs.md#where-are-the-run-files).

## Run record { #run-record }
<!-- abbr: run records -->

The file `<cluster>.json` in the run directory that holds the cluster's last [run](#run): its ID,
command, inputs, plan and where each node stands. `chalkctl runs describe` shows it. See
[Runs, fencing and resuming](../operate/runs.md#what-does-a-run-record-hold).

## Secrets file { #secrets-file }

The file that holds every secret of a cluster, written once by
[`chalkctl gen secrets`](cli/chalkctl_gen_secrets.md). It holds the cluster's CA, its node issuer,
the materials its images' [flavor](#flavor) declares, and the secret recovery keys derive from. It is `<cluster>.age`, encrypted
with age, or `<cluster>.json`; its public part is `<cluster>.pub.json`. chalkctl reads it only where
`--secrets` or the Cluster's `spec.secrets.file.path` names it, or from standard input with
`--secrets -`. See
[Set up your workstation](../operate/workstation.md) and
[Security model](../how-it-works/node/security.md).

## Secure Boot { #secure-boot }

The UEFI firmware's check that a boot binary is signed by a certificate in [db](#db-and-dbx).
chalkos signs systemd-boot and the [UKI](#uki), whose signature
covers the store through the [root hash](#root-hash). See
[Security model](../how-it-works/node/security.md).

## Slot { #slot }
<!-- abbr: slots, Slots -->

A pair of partitions that holds one image's [store](#store): the erofs data and its dm-verity hash
tree. They are labelled `store_<hash16>` and `store-verity_<hash16>`
from the first 16 hex characters of its [root hash](#root-hash), or `_empty`. A node has two, A
and B. See [The image](../how-it-works/node/image.md).

## Staged image { #staged-image }
<!-- abbr: staged images, Staged images -->

An image that an [upgrade](#upgrade) wrote to a node's inactive [slot](#slot) without making it
boot next, as `chalkctl upgrade --until stage` does. `chalkctl node activate` makes it boot next,
and `chalkctl config apply --staged` delivers the config it boots with. See
[A staged image and the next upgrade take config of their own](../how-it-works/node/config.md#a-staged-image-and-the-next-upgrade-take-config-of-their-own).

## Stale output { #stale-output }
<!-- abbr: stale outputs, Stale outputs -->

A file an [operation](#operation) wrote from a managed [material](#material) that a
[rotation](#rotation) has changed since. The operation's `derivesFrom` names the materials, and
the caller that keeps the files, chalkctl or the chalkos controller, runs the operation again. See
[Orchestrate a flavor](../build/materials.md#outputs-that-derive-from-materials).

## STATE { #state }

A small partition that holds a node's config, certificates and keys. It is 128 MiB, encrypted and
sealed to the TPM, all by default. It holds the node's config, node certificate,
trusted CAs, materials and storage definitions, and the marker that the node is installed.
See [Storage and encryption](../how-it-works/node/storage.md).

## Store { #store }

The read-only Nix store of an image: an erofs file system compressed with zstd, checked by
dm-verity on every read. See [The image](../how-it-works/node/image.md).

## TPM { #tpm }

The machine's Trusted Platform Module 2.0, which seals disk keys to the Secure Boot state. It
seals the keys of [STATE](#state), [VAR](#var) and encrypted volumes to [PCR 7](#pcr-7), so they
unlock without a password only under the same Secure Boot state. See
[Security model](../how-it-works/node/security.md).

## Trial { #trial }
<!-- abbr: none -->

A config delivered with `chalkctl config apply --try`, which the node rolls back to its [previous
config](#previous-config) at a deadline unless chalkctl confirms it. While it is open, the node
refuses other deliveries, upgrades and image rollbacks, and a reboot ends it with the config from
before it. See [Config and cluster
files](../how-it-works/node/config.md#a-trial-rolls-a-config-back-unless-it-is-confirmed).

## Trust generation { #trust-generation }

A counter in the secrets file that moves on with every change of what nodes trust or refuse: each
phase of a cluster CA or node issuer rotation, a new cluster's node issuer, and every change of the
[revocation list](#revocation-list) or the [retired names](#retired-name). Nodes keep the highest
one they were given, and chalkctl refuses a secrets file whose generation is lower, as a stale
copy. See [Chain of trust](../how-it-works/node/trust.md#the-trust-generation-refuses-a-stale-secrets-file).

## UKI { #uki }
<!-- abbr: UKIs -->

A unified kernel image: the kernel, initrd, kernel command line and os-release in one EFI
binary. systemd-boot loads it and Secure Boot verifies it. chalkos keeps one per slot on the ESP
as `chalkos_<generation>.efi`. See [The image](../how-it-works/node/image.md).

## Upgrade { #upgrade }
<!-- abbr: none -->

The installation of another image into a node's inactive [slot](#slot), from which it boots next.
That boot uses [boot counting](#boot-counting).
[`chalkctl upgrade`](cli/chalkctl_upgrade.md) rolls it through a cluster. See [Upgrades](../how-it-works/node/upgrades.md).

## Validator { #validator }
<!-- abbr: none -->

A program of the image's store that checks a node's config documents for what the kinds' schemas
and change rules do not see, and reports the refusals it finds. chalkd runs every validator before
a delivery changes the node, as [`chalkos.validators`](extension-api.md#chalkosvalidators)
declares it. See [Validate config with a program](../build/validate-config.md).

## VAR { #var }

The partition mounted at `/var` that holds what a node writes, such as the state of its
services and its logs. The node's [`SystemDisk`](kinds.md#systemdisk) document sizes it; by
default it fills the rest of the system disk, and it is encrypted like [STATE](#state). See
[Storage and encryption](../how-it-works/node/storage.md).

## Volume { #volume }
<!-- abbr: volumes, Volumes -->

A partition beyond [VAR](#var), declared by a [`Volume`](kinds.md#volume) document in a node's
config. It sits on the system disk or a disk of its own,
encrypted or not, formatted and mounted or left raw. See
[Storage and encryption](../how-it-works/node/storage.md).

---
title: "Architecture"
description: "The parts of chalkos, where each one runs, and how chalkd picks its mode"
---

# Architecture

chalkos builds signed, read-only images with Nix and configures the machines that boot them with
YAML documents, through one agent on each node. This page names the parts, says where each one
runs and explains the two modes of the agent.
[Three machines take part](overview.md#three-machines-take-part) shows the machines and the trust
between them. The diagram here shows the parts inside them and what each one drives, chalklab and
the node's own parts included.

```mermaid
flowchart LR
    flake["Flake calling mkImages"] -->|nix build| images["Image directories and installer"]
    fleet["Fleet documents and YAML config"] --> chalkctl
    images --> chalkbuild
    chalkbuild -->|signed image directories| chalkctl
    chalklab -->|starts VMs, installs with| chalkctl
    chalkctl -->|node API, mutual TLS, port 50000| chalkd
    subgraph node["Node"]
        chalkd --> systemd
        chalkd --> disk["Disk: slots, STATE, VAR"]
        chalkd --> tpm["TPM"]
        console["chalkos-console on tty1"] -->|node API, local socket| chalkd
    end
```

Nix and chalkbuild run on the build host, chalkctl and chalklab on the operator's workstation, and
chalkd on every node. The sections below take them in that order.

## Nix builds the software and the config carries the rest

Nix builds the software a node runs: the operating system, the services of the image and chalkd.
[`chalkos.lib.mkImages`](../../reference/mkimages.md#mkimages-arguments) evaluates one NixOS system
per image the flake lists, each with a name and a platform. Each system comes from chalkos's node
modules, the platform's modules, the modules every image shares and the image's own. Nix builds each
into an unsigned raw disk image in an image directory. It also builds one installer, which installs
images of every platform. mkImages takes no node, address or cluster setting. Its only input of a
cluster is the optional public part of its secrets, for the OS CA. So one image serves every node
the [fleet documents](../../reference/fleet-documents.md) give it.
[Images and platforms](../../build/images-and-platforms.md) explains images, platforms and how their
modules combine.

Everything that differs between nodes is config, delivered at runtime. The split keeps the images
few, so a cluster of fifty nodes that run the same software builds and signs one image per
platform. A change to what the image fixes, such as the kernel or a
service, is a new image and an [upgrade](upgrades.md). A change to the config, such as the
hostname or the time servers, is a change to YAML files, delivered with
[`chalkctl config apply`](../../reference/cli/chalkctl_config_apply.md) without a reboot. A storage
change that would destroy data is refused there and takes a reset or a reinstall, as
[Additive changes apply while the node runs](storage.md#additive-changes-apply-while-the-node-runs)
describes.
[Boot and the image](../../reference/boot.md#what-an-image-fixes-and-what-config-delivers) lists
what falls on each side, and
[Images and platforms](../../build/images-and-platforms.md#add-an-image-only-for-other-software)
draws the line in detail. [Config and fleet documents](config.md) explains the config side.

## chalkctl and chalklab run on the operator's machine

chalkctl reads the cluster from fleet documents: the file `--fleet` names, else the file
`$CHALKOSFLEET` names, else `chalkos.yaml` in the current directory. The fleet documents name
each node, the address chalkctl reaches it at, the YAML files of its config and the image it
runs, by the image directory of its build. chalkctl reads the image directory when a command needs
the image. Without fleet documents, a command that only reaches a node works with a client file and
`--address`. [Config and fleet documents](config.md)
describes the files.

chalkctl authenticates with the secrets file, which holds every CA key of the cluster, or with a
client file, which holds one certificate of the reader, operator or admin role. Installs, config
changes and rotations need the secrets file. Upgrades, reboots, status and logs work with a client
file, so the people who operate a cluster need not hold its CA keys.
[Clients authenticate with the secrets file or a client file](security.md#clients-authenticate-with-the-secrets-file-or-a-client-file)
explains both.

chalklab runs the nodes a lab file names as QEMU virtual machines on one machine, each with Secure
Boot and a TPM. It never builds images. It copies the `kvm` image the fleet documents name for each
node, signs the copy with lab keys it enrols in the VMs' firmware, boots each node and installs it
with chalkctl. A lab is how the [quick start](../../get-started/quick-start.md) runs.

## A node runs its image from a read-only store

A node runs its image from a read-only store checked by dm-verity, with its root file system in
memory. What it writes goes to two encrypted partitions. STATE, 128 MiB by default, holds the
node's config, certificates and the materials of its secrets. VAR, mounted at `/var`, holds the
data of the image's services and the logs. [The image](image.md) describes the disk, and
[Storage and encryption](storage.md) describes STATE and VAR.

At every boot, two units in the initrd unlock STATE and mount VAR. A unit before networkd applies
the config on STATE. Then chalkd starts and serves the node API, and on a counted boot a health
check decides whether a new image is healthy.
[Boot and the image](../../reference/boot.md#boot-units) lists the units.

chalkd runs as root, because it partitions disks, enrols TPM keyslots, writes EFI variables,
mounts volumes and sets the hostname. It restarts whenever it stops, with no limit, because it is
the only way to reach the node.
[chalkd's sandbox](../../contribute/internals/sandbox.md) lists what its unit allows.

The machine's screen shows chalkos-console, the [console](../../operate/console.md), in place of a
login prompt. It reaches chalkd through a local socket and calls the node API there, for the reads
and the few actions the console may call. It changes nothing on the node itself.

## An image carries the base and at most one flavor

Every image carries the base: chalkd, the config pipeline, storage, upgrades and the node API. A
flavor adds one role on top of the base, such as a database whose nodes elect a leader. The flavor
is a set of the image's own NixOS modules. One of them sets `chalkos.flavor` to the flavor's name
and declares the flavor's hooks in `chalkos.hooks` and its orchestration descriptor in
`chalkos.orchestration`.
An image carries one flavor at most, and one whose modules set two names fails to evaluate. The
test images carry the flavor `chalktest`, from `modules/testing/hooks.nix`.

`chalkos.flavor` writes the flavor's name to `/etc/chalkos/flavor`. chalkd reads the file when it
starts and reports the flavor in `Info` and `Contract`.

A hook is one step of the flavor's orchestration that the flavor writes itself: a gate, an action,
a fact, a health check or a plan. chalkd runs each hook on its node through the
[hook API](../../reference/api.md#hookservice): a hook program in a transient systemd unit, or a
built-in hook of a flavor plugin in chalkd's own process. The orchestration descriptor tells
chalkctl in which order, and around which hooks, it upgrades, reboots and reconfigures the
flavor's nodes. [Write a hook](../../build/write-a-hook.md) and
[Orchestrate a flavor](../../build/orchestrate-a-flavor.md) build both.

chalkos's own chalkd and chalkctl carry no flavor plugin. A flavor that needs code in chalkd's
process, such as a loop that holds state between deliveries, builds its own chalkd from
`pkg/chalkd/daemon` with a plugin. chalkd starts the plugin only on an image that carries its
flavor. The plugin's units run its subcommands as `chalkd <flavor> <command>`, and an effect may
name its action as `<flavor>:<action>`, which acts on what only the running chalkd holds;
[React to changes](../../build/react-to-changes.md#choose-what-the-effect-does) covers the action.
An image whose effects name a flavor it does not carry fails to evaluate.

Kubernetes and router distributions built with chalkos live in
[chalk8s](https://github.com/chalkos-dev/chalk8s) and
[chalknos](https://github.com/chalkos-dev/chalknos). Both are frozen until they are rebuilt on
chalkos's coming format release, and the clusters that run them stay on chalkos v0.15.

## The installed marker decides chalkd's mode

chalkd runs in one of two modes, and the file `installed` on STATE decides which. The flowchart
shows how chalkd picks the mode when it starts.

```mermaid
flowchart TD
    start["chalkd starts"] --> read{"Can it tell whether STATE holds installed?"}
    read -->|no| fail["Fails, systemd restarts it"]
    read -->|yes, installed| cert{"Node certificate on STATE loads?"}
    cert -->|no| fail
    cert -->|yes| normal["Normal mode: clients of the OS CAs on STATE"]
    read -->|yes, not installed| ca{"Image carries an OS CA?"}
    ca -->|yes| maintca["Maintenance mode: clients of that OS CA"]
    ca -->|no| maintany["Maintenance mode: any client"]
```

### Maintenance mode serves a node that is not installed

A machine reaches maintenance mode in one of two ways:

- It boots the installer, from a USB disk, an ISO or a network boot. The installer never touches
  the medium it boots from. It writes the node's image to another disk.
- It boots its image directly, written to its disk with `dd`, used as a VM's disk or created by
  chalklab. On the first boot, systemd-repart adds slot B and an empty STATE behind the
  partitions the image ships with. STATE has no `installed` file, so chalkd starts in maintenance
  mode.

In maintenance mode, chalkd serves a self-signed certificate and accepts only reads (node
information, the image's contract, disks, logs and the drivers the firmware loaded), diagnostics,
a reboot, a shutdown, the enrolment of Secure Boot keys and an install. How chalkctl trusts that certificate by
the fingerprint on the console, and whom chalkd accepts, is explained in
[A node in maintenance mode is trusted by its fingerprint](security.md#a-node-in-maintenance-mode-is-trusted-by-its-fingerprint).
[Install a node](../../operate/install.md) covers the install as a task.

### Normal mode serves an installed node

In normal mode, chalkd serves its node certificate and accepts only clients whose certificate
chains to the OS CAs on STATE. Each method is open to the client roles allowed to call it, and the
install method is closed.

When chalkd cannot read STATE well enough to tell whether the node is installed, it fails and
restarts. It never falls back to maintenance mode, which would offer an installed node for a new
install.

## chalkctl and chalkd talk over the node API

They use the [node API](../../reference/api.md): Connect RPC over HTTPS with TLS 1.3 on TCP port
50000, with a client certificate on every call. chalkd takes the client's role from the
certificate and checks the certificate again for every request, as
[chalkd checks the role of every request](security.md#chalkd-checks-the-role-of-every-request)
explains. [Roles and credentials](../../reference/access.md) lists what each role may call.

## Limits

--8<-- "docs/includes/no-os-ca.md"

- [How a node works](overview.md#what-chalkos-does-not-do) lists what chalkos leaves to the
  operator, such as enrolling Secure Boot keys.

## Related pages

- [Images and platforms](../../build/images-and-platforms.md),
  [Config and fleet documents](config.md) and [The image](image.md) for what Nix builds and what a
  node receives.
- [Security model](security.md) for the client roles and what Secure Boot and the TPM protect.
- [Install a node](../../operate/install.md) for the install as a task.
- [`chalkctl install`](../../reference/cli/chalkctl_install.md) and the
  [node API](../../reference/api.md) for the details.
- [Architecture for developers](../../contribute/architecture.md) for the code's layout, and
  [The install in code](../../contribute/internals/install.md) for the steps of an install.

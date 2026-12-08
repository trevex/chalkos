---
title: "Images and platforms"
description: "Build images for nodes that run other software or other machines"
---

# Images and platforms

This page is for an image author whose nodes do not all run the same software, or do not all run
on the same kind of machine. At the end your flake builds one image for each group of nodes, and the
cluster files give each node the image it needs. It starts from the flake of
[Your first image flake](first-image.md).

An image has a name, a platform and NixOS modules. The modules are the software a group of nodes
runs. A platform is the kind of machine an image runs on, such as `metal` or `kvm`. `mkImages`
builds the images its `images` list names.

## List the images

This call builds three images: database nodes for `metal` and `kvm`, which carry the flavor
`acmedb` of the module `./acmedb.nix`, and storage nodes without a flavor for `metal`:

```nix
images = chalkos.lib.mkImages {
  bootstrapCA = ./bootstrap-ca.pem;
  # Every image carries these.
  modules = [ ./site.nix ];
  images = [
    {
      name = "node-metal";
      platform = "metal";
      modules = [ ./acmedb.nix ];
    }
    {
      name = "node-kvm";
      platform = "kvm";
      modules = [ ./acmedb.nix ];
    }
    {
      name = "storage-metal";
      platform = "metal";
      modules = [ ./storage.nix ];
    }
  ];
};
```

It returns `images.node-metal`, `images.node-kvm`, `images.storage-metal` and `images.installer`.
Expose each image the cluster runs as a package, as the first flake exposes `node-metal`, and
build it the same way:

```sh
nix build .#storage-metal -o images/storage-metal
```

An entry of `images` sets three things:

- `name`, which names the image in the flake, in its os-release and in `chalkctl upgrade`.
- `platform`, the kind of machine it runs on.
- `modules`, the NixOS modules of the image: a flavor's module, a monitoring agent, a storage daemon, more
  kernel module groups or an extension's kinds and services.

A name is lower-case letters, digits and dashes, and starts with a letter or digit. It becomes
`CHALKOS_IMAGE` in the image's os-release and `name` in its `metadata.json`. `mkImages` refuses
two entries of one name, and an entry named `installer`, which names the installer. The names
above end in their platform only by convention; `platform` alone sets the platform.

`chalkctl upgrade --image` without node names installs the image on the nodes that run an image
of the same name. A renamed image matches no running node, so its first upgrade names the nodes.

## Add a flavor

A flavor names what an image runs on top of chalkos's base, such as a database or a storage
daemon, and tells chalkctl how to roll changes through the nodes that run it. An image's own
module adds it: the module sets `chalkos.flavor`, declares the hooks chalkd calls for the flavor in
`chalkos.hooks`, and the orchestration descriptor chalkctl's engine follows in
`chalkos.orchestration`:

```nix title="acmedb.nix"
{ chalkosLib, config, pkgs, ... }:
let
  program = pkgs.callPackage ./hooks { };   # a Go program built with pkg/hook
in
{
  chalkos.flavor = "acmedb";
  services.acmedb.enable = true;
  chalkos.hooks.local-ready = chalkosLib.hook { inherit program; role = "reader"; };
  # The node is healthy once its database serves.
  chalkos.orchestration.health.node = [ config.chalkos.hooks.local-ready ];
}
```

The image's `/etc/chalkos/flavor` holds the name, from which chalkd learns the flavor whose hooks it
serves. [Write a hook](write-a-hook.md) writes the hook program, and
[Orchestrate a flavor](orchestrate-a-flavor.md) the descriptor, for the same flavor `acmedb`. The
test images of the chalkos repository carry a flavor of this kind, `chalktest`, in
`modules/testing/hooks.nix`.

An image carries one flavor at most. Two modules that set `chalkos.flavor` to different names fail
the evaluation, which names both. An image without a flavor, such as `storage-metal` above, runs
chalkos's base alone: chalkd, config, storage, networking, time and upgrades, and the units and
kinds of its own modules. chalkctl rolls changes through its nodes with the defaults of a plain
image.

Distributions built on chalkos ship their flavor as such a module:
[chalkos-router](https://github.com/chalkos-dev/chalkos-router) for routers, rebuilt on current
chalkos, and [chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) for Kubernetes, which is
being rebuilt there.

## Add an image only for other software

An image fixes the software a node runs. The node's config sets every value that names the
cluster, the node or its surroundings:

| Fixed when the image is built | Set at runtime by the node's config |
| --- | --- |
| Kernel, kernel modules and initrd | Hostname |
| NixOS services and the image's modules | systemd-networkd units: `Network`, `NetDev` and `Link` documents |
| The Bootstrap CA for maintenance mode, from `bootstrapCA` | Storage: system disk, VAR, volumes and encryption |
| Partition sizes of the system region, from `chalkos.disk` | Time servers and whether DHCP may add more |
| Boot tries and health timeout, from `chalkos.upgrade` | `Secret` documents and documents of the kinds extensions declare |
| The image's revision and tag, which only `metadata.json` records | |

A change in the left column is a new image and an upgrade. A change in the right column reaches
the node with `chalkctl config apply` and needs no reboot; a storage change that would destroy
data is refused there and needs `chalkctl storage reset`.

So a cluster needs a second image on a platform only for nodes that run other software, such as
storage nodes with a daemon the others should not carry, or GPU nodes with drivers. A cluster
whose nodes run the same software has one image per platform, and its nodes differ only in
config. Because no cluster value is in the image, a cluster of fifty nodes on one platform builds
one image.


## Give each node its image

A node runs the image its pool names in the [cluster files](../reference/cluster-files.md).
Add the new image to the `images` of the Cluster that runs it, and give the nodes that run it a
pool of their own, here `storage1` in a cluster `storage`:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: cluster}
spec:
  flavor: acmedb
  images:
    node-metal: {source: {directory: images/node-metal}}
  files: [cluster/*.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: databases}
spec:
  clusterRef: {name: cluster}
  imageName: node-metal
  machines:
    db1: {address: 192.168.1.11, files: [nodes/db1.yaml]}
    db2: {address: 192.168.1.12, files: [nodes/db2.yaml]}
    db3: {address: 192.168.1.13, files: [nodes/db3.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: storage}
spec:
  images:
    storage-metal: {source: {directory: images/storage-metal}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: storage}
spec:
  clusterRef: {name: storage}
  imageName: storage-metal
  machines:
    storage1: {address: 192.168.1.31, files: [nodes/storage1.yaml]}
```

`storage1` is in a cluster of its own because every image of a cluster carries the cluster's
flavor, and `storage-metal` carries no flavor; it would also refuse the documents of the `acmedb`
kinds in `cluster/`. A cluster's nodes that run different images of its flavor, such as database
nodes with GPUs, are pools of the same cluster. Several storage nodes share the pool `storage`.

No check compares the software of two images. A node may move to another image with an upgrade.
The node checks the config the upgrade carries against the new image's schemas before the image
becomes its next boot, so an image that does not accept the node's config never boots.

## Build an image per kind of machine

A platform's NixOS modules add what one kind of machine needs and other machines do not: drivers,
firmware, agents and the console. chalkos has modules for two platforms, which an image of the
platform carries before its own modules:

- `metal` sets the kernel's consoles to the first serial port and the screen, the screen last.
- `kvm` sets the kernel's console to the first serial port alone, adds the virtio disk drivers to
  the initrd and runs a QEMU guest agent, which starts only under KVM. The host may ask the agent
  about the node and shut it down. It never runs commands or reads and writes files on the node.

Any other name is a platform of the image's own modules. This image adds modules for one server
model as a platform `r650`:

```nix title="platforms/r650.nix"
{
  chalkos.consoles = [
    "tty0"
    "ttyS1,115200"
  ];
  chalkos.kernel.extraModules = [ "mlx5_ib" ];
}
```

```nix
{
  name = "node-r650";
  platform = "r650";
  modules = [
    ./platforms/r650.nix
    ./acmedb.nix
  ];
}
```

Only `node-r650` carries the module and the consoles. Here the BMC's serial-over-LAN on the second
serial port is the console people watch, so that port comes last. A platform of your own starts from
chalkos's node modules alone, without `metal`'s modules; its consoles default to the first serial
port and the screen, as on `metal`. Its name follows the rules of an image's name and becomes
`CHALKOS_PLATFORM` in the image's os-release.

A node refuses an image of a platform other than the one it runs, so a node changes platform only
by being installed again. Its config files stay as they are on any platform. One image per
platform keeps each image small, because a universal image would carry every platform's agents
and drivers.

### Choose the console people watch

[`chalkos.consoles`](../reference/image-options.md#chalkosconsoles) lists the kernel's consoles in
order, each as the kernel's `console=` parameter takes it, such as `ttyS0,115200` or `tty0` for
the screen. The kernel prints its messages on every console, and systemd asks for each passphrase
and recovery key on every console, so any of them can answer. The last entry becomes
`/dev/console`: systemd's boot status and the emergency messages appear there alone.

`metal`, a platform of your own and the installer put the screen last, so a machine without a
serial port shows its boot and its emergency messages on the screen. While the last console is a
virtual terminal such as the screen, the unit `chalkos-serial-log@` copies chalkd's lines, with
its fingerprint and addresses, from the journal to every serial port of the list, such as
`ttyS0`, `ttyAMA0` or `hvc0`, so a BMC's serial-over-LAN shows them. An entry of another form,
such as `uart8250,mmio32,0xfe215040`, gets only the kernel's messages. No serial port gets a
login prompt, as no account logs in on a node. On the screen, chalkd's
lines keep off [the console](../operate/console.md), which shows the fingerprint and addresses
itself; an image without the console shows chalkd's lines there. While the last console is a
serial port, chalkd's lines reach it as `/dev/console`.

A machine whose BMC's serial-over-LAN is the console people watch can put that port last, so the
boot's status and the emergency messages appear there too. Set it in the image's modules, or in
`modules` for every image:

```nix
{
  chalkos.consoles = [
    "tty0"
    "ttyS0,115200"
  ];
}
```

The build refuses a `console=` entry in `boot.kernelParams` and names `chalkos.consoles`.

## Override a platform's value

An image is one NixOS system of four lists of modules: chalkos's, its platform's, `modules` and
its own. [Module order](../reference/mkimages.md#module-order) lists them, and the installer's.
NixOS merges a value by priority, not by module order. So an image that sets a value its platform
also sets plainly gets a conflict, and overrides that value with `lib.mkForce`. A value the
platform forces itself, such as the `kvm` platform's `ExecStart` of the guest agent, needs
`lib.mkOverride` with a priority below 50, for example `lib.mkOverride 40`.

A flake can also build each image with `chalkos.lib.mkImage` and the installer with
`chalkos.lib.mkInstaller` itself, as [mkImage and mkInstaller](../reference/mkimages.md#mkimage)
shows. [Customise the installer](customise-installer.md) adds modules to the installer.

## Tie the images to one cluster

`bootstrapCA` is a PEM file of one or more CA certificates, the Bootstrap CA. Every image and the
installer carry it as `/etc/chalkos/bootstrap-ca.pem`, so chalkd in maintenance mode accepts only
clients with a certificate from it. It decides who may install a machine and nothing else: once a
node is installed, chalkd trusts the CA the install delivered. The build refuses a file that
holds a private key.

Give the images a Bootstrap CA of their own. It outlives every cluster CA rotation, so the images
need no rebuild when a cluster's CA changes, and one image build serves every cluster that holds
one of its clients. [`chalkbuild bootstrap-ca new`](../reference/cli/chalkbuild_bootstrap-ca_new.md)
creates it: `bootstrap-ca.pem`, the certificate, and `bootstrap-ca.key.age`, its key encrypted
with age:

```console
$ chalkbuild bootstrap-ca new --name "acme bootstrap 2027" --out bootstrap --recipient age1qyqs…
wrote bootstrap/bootstrap-ca.pem (acme bootstrap 2027, fingerprint ab12cd34…, expires 2037-12-08)
wrote bootstrap/bootstrap-ca.key.age, encrypted to age1qyqs…
$ git add bootstrap/bootstrap-ca.pem
```

```nix
bootstrapCA = ./bootstrap/bootstrap-ca.pem;
```

Keep the key offline, as the Secure Boot db key is kept: whoever holds it installs any machine
that waits in maintenance mode on these images. Each cluster, or each team that installs the
images, gets a bootstrap client, a certificate of the CA with its key, which
[`chalkbuild bootstrap-ca client`](../reference/cli/chalkbuild_bootstrap-ca_client.md) issues for
a year:

```console
$ chalkbuild bootstrap-ca client --ca bootstrap/bootstrap-ca.pem --ca-key bootstrap/bootstrap-ca.key.age \
    --name prod-installer --out prod-installer.pem
wrote prod-installer.pem: bootstrap client prod-installer of acme bootstrap 2027, expires 2027-12-08
```

The Cluster names the file in
[`spec.bootstrapClients`](../reference/kinds.md#cluster), and chalkctl
presents it to a machine whose image carries the CA;
[Install nodes](../operate/install.md#present-a-bootstrap-client) shows the install. The file
holds a private key, so it stays out of the repository, as the secrets file does unless it is
encrypted.

A cluster CA can serve as the Bootstrap CA too, which needs no second key: chalkctl presents an
admin certificate it issues from the secrets file, which the cluster CA signs, so the images accept
it. Extract its certificate from `cluster.pub.json`, the public half of the cluster's secrets that
[`chalkctl gen secrets`](../reference/cli/chalkctl_gen_secrets.md) writes:

```sh
jq -r '.ca[0]' cluster.pub.json > bootstrap-ca.pem
git add bootstrap-ca.pem
```

The images then hold the cluster CA of the day they were built. After a
[cluster CA rotation](../operate/access.md#rotate-the-cluster-ca) they refuse the new admin
certificate, so every image and the installer need a rebuild with the new CA before the next
install. Images that serve several clusters, such as `cluster` and `storage` here, take the CA of
each: `jq -r '.ca[0]' cluster.pub.json storage.pub.json > bootstrap-ca.pem`.

Left `null`, images carry no Bootstrap CA.

--8<-- "docs/includes/no-bootstrap-ca.md"

The Bootstrap CA is the only value of this kind an image carries. Images built with a cluster's
CA serve that cluster alone, images with a Bootstrap CA of their own serve every cluster that
holds one of its clients, and images built without one serve any.

The Bootstrap CA does not verify the image itself. Secure Boot does: the firmware boots only a UKI
signed with the machine's db key, and the UKI names the store's dm-verity root hash, so the
signature covers the UKI and, through the root hash, the store. It does not cover the files beside
them in the image directory, such as `metadata.json`. [`chalkbuild sign`](../reference/cli/chalkbuild_sign.md) signs
an image directory or an OCI layout, and the release workflows sign published OCI images with
cosign. Neither chalkctl nor chalkd verifies cosign signatures yet, as
[issue #371](https://github.com/chalkos-dev/chalkos/issues/371) tracks.

No module reads the secrets file itself. chalkctl reads it where `--secrets` names it. Keep a
plaintext `cluster.json` out of git with a `.gitignore` entry, and so out of `/nix/store`, which
copies a flake's tracked files.

## Limits

- One image serves every node it is given. A per-node kernel parameter, package or driver needs
  an image of its own.
- `mkImages` builds images for one Nix `system` per call. A cluster of x86-64 and arm64 machines
  calls it once for each.
- `mkImages` builds the list it is given. A flake that builds the same software for several
  platforms writes an entry for each, or maps over a list of platforms itself.
- A flake rebuilds an image whenever its modules or `flake.lock` change. A build whose store
  changed has a new root hash and is a new image to `chalkctl upgrade`. A build whose store did not
  change is the image the nodes run already.

## If it fails

| Failure | Cause and fix |
| --- | --- |
| `mkImages` refuses an entry | Two entries share a name, or one is named `installer`. Rename it, as [List the images](#list-the-images) describes. |
| The build says that the image sets `chalkos.flavor` to two flavors | Two of its modules set `chalkos.flavor`. An image carries one flavor at most; put each flavor in an image of its own. |
| `does not accept kind "Rack" of apiVersion "rack.example.org/v1alpha1"` | The node's image carries no module that declares the kind. Remove the documents from the node's config with `chalkctl config apply` first, then upgrade it to the image. |
| chalkctl refuses an image of a cluster | The image does not carry the cluster's flavor, or the pool names an image its Cluster does not define. See [Give each node its image](#give-each-node-its-image). |
| The build names `chalkos.consoles` | `boot.kernelParams` holds a `console=` entry. Set the consoles in `chalkos.consoles`. |
| The build says that `bootstrapCA` holds a private key | The file holds the CA's key beside its certificate. Give a file of the certificates alone. |
| `chalkctl upgrade --image` of a renamed image | A renamed image matches no running node. Name the nodes in its first upgrade. |

## What next

- [Add software, drivers and kernel modules](add-software.md) writes the modules an image or
  platform carries.
- [mkImages](../reference/mkimages.md) documents every argument, and [Image options](../reference/image-options.md) every option of the node modules.
- [Upgrade nodes](../operate/upgrade.md) rolls new images out.

---
title: "Write a node's config"
description: "Write a node's documents: its system disk, interfaces, hostname, time servers and volumes, and validate them"
---

# Write a node's config

This page is for an operator who describes the cluster's nodes before installing them. At the end
each node of the cluster files has its config files, with its system disk, network, time servers
and volumes, and `chalkctl validate` accepts them. The page describes three bare-metal servers,
`node1`, `node2` and `node3`, on one image without a flavor, whose cluster files
[Cluster files](cluster-files.md) writes.

## Before you begin

You need a workstation set up as [Set up your workstation](workstation.md) describes: chalkctl, the
repository and the image directory the cluster files name. `chalkctl validate` checks the config
against that image, so the image author builds it first.

You need to know each machine's disks and network interfaces. On a machine that runs the
installer, `chalkctl disks` lists the disks, as
[Choose the system disk](install.md#choose-the-system-disk) shows.

## Give each node its files

The [cluster files](cluster-files.md) name the files each node's documents come from: the files of
`cluster/` for every node of the cluster `site`, and each node's own file in `nodes/`, as
[Write the cluster files](cluster-files.md#write-the-cluster-files) shows. A document of a kind and
name may appear once in a node's set, so a value every node shares goes into a shared file once.

Here is `node1`'s own file, `nodes/node1.yaml`:

```yaml title="nodes/node1.yaml"
# The node's system disk, by its path below /dev/disk/by-id, which chalkctl disks shows while the
# machine waits in the installer.
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec:
  disk: {path: /dev/disk/by-id/nvme-EXAMPLE_SSD_node1}
---
# The port's static address, the one chalkos.yaml names for node1, its gateway and its DNS server.
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-lan}
spec:
  match: {macAddress: "02:00:00:00:00:11"}
  network: {address: [192.168.1.11/24], gateway: 192.168.1.1, dns: [192.168.1.1]}
```

Each document has an `apiVersion` with its group and version, a `kind`, a `metadata.name` and a
`spec`. A kind of which a node holds one takes any `metadata.name`; the examples use
`default` or a short name such as `system`.

## Choose the system disk and the size of VAR

A `SystemDisk` names the disk that holds the system region and VAR, the partition for the node's
data. Every node holds exactly one. The nodes above take the whole disk for VAR. This one gives VAR
200 GiB and leaves the rest of the disk to volumes:

```yaml
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec:
  disk: {path: /dev/disk/by-id/nvme-EXAMPLE_SSD_node1}
  var: {size: 200G}
```

Name the disk by a path below `/dev/disk/by-id`, which stays the same across boots, or by
selectors such as `model`, `serial` or `size`. Without `var.size`, VAR fills the rest of the
disk. By default STATE, VAR and every volume are encrypted with a key sealed to the TPM, with the
node's recovery key as the second keyslot. [Add storage volumes](storage-volumes.md) covers the
disk selectors, the encryption and the sizes.

## Configure the interfaces

A node's network is a set of `Network`, `NetDev` and `Link` documents. Each is one
systemd-networkd unit file: a `.network`, a `.netdev` or a `.link` file. The document's
`metadata.name` is the file's name without its suffix, so networkd orders the files by it. Its
`spec` holds networkd's sections and keys in camelCase: `[Match]` with `MACAddress=` is
`match: {macAddress: …}`. A node of the container platform takes no `Link` documents, as
[Run a node in a container](container.md#configure-its-networks) describes.

The nodes above give their port a static address, a gateway and a DNS server, and match the
port by its MAC address:

```yaml
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-lan}
spec:
  match: {macAddress: "02:00:00:00:00:11"}
  network: {address: [192.168.1.11/24], gateway: 192.168.1.1, dns: [192.168.1.1]}
```

The image brings one unit of its own, `99-ethernet-default-dhcp`, which runs DHCP on every
physical Ethernet interface that no `Network` document matches. A node whose config holds no
`Network` document therefore runs DHCP on all of them. The documents' units take precedence over
the image's units.

A bond, a VLAN and a dummy interface are `NetDev` documents, each
with the `Network` documents that attach it or configure it. On this machine, two ports form an
LACP bond, and the machine's address is on VLAN 20 of the bond:

```yaml
apiVersion: networkd.chalkos.dev/v1alpha1
kind: NetDev
metadata: {name: 10-bond0}
spec:
  netDev: {name: bond0, kind: bond}
  bond: {mode: 802.3ad, transmitHashPolicy: layer3+4, miiMonitorSec: 100ms, lacpTransmitRate: fast}
---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: NetDev
metadata: {name: 20-vlan20}
spec:
  netDev: {name: vlan20, kind: vlan}
  vlan: {id: 20}
---
# The two ports join the bond and get no address of their own.
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-bond0-ports}
spec:
  match: {name: enp1s0 enp2s0}
  network: {bond: bond0}
---
# The bond carries the VLAN and no address of its own.
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 20-bond0}
spec:
  match: {name: bond0}
  network: {vlan: vlan20, linkLocalAddressing: "no"}
---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 30-vlan20}
spec:
  match: {name: vlan20}
  network: {address: [192.0.2.21/24], gateway: 192.0.2.1, dns: [192.0.2.1]}
```

The `NetDev` documents create the devices `bond0` and `vlan20`. The `Network` documents attach
the ports to the bond and the VLAN to the bond, and give the VLAN device the node's address. The
switch ports must form an LACP group too.

A `Link` document is a `.link` file, which sets the properties of a physical device, such as its
name or its MTU. This one names `node1`'s port by its permanent MAC address, so that its other
documents can name the port `lan`, whatever the kernel calls it, such as `enp1s0`:

```yaml
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Link
metadata: {name: 10-lan}
spec:
  match: {permanentMACAddress: "02:00:00:00:00:11"}
  link: {name: lan}
```

The installer holds no config, so a machine's ports keep the kernel's names until the installed
node's first boot, which renames them. The nodes above keep the kernel's names and match their
port by its MAC address instead.

The schemas of the three kinds come from the networkd of the image's own systemd,
so they accept exactly the sections and keys that networkd accepts.
[Config kinds](../reference/kinds.md#network) lists them, and
[Networking](../how-it-works/node/networking.md) describes how a node applies them.

A node applies its `Link` documents at every boot, before networkd brings the links up. A
delivery applies a changed `Link` document to the running ports at once, as far as their drivers
allow, and that includes a new name. Every document that names the port must change in the same
delivery: the `match` of its `Network`, and every other document that names the interface.
Deliver a rename as a trial, with
[`chalkctl config apply --try`](../reference/cli/chalkctl_config_apply.md#flag-try), so a
mistake that cuts the node off rolls back. The rollback renames the port back when the previous
config names it in a `Link` document; otherwise the port keeps the new name until the next boot.
An added alternative name or setting also takes effect at once, and a removed one at the next
boot.

A VLAN takes the MAC address of its port, and the ports of a bond take the bond's, so a `Link`
document that matches by `macAddress` can match the wrong device. Match a port by
`permanentMACAddress`, which only the physical device has.

## Set the hostname

The hostname is the node's name unless a `Host` document gives another:

```yaml
apiVersion: chalkos.dev/v1alpha1
kind: Host
metadata: {name: default}
spec: {hostname: node1-shelf-a}
```

The `Host` document changes the hostname alone. The node's name and its certificate stay as the
cluster files give them.

## Name the time servers

Nodes check certificates against their clocks. Without a `TimeSync` document, a node synchronises
its clock with three servers of the German national metrology institute, PTB, authenticated with
NTS. NTS needs the nodes to reach the servers on TCP port 4460 as well as UDP port 123. A network
without outbound NTP names its own servers, in a file every node gets:

```yaml title="cluster/time.yaml"
apiVersion: time.chalkos.dev/v1alpha1
kind: TimeSync
metadata: {name: default}
spec:
  servers:
    - host: ntp1.example.internal
    - host: ntp2.example.internal
      nts: false
```

A server authenticates with NTS unless `nts: false`. `dhcp: true` also takes the servers that
DHCP announces, which nothing authenticates.

## Add storage beside VAR

A `Volume` is a further partition, on the system disk or on a disk of its own. This one takes a
SATA SSD, which a selector finds by its model and type, for a storage system's replicas:

```yaml
apiVersion: storage.chalkos.dev/v1alpha1
kind: Volume
metadata: {name: replicas}
spec:
  disk: {model: "Samsung SSD 870*", type: ssd}
  format: xfs
  mountPoint: /var/lib/replicas
```

A node may hold several volumes, each with a name of its own. Some later changes to a volume take a
reset or a reinstall. [Add storage volumes](storage-volumes.md) covers the formats, the
encryption and which changes a node accepts.

## Keep secret values in Secret documents

A `Secret` document holds secret values by key in `spec.data`. A field of a kind, built in or an
extension's, references one of its keys instead of holding the value. A `Registry` document in
`cluster/registry.yaml` does so with `password: {secretRef: {name: registry, key: token}}`, and
the same file holds the `Secret` named `registry`, as
[Registries and mirrors](registries.md#give-the-nodes-the-registrys-credentials) shows. chalkctl
refuses a set in which a reference names a `Secret` or a key that the set lacks.

`Secret` documents are config, separate from the cluster's secrets file.
[Keep the services' secrets in Secret documents](secrets.md#keep-the-services-secrets-in-secret-documents)
says where to keep the files that hold them.

## Check that it worked

`chalkctl validate` builds each node's set and checks it against the schemas of the node's image,
as chalkd will. It reaches no node and needs no credentials, so it also runs in CI:

```console
$ chalkctl validate
node1: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 91a07f018b112dd92925b568babd16a428cee713fbb9e9c393ac11a2f4f5976e
node2: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 138189d54c5a0f2d15e197b349f23afbe71ded1b6179bde77bfdaf63a7ed93d7
node3: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 52a62aa28b05f78a15e09f984db2709f79a89fe79a87a87c3d8a9066f0d8e7d5
```

Each line names the node's image, its own name and platform, the first 12 hex characters of its
root hash, and the hash of the node's config. `chalkctl status` later compares that hash with the
config the node runs. `chalkctl validate node1` checks `node1` alone.

`validate` checks that each set:

- holds exactly one `SystemDisk`, and every other kind at most once, unless the kind allows
  several;
- holds only kinds that the node's image declares;
- holds no two documents of a kind with the same name;
- names only `Secret` documents and keys that it holds;
- passes each kind's schema, and the checks that chalkd runs when it translates the set, such as
  a volume that does not fit its disk.

It also runs the change rules of the image that read no facts about the node. It warns of a node
whose `SystemDisk` leaves STATE unencrypted.

`validate` checks no signature, so CI needs no db key. When the cluster files name a signed copy,
a CI job puts the unsigned build of the same image in that directory instead.

## If validate refuses the config

`validate` names each node whose config is invalid and exits with status 1. A misspelled field
names the document and the field:

```text
node1: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 91a07f018b112dd92925b568babd16a428cee713fbb9e9c393ac11a2f4f5976e
node3: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 52a62aa28b05f78a15e09f984db2709f79a89fe79a87a87c3d8a9066f0d8e7d5
chalkctl: the config of 1 node is invalid:
node node2: Network "10-lan": - at '/spec/network': additional properties 'keepconfiguration' not allowed
```

Here `keepconfiguration` should be `keepConfiguration`. The common refusals and their fixes:

- An unknown kind means that the node's image does not declare it. Check the `apiVersion`, or ask
  the image author for the extension that brings the kind.
- `names no file` means that a path or glob of the cluster files matches no file. Check the
  path, which is relative to the file that names it.
- `both hold` names two files with a document of the same kind and name. Remove one, or move the
  shared document to the shared file alone.
- An error of the cluster files names the file and the document. Check the Cluster's `images`
  and the `imageName` of the node's pool.

## What next

- [Install a node](install.md) installs a node with its config.
- [Add storage volumes](storage-volumes.md) plans the disks and volumes in depth.
- [Config and cluster files](../how-it-works/node/config.md) explains how a node checks, keeps
  and applies its config.

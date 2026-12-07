---
title: "Write a node's config"
description: "Give nodes their config files and images in the fleet documents, write the built-in kinds and validate them"
---

# Write a node's config

This page is for an operator who describes the cluster's nodes before installing them. At the end
each node of the fleet documents has its config files, with its system disk, network, time servers
and volumes, and `chalkctl validate` accepts them. The page describes three bare-metal servers,
`node1`, `node2` and `node3`, on one image without a flavor. Where it needs a second pool and image,
it adds two GPU servers, `node4` and `node5`, on an image of their own.

## Before you begin

You need a workstation set up as [Set up your workstation](workstation.md) describes: chalkctl, the
repository and the image directory the fleet documents name. `chalkctl validate` checks the config
against that image, so the image author builds it first.

You need to know each machine's disks and network interfaces. On a machine that runs the
installer, `chalkctl disks` lists the disks, as
[Choose the system disk](install.md#choose-the-system-disk) shows.

## Give each node its files in the fleet documents

A node's config is the set of YAML documents that makes it this node. The
[fleet documents](../reference/fleet-documents.md) name the files each node's documents come from.
These give every node of the cluster the files of `cluster/`, and each node its own file in
`nodes/`:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: site}
spec:
  images:
    # nix build .#node-metal -o images/node-metal puts the image here.
    node-metal: {source: {directory: images/node-metal}}
  secrets: {file: {path: secrets.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec: {files: [cluster/*.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: servers}
spec:
  clusterRef: {name: site}
  imageName: node-metal
  machines:
    node1: {address: 192.168.1.11, files: [nodes/node1.yaml]}
    node2: {address: 192.168.1.12, files: [nodes/node2.yaml]}
    node3: {address: 192.168.1.13, files: [nodes/node3.yaml]}
```

The file holds three documents:

- The `Fleet` names each image and the directory of its build, relative to the file, in
  `images`, and the secrets file in `secrets`. Its `files`, left out here, are files every node
  of the fleet gets.
- The `Cluster` names the files every node of the cluster gets in `files`, and in `flavor` the
  flavor its images carry. Without `flavor`, as here, its images carry none. Its name, `site`
  here, names the cluster's fence and run record.
- The `MachinePool` names its cluster in `clusterRef`, the image its machines run in
  `imageName`, and its machines in `machines`, each with the `address` chalkctl reaches its
  chalkd at, as a host or `host:port`, and its own files.

The key of `machines`, such as `node1`, is the node's name. Install writes it into the node's
certificate. The hostname defaults to it, and the recovery key and the seeds of the partition
UUIDs derive from it. Renaming a node therefore takes a reinstall. A node belongs to one pool of
the fleet. A machine can also be a `Machine` document of its own, as
[Machine documents](../reference/fleet-documents.md#machine-documents) shows.

`address` is where chalkctl reaches the node, also in maintenance mode before the node has any
config. chalkctl never reads it from the node's `Network` documents. A node that installs with a
DHCP address and then gets a static one names the static one here, as these nodes do.
`--address` overrides it for one command.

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

## Keep each document in one file

Documents never merge, so a node's set must hold each document once. Two documents of the same
kind and name in one node's set are an error that names both files:

```text
chalkctl: the config of 3 nodes is invalid:
node node1: cluster/net.yaml and nodes/node1.yaml both hold Network "10-lan"
node node2: cluster/net.yaml and nodes/node2.yaml both hold Network "10-lan"
node node3: cluster/net.yaml and nodes/node3.yaml both hold Network "10-lan"
```

Put a value that every node shares into a shared file once. When one node needs a different value,
that node's own file holds its own document of that kind, and the shared file leaves the kind out.
[Fleet documents give each node a set of
files](../how-it-works/node/config.md#fleet-documents-give-each-node-a-set-of-files) explains the
order in which a node's set takes its files.

## Share files and an image through a pool

A pool holds the nodes of a cluster that run one image, and the files they share. The fleet above
needs one, because its nodes share one image and one set of files. Two GPU servers, `node4` and `node5`,
run an image of their own, `gpu-metal`, with the kernel's GPU drivers, as
[Add software](../build/add-software.md#add-a-module-group-or-single-modules) builds it. A pool
`gpu` gives them that image and the files of `gpu/`, and each of them names its own file in the
pool:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: site}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
    gpu-metal: {source: {directory: images/gpu-metal}}
  secrets: {file: {path: secrets.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec: {files: [cluster/*.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: servers}
spec:
  clusterRef: {name: site}
  imageName: node-metal
  machines:
    node1: {address: 192.168.1.11, files: [nodes/node1.yaml]}
    node2: {address: 192.168.1.12, files: [nodes/node2.yaml]}
    node3: {address: 192.168.1.13, files: [nodes/node3.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: gpu}
spec:
  clusterRef: {name: site}
  imageName: gpu-metal
  files: [gpu/*.yaml]
  machines:
    node4: {address: 192.168.1.14, files: [nodes/node4.yaml]}
    node5: {address: 192.168.1.15, files: [nodes/node5.yaml]}
```

The diagram shows how these documents give a server of each pool its files and its image:

```mermaid
flowchart LR
    cluster["Cluster: cluster/*.yaml"] --> node1["node1's set"]
    cluster --> node4["node4's set"]
    gpup["pool gpu: gpu/*.yaml"] --> node4
    node1f["nodes/node1.yaml"] --> node1
    node4f["nodes/node4.yaml"] --> node4
    nodemetal["node-metal"] -->|servers' imageName| node1
    gpumetal["gpu-metal"] -->|gpu's imageName| node4
```

Each node of `servers` gets the files of `cluster/`, then its own, and runs `node-metal`. Each GPU
server gets the files of `cluster/`, then those of its pool, then its own, and runs `gpu-metal`.
Every image of a cluster carries the cluster's flavor, here none; a node whose image carries a
flavor, such as an `acmedb` database flavor of your own, belongs in a cluster of that flavor.

chalkctl refuses an `imageName` that names no image of the Fleet's `images`:

```text
chalkctl: chalkos.yaml: MachinePool gpu: imageName names gpu-kvm, which the Fleet's images do not define
```

The image stays out of the node's config. A new build of an image, or a node's move to another
image, changes no node's config.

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
`match: {macAddress: …}`.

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
fleet documents give them.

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

`validate` checks no signature, so CI needs no db key. When the fleet documents name a signed copy,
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
- `names no file` means that a path or glob of the fleet documents matches no file. Check the
  path, which is relative to the file that names it.
- `both hold` names two files with a document of the same kind and name. Remove one, or move the
  shared document to the shared file alone.
- An error of the fleet documents names the file and the document. Check the Fleet's `images`
  and the `imageName` of the node's pool.

## What next

- [Install a node](install.md) installs a node with its config.
- [Add storage volumes](storage-volumes.md) plans the disks and volumes in depth.
- [Config and fleet documents](../how-it-works/node/config.md) explains how a node checks, keeps
  and applies its config.

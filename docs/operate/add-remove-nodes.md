---
title: "Add and remove nodes"
description: "Add a node to the cluster files and install it, reinstall a node, or remove it and retire its name"
---

# Add and remove nodes

This page is for an operator who changes which machines belong to a running cluster. It adds a
fourth server, `node4`, to the cluster `site` of three servers that
[Set up your workstation](workstation.md#lay-out-the-repository) lays out, reinstalls a node on its
machine, and removes `node4` when its machine leaves for good. At the end
the cluster files name exactly the nodes that run, and `chalkctl validate` accepts them.

## Before you begin

You need a workstation set up as [Set up your workstation](workstation.md) describes, with the
secrets file. Installing and reinstalling a node need it.

You need to know the new machine's disks and network interfaces, as for any node.
[Write a node's config](node-config.md) describes the documents a node's file holds.

## Add a node to the cluster files

A new node needs an entry in a pool's `machines`, or a `Machine` document of its own, and a file of
its own. Its name, the key in `machines` or the document's name, stays the node's name until it is
reinstalled. Its recovery key derives from that
name. The cluster gains a server `node4` on the network of the others. Its file
`nodes/node4.yaml` is a copy of `node1`'s with the new machine's disk, the MAC address of its port
and the address `192.168.1.14`:

```yaml title="nodes/node4.yaml"
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec:
  disk: {path: /dev/disk/by-id/nvme-Samsung_SSD_990_PRO_2TB_S7KHNJ0W100004}
---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-lan}
spec:
  match: {macAddress: "02:00:00:00:00:14"}
  network: {address: [192.168.1.14/24], gateway: 192.168.1.1, dns: [192.168.1.1]}
```

The cluster files name `node4` with its address and file in the pool `servers`, which gives it
the image, and its cluster gives it the files of `cluster/`, as it does the other nodes. A pool of
its own would give it another image:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
  files: [cluster/*.yaml]
  secrets: {file: {path: site.age}}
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
    node4: {address: 192.168.1.14, files: [nodes/node4.yaml]}
```

A `Machine` document can declare `node4` instead of the entry in `machines`. It names its cluster in
`clusterRef` and its pool in `poolRef`, and goes into `chalkos.yaml` after a `---`, or into a file of its own when the cluster
files are a directory, as [Machine documents](../reference/cluster-files.md#machine-documents)
shows. Its paths are relative to the file that holds it. Declare a machine once: chalkctl refuses a
name that is both in a pool's `machines` and a `Machine` document's.

```yaml
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Machine
metadata: {name: node4}
spec:
  clusterRef: {name: site}
  poolRef: {name: servers}
  address: 192.168.1.14
  files: [nodes/node4.yaml]
```

Check the new node's config against its image:

```console
$ chalkctl validate node4
node4: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config d293e0172dbc6c5bef6eba9da6cd05d1ec9ae19c1a93f604662d1dc5adc2dd41
```

Adding a node changes no other node's config, so the other nodes need no `config apply`. An
image whose flavor gives nodes roles reads the new node's role from its config; the flavor's own
documentation says which roles a cluster can grow by.

## Install the new node

Install `node4` as [Install a node](install.md) describes: boot it into maintenance mode, note the
address and the fingerprint, and run `chalkctl install`:

```sh
chalkctl install node4 --secrets=site.age --address=<address> --fingerprint=<fingerprint>
```

`<address>` and `<fingerprint>` are the ones the console shows.

## Reinstall a node on its machine

A reinstall gives a node a new disk layout, new keys sealed to its TPM and a fresh VAR, from the
node's config in the cluster files' files. Everything on its disks is lost. chalkctl has no
command that wipes or resets a whole node. An installed node runs no maintenance mode, so chalkctl
cannot reach it for an install until it boots the installer again. When the image's flavor keeps
state across nodes, take the node out of it first, as the flavor's documentation describes.

To reinstall `node4`:

1. Boot the machine into the installer, through its BMC or its boot menu.
2. Install the node, and let the installer replace what the disk holds:

    ```sh
    chalkctl install node4 --secrets=site.age --address=<address> --fingerprint=<fingerprint> \
      --wipe-disk
    ```

The node keeps its name and its recovery key, and gets new certificates. Its old certificates
stay valid until they expire. When the old disk leaves your hands, or a copy of the node's key may
exist, revoke them before the reinstall, as
[Revoke a node's old certificates](#revoke-a-nodes-old-certificates) describes.
[Replace what a disk holds](install.md#replace-what-a-disk-holds) explains `--wipe-disk`.

A VM installed in place can boot the installer as a CD-ROM in the same way.

[`chalkctl storage reset`](../reference/cli/chalkctl_storage_reset.md) wipes and recreates one
volume, not the node. [Reset a volume](storage-volumes.md#reset-a-volume) covers it.

## Remove a node from the cluster

Removing a node takes it out of its flavor's cluster, retires its name and takes it out of the
cluster files and the repository. A retired name is never issued a certificate again, so the
machine cannot come back with the certificates it still holds.

To remove `node4`:

1. Run `chalkctl node remove node4` while the cluster files still list it. It runs the remove
   phase of the image's flavor about the node, such as moving its work to other nodes and leaving
   the cluster's membership, and then retires the name, as
   [Retire a node's name](#retire-a-nodes-name) describes:

    ```console
    $ chalkctl node remove node4 --secrets=site.age
    acmedb (site): remove drain on node1: OK "node4 drained"
    retired: node4 (cluster site). The name can never be issued again.
    trust generation 8 → 9
    pushed to 4 of 4 nodes
    chalkctl: remove node4 from MachinePool servers (chalkos.yaml); a retired name can't be listed
    ```

    A remove phase that fails retires nothing; run the command again. A flavor without a remove
    phase goes straight to the retirement. `--keep-name` keeps the name for a node you reinstall
    under it: revoke the name with `chalkctl node revoke` before the install.
2. Power the machine off.
3. Delete its entry from its pool's `machines` in `chalkos.yaml`, or delete its `Machine`
   document. For a node of a `Machine` document, `chalkctl node remove` ends with
   `chalkctl: delete the Machine document of node4 (chalkos.yaml); a retired name can't be declared`.
4. Delete its file, `nodes/node4.yaml`, unless another node still names it.

chalkctl then no longer knows the node:

```console
$ chalkctl validate node4
chalkctl: usage: the cluster site of chalkos.yaml has no node node4; its nodes are node1, node2, node3
```

Removing a node from the cluster files changes nothing on the machine. Its disk still holds the
installed node, with its encrypted volumes sealed to the machine's TPM. The node's recovery key
still derives from the secrets file and the node's name, so whoever holds the secrets file can
still unlock that disk. chalkos has no command that erases a disk. To use the machine for another
node, install that node, under a new name, with `--wipe-disk`.

## Revoke a node's old certificates

`chalkctl node revoke` sets a cutoff for a node's name: every node of the cluster refuses the
certificates of the name issued before it, and a node reinstalled under the name is let in.
Revoke a node this way before its disk leaves your hands, when its machine may be compromised, or
when a copy of its key may exist:

```console
$ chalkctl node revoke node4 --reason "disk replaced; reinstalling" --secrets=site.age
revocations v2: certificates of node4 issued before 2026-12-04T09:14:00Z are revoked
trust generation 7 → 8
pushed to 4 of 4 nodes
```

[Revocation](revocation.md) describes what a cutoff refuses, how to drop one, and when a node needs
a rotation instead.

## Retire a node's name

`chalkctl node remove` retires the node's name, and `chalkctl node revoke --retire` retires a name
without the flavor's remove phase. A retired name is never issued a certificate again, so give a
new machine a new name. [Retire a name](revocation.md#retire-a-name) describes it.

## Check that it worked

`chalkctl validate` lists exactly the nodes of the cluster files. After `node4` is added, it lists
the three nodes before it and `node4`:

```console
$ chalkctl validate
node1: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 91a07f018b112dd92925b568babd16a428cee713fbb9e9c393ac11a2f4f5976e
node2: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 138189d54c5a0f2d15e197b349f23afbe71ded1b6179bde77bfdaf63a7ed93d7
node3: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 52a62aa28b05f78a15e09f984db2709f79a89fe79a87a87c3d8a9066f0d8e7d5
node4: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config d293e0172dbc6c5bef6eba9da6cd05d1ec9ae19c1a93f604662d1dc5adc2dd41
```

`chalkctl status node4` shows the new node's config, image and volumes, as
[Install a node](install.md#check-that-it-worked) describes. After `node4` is
removed again, `validate` lists the other three alone.

## What next

- [Install a node](install.md) covers maintenance mode, the system disk and `--wipe-disk`.
- [Recover a node](recover-node.md) helps a node that no longer unlocks, boots or rejoins.

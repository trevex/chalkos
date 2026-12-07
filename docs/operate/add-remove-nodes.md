---
title: "Add and remove nodes"
description: "Add a node to the fleet documents and install it, reinstall a node, revoke its old certificates, or retire its name for good"
---

# Add and remove nodes

This page is for an operator who changes which machines belong to a running cluster. It adds a
fourth server, `node4`, to the cluster `site` of three servers that
[Set up your workstation](workstation.md#lay-out-the-repository) lays out, reinstalls a node on its
machine, revokes a node's old certificates, and retires `node4` when its machine leaves for good. At the end
the fleet documents name exactly the nodes that run, and `chalkctl validate` accepts them.

## Before you begin

You need a workstation set up as [Set up your workstation](workstation.md) describes, with the
secrets file. Installing and reinstalling a node need it.

You need to know the new machine's disks and network interfaces, as for any node.
[Write a node's config](node-config.md) describes the documents a node's file holds.

## Add a node to the fleet documents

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

The fleet documents name `node4` with its address and file in the pool `servers`, which gives it
the image, and its cluster gives it the files of `cluster/`, as it does the other nodes. A pool of
its own would give it another image:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: site}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
  secrets: {file: {path: secrets.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec:
  files: [cluster/*.yaml]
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

A `Machine` document can declare `node4` instead of the entry in `machines`. It names its pool in
`poolRef`, and goes into `chalkos.yaml` after a `---`, or into a file of its own when the fleet
documents are a directory, as [Machine documents](../reference/fleet-documents.md#machine-documents)
shows. Its paths are relative to the file that holds it. Declare a machine once: chalkctl refuses a
name that is both in a pool's `machines` and a `Machine` document's.

```yaml
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Machine
metadata: {name: node4}
spec:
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
chalkctl install node4 --secrets=secrets.age --address=<address> --fingerprint=<fingerprint>
```

`<address>` and `<fingerprint>` are the ones the console shows.

## Reinstall a node on its machine

A reinstall gives a node a new disk layout, new keys sealed to its TPM and a fresh VAR, from the
node's config in the fleet documents' files. Everything on its disks is lost. chalkctl has no
command that wipes or resets a whole node. An installed node runs no maintenance mode, so chalkctl
cannot reach it for an install until it boots the installer again. When the image's flavor keeps
state across nodes, take the node out of it first, as the flavor's documentation describes.

To reinstall `node4`:

1. Boot the machine into the installer, through its BMC or its boot menu.
2. Install the node, and let the installer replace what the disk holds:

    ```sh
    chalkctl install node4 --secrets=secrets.age --address=<address> --fingerprint=<fingerprint> \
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
fleet documents and the repository. A retired name is never issued a certificate again, so the
machine cannot come back with the certificates it still holds.

To remove `node4`:

1. Run `chalkctl node remove node4` while the fleet documents still list it. It runs the remove
   phase of the image's flavor about the node, such as moving its work to other nodes and leaving
   the cluster's membership, and then retires the name, as
   [Retire a node's name](#retire-a-nodes-name) describes:

    ```console
    $ chalkctl node remove node4 --secrets=secrets.age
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

Removing a node from the fleet documents changes nothing on the machine. Its disk still holds the
installed node, with its encrypted volumes sealed to the machine's TPM. The node's recovery key
still derives from the secrets file and the node's name, so whoever holds the secrets file can
still unlock that disk. chalkos has no command that erases a disk. To use the machine for another
node, install that node, under a new name, with `--wipe-disk`.

## Revoke a node's old certificates

`chalkctl node revoke` sets a cutoff for a name: every node and client certificate of the name
issued before the cutoff is refused by every node of the fleet. A certificate issued later passes,
so a node reinstalled under the name is let in. Revoke a node this way before its disk leaves your
hands, when its machine may be compromised, or when a copy of its key may exist:

```console
$ chalkctl node revoke node4 --reason "disk replaced; reinstalling" --secrets=secrets.age
revocations v2: certificates of node4 issued before 2026-12-04T09:14:00Z are revoked
trust generation 7 → 8
pushed to 4 of 4 nodes
```

The command needs the secrets file, and writes the new list into it. It takes the run lock of every
cluster of the fleet documents, so it waits while another command of any cluster runs. It then
pushes the new lists to every node that answers. A node that does not answer gets them with the
next delivery that reaches it, and the command names it:

```text
pushed to 3 of 4 nodes (node4: unreachable; it gets the lists with its next delivery)
```

From then on:

- chalkd on every node refuses the old certificates of `node4`, as a client and as a node peer, and
  closes the connections they opened.
- No flavor that renews node certificates renews `node4`'s, because the old certificate it would
  authenticate with is refused.
- `chalkctl config apply`, `chalkctl node renew` and the other commands that reach a node refuse
  `node4` while it presents a certificate from before the cutoff:

    ```text
    chalkctl: node4 is revoked: its certificate was issued 2026-11-20T10:02:44Z, before the cutoff 2026-12-04T09:14:00Z; pass --ignore-revoked to reach it
    ```

    `chalkctl node renew --ignore-revoked` and `chalkctl install --ignore-revoked` give the node a
    new certificate all the same, and move the cutoff past it, so the node stays revoked.
    `chalkctl rotate` skips the node and names it.

An image's flavor can add a warning after the push, about credentials of its own that a cutoff
does not reach. A node that holds the node CA's key, as a flavor may give one, can issue new
certificates: a cutoff refuses its old certificates, but whoever holds a copy of its disk can
issue new ones. Such a node needs rotations of `os-ca` and its cluster's `node-ca`, as
[Manage access and certificates](access.md#rotate-the-os-ca) describes.

### Reinstall the node under its name

A revoked name installs as usual. The install issues a certificate after the cutoff, so the
reinstalled node is let in, and its old certificates stay refused:

```sh
chalkctl install node4 --secrets=secrets.age --address=<address> --fingerprint=<fingerprint> --wipe-disk
```

[Reinstall a node on its machine](#reinstall-a-node-on-its-machine) gives the steps.

### Drop a cutoff

`chalkctl node unrevoke` drops a name's cutoff, for example after revoking the wrong node. The old
certificates then work again until they expire:

```console
$ chalkctl node unrevoke node4 --secrets=secrets.age
revocations v3: node4 has no cutoff any more
trust generation 8 → 9
pushed to 4 of 4 nodes
```

A cutoff keeps nothing out once every certificate it refuses has expired: a year after the cutoff,
a node certificate's lifetime, or longer when `chalkctl client new` issued a client certificate
for longer. The secrets file records the longest `--ttl` it issued as `longestClientLifetime`.
[`chalkctl node prune-revoked`](../reference/cli/chalkctl_node_prune-revoked.md) drops those
cutoffs:

```console
$ chalkctl node prune-revoked --secrets=secrets.age
revocations v4: pruned node4, whose certificates have all expired
trust generation 9 → 10
pushed to 4 of 4 nodes
```

It prints `pruned nothing: every cutoff may still refuse a valid certificate` when no cutoff is
old enough.

## Retire a node's name

`chalkctl node revoke --retire` puts a name on the retired list. No certificate is ever issued for
a retired name again, and every certificate of the name is refused, whenever it was issued. Retire
a name when its machine leaves the fleet for good:

```console
$ chalkctl node revoke node4 --retire --secrets=secrets.age
retired: node4 (cluster site). The name can never be issued again.
trust generation 8 → 9
pushed to 4 of 4 nodes
chalkctl: remove node4 from MachinePool servers (chalkos.yaml); a retired name can't be listed
```

The cluster whose fleet documents list the name runs the revoke phase of its flavor for it, when
the flavor keeps credentials of its own, so its own software refuses the name too. When the flavor's part fails, for example because none of its nodes
answers, the command warns, and the secrets file records the revocation as pending:

```text
chalkctl: warning: cluster <cluster> (<flavor>): revoke: ...; the revocation is pending, and the cluster's next command runs it again
```

Every later run of the cluster from the secrets file, `chalkctl rotate` and
`chalkctl node prune-revoked` run the pending revocations first; a command with a client file
does not. To retry at once, run `chalkctl node prune-revoked` and check that it warns of no
pending revocation. It drops no cutoff while one is pending.

A retired name is never dropped, so it cannot be given to a new node. Give the new machine a new
name. `chalkctl node unrevoke` refuses a retired name:

```console
$ chalkctl node unrevoke node4 --secrets=secrets.age
chalkctl: node4 is retired, and retired names can't be restored; a replacement node needs a new name
```

`chalkctl install` refuses a retired name before it reaches the machine, and every command of a
cluster whose fleet documents still list a retired name refuses to deliver to it:

```text
chalkctl: node4 is retired, but MachinePool servers (chalkos.yaml) declares it; remove it from the fleet documents
```

## Check that it worked

`chalkctl validate` lists exactly the nodes of the fleet documents. After `node4` is added, it lists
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

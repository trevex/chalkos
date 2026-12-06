---
title: "Add and remove nodes"
description: "Add a node to the fleet documents and install it, reinstall a node, revoke its old certificates, or retire its name for good"
---

# Add and remove nodes

This page is for an operator who changes which machines belong to a running cluster. It adds a
worker `w1` to the cluster of the `cluster-metal` template, reinstalls a node on its machine,
revokes a node's old certificates, and retires `w1` when its machine leaves for good. At the end
the fleet documents name exactly the nodes that run, and `chalkctl validate` accepts them.

## Before you begin

You need a workstation set up as [Set up your workstation](workstation.md) describes, with the
secrets file. Installing and reinstalling a node need it.

You need to know the new machine's disks and network interfaces, as for any node.
[Write a node's config](node-config.md) describes the documents a node's file holds.

## Add a node to the fleet documents

A new node needs an entry in a pool's `nodes` and a file of its own. Its name, the key in
`nodes`, stays the node's name until it is reinstalled. Its recovery key derives from that
name. The cluster gains a worker `w1` on the network of the control planes. Its file
`nodes/w1.yaml` is a copy of `cp1`'s with the new machine's disk, the MAC address of its port,
the address `192.168.1.14` and `type: worker`:

```yaml title="nodes/w1.yaml"
apiVersion: kubernetes.chalkos.dev/v1alpha1
kind: Node
metadata: {name: default}
spec:
  type: worker
---
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec:
  disk: {path: /dev/disk/by-id/nvme-Samsung_SSD_990_PRO_2TB_S7KHNJ0W100003}
---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-lan}
spec:
  match: {macAddress: "02:00:00:00:00:14"}
  network: {address: [192.168.1.14/24], gateway: 192.168.1.1, dns: [192.168.1.1]}
```

The fleet documents name `w1` with its address and file in the pool `control-plane`, here, which
gives it the image, and its cluster gives it the files of `cluster/`, as it does the control
planes. A pool `workers` of its own would hold the workers apart:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: cluster}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: cluster}
spec:
  flavor: kubernetes
  files: [cluster/*.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: StaticMachinePool
metadata: {name: control-plane}
spec:
  clusterRef: {name: cluster}
  imageName: node-metal
  nodes:
    cp1: {address: 192.168.1.11, files: [nodes/cp1.yaml]}
    cp2: {address: 192.168.1.12, files: [nodes/cp2.yaml]}
    cp3: {address: 192.168.1.13, files: [nodes/cp3.yaml]}
    w1: {address: 192.168.1.14, files: [nodes/w1.yaml]}
```

Check the new node's config against its image:

```console
$ chalkctl validate w1
w1: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config d293e0172dbc6c5bef6eba9da6cd05d1ec9ae19c1a93f604662d1dc5adc2dd41
```

Adding a node changes no other node's config, so the other nodes need no `config apply`.

With the Kubernetes flavor, the `Node` document sets the node's type. `type: worker` makes `w1` a
worker. A node with `type: controlplane` joins etcd and the control plane. Grow the control planes
to an odd number, as [Add a control plane](../kubernetes/ha-control-plane.md#add-a-control-plane)
explains.

In a cluster with a `ClusterRegistry`, a new control plane changes the other nodes' config: every
control plane serves the cluster registry, so its address goes into the document's `endpoints`
before you install it, and its config is refused until the list names it. Apply the config to
every node, and after the install push the cluster registry's images again, so the new endpoint
holds them. [Add or remove a control plane](../kubernetes/cluster-registry.md#add-or-remove-a-control-plane)
lists the steps.

## Install the new node

Install `w1` as [Install a node](install.md) describes: boot it into maintenance mode, note the
address and the fingerprint, and run `chalkctl install`:

```sh
chalkctl install w1 --secrets=secrets.age --address=<address> --fingerprint=<fingerprint>
```

`<address>` and `<fingerprint>` are the ones the console shows.

!!! note "With the Kubernetes flavor, the new node joins on its own"

    The cluster runs already, so the new node needs no bootstrap. A worker registers with the
    cluster endpoint with the kubelet certificate chalkctl gave it. A control plane joins etcd
    and the control plane.

## Reinstall a node on its machine

A reinstall gives a node a new disk layout, new keys sealed to its TPM and a fresh VAR, from the
node's config in the fleet documents' files. Everything on its disks is lost. chalkctl has no
command that wipes or resets a whole node. An installed node runs no maintenance mode, so chalkctl
cannot reach it for an install until it boots the installer again.

!!! note "With the Kubernetes flavor, take the node out of Kubernetes before step 1"

    Drain a worker with `kubectl drain w1`, and uncordon it with `kubectl uncordon w1` once it is
    `Ready` again. Its kubelet registers its Node again. Take a control plane out of etcd with
    `chalkctl etcd leave` before the reinstall, so that the others keep a correct membership. It
    joins etcd as a new member.
    [Reinstall a control plane](../kubernetes/ha-control-plane.md#reinstall-a-control-plane)
    shows the commands.

To reinstall `w1`:

1. Boot the machine into the installer, through its BMC or its boot menu.
2. Install the node, and let the installer replace what the disk holds:

    ```sh
    chalkctl install w1 --secrets=secrets.age --address=<address> --fingerprint=<fingerprint> \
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

Removing a node retires its name and takes it out of the fleet documents and the repository. A
retired name is never issued a certificate again, so the machine cannot come back with the
certificates it still holds.

!!! note "With the Kubernetes flavor, take the node out of Kubernetes before step 1"

    Drain a worker with `kubectl drain w1`. Take a control plane out of etcd with
    `chalkctl etcd leave`, which refuses when the remaining voters would lose their quorum.
    [Remove a control plane](../kubernetes/ha-control-plane.md#remove-a-control-plane) covers the
    control plane. A control plane whose machine is gone leaves through the others, as
    [Replace a failed machine](../kubernetes/ha-control-plane.md#replace-a-failed-machine)
    describes.

To remove `w1`:

1. Retire the name with `chalkctl node revoke w1 --retire`, as
   [Retire a node's name](#retire-a-nodes-name) describes. Retire it while the fleet documents
   still list it, so the cluster's flavor refuses the name too.
2. Power the machine off.
3. Delete its entry from its pool's `nodes` in `chalkos.yaml`.
4. Delete its file, `nodes/w1.yaml`, unless another node still names it.

chalkctl then no longer knows the node:

```console
$ chalkctl validate w1
chalkctl: usage: the cluster cluster of chalkos.yaml has no node w1; its nodes are cp1, cp2, cp3
```

A control plane of a cluster with a `ClusterRegistry` serves an endpoint of the cluster registry.
Once it is out of the fleet documents, take its address out of the document's `endpoints` and apply
the config to every remaining node. Until then, containerd passes over the missing endpoint to the
next source.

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
$ chalkctl node revoke w1 --reason "disk replaced; reinstalling" --secrets=secrets.age
revocations v2: certificates of w1 issued before 2026-12-04T09:14:00Z are revoked
trust generation 7 → 8
pushed to 4 of 4 nodes
chalkctl: warning: cluster cluster (kubernetes): a time cutoff can't block kubelet client certificates by name; w1's kubelet client certificates issued before the cutoff stay valid at the API server until they expire (at most 2027-12-04T09:14:00Z). If w1 may be compromised, rotate the Kubernetes CAs: chalkctl rotate cluster/cas
```

The command needs the secrets file, and writes the new list into it. It takes the run lock of every
cluster of the fleet documents, so it waits while another command of any cluster runs. It then
pushes the new lists to every node that answers. A node that does not answer gets them with the
next delivery that reaches it, and the command names it:

```text
pushed to 3 of 4 nodes (w1: unreachable; it gets the lists with its next delivery)
```

From then on:

- chalkd on every node refuses the old certificates of `w1`, as a client and as a node peer, and
  closes the connections they opened.
- No control plane renews `w1`'s node certificate, because the old one it would authenticate with
  is refused.
- `chalkctl config apply`, `chalkctl node renew` and the other commands that reach a node refuse
  `w1` while it presents a certificate from before the cutoff:

    ```text
    chalkctl: w1 is revoked: its certificate was issued 2026-11-20T10:02:44Z, before the cutoff 2026-12-04T09:14:00Z; pass --ignore-revoked to reach it
    ```

    `chalkctl node renew --ignore-revoked` and `chalkctl install --ignore-revoked` give the node a
    new certificate all the same, and move the cutoff past it, so the node stays revoked.
    `chalkctl rotate` skips the node and names it.

The warning comes from the Kubernetes flavor. The API server knows nothing of the revocation list,
and a kubelet client certificate names its node, so the old machine's kubelet keeps writing to the
API server until its certificate expires. Rotate the Kubernetes CAs, as
[Rotate the Kubernetes CAs and keys](../kubernetes/rotate-kubernetes-cas.md) describes, when that
matters. A retired name has no such gap, because the Kubernetes flavor refuses it at the API server
as well.

A control plane holds the node CA's key and, with the Kubernetes flavor, the Kubernetes CAs' keys.
A cutoff refuses its old certificates, but whoever holds a copy of its disk can issue new ones. A
compromised control plane needs rotations of `os-ca`, its cluster's `node-ca` and, with Kubernetes,
its cluster's `cas`, as [Manage access and certificates](access.md#rotate-the-os-ca) describes.

### Reinstall the node under its name

A revoked name installs as usual. The install issues a certificate after the cutoff, so the
reinstalled node is let in, and its old certificates stay refused:

```sh
chalkctl install w1 --secrets=secrets.age --address=<address> --fingerprint=<fingerprint> --wipe-disk
```

[Reinstall a node on its machine](#reinstall-a-node-on-its-machine) gives the steps. With the
Kubernetes flavor, the reinstalled node's kubelet registers its Node again under the same name.

### Drop a cutoff

`chalkctl node unrevoke` drops a name's cutoff, for example after revoking the wrong node. The old
certificates then work again until they expire:

```console
$ chalkctl node unrevoke w1 --secrets=secrets.age
revocations v3: w1 has no cutoff any more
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
revocations v4: pruned w1, whose certificates have all expired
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
$ chalkctl node revoke w1 --retire --secrets=secrets.age
retired: w1 (cluster cluster). The name can never be issued again.
trust generation 8 → 9
kubernetes (cluster): revoke on cp1: w1 added to the admission-policy list; its Node deleted
pushed to 4 of 4 nodes
chalkctl: remove w1 from StaticMachinePool control-plane (chalkos.yaml); a retired name can't be listed
```

The cluster whose fleet documents list the name has its flavor refuse it too. With the Kubernetes
flavor, a control plane adds the name to the API server's admission policy and deletes its Node,
so the old machine's kubelet can write nothing, and chalkd approves none of its kubelet serving
certificates.
[A retired name's kubelet can write nothing](../how-it-works/kubernetes/certificates.md#a-retired-names-kubelet-can-write-nothing)
lists what that covers. When the flavor's part fails, for example because no control plane
answers, the command warns, and the secrets file records the revocation as pending:

```text
chalkctl: warning: cluster cluster (kubernetes): revoke: ...; the revocation is pending, and the cluster's next command runs it again
```

Every later run of the cluster from the secrets file, `chalkctl rotate` and
`chalkctl node prune-revoked` run the pending revocations first; a command with a client file
does not. To retry at once, run `chalkctl node prune-revoked` and check that it warns of no
pending revocation. It drops no cutoff while one is pending.

A retired name is never dropped, so it cannot be given to a new node. Give the new machine a new
name. `chalkctl node unrevoke` refuses a retired name:

```console
$ chalkctl node unrevoke w1 --secrets=secrets.age
chalkctl: w1 is retired, and retired names can't be restored; a replacement node needs a new name
```

`chalkctl install` refuses a retired name before it reaches the machine, and every command of a
cluster whose fleet documents still list a retired name refuses to deliver to it:

```text
chalkctl: w1 is retired, but StaticMachinePool control-plane lists it; remove it from the fleet documents
```

## Check that it worked

`chalkctl validate` lists exactly the nodes of the fleet documents. After `w1` is added, it lists
the three nodes before it and `w1`:

```console
$ chalkctl validate
cp1: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 91a07f018b112dd92925b568babd16a428cee713fbb9e9c393ac11a2f4f5976e
cp2: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 138189d54c5a0f2d15e197b349f23afbe71ded1b6179bde77bfdaf63a7ed93d7
cp3: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 52a62aa28b05f78a15e09f984db2709f79a89fe79a87a87c3d8a9066f0d8e7d5
w1: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config d293e0172dbc6c5bef6eba9da6cd05d1ec9ae19c1a93f604662d1dc5adc2dd41
```

`chalkctl status w1` shows the new node's config, image and volumes, as
[Install a node](install.md#check-that-it-worked) describes. After `w1` is
removed again, `validate` lists the other three alone.

## What next

- [Install a node](install.md) covers maintenance mode, the system disk and `--wipe-disk`.
- [Recover a node](recover-node.md) helps a node that no longer unlocks, boots or rejoins.
- [Run a highly available control plane](../kubernetes/ha-control-plane.md) adds and removes
  control planes with the Kubernetes flavor.

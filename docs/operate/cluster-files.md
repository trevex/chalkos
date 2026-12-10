---
title: "Cluster files"
description: "Name a cluster's images, pools and machines in the cluster files, split them into a folder, keep several clusters in one repository, and pick them with -f, -c and contexts"
---

# Cluster files

This page is for an operator who writes the cluster files: the YAML that tells chalkctl which
clusters exist, which image each node runs, where chalkctl reaches each node, and which config
files each node gets. At the end chalkctl finds the cluster files and the cluster of each command,
and `chalkctl validate` accepts every node.

In short:

```sh
chalkctl validate                          # ./chalkos.yaml, its only cluster
chalkctl validate -f clusters/ -c db       # a folder of cluster files, the cluster db
chalkctl context set db --file ~/site/clusters --cluster db --secrets ~/site/db.age
chalkctl status                            # the context db, from any directory
```

[Cluster files](../reference/cluster-files.md) in the reference lists every field.

## Before you begin

You need a workstation set up as [Set up your workstation](workstation.md) describes: chalkctl and
the repository. `chalkctl validate` checks each node's config against its image, so the image
author builds the images the cluster files name first.

## Write the cluster files

A node's config is the set of YAML documents that makes it this node. The
[cluster files](../reference/cluster-files.md) name the files each node's documents come from.
These give every node of the cluster the files of `cluster/`, and each node its own file in
`nodes/`:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec:
  images:
    # nix build .#node-metal -o images/node-metal puts the image here.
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
```

The file holds two documents:

- The `Cluster` names each image and the directory of its build, relative to the file, in
  `images`, the files every node of the cluster gets in `files`, the secrets file in `secrets`,
  and in `flavor` the flavor its images carry. Without `flavor`, as here, its images carry none.
  Its name, `site` here, names the cluster's fence and run record.
- The `MachinePool` names its cluster in `clusterRef`, the image its machines run in
  `imageName`, and its machines in `machines`, each with the `address` chalkctl reaches its
  chalkd at, as a host or `host:port`, and its own files.

The key of `machines`, such as `node1`, is the node's name. Install writes it into the node's
certificate. The hostname defaults to it, and the recovery key and the seeds of the partition
UUIDs derive from it. Renaming a node therefore takes a reinstall. A node belongs to one pool of
its cluster. A machine can also be a `Machine` document of its own, as
[Machine documents](../reference/cluster-files.md#machine-documents) shows.

`address` is where chalkctl reaches the node, also in maintenance mode before the node has any
config. chalkctl never reads it from the node's `Network` documents. A node that installs with a
DHCP address and then gets a static one names the static one here, as these nodes do.
`--address` overrides it for one command.

Each node's own file holds its documents, such as its system disk and its network, as
[Write a node's config](node-config.md) describes.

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
[Cluster files give each node a set of
files](../how-it-works/node/config.md#cluster-files-give-each-node-a-set-of-files) explains the
order in which a node's set takes its files.

## Keep shared config in a MachineConfig

A MachineConfig holds config documents inline in the cluster files, so config that a cluster's
nodes share can sit beside the Cluster instead of in a file of its own. The Cluster names it in
`configs`, and every node of the cluster gets its documents before those of the Cluster's
`files`:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
  configs: [{name: site-time}]
  files: [cluster/*.yaml]
  secrets: {file: {path: site.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachineConfig
metadata: {name: site-time}
spec:
  documents:
    - apiVersion: time.chalkos.dev/v1alpha1
      kind: TimeSync
      metadata: {name: default}
      spec: {servers: [{host: ptbtime1.ptb.de}]}
```

A pool and a machine take `configs` too. The chalkos controller reads MachineConfigs and
`configs` as they are, so cluster files that use them alone move to the controller without
conversion; [Cluster files](../reference/cluster-files.md#machineconfigs) describes the order and
the checks.

A cluster file may start with the line `%CHALKOS 1`, followed by `---`. kubectl refuses the line,
so a `kubectl apply -f chalkos.yaml` by mistake applies none of the file's objects to a Kubernetes
cluster; chalkctl strips it. [The guard against
kubectl](../reference/cluster-files.md#the-guard-against-kubectl) describes what it protects
against.

## Share files and an image through a pool

A pool holds the nodes of a cluster that run one image, and the files they share. The cluster above
needs one, because its nodes share one image and one set of files. Two GPU servers, `node4` and `node5`,
run an image of their own, `gpu-metal`, with the kernel's GPU drivers, as
[Add software](../build/add-software.md#add-a-module-group-or-single-modules) builds it. A pool
`gpu` gives them that image and the files of `gpu/`, and each of them names its own file in the
pool:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
    gpu-metal: {source: {directory: images/gpu-metal}}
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

chalkctl refuses an `imageName` that names no image of its Cluster's `images`:

```text
chalkctl: chalkos.yaml: MachinePool gpu: imageName names gpu-kvm, which the images of Cluster site do not define
```

The image stays out of the node's config. A new build of an image, or a node's move to another
image, changes no node's config.

## Name the cluster files

chalkctl reads the cluster files `-f` or `--file` names, else those of the
[context](contexts.md) in effect, else `chalkos.yaml` in the current directory. Paths in the
cluster files are relative to the file that names them, so a command finds the same files from any
directory:

```sh
chalkctl validate --file ~/site/chalkos.yaml
chalkctl context set site --file ~/site/chalkos.yaml
chalkctl status
```

A `chalkos.yaml` in the current directory beats the current context, so inside a repository
chalkctl reads the repository's own cluster files. [Which context
applies](contexts.md#which-context-applies) gives the full order.

`--file` also takes a folder, of which chalkctl reads every `*.yaml` and `*.yml` file in name
order, and no subfolder. A folder suits a site of several clusters, one file per cluster:

```text
clusters/
  10-infra.yaml   Cluster infra of plain images, with its images, files, secrets file and MachinePool
  20-db.yaml      Cluster db of the acmedb flavor, with its images, files, secrets file and pools
site/ infra/ db/  config documents, which the files fields name
secrets/infra.age
secrets/db.age
```

A config document in that folder is refused, because chalkctl reads every file there as a cluster
file. Config documents belong in the files that `files` names.

## Keep several clusters in one repository

Cluster files can hold several clusters, each with its own images, secrets file and pools. The
cluster `db` below runs the database flavor `acmedb`, and the cluster `infra` runs plain images.
Both give their nodes the files of `site/`:

```yaml title="clusters/10-infra.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: infra}
spec:
  images:
    plain-metal: {source: {directory: ../images/plain-metal}}
  files: [../site/*.yaml, ../infra/*.yaml]
  secrets: {file: {path: ../secrets/infra.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: infra}
spec:
  clusterRef: {name: infra}
  imageName: plain-metal
  machines:
    gw: {address: 192.0.2.1, files: [../infra/gw.yaml]}
```

```yaml title="clusters/20-db.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: db}
spec:
  flavor: acmedb
  images:
    db-metal: {source: {directory: ../images/db-metal}}
  files: [../site/*.yaml, ../db/*.yaml]
  secrets: {file: {path: ../secrets/db.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: db}
spec:
  clusterRef: {name: db}
  imageName: db-metal
  machines:
    db1: {address: 192.0.2.11}
    db2: {address: 192.0.2.12}
    db3: {address: 192.0.2.13}
```

Every command runs on one cluster. No command walks every cluster, so cluster files of several
clusters need the cluster named:

```console
$ chalkctl validate -f clusters
chalkctl: usage: the documents hold the clusters db and infra; name one with --cluster or a context
$ chalkctl validate -f clusters -c db
db1: valid for the image db-metal (db-metal on metal, root hash 81bd81bd81bd), config <config version>
...
```

chalkctl picks the cluster from `-c` or `--cluster`, else from the context in effect, else the
cluster files' only cluster. A context per cluster names it for every command, and `-c` still
wins:

```sh
chalkctl context set db --file ~/site/clusters --cluster db --secrets ~/site/db.age
chalkctl context set infra --file ~/site/clusters --cluster infra --secrets ~/site/infra.age
chalkctl context use db
chalkctl status                   # the cluster db
chalkctl status -c infra          # the cluster infra
chalkctl status --context infra   # the cluster infra, with the context's secrets file
```

A cluster that the cluster files don't declare stops the command, which names the clusters the
files declare:
`chalkctl: the documents declare no Cluster staging (they have: db, infra)`. A flavor's operations,
such as `chalkctl run acmedb backup`, pick from the clusters of their flavor alone, so they need no
`-c` here.

Each cluster keeps its own secrets file, run lock and run record. A command refuses a node or a
secrets file of another cluster than the one it runs on:

```text
chalkctl: gw is a node of cluster infra, not of db
chalkctl: the secrets file is cluster infra's, not db's
```

A site whose clusters change in an order, such as a router cluster before the database cluster
behind it, runs one command per cluster in that order:

```sh
chalkctl upgrade -c infra
chalkctl upgrade -c db
```

## Check that it worked

`chalkctl validate` reads the cluster files, the config files and the image directories without
connecting to a node, and prints a line per node of the cluster:

```console
$ chalkctl validate
node1: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 91a07f018b112dd92925b568babd16a428cee713fbb9e9c393ac11a2f4f5976e
node2: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 138189d54c5a0f2d15e197b349f23afbe71ded1b6179bde77bfdaf63a7ed93d7
node3: valid for the image node-metal (node-metal on metal, root hash 98bb85096ed9), config 52a62aa28b05f78a15e09f984db2709f79a89fe79a87a87c3d8a9066f0d8e7d5
```

If it cannot open `chalkos.yaml`, run it in the repository's root, or name the cluster files with
`--file` or a context.

## What next

- [Write a node's config](node-config.md) writes the documents each node's files hold.
- [Cluster files](../reference/cluster-files.md) lists every field, `Machine` documents and the
  rollout defaults.
- [Config and cluster files](../how-it-works/node/config.md) explains how a node's set of files is
  put together.

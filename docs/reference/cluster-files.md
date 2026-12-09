---
title: "Cluster files"
description: "How chalkctl reads Clusters, their MachinePools and Machines"
---

# Cluster files

This page is for operators who write the files chalkctl reads to find their nodes. Cluster files
name a site's clusters, the images each cluster's nodes run, and the pools of machines in each
cluster: where chalkctl reaches each node, its image and its config files. [Config
kinds](kinds.md#cluster-files-and-lab-files) lists every field of the three kinds.

## The three kinds

Cluster files are YAML documents of the API version `fleet.chalkos.dev/v1alpha1`, of three
kinds:

- `Cluster`: the flavor every image of the cluster carries, its images by name, the config files
  its nodes get, its secrets file, its rotation policy and the defaults of its runs. A cluster's
  name is the name of its fence and its run record.
- `MachinePool`: the machines of a cluster that run one image, with the config files they share
  and the documents its `nodeTemplate` renders for each. Each machine in its `machines` has the
  address chalkctl reaches its chalkd at, its own config files, its `facts`, and whether runs over
  the whole cluster leave it out. A machine is a node: its name is the node's name.
- `Machine`: one machine of a pool, in a document of its own that names its cluster in
  `clusterRef` and its pool in `poolRef`. It holds the same fields as an entry of a pool's
  `machines`.

Cluster files may hold several Clusters. Clusters share nothing but the config files they name,
and each command works on one of them.

The smallest cluster files are one cluster of one node that runs an image without a flavor, the
`chalkos.yaml` of `examples/extensions`:

```yaml title="chalkos.yaml"
--8<-- "examples/extensions/chalkos.yaml"
```

A cluster without `flavor` runs images without a flavor. Every image a cluster's pools name must
carry the cluster's flavor; chalkctl checks this where it reads an image's contract, in `validate`,
`config apply`, `upgrade` and `install`:

```text
$ chalkctl validate db1
chalkctl: Cluster db: the image node-metal of MachinePool servers carries the flavor chalktest, not acmedb; every image of a cluster carries the cluster's flavor
```

## A node's documents

A node's config is the documents of its files, in this order:

1. its Cluster's `files`,
2. its pool's `files`,
3. its own `files`, in the pool's `machines` or its `Machine` document,
4. the documents of its pool's `nodeTemplate`, rendered for it.

Each entry is a path or a glob, relative to the file that declares it; a glob's files come in
name order, and a file named twice counts where it comes first. Two files, or a file and the
`nodeTemplate`, that hold a document of the same kind and name are refused. The node runs the image
its pool's `imageName` names, from its Cluster's `images`. Clusters that share config name the
same files, such as `site/*.yaml`.

## Machine documents

A pool's machines are listed in its `machines`, or each is a `Machine` document of its own that
names its cluster in `clusterRef` and its pool in `poolRef`. The `clusterRef` must name the
pool's cluster. A `Machine` document can sit in any file of the cluster files, such
as a file per machine in a directory of cluster files. chalkctl adds each to its pool's machines
when it reads the cluster files, so commands treat both forms alike. Paths in a `Machine`
document are relative to the file that holds it. A machine is declared once: a name in a pool's
`machines` and in a `Machine` document is refused.

With `--file clusters`, chalkctl reads the pool from `clusters/servers.yaml` and `node4` from
`clusters/node4.yaml`:

```yaml title="clusters/node4.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Machine
metadata: {name: node4}
spec:
  clusterRef: {name: site}
  poolRef: {name: servers}
  address: 192.168.1.14
  files: [../nodes/node4.yaml]
  facts: {rootDisk: /dev/disk/by-id/nvme-Samsung_SSD_990_PRO_2TB_S7KHNJ0W100004}
```

Messages about a node name the document that declares it: `MachinePool servers (clusters/servers.yaml)`
for a machine in a pool's `machines`, `Machine node4 (clusters/node4.yaml)` for a machine of its own
document. After `chalkctl node revoke node4 --retire` or `chalkctl node remove node4`, chalkctl asks
for the document to go:

```text
chalkctl: delete the Machine document of node4 (clusters/node4.yaml); a retired name can't be declared
```

## Documents rendered per machine

A pool's `nodeTemplate` holds config documents that chalkctl renders for each machine of the pool.
A node gets them after the documents of its own files. A machine's `facts` hold the values that
differ between machines, such as the path of its system disk. The pool `servers` gives each machine
a `SystemDisk` on the disk its facts name, so the machines' own files hold no `SystemDisk`:

```yaml
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: servers}
spec:
  clusterRef: {name: site}
  imageName: node-metal
  nodeTemplate:
    - apiVersion: storage.chalkos.dev/v1alpha1
      kind: SystemDisk
      metadata: {name: system}
      spec: {disk: {path: "${machine.spec.facts.rootDisk}"}}
  machines:
    node1: {address: 192.168.1.11, files: [nodes/node1.yaml], facts: {rootDisk: /dev/disk/by-id/nvme-Samsung_SSD_990_PRO_2TB_S7KHNJ0W100001}}
    node2: {address: 192.168.1.12, files: [nodes/node2.yaml], facts: {rootDisk: /dev/disk/by-id/nvme-Samsung_SSD_990_PRO_2TB_S7KHNJ0W100002}}
```

A string value of the template holds CEL expressions in `${…}`:

- A string that is exactly one `${expr}` becomes the expression's value, of any type: a string,
  number, boolean, list or map. `"${machine.spec.facts.disks * 2}"` becomes the number `4` for a
  machine whose facts hold `disks: 2`.
- `${expr}` inside text becomes the expression's value in the text. The value must be a string, an
  integer or a boolean, as in `"${machine.metadata.name}-root"`.
- Keys are never rendered, and values other than strings are copied as written.

An expression reads `machine`, which holds the machine as a `Machine` document would:

| Field | Value |
| --- | --- |
| `machine.metadata.name` | The machine's name, which is the node's name. |
| `machine.spec.poolRef.name` | The name of its pool. |
| `machine.spec.address` | Its `address`, or the empty string. |
| `machine.spec.facts` | Its `facts`, or an empty map. An integer fact is a CEL integer. |
| `machine.spec.locked` | Its `locked`. |

chalkctl compiles the expressions when it reads the cluster files, and a syntax error names the
pool and the field:

```text
chalkctl: chalkos.yaml: MachinePool servers: nodeTemplate[0].spec.disk.path: ERROR: <input>:1:14: Syntax error: no viable alternative at input '.('
```

It renders the documents when a command builds a node's config. An expression that fails for a
node, such as one that reads a fact the machine lacks, names the node and the field:

```text
chalkctl: node node3: MachinePool servers: nodeTemplate[0].spec.disk.path: ${machine.spec.facts.rootDisk}: no such key: rootDisk
```

A rendered document of the same kind and name as a document of the node's files is refused, as two
files that hold one are.

## Where chalkctl finds them

chalkctl reads the cluster files `-f` or `--file` names, else those `$CHALKOSFILE` names,
else `chalkos.yaml` in the current directory. `--file` takes a file, whose documents are
separated by `---`, or a folder, of which chalkctl reads every `*.yaml` and `*.yml` file in
name order and no subfolder. A folder suits a site of several clusters, one file per
cluster:

```text
clusters/
  10-infra.yaml   Cluster infra of plain images, with its images, files, secrets file and MachinePool
  20-db.yaml      Cluster db of the acmedb flavor, with its images, files, secrets file and pools
site/ infra/ db/  config documents, which the files fields name
secrets/infra.age
secrets/db.age
```

A config document in that folder is refused, because chalkctl reads every file there as a cluster file:
config documents belong in the files that `files` names.

## Checks when chalkctl loads them

chalkctl checks every document and reference before a command does anything, whichever cluster
the command then works on. It refuses, naming the file of the document at fault:

| Check | Message |
| --- | --- |
| Cluster and pool names unique | `Cluster lab is declared twice: a.yaml and b.yml`, `MachinePool cp is declared twice: …` |
| A machine in one pool | `lab.yaml: MachinePool lab: node2 is listed in MachinePool edge too (edge.yaml); a machine belongs to one pool` |
| A machine declared once | `n1.yaml: Machine n1: n1 is declared twice: here and in lab.yaml` |
| `clusterRef` exists | `MachinePool cp: clusterRef names the cluster lab, which the documents do not declare` |
| `poolRef` exists | `Machine x1: poolRef names the pool nopool, which the documents do not declare` |
| A Machine's `clusterRef` is its pool's | `Machine m: clusterRef names the cluster b, but its pool p is of cluster a` |
| `imageName` in its Cluster's images | `MachinePool cp: imageName names node-gpu, which the images of Cluster lab do not define` |
| `nodeTemplate` expressions compile | `MachinePool servers: nodeTemplate[0].spec.disk.path: ERROR: …` |
| One source per image | `the image node-metal names both directory and oci as its source; name exactly one` |
| `rollout.trial` a duration | `Cluster cluster: rollout.trial "soon" is no duration, such as 10m` |
| No config document | `site.yaml: TimeSync "default" of time.chalkos.dev/v1alpha1 is a config document; reference it from files` |

A command then checks the nodes of the cluster it operates together: every node of a cluster must
hold the same value of a field an image marks as fixed per cluster, such as an `Endpoint`'s
`addresses`, and the flavor's descriptor may add checks of its own.

```text
$ chalkctl status --file clusters
chalkctl: clusters/db.yaml: MachinePool db: node2 is listed in MachinePool infra too (clusters/infra.yaml); a machine belongs to one pool
```

## What chalkctl refuses

Some kinds and fields of `fleet.chalkos.dev` are read by the chalkos controller alone. chalkctl
refuses them, so a document never asks for something no program does:

- the kinds `ProvisionClass`, `Provision`, `Endpoint`, `MachineConfig`, `Operation`,
  `CronOperation` and `OperationPolicy`;
- `Cluster.spec.management` and `Cluster.spec.paused`;
- an entry of `files` that names a `machineConfigRef`.

chalkctl refuses the `Fleet` kind, which is gone. Each Cluster names its images, its secrets and the
files it shares with other clusters:

```text
chalkctl: chalkos.yaml: Fleet site-a: the Fleet kind is gone; move spec.images and spec.secrets onto each Cluster and name shared files in each Cluster's spec.files
```

chalkctl refuses `Cluster.spec.dependsOn` too. It ordered runs over several clusters, and every
command now runs on one:

```text
chalkctl: chalkos.yaml: Cluster db: spec.dependsOn is gone: chalkctl runs each command on one cluster; run the clusters' commands in the order they need
```

## How a command picks its cluster

Every command runs on one cluster, which chalkctl picks in this order:

1. The cluster `-c` or `--cluster` names.
2. The cluster `$CHALKOSCLUSTER` names.
3. The cluster files' only cluster.

A flavor's operations, such as `chalkctl run acmedb backup`, pick from the clusters of their
flavor alone, so a fleet of one plain cluster and one `acmedb` cluster needs no `-c` for
them. No command walks every cluster, so cluster files of several clusters need `-c` or
`$CHALKOSCLUSTER`:

```text
$ chalkctl validate
chalkctl: usage: the documents hold the clusters db and infra; name one with --cluster or $CHALKOSCLUSTER
```

`-c` takes the cluster for one command:

```sh
chalkctl validate -c db
```

`$CHALKOSCLUSTER` takes it for every command of the shell that names none, as `$CHALKOSFILE`
does for the cluster files. A command with `-c` still runs on the cluster `-c` names:

```sh
export CHALKOSFILE=~/site/clusters
export CHALKOSCLUSTER=db
chalkctl status            # the cluster db
chalkctl status -c infra   # the cluster infra
```

`$CHALKOSCLUSTER` names a cluster of the cluster files. A command refuses a name the files don't
declare, so a variable left over from another site reaches no cluster:

```text
$ CHALKOSCLUSTER=staging chalkctl status
chalkctl: $CHALKOSCLUSTER names the cluster staging, which the cluster files do not declare; they declare db and infra
```

Without cluster files, chalkctl ignores `$CHALKOSCLUSTER`.

A node of another cluster than the chosen one is refused, naming its cluster:

```text
$ chalkctl upgrade -c db gw
chalkctl: gw is a node of cluster infra, not of db
```

The command takes the cluster's run lock, fencing token and run record, `runs/<cluster>.json`.
A site whose clusters change in an order, such as a router cluster before the database cluster
behind it, runs one command per cluster in that order:

```sh
chalkctl upgrade -c infra
chalkctl upgrade -c db
```

CI that validates cluster files of several clusters validates each cluster:

```sh
for c in infra db; do chalkctl validate -c "$c"; done
```

`status` without a node prints one table of the cluster's nodes, with the cluster and its flavor
in front, and then the cluster's unfinished run with the flags that resume it:

```text
$ chalkctl status -c db
CLUSTER  FLAVOR  NODE  IMAGE                                BOOT     CONFIG            FENCE     PROBLEMS
db       acmedb  db1   81bd81bd81bd (v1.4.0, a1b2c3d4e5f6)  healthy  cluster files'  db/43     0
run db-20261204-3 (chalkctl/alice@x1#3f9a, fence db/3): stopped at db1; resume with --resume --cluster db
```

A secrets file belongs to one cluster. A command refuses the secrets file of another cluster than
the one it runs on:

```text
$ chalkctl node revoke db3 -c db --reason "disk replaced" --secrets secrets/infra.age
chalkctl: the secrets file is cluster infra's, not db's
```

A fence names its cluster. A node that holds a fence of another cluster is refused before any
node is raised, because its address may reach a node of another cluster, or the node moved to
another cluster without a reinstall:

```text
chalkctl: db1 holds fence staging/40 of another cluster than db; a node that moves to another cluster is reinstalled first, or its fence is cleared with the console's "Clear the fence" action
```

`upgrade --pool POOL=IMAGE` gives the nodes of one pool an image of their own, as `--image` gives
one to every node it upgrades:

```sh
chalkctl upgrade -c db --pool replicas=images/db-metal-v2
```

## Rollout defaults and locked nodes

A Cluster's `rollout` sets the defaults of its runs, and a pool's `rollout` narrows its cluster's
for the pool's nodes:

| Field | What chalkctl does with it |
| --- | --- |
| `maxUnavailable` | The default of `upgrade --max-unavailable`: the smallest of the run's nodes'. |
| `trial` | The default of `config apply --try` when every node of the delivery has one: the shortest. |
| `stopOnFailure` | chalkctl stops a run at its first failure, so `false` is refused. |
| `allowDisruption` | Accepted; chalkctl does not read it yet. A pool allows disruption only where its cluster does too. |

A node with `locked: true` is left out of a run over all of its cluster's nodes, with a line on
standard error. A command that names the node includes it:

```text
$ chalkctl config apply -c db
db3 is locked by MachinePool replicas (chalkos.yaml); name it to apply its config
```

## The secrets file

`Cluster.spec.secrets.file.path` names the cluster's secrets file, relative to the Cluster's file:
an age-encrypted, SOPS-encrypted or plaintext file, as `--secrets` takes. A command that needs the
secrets file reads the one of the cluster it runs on when `--secrets` names none, and keeps its run
files in `runs/` beside it. `--secrets` wins, also with an `age://` or `sops://` URI or `-` for
standard input. The secrets file holds every key of the cluster, so a command that accepts a client
file takes the Cluster's secrets file last: after `--config`, the client file `$CHALKOSCONFIG` names
and `~/.config/chalkos/config`.

chalkctl reads files alone, so it refuses the controller's other sources:

```text
chalkctl: Cluster db: spec.secrets.secretRef names a Kubernetes Secret, which only the chalkos controller reads; give chalkctl the secrets file with --secrets
```

## The bootstrap clients

`Cluster.spec.bootstrapClients` lists the client certificates of Bootstrap CAs that an install
presents to a machine whose image carries a Bootstrap CA. Each entry names exactly one of a file,
`file.path`, relative to the Cluster's file and as
[`chalkbuild bootstrap-ca client`](cli/chalkbuild_bootstrap-ca_client.md) writes it, and a
`kubernetes.io/tls` Secret, `secretRef.name`, which the chalkos controller reads. chalkctl reads
the files, in order, then those of `--bootstrap-client`, and offers its admin certificate last.
The machine gets the first certificate its Bootstrap CA issued:

```yaml
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: db}
spec:
  bootstrapClients:
    - file: {path: bootstrap/db-installer.pem}      # chalkctl
    - secretRef: {name: db-installer}               # the chalkos controller
```

An entry with both or neither is refused:

```text
chalkctl: chalkos.yaml: Cluster "db": - at '/spec/bootstrapClients/0': maxProperties: got 2, want 1
```

## A fleet of two clusters

The cluster `db` runs the database flavor `acmedb`, and the cluster `infra` runs plain images.
Each names its own images and secrets file, and both give their nodes the files of `site/`. Each
command names its cluster with `-c`, or `$CHALKOSCLUSTER` names it:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: infra}
spec:
  images:
    plain-metal: {source: {directory: images/plain-metal}}
  files: [site/*.yaml, infra/*.yaml]
  secrets: {file: {path: secrets/infra.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: infra}
spec:
  clusterRef: {name: infra}
  imageName: plain-metal
  machines:
    gw: {address: 192.0.2.1, files: [infra/gw.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: db}
spec:
  flavor: acmedb
  images:
    db-metal: {source: {directory: images/db-metal}}
  files: [site/*.yaml, db/*.yaml]
  secrets: {file: {path: secrets/db.age}}
  rollout: {maxUnavailable: 1, trial: 10m}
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
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: replicas}
spec:
  clusterRef: {name: db}
  imageName: db-metal
  machines:
    db3: {address: 192.0.2.13, locked: true}
```

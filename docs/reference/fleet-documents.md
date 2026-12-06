---
title: "Fleet documents"
description: "How chalkctl reads the Fleet, its Clusters and their StaticMachinePools"
---

# Fleet documents

This page is for operators who write the files chalkctl reads to find their nodes. Fleet documents
name the images a fleet's nodes run, its clusters, and the pools of nodes in each cluster: where
chalkctl reaches each node, its image and its config files. [Config kinds](kinds.md#fleet-documents-and-lab-files)
lists every field of the three kinds.

## The three kinds

Fleet documents are YAML documents of the API version `fleet.chalkos.dev/v1alpha1`, of three kinds:

- `Fleet`: the images of the fleet by name, the config files every node gets, and the secrets
  file. Fleet documents hold exactly one Fleet.
- `Cluster`: the flavor every image of the cluster carries, the clusters it depends on, the config
  files its nodes get, and the defaults of its runs. A cluster's name is the name of its fence and
  its run record.
- `StaticMachinePool`: the nodes of a cluster that run one image. Each node has the address
  chalkctl reaches its chalkd at, its own config files, and whether runs over the whole cluster
  leave it out.

The smallest fleet is one cluster of one node that runs an image without a flavor, the
`chalkos.yaml` of `examples/extensions`:

```yaml title="chalkos.yaml"
--8<-- "examples/extensions/chalkos.yaml"
```

A cluster without `flavor` runs images without a flavor. Every image a cluster's pools name must
carry the cluster's flavor; chalkctl checks this where it reads an image's contract, in `validate`,
`config apply`, `upgrade` and `install`:

```text
$ chalkctl validate db1
chalkctl: Cluster db: the image node-metal of StaticMachinePool servers carries the flavor chalktest, not acmedb; every image of a cluster carries the cluster's flavor
```

## A node's documents

A node's config is the documents of its files, in this order:

1. the Fleet's `files`,
2. its Cluster's `files`,
3. its pool's `files`,
4. its own `files` in the pool's `nodes`.

Each entry is a path or a glob, relative to the file that declares it; a glob's files come in
name order, and a file named twice counts where it comes first. Two files that hold a document of
the same kind and name are refused. The node runs the image its pool's `imageName` names, from the
Fleet's `images`.

## Where chalkctl finds them

chalkctl reads the fleet documents `--fleet` names, else those `$CHALKOSFLEET` names,
else `chalkos.yaml` in the current directory. `--fleet` takes a file, whose documents are
separated by `---`, or a directory, of which chalkctl reads every `*.yaml` file and no
subdirectory. A directory suits a site of several clusters, one file per cluster:

```text
fleet/
  fleet.yaml      Fleet site-a: the images, site/*.yaml for every node, the secrets file
  infra.yaml      Cluster infra of plain images, with its StaticMachinePool
  db.yaml         Cluster db of the acmedb flavor, dependsOn infra, with its pools
site/ infra/ db/  config documents, which the files fields name
secrets.age
```

A config document in that directory is refused, because chalkctl reads it as a fleet document:
config documents belong in the files that `files` names.

## Checks when chalkctl loads them

chalkctl checks the documents as a set before a command does anything. It refuses, naming the
file of the document at fault:

| Check | Message |
| --- | --- |
| Exactly one Fleet | `chalkos.yaml holds no Fleet; fleet documents hold exactly one`, `fleet.yaml and other.yaml both hold a Fleet; fleet documents hold exactly one` |
| Cluster and pool names unique | `Cluster lab is declared twice: a.yaml and b.yaml`, `StaticMachinePool cp is declared twice: …` |
| A node in one pool | `lab.yaml: StaticMachinePool lab: node2 is listed in StaticMachinePool edge too (edge.yaml); a node belongs to one pool` |
| `clusterRef` exists | `StaticMachinePool cp: clusterRef names the cluster lab, which the fleet does not declare` |
| `dependsOn` exists and has no cycle | `Cluster lab: dependsOn names the cluster edge, which the fleet does not declare`, `Cluster a: dependsOn forms a cycle: a → b → a` |
| `imageName` in the Fleet's images | `StaticMachinePool cp: imageName names node-gpu, which the Fleet's images do not define` |
| One source per image | `the image node-metal names both directory and oci as its source; name exactly one` |
| `rollout.trial` a duration | `Cluster cluster: rollout.trial "soon" is no duration, such as 10m` |
| No config document | `site.yaml: TimeSync "default" of time.chalkos.dev/v1alpha1 is a config document; reference it from files` |

A command then checks the nodes of the cluster it operates together: every node of a cluster must
hold the same value of a field an image marks as fixed per cluster, such as an `Endpoint`'s
`addresses`, and the flavor's descriptor may add checks of its own.

```text
$ chalkctl status --fleet fleet
chalkctl: fleet/db.yaml: StaticMachinePool db: node2 is listed in StaticMachinePool infra too (fleet/infra.yaml); a node belongs to one pool
```

## What chalkctl refuses

Some kinds and fields of `fleet.chalkos.dev` are read by the chalkos controller alone. chalkctl
refuses them, so a document never asks for something no program does:

- the kinds `MachinePool`, `MachineConfig`, `Machine`, `Operation`, `CronOperation`,
  `OperationPolicy`, `StaticMachine`, `KubeVirtMachine` and `KubeVirtMachineClass`;
- `Fleet.spec.management`, `Fleet.spec.paused` and `Cluster.spec.paused`;
- `Cluster.spec.fleetRef`, as fleet documents hold one Fleet;
- an entry of `files` that names a `machineConfigRef`.

An `Inventory` of `chalkctl.chalkos.dev/v1alpha1`, the file chalkctl read before fleet documents,
is refused too; write the fleet documents anew, as no tool converts it:

```text
$ chalkctl status --fleet fleet
chalkctl: fleet/old.yaml: Inventory "lab" is no fleet document; chalkctl reads Fleet, Cluster and StaticMachinePool documents of fleet.chalkos.dev/v1alpha1
```

## How a command picks its clusters

A command that changes or reads one cluster, such as `install` or `node renew`, runs on the
cluster `--cluster` names, else on the cluster of the nodes it names, else on the fleet's only
cluster. A flavor's operations, such as `chalkctl run acmedb backup`, pick from the clusters of
their flavor alone, so a fleet of one plain cluster and one `acmedb` cluster needs no `--cluster`
for them. Nodes of two clusters in one such command are refused.

A command over clusters, such as `status`, `validate`, `config apply` and `upgrade`, runs the
cluster `--cluster` names, else the clusters of the nodes it names, else every cluster, in
`dependsOn` order: a cluster runs after those it depends on, and clusters that wait for none run
in name order. Each cluster's run takes its own run lock, fencing token and run record,
`runs/<cluster>.json`. With more than one cluster, a line names each cluster before its output,
and the first cluster that fails stops the command:

```text
$ chalkctl validate
cluster infra (plain)
gw: valid for the image plain-metal (plain-metal on metal, root hash 890562176777), config 18c13611cbbb…
cluster db (acmedb)
db1: valid for the image db-metal (db-metal on metal, root hash 34f8d3950b52), config e2699ef19bf0…
db2: valid for the image db-metal (db-metal on metal, root hash 34f8d3950b52), config 8c845e9b5dfd…
db3: valid for the image db-metal (db-metal on metal, root hash 34f8d3950b52), config aab5d1221faa…
```

`status` without a node prints one table of every cluster's nodes, with the cluster and its
flavor in front, and then each cluster's unfinished run with the flags that resume it:

```text
$ chalkctl status
CLUSTER  FLAVOR  NODE  IMAGE                                BOOT     CONFIG            FENCE     PROBLEMS
infra    -       gw    3c6e1f0a92d4 (v1.4.0, a1b2c3d4e5f6)  healthy  fleet documents'  infra/12  0
db       acmedb  db1   81bd81bd81bd (v1.4.0, a1b2c3d4e5f6)  healthy  fleet documents'  db/43     0
run db-20261204-3 (chalkctl/alice@x1#3f9a, fence db/3): stopped at db1; resume with --resume --cluster db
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
chalkctl upgrade --cluster db --pool replicas=images/db-metal-v2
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
$ chalkctl config apply --cluster db
db3 is locked in StaticMachinePool replicas; name it to apply its config
```

## The secrets file

`Fleet.spec.secrets.file.path` names the secrets file, relative to the Fleet's file: an
age-encrypted, SOPS-encrypted or plaintext file, as `--secrets` takes. A command that needs the
secrets file reads it there when `--secrets` names none, and keeps its run files in `runs/`
beside it. `--secrets` wins, also with an `age://` or `sops://` URI or `-` for standard input. The
secrets file holds every key of the cluster, so a command that accepts a client file takes the
Fleet's secrets file last: after `--config`, the client file `$CHALKOSCONFIG` names and
`~/.config/chalkos/config`.

chalkctl reads files alone, so it refuses the controller's other sources:

```text
chalkctl: Fleet site-a: spec.secrets.secretRef names a Kubernetes Secret, which only the chalkos controller reads; give chalkctl the secrets file with --secrets
```

## A fleet of two clusters

The cluster `db` runs the database flavor `acmedb` and depends on the cluster `infra` of plain
images, so a run over every cluster changes `infra` first:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Fleet
metadata: {name: site-a}
spec:
  images:
    plain-metal: {source: {directory: images/plain-metal}}
    db-metal: {source: {directory: images/db-metal}}
  files: [site/*.yaml]
  secrets: {file: {path: secrets.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: infra}
spec:
  files: [infra/*.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: StaticMachinePool
metadata: {name: infra}
spec:
  clusterRef: {name: infra}
  imageName: plain-metal
  nodes:
    gw: {address: 192.0.2.1, files: [infra/gw.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: db}
spec:
  flavor: acmedb
  dependsOn: [{name: infra}]
  files: [db/*.yaml]
  rollout: {maxUnavailable: 1, trial: 10m}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: StaticMachinePool
metadata: {name: db}
spec:
  clusterRef: {name: db}
  imageName: db-metal
  nodes:
    db1: {address: 192.0.2.11}
    db2: {address: 192.0.2.12}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: StaticMachinePool
metadata: {name: replicas}
spec:
  clusterRef: {name: db}
  imageName: db-metal
  nodes:
    db3: {address: 192.0.2.13, locked: true}
```

---
title: "Upgrade Kubernetes"
description: "Move a cluster to a new Kubernetes release: the control plane through config first, then the kubelets through new images"
---

# Upgrade Kubernetes

This page is for an operator who moves a cluster to a new Kubernetes release. The release takes two
steps. First the control plane moves through config:
[`chalkctl config apply`](../reference/cli/chalkctl_config_apply.md) delivers new image references
to the control planes one at a time, then to the other nodes. Then the kubelets move through new OS
images: [`chalkctl upgrade`](../reference/cli/chalkctl_upgrade.md) installs them, keeps etcd's
quorum and drains each node within its PodDisruptionBudgets. Both commands keep the Kubernetes
version skew policy across the nodes. At the end every node runs the new release, and its Node is
`Ready` and schedulable again.

The second step builds on [Upgrade nodes](../operate/upgrade.md), which covers the image, the
config and rollback. A run of `chalkctl upgrade` on three control planes and a worker reads:

```text
upgrading node-kvm on kvm to 23112865089f (v2): cp1, cp2, cp3, w1
cluster: health OK
plan: kubernetes/plan on cp1 (running image), descriptor sha256:7b56a9bf7a37…
cluster: settle 1m: OK
cp1: installing 23112865089f (v2)
cp1: config unchanged
cp1: installed 23112865089f (v2), staged as .staged-chalkos_2.efi
cp1: beforeReboot gate etcd-quorum on cp2: OK "without cp1 etcd has 2 healthy voters of 3"
cp1: beforeReboot action drain on cp1: OK "cordoned, evicted 2 pods, kept 6"
cp1: activated 23112865089f (v2), which boots next as chalkos_2+3.efi
cp1: rebooting into 23112865089f (v2)
cp1: ready gate node-ready on cp1: OK "its Node is Ready"
cp1: runs 23112865089f (v2), found healthy
cp1: afterReboot action uncordon on cp1: OK "uncordoned"
cluster: settle 1m: OK
cp2: installing 23112865089f (v2)
...
cp3: afterReboot action uncordon on cp1: OK "uncordoned"
cluster: settle 1m: OK
w1: installing 23112865089f (v2)
w1: config unchanged
w1: installed 23112865089f (v2), staged as .staged-chalkos_2.efi
w1: beforeReboot action drain on cp1: OK "cordoned, evicted 1 pod, kept 2"
w1: activated 23112865089f (v2), which boots next as chalkos_2+3.efi
w1: rebooting into 23112865089f (v2)
w1: ready gate node-ready on w1: OK "its Node is Ready"
w1: runs 23112865089f (v2), found healthy
w1: afterReboot action uncordon on cp1: OK "uncordoned"
cluster: settle 1m: OK
upgraded 4 nodes to 23112865089f (v2)
```

`...` stands for cp2's and cp3's lines, which repeat cp1's with another control plane answering
cp2's quorum gate.

## Before you begin

- You have run an upgrade as [Upgrade nodes](../operate/upgrade.md) describes, and hold the
  credentials it lists.
- The nodes reach the new release's images, in their registry or through a mirror, as
  [Registries and mirrors](../operate/registries.md) describes.
- The image author has built the new image, and it is signed into the directory the fleet documents
  names.
- The cluster has three control planes, for an upgrade without API downtime. A cluster with one or
  two needs `--allow-disruption`, described below.
- The cluster is healthy: every etcd voter, API server and Node answers. A run starts only on a
  healthy cluster, as [Cluster health](#cluster-health) describes.
- kubectl is on your workstation, for the checks.

## Plan the two steps of a release

The image fixes the kubelet's release. The image author sets it in the image's modules, as [Choose
the kubelet's release](../build/images-and-platforms.md#choose-the-kubelets-release) describes, and
every image with the Kubernetes flavor is built again. The control plane, kube-proxy, CoreDNS and the
pod sandbox run the images the `Cluster` document names, as [Name the images of the
components](configure.md#name-the-images-of-the-components) describes.

A kubelet must not be newer than the API server it talks to, so the control plane moves first:

1. Change the references of `images` in the `Cluster` document to the new release and deliver the
   config to every node with `chalkctl config apply`, as
   [Roll the control plane out through config](#roll-the-control-plane-out-through-config)
   describes.
2. Upgrade the nodes to the new image with `chalkctl upgrade`, as the sections from
   [Choose the order and the batch size](#choose-the-order-and-the-batch-size)
   on describe.

A patch release of the control plane is the first step alone, and a patch release of the kubelet is
the second step alone. Move one minor release at a time, as the
[Kubernetes version skew policy](https://kubernetes.io/releases/version-skew-policy/) requires.

The two steps run apart. `chalkctl upgrade` delivers each node's config with its image, so it
refuses a config whose API server differs from the one the node runs, before it sends any image:

```text
chalkctl: w1: the fleet documents' config changes the API server from 1.37.2 to 1.37.3, which an upgrade does not deliver; deliver the config with chalkctl config apply first, which orders the nodes for it, then upgrade
```

Deliver the new `Cluster` document with `chalkctl config apply` to every node first. The upgrade
that follows delivers the same config, which changes no API server.

## Roll the control plane out through config

Change the four versioned references of the `Cluster` document to the new release, and the other
references when the release names new ones. Pin each by its digest, as
[Name the images of the components](configure.md#name-the-images-of-the-components)
describes:

```yaml title="cluster/cluster.yaml"
images:
  apiServer: registry.k8s.io/kube-apiserver:v1.37.3@sha256:<digest>
  controllerManager: registry.k8s.io/kube-controller-manager:v1.37.3@sha256:<digest>
  scheduler: registry.k8s.io/kube-scheduler:v1.37.3@sha256:<digest>
  proxy: registry.k8s.io/kube-proxy:v1.37.3@sha256:<digest>
  # etcd, coredns, pause and flannel as before
```

Then deliver the config to every node of the cluster in one command:

```sh
chalkctl config apply cp1 cp2 cp3 w1 --secrets=secrets.age
```

The config changes the API server's version, so chalkctl orders the run. It checks the versions
every node runs first, as
[Check the versions every node runs](#check-the-versions-every-node-runs)
describes. Then the control planes get the config one at a time, in the order of their names,
whatever order the command names them in:

1. chalkctl checks that etcd keeps its quorum without the control plane, as before a reboot.
2. It delivers the config on trial, for `--try` or else 10 minutes. The kubelet restarts and
   replaces the static pods of the API server, the controller-manager and the scheduler.
3. It waits until the node's Node is `Ready` and its three static pods run the images the config
   names and are `Ready`. A Node that is not `Ready` only because no CNI runs yet passes, as in a
   cluster created without one.
4. It confirms the trial once the node is healthy, as any trial.

The other nodes get the config after the last control plane, without a trial unless `--try` asks
for one. No node reboots and no node drains. A run on three control planes and a worker reads:

```text
cp1: config 0 added, 0 removed, 1 changed
cp1: delivering config <version> on trial until <deadline>
restarted chalkos-kubernetes.service
restarted kubelet.service
cp1 runs config <version> on trial; it rolls back to config <previous-version> by itself unless confirmed within 10m0s
cp1: waiting for kubernetes to serve with the config
cp1: waiting for a new connection and the node's health to confirm config <version>
cp1 keeps config <version>: the trial is confirmed
cp2: config 0 added, 0 removed, 1 changed
...
cp3 keeps config <version>: the trial is confirmed
w1: config 0 added, 0 removed, 1 changed
restarted chalkos-kubernetes.service
restarted kubelet.service
w1 runs config <version>
```

`<version>` stands for each node's new config version, and `...` for cp2's and cp3's lines, which
repeat cp1's. Each control plane takes a few minutes: its kubelet pulls the new images and starts
the static pods again. The first control plane that gets the config applies the add-ons too, so
kube-proxy's DaemonSet moves to the new image while the other control planes still run the old API
server. Within a patch release the skew policy allows that. In a minor upgrade, kube-proxy runs one
minor ahead of the API servers not yet rolled until the run finishes, so run it to the end without
a pause.

A command that names one node takes the same path when the config changes its API server: the
version check over every node, etcd's quorum check, the trial and the wait. Without such a change,
`chalkctl config apply` delivers node by node, as for any other config.

### Act on a node that fails its trial

The first node that fails stops the run. A control plane whose static pods do not run the new
images by the trial's deadline is rolled back at once, and the nodes after it get nothing. chalkctl
prints which nodes run which API server:

```text
cp2 runs config <previous-version> again: config <version> was rolled back
API server 1.37.2: cp2, cp3, w1
API server 1.37.3: cp1
chalkctl: cp2: config <version> was not confirmed within its trial: its control plane: kube-apiserver is not Ready
```

Nodes that run the new version keep it, which the skew policy allows. The error names what the
node's static pods lacked. A reference the registry does not serve, or a pull the mirror refuses,
shows as a pod that is not `Ready`, as `kube-apiserver has no mirror pod yet`, or as
`its static pods are unknown` while the node's API server is down.
`chalkctl logs cp2 --unit kubelet.service` names the image the kubelet could not pull, and
`chalkctl status` prints each node's versions in its `kubernetes versions` line. Fix the reference
or the registry, then run the same command again. It skips the nodes that run the config already,
checks that each such control plane still serves with it, and continues with the first that does
not:

```text
cp1 runs config <version> already
cp1: waiting for kubernetes to serve with the config
cp2: config 0 added, 0 removed, 1 changed
...
```

### Walk the control planes by hand

`--until deliver` delivers the config on trial to the first node that does not run it yet, and
leaves the trial open. `chalkctl config confirm` confirms it once its static pods run the
new images, and the same `--until deliver` command then goes on with the next control plane:

```sh
chalkctl config apply cp1 cp2 cp3 w1 --secrets=secrets.age --until deliver
kubectl get pods -n kube-system -o wide
chalkctl config confirm cp1 --secrets=secrets.age
chalkctl config apply cp1 cp2 cp3 w1 --secrets=secrets.age --until deliver
```

While a trial is open, the run refuses to go on, and `chalkctl config rollback cp1` rolls
the open trial back. Once every control plane runs the config, the last command delivers it to the
other nodes and finishes.

## Check the versions every node runs

Each node reports, in its status, the Kubernetes version of the API server its config names and the
release of its image's kubelet. chalkctl reads them from the fleet documents' nodes with a `Node`
document and holds them to the [Kubernetes version skew
policy](https://kubernetes.io/releases/version-skew-policy/), minor versions compared:

| Rule | Checked by |
| --- | --- |
| The API servers of a cluster are at most one minor apart. | `config apply` |
| A kubelet is no newer than the API server. | the image's checker, `config apply`, `upgrade` |
| A kubelet is at most three minors older than the API server. | the image's checker, `config apply` |
| The controller-manager and the scheduler are no newer than the API server and at most one minor older. | the image's checker |
| kube-proxy is no newer than the API server and at most three minors older. | the image's checker |

The image's checker compares the config with the image's own kubelet, as
[Keep the versions within the skew policy](configure.md#keep-the-versions-within-the-skew-policy)
describes. Before a run changes anything, the descriptor's `plan` hook compares the config's API
server with the API server and kubelet of every node the run reads, and plans the stages of a
change of the API server: the control planes first, then the other nodes. A refusal names the
reason and the node:

```text
chalkctl: plan refused by kubernetes/plan on cp1 (kubernetes.chalkos.dev/MINOR_SKIPPED): images.apiServer: v1.39.0 is 2 minors newer than the API server 1.37 that cp1 runs; a cluster's API servers may be at most one minor apart, so upgrade one minor at a time; nothing was changed
```

The plan also refuses a config that names two API servers for the nodes of one run. A config older
than a minor the control planes run is a downgrade, which `--set kubernetes.allowDowngrade=true`
allows by one minor, and only while some control plane still runs the older minor: it undoes an
upgrade that has not reached every control plane. A worker gets a new API server only once every
bootstrapped control plane runs it. An upgrade whose config changes the API server of a node outside
the run of the control planes stops before anything is changed:

```text
chalkctl: stage nodes requires cluster.nodes.filter(n, n.role.coordinator && n.status.kubernetes.phase == "bootstrapped").all(n, n.status.kubernetes.versions.apiServer == stage.versions.apiServer), which does not hold: stage.versions are {"apiServer":"1.37.2"}
```

The plan compares the nodes the run reads. A node that does not answer is left out of the
comparison, so bring every node back before a change of the API server. A node whose fleet
documents entry holds no Kubernetes `Node` document does not count.

## Choose the order and the batch size

chalkctl upgrades the control planes first, one at a time, each only while etcd keeps its quorum
without it. The workers follow in batches of `--max-unavailable`, one node by default:

```mermaid
flowchart TD
    stagecp["Stage the control plane's image"] --> guard["Check etcd's quorum without the control plane"]
    guard -->|quorum kept| cp["Drain, activate and reboot the control plane"]
    cp --> healthy{"Found healthy and Ready?"}
    healthy -->|yes| uncordon["Uncordon it"]
    uncordon -->|next control plane| stagecp
    uncordon -->|last control plane| batch["Stage a batch of workers' images"]
    batch --> install["Drain, activate and reboot the batch"]
    install --> ready{"Found healthy and Ready?"}
    ready -->|yes| next["Uncordon the batch"]
    next -->|next batch| batch
    guard -->|no quorum| stop["Stop the run"]
    healthy -->|no| stop
    ready -->|no| stop
```

The diagram shows the order. Within each group the nodes go in the order of their names. A node is
drained once its image is staged, and the image is activated right after the drain, before the
node reboots. A quorum check or a drain that fails stops the run with the image staged and not
active, so the node keeps booting its current image. An activation that fails stops the run too,
and chalkctl uncordons the node, which does not reboot. After each reboot, chalkctl waits until the
node runs the new image, its boot was found healthy and its Node is `Ready`. Then it uncordons the
node. `chalkctl node reboot` runs the same quorum check, drain, reboot, wait and uncordon for one
node.

## Cluster health

A run looks at the cluster every ten seconds through a control plane: the `etcd-health` and
`api-servers` hooks. The cluster is healthy when every etcd voter answers, no learner waits, etcd
has a leader, and every API server and Node is Ready. A run starts only on a healthy cluster;
`--allow-degraded=<why>` starts it anyway and keeps the reason in the run's record. Before each
node, or each batch, the cluster must have been healthy for a minute:

```text
cluster: health OK
plan: kubernetes/plan on cp1 (running image), descriptor sha256:7b56a9bf7a37…
cluster: settle 1m: OK
cp1: installing 3fa9c1e2b7d0
```

While a node reboots, its own etcd member, API server and Node may be unhealthy for up to 15
minutes, and the run goes on. Any other degradation pauses the run before the next node. It resumes
a minute after the cluster is healthy again:

```text
cluster: health DENIED chalkos.dev/EXPECT_FAILED "facts.etcd.voters.all(v, v.healthy) && ..."
run: paused: ClusterDegraded at a safe point (after cp1); resumes 1m after the cluster is healthy
cluster: health OK
cluster: settle 1m: OK
run: resumed
```

A pause that lasts longer than `--max-pause`, 30 minutes by default, stops the run as `Paused`.
`chalkctl upgrade --resume` continues it once the cluster is healthy.

## Keep etcd's quorum while a control plane reboots

Before chalkctl reboots a control plane, the `etcd-quorum` hook on another control plane checks
that etcd keeps its quorum without it. The other voters must be healthy and enough for a quorum,
the majority of voters etcd needs to accept a write. Right after the previous control plane came
back, etcd may need a moment, so the hook answers `RETRY` and chalkctl asks again for up to a
minute. With cp3 down, an upgrade of cp1 stops there:

```text
cp1: beforeReboot gate etcd-quorum on cp2: RETRY 5s "without cp1 etcd has 1 healthy voter of 3, fewer than the 2 its quorum needs"
```

`chalkctl etcd members` shows which voter is unhealthy. Bring it back, then run the same command
again. A run whose cluster health is checked pauses before cp1 already, because cp3's etcd member
does not answer.

A cluster of one or two control planes loses etcd's quorum while any of them reboots, so etcd and
the API server are down until it is back. chalkctl refuses such a run before it starts:

```text
chalkctl: etcd loses its quorum while cp1 reboots, and the cluster's API is down meanwhile; pass --allow-disruption to go ahead
```

Pass `--allow-disruption` when that downtime is acceptable. The run then prints the reason before it
starts and at the gate, and its trail keeps it. With three or more control planes, the flag changes
nothing: chalkctl still waits for the other voters to be healthy.

`chalkctl config apply` runs the same check before each control plane gets a new API server. The
delivery restarts that control plane's API server, controller-manager and scheduler, not etcd, so
with too few other control planes the cluster's API may be unavailable meanwhile. Its refusal reads
`the API server of cp1 restarts, and with fewer than three control planes the cluster's API may be
unavailable meanwhile; pass --allow-disruption to go ahead`, and `--allow-disruption` accepts it
the same way.

A control plane that is joining holds the run too, because its etcd member is a learner. The hook
answers `RETRY` with `etcd member cp3 is a learner yet; it joins first`. Run the command again once
the node has joined.

## Drain within the PodDisruptionBudgets

The `drain` hook cordons the node and evicts its pods through the eviction API, so each pod's
PodDisruptionBudget applies. An eviction that the budget does not allow yet is tried again for up
to five minutes. The drain keeps these pods on the node:

- DaemonSet pods, which run on the node again once it is back;
- static pods, such as the control plane's own;
- finished pods;
- pods without a controller, which nothing starts elsewhere.

The drain's answer names the last kind, because those pods are gone for good if the node stays down
longer than their tolerations allow:

```text
w1: beforeReboot action drain on cp1: OK "cordoned, evicted 2 pods, kept 3; keeps pods without a controller: <pods>; nothing starts them elsewhere, and they are deleted for good if the node stays down longer than their tolerations allow"
```

`<pods>` stands for the pods' namespaces and names. A pod with an `emptyDir` volume stops the drain
unless `--set kubernetes.deleteEmptyDir=true` allows the eviction, because the eviction deletes the
volume's data:

```text
drain w1: pods <pods> have emptyDir volumes, whose data an eviction deletes; pass --set kubernetes.deleteEmptyDir=true to evict them; it stays cordoned
```

A node that was cordoned before the run, by `kubectl cordon` for example, stays cordoned after it.
The drain line then reads `was cordoned before and stays so`. chalkctl uncordons only the nodes it
cordoned itself.

## Choose the flags for Kubernetes

These flags of `chalkctl upgrade` and `chalkctl node reboot` change how they treat the cluster.
[`chalkctl upgrade`](../reference/cli/chalkctl_upgrade.md) lists the others.

| Flag | Default | Effect |
| --- | --- | --- |
| `--allow-disruption` | off | Lets a cluster of one or two control planes upgrade, although etcd and the API server are down while one of them reboots. |
| `--set kubernetes.deleteEmptyDir=true` | false | Also evicts pods with `emptyDir` volumes, whose data is lost. |
| `--allow-degraded=<why>` | none | Starts the run on a cluster whose health is not OK, keeping the reason in the run's record. |
| `--max-pause=<duration>` | 30 minutes | How long the run may pause for the cluster's health before it stops, `Paused`. |
| `--timeout=<duration>` | 30 minutes | How long each node may take to come back healthy and `Ready`. |
| `--max-unavailable=<n>` | 1 | How many workers go at once. Control planes always go one at a time. |

`chalkctl node reboot --no-hold` reboots a node without the drain and the uncordon.

Raise `--max-unavailable` only when the other nodes can run the evicted pods. Pods that find no
room stay pending, and their budgets then stop the next drain.

These flags of `chalkctl config apply` change how it rolls the control plane out:

| Flag | Default | Effect |
| --- | --- | --- |
| `--allow-disruption` | off | Lets a cluster of one or two control planes take a new API server, although the cluster's API may be unavailable while a control plane's API server restarts. |
| `--set kubernetes.allowDowngrade=true` | false | Lets the config name an API server one minor older than the newest the control planes run, while some control plane still runs that minor. |
| `--try=<duration>` | 10 minutes for control planes | How long each node's trial lasts. Its static pods must run the new images within it. |
| `--until=deliver` | `confirm` | Leaves the first node's trial open, for `chalkctl config confirm`. |

## Run the same command again to continue

A run that stopped continues where it stopped. When a budget allows no eviction within five
minutes, the drain is denied and the node stays cordoned:

```text
w1: beforeReboot action drain on cp1: DENIED kubernetes.chalkos.dev/DRAIN_FAILED "drain w1: pods default/web-64f96cd96-xzlzx still run: default/web-64f96cd96-xzlzx: Cannot evict pod as it would violate the pod's disruption budget.; it stays cordoned"
```

`kubectl get pdb -A` shows the budget that allows no disruption:

```console
$ kubectl get pdb -A
NAMESPACE   NAME   MIN AVAILABLE   MAX UNAVAILABLE   ALLOWED DISRUPTIONS   AGE
default     web    1               N/A               0                     11m
```

Here both pods of `web` ran on w1, the only worker, so no evicted pod could start elsewhere. Make
room for the pods, or change the budget, then run the same command again. It skips the nodes that
run the new image and drains w1 again:

```text
upgrading node-kvm on kvm to 23112865089f (v2): cp1, cp2, cp3, w1
cp1: runs 23112865089f (v2), found healthy
cp2: runs 23112865089f (v2), found healthy
cp3: runs 23112865089f (v2), found healthy
w1: beforeReboot action drain on cp1: OK "was cordoned before and stays so, evicted 1 pod, kept 2"
w1: installing 23112865089f (v2)
...
```

## Uncordon a node that rolled back

A node of the cluster whose new image is not found healthy boots its previous image and stays
cordoned, so you can look at it before workloads return. The run stops with
`rolled back to <old>; it stays cordoned`. [A node rolled back during the
upgrade](../operate/upgrade.md#a-node-rolled-back-during-the-upgrade) explains how to find the
cause.

The next run that installs an image on the node uncordons it once the node is healthy, with a fixed
image or with `--retry-failed`. To give the node back to the scheduler before that, uncordon it
yourself:

```sh
kubectl uncordon w1
```

## Check that it worked

`kubectl get nodes` shows each node's kubelet release in the `VERSION` column, and no node
`SchedulingDisabled`:

```console
$ kubectl get nodes
NAME   STATUS   ROLES           AGE   VERSION
cp1    Ready    control-plane   19m   v1.37.2
cp2    Ready    control-plane   19m   v1.37.2
cp3    Ready    control-plane   19m   v1.37.2
w1     Ready    <none>          19m   v1.37.2
```

`chalkctl etcd members` shows every control plane as a healthy voter again.

`chalkctl status` shows each node's versions after its Kubernetes line. On a control plane the
line ends `control-plane pods current` once its static pods run the config's images:

```text
kubernetes controlplane: bootstrapped, node ready: True, vip holder, control plane current
kubernetes versions: API server 1.37.3, kubelet 1.37.2, control-plane pods current
```

`kubectl get pods -n kube-system -o wide` lists the static pods, kube-proxy and CoreDNS, and
`kubectl describe pod -n kube-system kube-apiserver-cp1` shows the image the API server runs.

## If something goes wrong

- `without cp1 etcd has 1 healthy voter of 3, fewer than the 2 its quorum needs`: another control
  plane is down or unhealthy. chalkctl does not reboot cp1 until enough of the others are healthy.
  `chalkctl etcd members` shows which one is not.
- `etcd loses its quorum while cp1 reboots, and the cluster's API is down meanwhile; pass
  --allow-disruption to go ahead`: the cluster has one or two control planes, so etcd and the API
  server are down while one reboots. Pass `--allow-disruption` when that is acceptable.
- `run: paused: ClusterDegraded`: an etcd voter, an API server or a Node other than the one the run
  reboots is unhealthy. The `cluster: health` line before it names what failed. The run resumes a
  minute after the cluster is healthy again.
- `pods ... have emptyDir volumes, whose data an eviction deletes; pass --set
  kubernetes.deleteEmptyDir=true to evict them`: the drain refuses to delete those pods' scratch
  data. Pass the flag when the data may be lost.
- `etcd member cp3 is a learner yet; it joins first`: a control plane is still joining. Run the
  command again once it has joined.
- `drain w1: ... Cannot evict pod as it would violate the pod's disruption budget.; it stays
  cordoned`: a PodDisruptionBudget allowed no eviction within five minutes. `kubectl get pdb -A`
  shows it.
- `images.apiServer: v1.39.0 is 2 minors newer than the API server 1.37 that cp1 runs; ...`: the
  config skips a minor release. Name the next minor release first, and roll the control plane out
  once per minor.
- `images.apiServer: v1.37.5 is older than the API server 1.38 that cp1 runs, a minor downgrade,
  ...`: the config names an older minor than a control plane runs. `--set
  kubernetes.allowDowngrade=true` allows it only while another control plane still runs that minor,
  to undo an upgrade that has not reached them all.
- `images.apiServer: v1.38.0 is 4 minors newer than the kubelet 1.34 that w1 runs; ...`: a node
  runs a kubelet too old for the new API server. Upgrade that node's image first.
- `stage nodes requires ...`: the command named a worker before every control plane runs the new
  API server. Name the control planes too, or deliver to them first.
- `cp2: config <version> was not confirmed within its trial: components-current on cp2 answered
  RETRY 5s: its control plane: kube-apiserver is not Ready`: the control plane's static pods did
  not run the new images within the trial, and chalkctl rolled its config back. Check that the
  registry or the mirror serves the references, then run the same command again.
- `its facts hook facts answered RETRY ...: the node's Kubernetes status: ...`: chalkctl could not
  read a node's facts. Bring the node back, or remove it from the fleet documents.
- `images.apiServer: v1.37.1 is older than the image's kubelet 1.38; a kubelet must not be newer
  than the API server`: the image's kubelet is ahead of the control plane. Roll the control plane
  out through config first.

## What next

- [Run a highly available control plane](ha-control-plane.md) covers etcd's members and how to
  bring one back.
- [Upgrade nodes](../operate/upgrade.md) covers the image, the config and rollback.
- [Troubleshoot Kubernetes](troubleshooting.md) starts from symptoms.
- [`chalkctl config apply`](../reference/cli/chalkctl_config_apply.md) and
  [`chalkctl upgrade`](../reference/cli/chalkctl_upgrade.md) list every flag.
- [Kubernetes upgrades](../how-it-works/kubernetes/upgrades.md) explains the order and the checks.

---
title: "Labs of several clusters"
description: "Run nodes of two clusters in one chalklab lab, each cluster with its own secrets file and client file, reach each with --cluster and --config, and upgrade them with images chalklab sign signs"
---

# Labs of several clusters

This page is for an image author who tests how clusters work together, such as a flavor's cluster
behind a router cluster, on one machine. chalklab runs the nodes of every cluster the lab file
names as QEMU virtual machines on one lab network. Each cluster keeps its own secrets file, and
chalklab writes a client file per cluster. At the end both clusters run, and you reach each with
chalkctl.

In short:

```sh
chalklab create --lab two-clusters.yaml
export CHALKOSFILE=~/.local/state/chalklab/two/chalkos.yaml
chalkctl status k1 --cluster lab --config ~/.local/state/chalklab/two/chalkctl-lab.json
chalkctl status r1 --cluster net --config ~/.local/state/chalklab/two/chalkctl-net.json
chalklab destroy
```

The examples run a cluster `lab` of one node, `k1`, and a cluster `net` of one router, `r1`. Both
run kvm images; `r1` routes for `k1`.

## Before you begin

You need a lab of one cluster running, as the [quick start](../get-started/quick-start.md) runs
one, and the kvm images of both clusters built. Each VM takes 2 CPUs and up to 2 GiB of memory
unless the lab file says otherwise, so give a lab the fewest nodes its test needs.

## Write the cluster files

Both clusters go into one cluster file, or into a folder of cluster files, which the lab file
names. Each Cluster names its own secrets file in `spec.secrets.file`, relative to the cluster
file, and the file must exist: chalklab passes it to every chalkctl command on that cluster, so it
installs each node with its own cluster's secrets.

```yaml title="clusters.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec:
  flavor: acmedb
  images:
    db-kvm: {source: {directory: images/db-kvm}}
  files: [lab/*.yaml]
  secrets: {file: {path: lab.json}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: lab}
spec:
  clusterRef: {name: lab}
  imageName: db-kvm
  machines:
    k1: {address: 192.168.100.21, files: [nodes/k1.yaml]}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: net}
spec:
  flavor: router
  images:
    router-kvm: {source: {directory: images/router-kvm}}
  files: [net/*.yaml]
  secrets: {file: {path: net.json}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: net}
spec:
  clusterRef: {name: net}
  imageName: router-kvm
  machines:
    r1: {address: 192.168.100.1, files: [nodes/r1.yaml]}
```

Generate a secrets file for each cluster:

```sh
chalkctl gen secrets --cluster lab --plaintext
chalkctl gen secrets --cluster net --plaintext
```

Each image accepts the clients of its Bootstrap CA in maintenance mode. Images built without one,
as in the quick start, accept chalklab's installs of either cluster. Images built with a cluster CA
as their Bootstrap CA accept only that cluster's installs, as
[Bootstrap CA](../operate/bootstrap-ca.md) describes.

## Write the lab file

The lab file names the cluster files and the nodes the lab runs, with the MAC address each node's
`Network` document matches on the lab network:

```yaml title="two-clusters.yaml"
apiVersion: chalklab.chalkos.dev/v1alpha1
kind: Lab
metadata: {name: two}
spec:
  file: ./clusters.yaml
  nodes:
    k1: {mac: "52:54:00:00:02:21"}
    r1: {mac: "52:54:00:00:02:01", memory: 1024}
```

`metadata.name` keys the lab's state directory, `~/.local/state/chalklab/two`, so two labs on one
machine need two names. `spec.file` also takes a folder of cluster files.

## Create the lab

```console
$ chalklab create --lab two-clusters.yaml
creating the lab's Secure Boot keys in /home/alice/.local/state/chalklab/two/keys
...
k1 is installed and reboots
r1 is installed and reboots

the lab two runs k1, r1; next:
  export CHALKOSFILE=/home/alice/.local/state/chalklab/two/chalkos.yaml
  chalkctl status k1 --cluster lab --config /home/alice/.local/state/chalklab/two/chalkctl-lab.json
  chalkctl status r1 --cluster net --config /home/alice/.local/state/chalklab/two/chalkctl-net.json
  chalklab status
  chalklab destroy
The lab's cluster files name unsigned images, which its firmware refuses; upgrade with a
copy signed by the lab's db key:
  chalklab sign <image dir> --out <signed dir>
  chalkctl upgrade --image <signed dir> --cluster <cluster> --config <its client file>
```

chalklab writes an admin client file per cluster, `chalkctl-<cluster>.json`. chalkctl reads one
client file per command, so a lab of several clusters exports the cluster files alone, and each
command names its cluster and client file. A lab of one cluster exports its client file as
`$CHALKOSCONFIG` instead.

The lab's `chalkos.yaml` holds the clusters of the lab file's cluster files with the nodes the lab
runs, at their forwarded ports. Its paths are absolute, so it reads the same config files from the
lab's state directory, and it holds the MachineConfigs the clusters name, each relative source of
their Secret documents made absolute.

## Reach each cluster

Export the cluster files once, then name the cluster and its client file on each command:

```sh
export CHALKOSFILE=~/.local/state/chalklab/two/chalkos.yaml
chalkctl status r1 --cluster net --config ~/.local/state/chalklab/two/chalkctl-net.json
chalkctl config apply k1 --cluster lab --secrets lab.json
```

For a shell that works on one cluster, `$CHALKOSCLUSTER` and `$CHALKOSCONFIG` name both:

```sh
export CHALKOSCLUSTER=lab CHALKOSCONFIG=~/.local/state/chalklab/two/chalkctl-lab.json
chalkctl status k1
```

[Cluster files](../operate/cluster-files.md#keep-several-clusters-in-one-repository) describes how
a command picks its cluster.

## Reach the host from the nodes

The nodes reach the host at `10.0.2.2` on QEMU's user-mode network, which also carries chalkctl's
connections to their forwarded ports. Do not route `10.0.2.2` through another node, such as the
router: a node that routes it elsewhere answers chalkctl on the wrong link. To reach a service on
the host through the router, such as a local registry, forward a guest address of its own to it
and route that address instead:

```sh
chalklab create --lab two-clusters.yaml --guest-forward 10.0.2.100:5000=127.0.0.1:5000
```

chalklab pulls the images as `chalkbuild pull` does, with the credentials of your docker config,
and reaches a registry at a loopback or private address over plain HTTP. chalkctl and the nodes
read the image through the nodes' config, so a registry that serves plain HTTP needs a `Registry`
of its host with `insecure: true` there.
[Registries and mirrors](../operate/registries.md#allow-a-registry-that-serves-plain-http) shows
the document.

## Upgrade the lab's nodes

The lab's firmware trusts the lab's own Secure Boot keys, so a new build needs a signed copy before
an upgrade. `chalklab sign` signs it with the lab's db key, and each cluster upgrades with its own
client file:

```sh
chalklab sign images/router-kvm --out router-kvm-signed --name two
chalkctl upgrade --image router-kvm-signed --cluster net --config ~/.local/state/chalklab/two/chalkctl-net.json
```

Upgrade the cluster that routes for the others first, then the clusters behind it.

## Check that it worked

`chalklab status` lists every VM of the lab with its forwarded port and its console log. `chalkctl status` of each cluster shows its nodes healthy.

## What next

- [Upgrade a lab](upgrade-the-lab.md) rolls a new image out to a lab of one cluster.
- [Flavor repositories](write-a-flavor.md#run-end-to-end-tests-on-vms) runs a lab from a Go test,
  with `pkg/lab/labtest` and `chalkos.lib.e2eCheck`.
- [`chalklab create`](../reference/cli/chalklab_create.md) lists every flag.

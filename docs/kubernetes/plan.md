---
title: "Plan a cluster"
description: "Decide the control planes, the cluster endpoint, the address families and scheduling before installing a cluster"
---

# Plan a cluster

This page is for an operator who is about to install the nodes of a new Kubernetes cluster. It
takes the decisions that shape the `Cluster` document every node gets and the `Node` document of
each control plane. A few of them are fixed once the cluster runs, so they are made here, before
the first install. At the end you have a `Cluster` document and a list of control planes with
their addresses.

The decisions lead to documents such as these, for three control planes behind a VIP:

```yaml title="cluster/endpoints.yaml"
apiVersion: chalkos.dev/v1alpha1
kind: Endpoint
metadata: {name: api}
spec:
  addresses: [192.0.2.10]
  ports:
    - {name: apiserver, port: 6443}
    - {name: chalkd, port: 50000}
```

```yaml title="cluster/cluster.yaml"
apiVersion: kubernetes.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: default}
spec:
  # The VIP the control planes hold, so the endpoint outlives any one of them.
  endpoint: {endpointRef: {name: api, port: apiserver}}
  vip: {endpointRef: {name: api}}
  # Fixed once the cluster exists.
  ipFamilies: [ipv4]
  podCIDRs: {ipv4: 10.244.0.0/16}
  serviceCIDRs: {ipv4: 10.96.0.0/12}
  --8<-- "templates/cluster-metal/cluster/cluster.yaml:images"
```

The references of `images` must suit the kubelet release of the nodes' image, which the image
directory names in `facts/kubernetes.json`. [Configure Kubernetes](configure.md) shows near its top
how to read it, and where to find a set of references that matches.

## Before you begin

You need the workstation that [Set up your workstation](../operate/workstation.md) describes: the
repository with the fleet documents, the secrets file and the image directories. The nodes' files
are laid out as [Write a node's config](../operate/node-config.md) describes. Who may use the nodes
and the Kubernetes API is on [Manage access and certificates](../operate/access.md).

Know the machines: how many there are, which network segments they sit on and which addresses
they can keep.

## Choose one or three control planes

A control plane runs etcd, the API server, the controller-manager and the scheduler. Every
control plane is an etcd member, and etcd needs a majority of its voters to accept a write. The
number of control planes therefore decides how many machines the cluster can lose:

| Control planes | Survives the loss of | Upgrades and reboots |
| --- | --- | --- |
| 1 | none | The API server is down while the node reboots, so `chalkctl upgrade` needs `--allow-disruption`. |
| 3 | one | One at a time, with no API downtime. |
| 5 | two | One at a time. Each member adds etcd write latency. |

Use three. One control plane suits a lab, or a cluster whose API may go away while the node
reboots. An even number adds no tolerance: two control planes need both for a majority, and four
tolerate the loss of one, like three. Two are less available than one, because etcd stops when
either of two machines fails.

A node is a control plane when its `Node` document has `type: controlplane`, and a worker with
`type: worker`. The type is fixed once the node holds Kubernetes materials; a node of the other type
is a reinstall. [Run a highly available control plane](ha-control-plane.md) installs three.

## Choose the cluster endpoint

The cluster endpoint is where kubelets, kubeconfigs and joining control planes reach the API server
on port 6443. An `Endpoint` document holds its addresses and named ports, and `spec.endpoint` of
the `Cluster` document references it and the API server's port. Workers also renew their node
certificates through it: chalkd on a worker connects to the endpoint's first address on the
endpoint's `chalkd` port, 50000 when it declares none, where a control plane's chalkd answers. Whatever the addresses point at must reach both ports of a
healthy control plane. `chalkctl status --endpoints` checks every port of every address, as
[Check the endpoints](../operate/status-and-logs.md#check-the-endpoints) describes.

The URL that kubeconfigs and kubelets use names the `Endpoint`'s first address. To name the API
server by a DNS name instead, give the `Endpoint` a `host`:

```yaml title="cluster/endpoints.yaml"
apiVersion: chalkos.dev/v1alpha1
kind: Endpoint
metadata: {name: api}
spec:
  host: k8s.example.com
  addresses: [192.0.2.10]
  ports:
    - {name: apiserver, port: 6443}
    - {name: chalkd, port: 50000}
```

The kubeconfigs then name `https://k8s.example.com:6443`, and the API server's certificate holds
both `k8s.example.com` and `192.0.2.10`, so a client that connects by address also verifies it.
The kubeconfigs that name the host need it resolved: chalkctl's admin kubeconfig, and every node's
kubelet and kube-proxy, so with a `host` every node must resolve it. chalkd never resolves the
host. It dials the addresses for the VIP, for the join's check of a running cluster and its etcd
members, and for certificate renewal, and `chalkctl status --endpoints` dials them too. A `host`
that is an address is refused; list it in `addresses`.

The diagram shows the two ways to keep the endpoint reachable when a control plane fails.

```mermaid
flowchart LR
    clients["kubectl, kubelets, workers' chalkd"]
    clients -->|"6443 and 50000"| vip(["VIP"])
    vip --- holder["the control plane holding the VIP"]
    clients -->|"6443 and 50000"| lb["your load balancer"]
    lb --> cp1["cp1"]
    lb --> cp2["cp2"]
    lb --> cp3["cp3"]
```

Choose one:

- A VIP, whose addresses `spec.vip.endpointRef` takes from an `Endpoint`, usually the one
  `spec.endpoint` references. chalkd holds it on one healthy control plane at a time. By
  default the holder announces it with gratuitous ARP and unsolicited neighbour advertisements, so
  the control planes must share one layer-2 segment, as in the `cluster-metal` template. Use it
  for machines in one rack or VLAN. With `spec.vip.mode: routed`, a routing daemon on each control
  plane announces the VIP instead, such as the Kubernetes flavor's [BGP speaker](bgp.md), and the
  control planes may sit on different links. The endpoint's first address must be one of the VIPs;
  `chalkctl validate` refuses another with `vip: the endpoint 192.0.2.11 is none of the virtual
  addresses`.
- A load balancer you run, for control planes in different segments. It forwards TCP ports 6443
  and 50000 to the control planes and passes TLS through, because clients authenticate with
  certificates. A balancer that forwards only 6443 leaves workers unable to renew their node
  certificates. Set no `spec.vip`, and give the `Endpoint` the balancer's address, with its name as
  `host` if clients use one.

When the holder crashes or loses its network, another control plane takes the VIP once the
holder's etcd lease of 10 seconds expires.
[Kubernetes networking](../how-it-works/kubernetes/networking.md#one-healthy-control-plane-holds-the-vip)
describes the election.

A single control plane can take the endpoint of its own address. Every kubeconfig names the
endpoint, so moving to a VIP later means issuing every kubeconfig again. A VIP from the start, even
on one control plane, keeps the endpoint when control planes join.

## Keep the control planes' addresses

Give every control plane a static address in a `Network` document of its own file, and the same
address as its `address` in the fleet documents. A control plane's addresses are pinned on STATE
when it becomes an etcd member, and every later boot waits for exactly those addresses before it
starts etcd. Changing a control plane's address means taking it out of etcd and reinstalling it. The
`cluster-metal` template's control planes hold their addresses on their Ethernet port, in a
`Network` document that matches the port by its MAC address.

Workers may take their address from DHCP. `spec.nodeIP.validSubnets` of the `Cluster` document then
picks it from the subnets you list. The fleet documents name such a worker by an address or name
that stays.

## Choose the IP families and ranges

`spec.ipFamilies` lists the cluster's address families, the primary one first: `[ipv4]` by
default, as in the `cluster-metal` template, `[ipv6]` for IPv6 alone, or `[ipv4, ipv6]` for dual
stack. Each family has a pod range, `podCIDRs`, and a service range, `serviceCIDRs`. The families,
the ranges and the cluster DNS addresses of `dnsIPs` are fixed once the cluster exists, because
the certificates, etcd and the ranges the control plane allocated were made for them. A node that
holds Kubernetes materials refuses a config that changes them, with a message such as:

```text
the config changes the cluster's podCIDRs from ipv4 10.244.0.0/16 to ipv4 10.245.0.0/16; they are fixed once the node holds Kubernetes materials, so keep them, or reinstall the node into a new cluster
```

A different choice later means a new cluster. Pick ranges that overlap none of your networks,
including the networks pods must reach. A dual-stack cluster names both families and a range of
each:

```yaml
apiVersion: kubernetes.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: default}
spec:
  endpoint: {endpointRef: {name: api, port: apiserver}}
  vip: {endpointRef: {name: api}}
  ipFamilies: [ipv4, ipv6]
  podCIDRs:
    ipv4: 10.244.0.0/16
    ipv6: fd00:10:244::/56
  serviceCIDRs:
    ipv4: 10.96.0.0/12
    ipv6: fd00:10:96::/112
  --8<-- "templates/cluster-metal/cluster/cluster.yaml:images"
```

[Kubernetes networking](../how-it-works/kubernetes/networking.md#each-node-picks-one-address-per-family-before-the-kubelet-starts)
explains how nodes pick an address of each family.

## Decide where workloads run

Each control plane registers with a `NoSchedule` taint, so only pods that tolerate it run there. A
cluster of one to three machines without workers leaves the taint off. Decide before the control
planes register, because the setting reaches only control planes that register later.
[Run workloads on control planes](configure.md#run-workloads-on-control-planes) shows the setting.

## Check that it worked

Put the `Cluster` document into the files every node gets. Give each control plane a `Node`
document with `type: controlplane`, and each worker one with `type: worker`; `type` has no
default. Then check every node's config against its image. `chalkctl validate` reaches no node and
needs no secrets file:

```console
$ chalkctl validate
cp1: valid for the image node-metal (node-metal on metal, root hash 3b80d0bf1243), config 451b547e8373fe70683c9dbf95f7cc08916ae0e920702da6c1a2c3e85c6f4080
cp2: valid for the image node-metal (node-metal on metal, root hash 3b80d0bf1243), config 10c35f7fe988679c3a54691ddf95e78267269d22297fb360ceae5527f5965d50
cp3: valid for the image node-metal (node-metal on metal, root hash 3b80d0bf1243), config 55ed0b193224383f68d0bb4014e45885697279cd67dfa6fc9232627757cfbd44
```

The output is the `cluster-metal` template's. Each node of your fleet documents gets a line. A
refused config names the node and the field, as in the VIP message above.

## What next

- [Install a node](../operate/install.md) on each machine.
- [Bootstrap and get a kubeconfig](bootstrap.md) once the nodes are installed.
- [Configure Kubernetes](configure.md) for labels, taints, extra flags and add-ons.
- [Run a highly available control plane](ha-control-plane.md) for three control planes behind a
  VIP.
- [Add and remove nodes](../operate/add-remove-nodes.md) to add workers to a running cluster.

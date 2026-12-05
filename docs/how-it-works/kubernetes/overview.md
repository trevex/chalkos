---
title: "How Kubernetes runs on a node"
description: "What a Kubernetes node adds to the node OS: its components by node type, its materials and its config"
---

# How Kubernetes runs on a node

chalkos runs upstream Kubernetes in the layout kubeadm uses, without kubeadm, on images with the
Kubernetes flavor. The flavor is a predefined set of NixOS modules that chalkos ships,
`chalkos.nixosModules.kubernetes`, which an image lists in its modules like any other module. The
`Node` document of a node gives its type, and the type decides which components run. The diagram
shows the components of each type of node.

```mermaid
flowchart TB
    subgraph cp["Control plane"]
        cpchalkd["chalkd"]
        cpkubelet["containerd and the kubelet"]
        pods["Static pods: etcd, API server, controller-manager, scheduler"]
        cpchalkd -->|renders| pods
        cpkubelet -->|runs| pods
    end
    subgraph worker["Worker"]
        wkubelet["containerd and the kubelet"]
    end
    subgraph plain["Node of an image without the Kubernetes flavor"]
        pchalkd["chalkd, no Kubernetes"]
    end
    wkubelet -->|registers at the cluster endpoint| pods
    addons["Cluster objects: kube-proxy, flannel, CoreDNS"]
    cpchalkd -->|applies through the API server| addons
```

containerd and the kubelet are systemd units of the image. etcd, the API server, the
controller-manager and the scheduler run as static pods from the images the config names. chalkd
renders them on every control plane. Certificates come from the cluster's secrets file instead of
`kubeadm init`. Control planes join etcd on their own, and chalkd applies the cluster's add-ons at
every boot. The image fixes the kubelet's release. Every other image and every setting of the
cluster and of each node is in a config document. [The control plane](control-plane.md) explains
the static pods, the bootstrap, the joins and the add-ons.

## The image fixes the kubelet, the config names the other images

Each image fixes the parts of Kubernetes that run on the host: containerd, the CNI plugins and
the kubelet of the release
[`chalkos.kubernetes.version`](../../reference/image-options.md#chalkoskubernetesversion) selects,
the newest one chalkos pins by default. The `images` block of the
[`Cluster`](../../reference/kinds.md#cluster) document names every other image: the API server,
the controller-manager, the scheduler, kube-proxy, etcd, CoreDNS, the pod sandbox and, on an image
with flannel, flannel. containerd pulls them through the `Registry` and `Mirror` documents, which
[Registries and mirrors](../../operate/registries.md) describes.

The tags of the API server, the controller-manager, the scheduler and kube-proxy name their
Kubernetes version. The image's checker holds these versions to Kubernetes's version skew policy
against the image's kubelet, so a config whose control plane is older than the kubelet is refused.
[Configure Kubernetes](../../kubernetes/configure.md#name-the-images-of-the-components)
lists the rules. An upgrade of the kubelet is an image upgrade, which
[Kubernetes upgrades](upgrades.md) describes.

## The type of a node decides what runs

`spec.type` of the node's [`Node`](../../reference/kinds.md#node) document decides what the node is
in Kubernetes, so control planes and workers boot the same image. A `controlplane` runs
containerd, the kubelet, and etcd and the control plane as static pods. A `worker` runs containerd
and the kubelet. Images whose modules do not list the
[Kubernetes flavor](../../reference/mkimages.md#flavors), `chalkos.nixosModules.kubernetes`, lack it.
They run no Kubernetes and have no `Node` kind, so their nodes have no type. Their chalkd answers
the methods of KubernetesService, the Kubernetes flavor's API, such as Bootstrap, with
`UNIMPLEMENTED`. [Components by node type](../../reference/kubernetes.md#components-by-node-type)
lists them in one table.

A node keeps its type once it holds its Kubernetes materials. chalkd refuses config that changes
the type, because the materials a node holds depend on its type.

## The Kubernetes materials hold the secrets of a node

The Kubernetes materials are the Kubernetes CAs, keys and certificates a node receives from the
cluster's secrets file at install, which chalkd keeps on STATE below `/state/materials`. A control
plane holds the cluster, front-proxy, etcd and kubelet serving CAs with their keys, the
service-account key, the encryption key and the node CA. A worker holds the certificates of the
cluster CA and the kubelet serving CA, and a kubelet client certificate issued for it. A node
without materials, which is not installed yet, runs no kubelet. `chalkctl config apply` delivers
materials to an installed node that lacks them, and `--materials` delivers them again.
[Kubernetes certificates](certificates.md) describes what each node holds and what a control plane
issues from it.

## Four kinds of document describe the cluster

The image fixes what it ships: the kubelet's release and the pod network. It records them in
`/etc/chalkos/kubernetes/image.json`. Everything else is config, in documents of the kinds of the
group `kubernetes.chalkos.dev`:

- One [`Cluster`](../../reference/kinds.md#cluster) document, which is required. It holds the URL
  of the cluster's API server, the address families and ranges, the DNS domain and address, how
  nodes pick their addresses, the VIP, scheduling on control planes, the images of the cluster's
  components and extra flags of the control plane's components.
- One [`Node`](../../reference/kinds.md#node) document, which is required. It holds the node's
  type and its own labels, taints, addresses, extra flags of its kubelet and the interface it holds
  the VIP on.
- At most one [`Flannel`](../../reference/kinds.md#flannel) document, on images with flannel. It
  holds the MTU flannel assumes and the ranges its VXLAN must come from.
- Any number of [`Addon`](../../reference/kinds.md#addon) documents, which hold Kubernetes objects
  the control planes apply.

Two more kinds of the group configure the node's BGP speaker on images that carry it: one
[`BGPSpeaker`](../../reference/kinds.md#bgpspeaker) and any number of
[`BGPPeer`](../../reference/kinds.md#bgppeer-kubernetes) documents. They describe the node's
routing, and a node without them runs no BGP.

The cluster's documents go into the files the fleet documents give every node, so all nodes hold the
same ones. A node's `Node` goes into its own file, as
[Config and fleet documents](../node/config.md#fleet-documents-give-each-node-a-set-of-files)
describes.

On an image with Kubernetes, the node's config must hold one `Cluster` and one `Node` document.
[`chalkctl validate`](../../reference/cli/chalkctl_validate.md) and chalkd refuse a set without
one, with one of these messages:

```text
no Cluster: the config of a node whose image runs Kubernetes holds one Cluster document
no Node: the config of a node whose image runs Kubernetes holds one Node document
```

The `Cluster` document references the cluster endpoint, an `Endpoint` document with the API
server's address and ports, which every node holds alike, and names the images of the cluster's
components. Every other field has a default. A cluster on IPv4 with the default ranges needs no
more than the lab template's documents:

```yaml
--8<-- "templates/lab/cluster/endpoints.yaml"
---
--8<-- "templates/lab/cluster/cluster.yaml"
```

chalkctl delivers the documents at install and with
[`chalkctl config apply`](../../reference/cli/chalkctl_config_apply.md). At boot and on every
apply, chalkd builds the node's cluster from its `Node`, `Cluster` and `Flannel` documents and
`image.json`. It writes the result to `/run/chalkos/kubernetes/cluster.json`. The file carries the
release of the image's kubelet as `version` and the Kubernetes version of `images.apiServer`'s tag
as `apiServerVersion`, such as `1.37.2` for both; the image's rules read them as
`facts.cluster.version` and `facts.cluster.apiServerVersion`.

## Every node holds the same cluster documents

Every node of fleet documents whose set holds a `Cluster` document must hold the same `Cluster`
spec, the same `Flannel` spec, or no `Flannel` document on any of them, and likewise the same
`ClusterRegistry` spec or none, because each node builds the cluster from its own documents. The
specs compare as written, whatever the documents are called: a field left to its default differs
from one set to the default value. Only the order of the `Flannel` document's `vxlanSourceSubnets`
makes no difference. `chalkctl validate` and every chalkctl command that reads the fleet documents
refuse fleet documents whose nodes differ. The error names the first field that differs, in the
order of the fields' names, and the nodes of each of its values:

```text
chalkos.yaml: the nodes hold different Flannel specs: spec.mtu is 1480 on node1 and node2, 1450 on node3; every node of the cluster holds the same Cluster, Flannel and ClusterRegistry specs
```

A node without the `Flannel` document is named as holding none, as in `none on node3`. A node whose
files chalkctl cannot read, such as one whose files hold a document twice, is left out of the
comparison, and every command that reads its config refuses it. `chalkctl kubeconfig` points
clients at the endpoint of the nodes' `Cluster` documents, so it refuses fleet documents without
nodes.

So the cluster's documents belong in the files every node gets. What differs from node to
node goes into each node's `Node` document instead, which chalkctl does not compare:

- `type`, `controlplane` or `worker`;
- `labels` and `taints`;
- `nodeIP.addresses` and `nodeIP.validSubnets`, the node's own addresses or the subnets it picks
  them from;
- `kubeletExtraArgs`, the extra flags of the node's kubelet;
- `vip.interface`, the interface a control plane adds the VIP to, which a worker leaves null.

## The ranges of a cluster are fixed once it exists

A changed cluster restarts `chalkos-kubernetes` and the kubelet, as their
[effect](../../reference/builtins.md#effect-kubernetes) says. chalkd on a control plane then
starts its Kubernetes work again, so the static pods and add-ons follow the new settings.

Some settings are fixed once the cluster exists: `ipFamilies`, the pod ranges of `podCIDRs`, the
service ranges of `serviceCIDRs` and the addresses of `dnsIPs`. The certificates, etcd and the
ranges the control plane allocated were made for them. On a node that holds Kubernetes
materials, `chalkctl config apply` is refused when it changes them:

```text
the config changes the cluster's podCIDRs from ipv4 10.244.0.0/16 to ipv4 10.245.0.0/16; they are fixed once the node holds Kubernetes materials, so keep them, or reinstall the node into a new cluster
```

The [change rules](../../build/guard-changes.md) of the `Cluster` kind decide this.

## chalkos-kubernetes prepares a node before its kubelet starts

containerd and the kubelet run as systemd units from the image. Before the kubelet starts,
`chalkos-kubernetes.service` prepares the node. It picks the node's addresses, as
[Kubernetes networking](networking.md) describes, and issues a control plane's certificates. It
writes the kubelet's kubeconfig and per-node flags below `/run/chalkos/kubernetes`.

chalkd renders the kubelet's configuration from the node's cluster into
`/run/chalkos/kubernetes/kubelet/config.json`. The configuration is the same on every node of the
cluster:

- webhook authentication and authorisation;
- no anonymous access and no read-only port;
- the systemd cgroup driver;
- the cluster's DNS address and domain;
- `rotateCertificates` and `serverTLSBootstrap`.

The kubelet gets what differs per node as flags in `$KUBELET_ARGS`. These are the node name, which
is the node's [name in the fleet documents](../node/config.md#a-nodes-name-is-its-key-in-its-pool),
and the addresses, labels, taints and extra flags of its `Node` document. This worker carries fast
storage and keeps other workloads off:

```yaml
apiVersion: kubernetes.chalkos.dev/v1alpha1
kind: Node
metadata: {name: default}
spec:
  type: worker
  labels: {node.kubernetes.io/storage: ssd}
  taints: [{key: dedicated, value: storage, effect: NoSchedule}]
```

A control plane is tainted `node-role.kubernetes.io/control-plane:NoSchedule` unless the `Cluster`
document sets `allowSchedulingOnControlPlanes: true`. The kubelet applies the labels and taints,
this taint among them, only when it registers the node. So `labels`, `taints` and
`allowSchedulingOnControlPlanes` are fixed once the node holds Kubernetes materials, and kubectl
changes them on the Kubernetes node. The kubelet may not set `node-role.kubernetes.io/` labels on
its own node, so chalkd on each control plane labels its Node
`node-role.kubernetes.io/control-plane` through the API server once the kubelet registered it. It
checks the label about every 10 seconds and sets it again when it is gone.
`kubeletExtraArgs` of a node's `Node` document adds flags to
its kubelet. [Protected kubelet flags](../../reference/kubernetes.md#protected-kubelet-flags) lists
the flags chalkos refuses there.

## containerd pulls through the mirrors of the node

containerd pulls through the endpoints of the `Mirror` documents. It tries them in order before
the registry itself. Each document names one registry, as image references name it, in
`spec.registry`:

```yaml
apiVersion: oci.chalkos.dev/v1alpha1
kind: Mirror
metadata: {name: docker.io}
spec:
  registry: docker.io
  endpoints: [https://mirror.example.com]
```

`chalkos-registry-mirrors.service` writes containerd's
`/run/containerd/certs.d/<registry>/hosts.toml` from the `Mirror` and
[`Registry`](../../reference/kinds.md#registry) documents. It runs before containerd starts and
whenever the documents change. containerd reads those files on every pull. Each file lists the
endpoints as the `Mirror` names them, then the registry itself. A host that a `ClusterRegistry`
mirrors gets the cluster registry's endpoints before them, as
[the next section](#the-cluster-registry-serves-images-from-the-control-planes) describes.

A registry whose `Registry` sets `insecure` is reached over HTTP. It gets a file even without a
`Mirror`. An `http://` endpoint needs a `Registry` of its host with `insecure: true`, because
nothing authenticates what a plain HTTP endpoint serves.

containerd's config is built with the image and is read-only. Besides `runc`, it holds the runtime
handlers of
[`chalkos.kubernetes.containerd.runtimes`](../../reference/image-options.md#chalkoskubernetescontainerdruntimes),
which a `RuntimeClass` names in its `handler`. containerd reads CDI specifications from the
image's `/etc/cdi` and from `/var/run/cdi`, where units write them at boot.

`/lib/modules` leads to the image's module tree, whose files are its own, so a DaemonSet that
mounts it by `hostPath` reads the modules without the store. Programs in
[`chalkos.kubernetes.hostTools`](../../reference/image-options.md#chalkoskuberneteshosttools)
are linked into `/usr/bin` and `/usr/sbin`, for operators that run them in the host's mount
namespace through `nsenter`.

## The cluster registry serves images from the control planes

A [`ClusterRegistry`](../../reference/kinds.md#clusterregistry) document runs a registry on the
control planes, for clusters that cannot reach the registries their images come from. A node
whose static address is 192.0.2.12, with a `ClusterRegistry` of the endpoints `fd00::11` and
`192.0.2.12` that mirrors `docker.io`, and a `Mirror` of `docker.io` at `https://mirror.example`,
gets this `docker.io/hosts.toml`:

```toml
server = "https://registry-1.docker.io"

[host."https://192.0.2.12:5000/v2/docker.io"]
  capabilities = ["pull", "resolve"]
  override_path = true
  ca = "/state/chalkd/ca.crt"

[host."https://[fd00::11]:5000/v2/docker.io"]
  capabilities = ["pull", "resolve"]
  override_path = true
  ca = "/state/chalkd/ca.crt"

[host."https://mirror.example"]
  capabilities = ["pull", "resolve"]
```

The node serves `192.0.2.12`, so that endpoint comes first, then the others in the order of
`endpoints`, then the `Mirror`'s, then the host. containerd verifies the cluster registry by the OS
CAs in STATE's `chalkd/ca.crt`. A node serves the cluster registry when one of its static
addresses is an endpoint, and the image's rule on `endpoints` refuses a control plane that does
not.

chalkos-registry is the registry: distribution's registry handlers with its filesystem storage,
in a binary of chalkos's own. It runs as `chalkos-registry.service` under its own user, ID 333,
without capabilities, and keeps the images in `/var/lib/chalkos-registry`. The output
`cluster-registry` renders its port and firewall table on serving nodes alone, and the unit does
not start without them. The unit is ready once the registry listens, and the `kubernetes` effect
runs after the registry's effects, so a kubelet restarted by the same delivery finds its node's
registry answering. At boot the registry starts before the kubelet. The unit requires the mount
of its directory, and its effect also restarts it when a `Volume` mounted at or above
`/var/lib/chalkos-registry` changes, since systemd gives a new file system to the registry's user
only as the unit starts.

The registry holds each image below its host's name: `docker.io/library/nginx` lives at
`<endpoint>:5000/docker.io/library/nginx`. containerd's `override_path` makes the endpoint's path,
`/v2/docker.io`, the root of the registry API it asks, so one registry serves every mirrored
host.
[Kubernetes certificates](certificates.md#the-cluster-registry-serves-the-node-certificate)
describes who may read and write. Nothing copies images between the endpoints:
`chalkctl registry push` and `chalkctl registry delete` act on each endpoint in turn.

Nothing deletes images on its own. A tag deleted leaves its manifest. A manifest deleted leaves
its layers until an admin asks for garbage collection, which runs distribution's mark and sweep
and keeps untagged manifests. While it runs, the registry serves reads and refuses writes with
503, so no upload lands in the middle of a sweep. A push whose layers went up before the
collection and whose manifest comes after it fails, and is pushed again. A second collection
asked for while one runs gets 409. A collection runs to its end even when its client goes away.

## Pods pull private images with node credentials

A [`Registry`](../../reference/kinds.md#registry) with `username` and `password` gives every pod on
the node the images of its host, without `imagePullSecrets`:

```yaml
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: ghcr}
spec:
  host: ghcr.io
  username: robot
  password: {secretRef: {name: registry, key: token}}
```

The kubelet runs chalkd as its image credential provider. It asks chalkd for the credentials of an
image's host, and hands them to containerd as it hands over those of a pull secret.

The kubelet matches the `host`, in lower case and port included, against the image's host as the
pod spec writes it. It names Docker Hub `docker.io`. The comparison is case-sensitive, so
`GHCR.io/org/app` gets no credentials. An IPv6 host needs its port, `443` included, in both the
`Registry` and the image. The kubelet reads a bracketed address without a port as a glob character
class, so chalkd refuses such a `Registry` with credentials.

`chalkos-registry-credentials.service` writes the provider's configuration and the credentials to
`/run/chalkos/kubernetes/credential-provider/`. Only root reads its `credentials.json`. A node
without a `Registry` that has credentials runs the kubelet without a credential provider. When the
unit fails, the kubelet still starts and pulls without the node's credentials.

The kubelet reads the provider's configuration when it starts, and keeps each answer for 5
minutes. So a change of a `Registry`, or of a password it references, restarts both
`chalkos-registry-credentials.service` and `kubelet.service`. The restart empties that cache, and
running pods keep running.

### A mirror receives the credentials of its registry

containerd sends the credentials the kubelet gives it for the image's registry to every endpoint of
a `Mirror` that asks for credentials, and to the token service such an endpoint names. This holds
for credentials from the node's `Registry` and from an `imagePullSecret` alike. The kubelet passes
them without the host they belong to, so containerd 2.4 cannot tell a mirror from the registry. In
other words, a mirror of an authenticated registry receives that registry's credentials. An
`http://` endpoint, allowed by an `insecure` `Registry` of its host, receives them over plain HTTP.
The credentials of an endpoint's own `Registry` do not reach containerd.

chalkd pulls OS images through the same `Mirror` documents. It authenticates each endpoint with the
`Registry` of the endpoint's host instead, and sends each host only its own credentials, as
[Pull through a mirror](../../operate/registries.md#pull-through-a-mirror) describes. The
[`e2e-kubernetes`](../../contribute/testing.md#end-to-end-tests) check pins this behaviour. Its
worker pulls a private image through a mirror endpoint that accepts only the credentials of the
image's registry.

## Limits

- A node keeps its type, labels and taints once it holds Kubernetes materials. A new type needs a
  reinstall, and kubectl changes labels and taints.
- Node credentials hold for every pod on the node, in every namespace. Any pod scheduled there can
  pull every image those credentials read. Images that only some workloads may read need an
  `imagePullSecret` in their namespace.
- A mirror of an authenticated registry receives that registry's credentials on container pulls,
  so it needs the trust the registry has.
- Image hosts in a pod spec match a `Registry` only in lower case.
- The endpoints of the cluster registry do not copy images to each other. An endpoint that missed
  a push lacks the image until it is pushed again.
- containerd mirrors whole hosts, so the cluster registry cannot mirror some repositories of a host
  alone.
- An endpoint of the cluster registry is a node's static address, which its node certificate
  names, so a VIP cannot be one.
- The cluster registry's port is open to every source. A client without a certificate of the OS CA
  completes the TLS handshake, and the registry answers its requests with 401.
- The node's noexec mounts bind the node's processes, not pods: runc mounts a pod's `hostPath`
  volumes with flags of its own. A program a pod leaves below `/var`, outside the exec paths, does
  not run on the node, as [Mount options](../../reference/image-layout.md#mount-options)
  describes. Restricting what pods mount is the job of Pod Security admission.
- Flexvolume drivers are not supported. The kubelet runs them from
  `/usr/libexec/kubernetes/kubelet-plugins/volume/exec`, which is on the noexec root. CSI drivers
  run in pods and are not affected.

## Related pages

- [The control plane](control-plane.md): the static pods, the bootstrap, the joins and the add-ons.
- [Run an air-gapped cluster with the cluster registry](../../kubernetes/cluster-registry.md).
- [Kubernetes networking](networking.md), [Kubernetes certificates](certificates.md) and
  [Kubernetes upgrades](upgrades.md).
- [Config and fleet documents](../node/config.md): how the Kubernetes documents reach the nodes.
- [Configure Kubernetes](../../kubernetes/configure.md) and
  [Registries and mirrors](../../operate/registries.md) for the tasks.
- [Config kinds](../../reference/kinds.md#cluster) for every field of `Cluster`, `Node`, `Flannel`
  and `Addon`, and [Kubernetes](../../reference/kubernetes.md) for the components, flags, add-ons
  and status states.

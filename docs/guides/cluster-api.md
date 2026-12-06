---
title: "Run clusters with Cluster API"
description: "Create, scale, upgrade and rotate chalkos Kubernetes clusters from Cluster API, with KubeVirt VMs on a kind cluster"
---

# Run clusters with Cluster API

This tutorial runs a chalkos Kubernetes cluster from [Cluster API](https://cluster-api.sigs.k8s.io/).
A kind cluster on your Linux host is the management cluster. It runs Cluster API, the KubeVirt
infrastructure provider (CAPK), KubeVirt, CDI and the two chalkos providers. The workload cluster
`lab` has one control plane and one worker, each a KubeVirt VM that boots a released chalkos
image. You build nothing. At the end you reach the workload cluster's API server from the host,
and you know how to scale, upgrade, remediate, rotate and delete it. The setup is the lab of the
[chalkos Cluster API providers](https://github.com/trevex/cluster-api-provider-chalkos), written
out as commands. Plan about twenty minutes; most of it is downloads and the VMs' first boot.

## How the providers work

The chalkos providers are a bootstrap provider and a control-plane provider. They ship together
and work only together:

| Kind | Provider | What it holds |
| --- | --- | --- |
| `ChalkosControlPlane` | control plane | The control plane's replicas, Kubernetes version, chalkos image, infrastructure template and the cluster-wide chalkos config documents in `files`. |
| `ChalkosConfig` | bootstrap | One Machine's image and the documents of its pool. |
| `ChalkosConfigTemplate` | bootstrap | The ChalkosConfig that a MachineDeployment clones for each Machine. |

The control-plane provider creates the control-plane Machines one at a time, bootstraps the
cluster on the first and joins the others to etcd. The bootstrap provider installs every Machine's
node, workers included.

### The install goes over chalkd

The providers never pass a node's configuration through the infrastructure provider. A Machine's
bootstrap data Secret holds a fixed marker, which CAPK hands to the VM as user data. chalkos
reads no user data and no config drive. The VM boots the chalkos image into maintenance mode, and
the bootstrap provider connects to chalkd at the Machine's `InternalIP`. It installs the node in
place: the documents, the node's certificates and the keys reach the machine in that one call,
over TLS. The infrastructure provider must therefore report an `InternalIP` that the providers can
reach.

### The cluster's secrets and its kubeconfig

The control-plane provider generates the cluster's secrets once the Cluster has a control-plane
endpoint. They live in plaintext in the Secret `lab-chalkos-secrets`, under the key
`secrets.json`: every CA and private key of the cluster, the OS CA and the node CA among them.
Anyone who can read that Secret controls the cluster, so restrict read access to Secrets in the
Cluster's namespace, and encrypt Secrets at rest in the management cluster.

The provider keeps an admin kubeconfig in the Secret `lab-kubeconfig`, as Cluster API expects.
Its client certificate is valid for a day by default and is issued again after two thirds of that
time.

### How the providers trust a node

A machine in maintenance mode presents a self-signed certificate. When the image carries no OS CA,
as the released images do, the bootstrap provider trusts that certificate on first use. It reads
the fingerprint over an unverified connection, then connects again pinned to it, so the install
goes to that certificate alone. It records each fingerprint with the time it saw it in the
ChalkosConfig's `status.maintenanceFingerprints`, so you can compare them later with fingerprints
taken from the machines' consoles. After the install the node presents a certificate of the
cluster's node CA, and the providers verify it.

--8<-- "docs/includes/no-os-ca.md"

An image built with the cluster's OS CA accepts only the cluster's clients, also in maintenance
mode. For such images, create the Secret `lab-chalkos-secrets` yourself before the Cluster, from
the output of `chalkctl gen secrets --plaintext`, and build the images with the `secrets.pub.json`
written beside it. The provider README's
[security model](https://github.com/trevex/cluster-api-provider-chalkos#security-model) lists the
Secret's type and labels.

### The control-plane endpoint

!!! note
    The providers still write `spec.endpoint` of the chalkos `Cluster` document as a URL, and
    `spec.vip.addresses`. This release replaced both with references to an `Endpoint` document, so
    the providers need updating before they work with it. The rest of this section describes them
    as they are.

The cluster endpoint, `spec.endpoint` of the chalkos `Cluster` document, comes from the Cluster
API Cluster's `spec.controlPlaneEndpoint`. The providers fill it in and refuse documents that set
it. On KubeVirt, CAPK creates the Service `lab-lb` in front of the control planes' VMs and makes
its ClusterIP the control-plane endpoint. The providers and the VMs reach that address inside the
kind cluster; the host does not, so
[Reach the API server from the host](#reach-the-api-server-from-the-host) adds a NodePort.

The endpoint needs to forward only the API server's port, 6443, which is all that CAPK's `lab-lb`
forwards. On its own, chalkd on a worker renews its node certificate through the endpoint's
`chalkd` port at its first address, as [Plan a cluster](../kubernetes/plan.md) explains. Under the providers, the
control plane renews the workers' node certificates instead: it holds the node CA, reaches each
worker's chalkd at its Machine's address, and delivers a new certificate before the worker would
ask for one. The ChalkosControlPlane's condition `NodeCertificatesRenewed` reports how the
renewals go.

On bare metal, such as with Metal3, no Service stands in front of the control planes. There a
chalkos VIP would be the endpoint: the Cluster's `controlPlaneEndpoint` names it, and the Cluster
document lists it in `spec.vip.addresses`. The providers are tested on KubeVirt alone.

## Before you begin

You need:

- an x86-64 Linux host with `/dev/kvm`, about 8 GiB of free memory for the kind cluster and two
  VMs (3 GiB and 2 GiB), 4 free cores and room on disk for one 20 GiB volume per VM, of which
  a new VM uses about 1.5 GiB;
- internet access: CDI, the providers and the nodes pull from `ghcr.io`, `registry.k8s.io` and
  GitHub;
- Docker, [kind](https://kind.sigs.k8s.io/), kubectl,
  [crane](https://github.com/google/go-containerregistry/tree/main/cmd/crane) and jq;
- clusterctl of the Cluster API release in `CAPI_VERSION` below, from the
  [Cluster API releases](https://github.com/kubernetes-sigs/cluster-api/releases);
- virtctl of the KubeVirt release in `KUBEVIRT_VERSION`, for the VMs' consoles, from the
  [KubeVirt releases](https://github.com/kubevirt/kubevirt/releases).

Without `/dev/kvm` KubeVirt can emulate the VMs, as
[Install KubeVirt and CDI](#install-kubevirt-and-cdi) shows, but the nodes then take much longer
to boot and install. Scaling the control plane to three needs another 6 GiB, and a roll one VM
more.

## Set the versions

Every command below reads these variables, so set them in the shell you run the tutorial in:

```sh
CHALKOS_VERSION=v0.14.1
KUBERNETES_MINOR=1.37
PROVIDER_VERSION=v0.6.1
CAPI_VERSION=v1.15.0-rc.0
CAPK_VERSION=v0.11.2
KUBEVIRT_VERSION=v1.10.0
CDI_VERSION=v1.66.1
CHALKOS_IMAGE=ghcr.io/trevex/chalkos/kubernetes-$KUBERNETES_MINOR-kvm
```

These are the versions the providers' lab runs at `PROVIDER_VERSION`, except for chalkos, whose
patch release v0.14.1 is newer than the lab's v0.14.0. `CAPI_VERSION` is the Cluster API core
release the providers are built against, which their `go.mod` names; keep clusterctl of the same
release. `CHALKOS_VERSION` is the chalkos release whose images the VMs boot. The provider
repository's `lab/justfile` holds the versions its lab currently tests. Newer releases are on the
release pages of [chalkos](https://github.com/trevex/chalkos/releases), of the
[providers](https://github.com/trevex/cluster-api-provider-chalkos/releases), of
[CAPK](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt/releases), of KubeVirt and
of [CDI](https://github.com/kubevirt/containerized-data-importer/releases).

## Create the management cluster

Create the kind cluster. kind makes its context, `kind-chalkos-lab`, the current one:

```sh
kind create cluster --name chalkos-lab
```

Turn on proxy ARP on the kind node:

```sh
docker exec chalkos-lab-control-plane sysctl -w net.ipv4.conf.all.proxy_arp=1
```

A VM on the pod network takes its pod's /24 as on-link from KubeVirt's DHCP server. It reaches
other pods, among them the providers and the other VMs, by ARP, and kind's network routes pods
without answering ARP for them. With proxy ARP the node answers for those addresses. Without it the
providers cannot reach chalkd, and no install starts. The setting lasts until the kind node
restarts; run the command again after a restart of Docker or the host.

## Install KubeVirt and CDI

Install the KubeVirt operator and its custom resource. KubeVirt uses the kind node's `/dev/kvm`:

```sh
kubectl apply --server-side --force-conflicts \
  -f "https://github.com/kubevirt/kubevirt/releases/download/$KUBEVIRT_VERSION/kubevirt-operator.yaml"
kubectl apply -f - <<'EOF'
apiVersion: kubevirt.io/v1
kind: KubeVirt
metadata:
  name: kubevirt
  namespace: kubevirt
spec:
  configuration:
    developerConfiguration:
      featureGates: []
EOF
```

On a host without `/dev/kvm`, turn on emulation:

```sh
kubectl -n kubevirt patch kubevirt kubevirt --type merge \
  -p '{"spec":{"configuration":{"developerConfiguration":{"useEmulation":true}}}}'
```

Install CDI, which imports each VM's disk from chalkos's containerDisk on `ghcr.io`:

```sh
kubectl apply --server-side --force-conflicts \
  -f "https://github.com/kubevirt/containerized-data-importer/releases/download/$CDI_VERSION/cdi-operator.yaml"
kubectl apply -f - <<'EOF'
apiVersion: cdi.kubevirt.io/v1beta1
kind: CDI
metadata:
  name: cdi
spec:
  imagePullPolicy: IfNotPresent
  workload:
    nodeSelector:
      kubernetes.io/os: linux
EOF
```

Wait until both are available:

```sh
kubectl -n kubevirt wait kubevirt kubevirt --for condition=Available --timeout 15m
kubectl wait cdi cdi --for condition=Available --timeout 15m
```

## Install Cluster API and the chalkos providers

clusterctl does not list the chalkos providers itself. Name them in a clusterctl configuration
file. The URLs point at the providers' GitHub releases, in the form clusterctl expects of a GitHub
repository, without the `download/` of a browser's link:

```yaml title="clusterctl.yaml"
providers:
- name: chalkos
  type: BootstrapProvider
  url: https://github.com/trevex/cluster-api-provider-chalkos/releases/latest/bootstrap-components.yaml
- name: chalkos
  type: ControlPlaneProvider
  url: https://github.com/trevex/cluster-api-provider-chalkos/releases/latest/control-plane-components.yaml
```

`latest` is replaced by the version that `clusterctl init` asks for. Each release holds
`bootstrap-components.yaml`, `control-plane-components.yaml` and `metadata.yaml`, which maps the
release to the Cluster API contract. Install Cluster API core, CAPK and both chalkos providers of
the same release; clusterctl installs cert-manager first:

```sh
clusterctl init --config clusterctl.yaml --wait-providers \
  --core "cluster-api:$CAPI_VERSION" \
  --infrastructure "kubevirt:$CAPK_VERSION" \
  --bootstrap "chalkos:$PROVIDER_VERSION" \
  --control-plane "chalkos:$PROVIDER_VERSION"
```

The bootstrap manager runs in the namespace `bootstrap-chalkos-system`, the control-plane manager
in `control-plane-chalkos-system`. The provider README's
[install section](https://github.com/trevex/cluster-api-provider-chalkos#install) shows how to
verify a release's components files and images with cosign before you install them.

## Resolve the chalkos image

The cluster names the chalkos image and its containerDisk by digest, and its Kubernetes version
is the one the image carries. Resolve all three from the release's tags:

```sh
IMAGE="$CHALKOS_IMAGE@$(crane digest "$CHALKOS_IMAGE:$CHALKOS_VERSION")"
DISK="$CHALKOS_IMAGE-disk@$(crane digest "$CHALKOS_IMAGE-disk:$CHALKOS_VERSION")"
VERSION=v$(crane manifest "$IMAGE" | jq -er '.annotations["dev.chalkos.kubernetes.version"]')
echo "$IMAGE $DISK $VERSION"
```

`IMAGE` is the image the providers install on each node. `DISK` is the containerDisk that CDI
imports into each VM's volume; the VM boots it into maintenance mode. CDI refuses a reference with
both a tag and a digest, so `DISK` holds the digest alone.
[Run an image in KubeVirt](../get-started/releases.md#run-an-image-in-kubevirt) describes the
containerDisk.

## Write the cluster manifest

Save this manifest as `cluster.yaml`. It is the providers' lab cluster, with the comments that
explain its choices:

```yaml title="cluster.yaml"
# The workload cluster's pod and service ranges stay clear of kind's, 10.244.0.0/16 and
# 10.96.0.0/16: the VMs' own addresses are kind pod addresses, and the endpoint is a kind Service.
apiVersion: cluster.x-k8s.io/v1beta2
kind: Cluster
metadata:
  name: lab
  namespace: default
spec:
  clusterNetwork:
    pods:
      cidrBlocks: [10.192.0.0/16]
    services:
      cidrBlocks: [10.128.0.0/16]
  infrastructureRef:
    apiGroup: infrastructure.cluster.x-k8s.io
    kind: KubevirtCluster
    name: lab
  controlPlaneRef:
    apiGroup: controlplane.cluster.x-k8s.io
    kind: ChalkosControlPlane
    name: lab
---
# CAPK makes the Service lab-lb in front of the control planes' VMs; its ClusterIP is the
# endpoint.
apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1
kind: KubevirtCluster
metadata:
  name: lab
  namespace: default
spec:
  controlPlaneServiceTemplate:
    spec:
      type: ClusterIP
---
apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1
kind: KubevirtMachineTemplate
metadata:
  name: lab-control-plane
  namespace: default
spec:
  template:
    spec:
      # chalkos has no cloud-init to report back; the providers find out over chalkd.
      virtualMachineBootstrapCheck:
        checkStrategy: none
      virtualMachineTemplate:
        metadata:
          namespace: default
        spec:
          runStrategy: Always
          dataVolumeTemplates:
          - metadata:
              name: system
            spec:
              source:
                registry:
                  url: "docker://<disk>"
              # At least the containerDisk's virtual size, 7554 MiB.
              storage:
                accessModes: [ReadWriteOnce]
                resources:
                  requests:
                    storage: 20Gi
          template:
            spec:
              domain:
                cpu:
                  cores: 2
                memory:
                  guest: 3Gi
                # chalkos boots with UEFI and seals its disk keys to the TPM, so both keep their
                # state across restarts. KubeVirt's Secure Boot variables hold Microsoft's keys
                # alone, so the unsigned image boots with Secure Boot off.
                firmware:
                  bootloader:
                    efi:
                      secureBoot: false
                      persistent: true
                features:
                  smm:
                    enabled: true
                devices:
                  tpm:
                    persistent: true
                  disks:
                  - name: system
                    disk:
                      bus: virtio
                  # The bridge binding gives the VM its pod's address over DHCP, so the node's
                  # address is the one KubeVirt reports for the Machine.
                  interfaces:
                  - name: default
                    bridge: {}
              networks:
              - name: default
                pod: {}
              volumes:
              - name: system
                dataVolume:
                  name: system
---
apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1
kind: KubevirtMachineTemplate
metadata:
  name: lab-worker
  namespace: default
spec:
  template:
    spec:
      virtualMachineBootstrapCheck:
        checkStrategy: none
      virtualMachineTemplate:
        metadata:
          namespace: default
        spec:
          runStrategy: Always
          dataVolumeTemplates:
          - metadata:
              name: system
            spec:
              source:
                registry:
                  url: "docker://<disk>"
              storage:
                accessModes: [ReadWriteOnce]
                resources:
                  requests:
                    storage: 20Gi
          template:
            spec:
              domain:
                cpu:
                  cores: 2
                memory:
                  guest: 2Gi
                firmware:
                  bootloader:
                    efi:
                      secureBoot: false
                      persistent: true
                features:
                  smm:
                    enabled: true
                devices:
                  tpm:
                    persistent: true
                  disks:
                  - name: system
                    disk:
                      bus: virtio
                  interfaces:
                  - name: default
                    bridge: {}
              networks:
              - name: default
                pod: {}
              volumes:
              - name: system
                dataVolume:
                  name: system
---
apiVersion: controlplane.cluster.x-k8s.io/v1alpha1
kind: ChalkosControlPlane
metadata:
  name: lab
  namespace: default
spec:
  replicas: 1
  version: "<version>"
  image: "<image>"
  machineTemplate:
    spec:
      infrastructureRef:
        apiGroup: infrastructure.cluster.x-k8s.io
        kind: KubevirtMachineTemplate
        name: lab-control-plane
  # Every node of the cluster gets these documents.
  files:
  # The images of the cluster's components, which containerd pulls as written. The providers set
  # the endpoint and the ranges from the Cluster, and the API server's, controller-manager's,
  # scheduler's and kube-proxy's images from the version.
  - apiVersion: kubernetes.chalkos.dev/v1alpha1
    kind: Cluster
    metadata: {name: default}
    spec:
      images:
        etcd: registry.k8s.io/etcd:3.7.0-0@sha256:6ecefbe2510c4a30573a62a4d6dd175acf881ca67003fcd91849a16df7a724d5
        coredns: registry.k8s.io/coredns/coredns:v1.14.6@sha256:900f9c109f7a33545d3c811516e8376df9019147b750f5ce3e254468769176ea
        pause: registry.k8s.io/pause:3.10.2@sha256:f548e0e8e3dc1896ca956272154dde3314e8cc4fde0a57577ee9fa1c63f5baf4
        flannel: ghcr.io/flannel-io/flannel:v0.28.9@sha256:708a2c9c1cfbfe529d1dbb249cb7113af117f3ed26b5e3e4c8ee015e10555204
  # The VM's one disk, the volume it booted from.
  - apiVersion: storage.chalkos.dev/v1alpha1
    kind: SystemDisk
    metadata: {name: system}
    spec:
      disk: {path: /dev/vda}
  # The VM's one card, on the pod network, which KubeVirt's DHCP server configures.
  - apiVersion: networkd.chalkos.dev/v1alpha1
    kind: Network
    metadata: {name: 10-pod}
    spec:
      match: {name: "en*"}
      network: {dhcp: ipv4}
---
apiVersion: bootstrap.cluster.x-k8s.io/v1alpha1
kind: ChalkosConfigTemplate
metadata:
  name: lab-workers
  namespace: default
spec:
  template:
    spec:
      image: "<image>"
---
apiVersion: cluster.x-k8s.io/v1beta2
kind: MachineDeployment
metadata:
  name: lab-workers
  namespace: default
spec:
  clusterName: lab
  replicas: 1
  selector:
    matchLabels:
      cluster.x-k8s.io/deployment-name: lab-workers
  template:
    metadata:
      labels:
        cluster.x-k8s.io/deployment-name: lab-workers
    spec:
      clusterName: lab
      version: "<version>"
      bootstrap:
        configRef:
          apiGroup: bootstrap.cluster.x-k8s.io
          kind: ChalkosConfigTemplate
          name: lab-workers
      infrastructureRef:
        apiGroup: infrastructure.cluster.x-k8s.io
        kind: KubevirtMachineTemplate
        name: lab-worker
```

The placeholders take the values of the previous step:

- `<image>` is `IMAGE`, the chalkos image by digest. The ChalkosControlPlane and the
  ChalkosConfigTemplate name it.
- `<disk>` is `DISK`, the containerDisk by digest, which both machine templates import.
- `<version>` is `VERSION`, the Kubernetes release the image carries. It is the control plane's
  and the MachineDeployment's version.

Fill them in:

```sh
sed -i -e "s|<image>|$IMAGE|g" -e "s|<disk>|$DISK|g" -e "s|<version>|$VERSION|g" cluster.yaml
```

The ChalkosControlPlane's `files` are chalkos config documents, written inline. They must hold the
`kubernetes.chalkos.dev` Cluster document. The providers set the fields they own from the Cluster
API objects and refuse documents that set them: the Node's type and provider ID, the Cluster
document's endpoint, and its IP families and ranges when the Cluster's `clusterNetwork` gives
ranges. [Plan a cluster](../kubernetes/plan.md) explains the settings that are fixed once the
cluster runs, and the [Cluster](../reference/kinds.md#cluster) kind lists every field. A
ChalkosConfigTemplate's `files` carry the documents of one pool of workers, such as a Node's
labels and taints.

## Create the cluster

Apply the manifest:

```sh
kubectl apply -f cluster.yaml
```

CAPK's webhook may refuse connections for a moment after `clusterctl init` returns. When the apply
fails with a webhook error, run it again a few seconds later.

Watch the cluster come up:

```sh
clusterctl describe cluster lab --show-conditions all
kubectl wait chalkoscontrolplane lab --for condition=Available --timeout 30m
kubectl wait cluster lab --for condition=Available --timeout 15m
```

CDI imports each VM's disk first, and the VMs boot into maintenance mode. The bootstrap provider
installs the control plane's node, which reboots into the installed image and bootstraps the
cluster. Then the worker installs and joins. The control-plane provider writes the Secret
`lab-kubeconfig` once the control plane is initialized. The ChalkosControlPlane is available once
the control plane is, before the worker is ready; the Cluster is available once the worker is
too. With `/dev/kvm` both take four to seven minutes, most of it for the first disk import.

## Reach the API server from the host

The kubeconfig Secret names the endpoint, `lab-lb`'s ClusterIP, which only the kind cluster
reaches. Expose the control planes on a port of the kind node with a NodePort Service that selects
them as `lab-lb` does:

```sh
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: Service
metadata:
  name: lab-api
  namespace: default
spec:
  type: NodePort
  selector:
    cluster.x-k8s.io/cluster-name: lab
    cluster.x-k8s.io/role: control-plane
  ports:
  - port: 6443
    targetPort: 6443
EOF
```

Write the kubeconfig and point it at the kind node's address and the NodePort:

```sh
PORT=$(kubectl get service lab-api -o jsonpath='{.spec.ports[0].nodePort}')
NODE=$(docker inspect -f '{{.NetworkSettings.Networks.kind.IPAddress}}' chalkos-lab-control-plane)
clusterctl get kubeconfig lab > lab.kubeconfig
SERVER=$(kubectl --kubeconfig lab.kubeconfig config view -o jsonpath='{.clusters[0].cluster.server}')
HOST=${SERVER#https://}; HOST=${HOST%:*}
CLUSTER=$(kubectl --kubeconfig lab.kubeconfig config view -o jsonpath='{.clusters[0].name}')
kubectl --kubeconfig lab.kubeconfig config set-cluster "$CLUSTER" \
  --server "https://$NODE:$PORT" --tls-server-name "$HOST"
```

The API server's certificate names the endpoint, not the kind node. `--tls-server-name` makes
kubectl check the certificate against the endpoint's address while it connects to the NodePort,
so the connection is still verified. kube-proxy opens the NodePort a moment after the Service
exists.

## Check that it worked

List the workload cluster's nodes:

```sh
kubectl --kubeconfig lab.kubeconfig get nodes -o wide
```

Both nodes show `Ready`, each under its Machine's name and with its VM's pod address as
`INTERNAL-IP`. On the management cluster, each ChalkosConfig reports the node installed, the root
hash of the image it installed and the fingerprints it trusted in maintenance mode:

```sh
kubectl get chalkosconfigs -o custom-columns='NAME:.metadata.name,INSTALLED:.status.installed,ROOT HASH:.status.imageRootHash,FINGERPRINTS:.status.maintenanceFingerprints[*].sha256'
```

The control plane checks the workers' node certificates every hour. Its condition
`NodeCertificatesRenewed` is `True` while every worker's certificate is current or was renewed:

```sh
kubectl get chalkoscontrolplane lab \
  -o jsonpath='{.status.conditions[?(@.type=="NodeCertificatesRenewed")]}{"\n"}'
```

## Run the cluster

Each change below is a change of the Cluster API objects on the management cluster. The provider
README describes what each one does and the conditions it reports; the sections link to it.

### Scale the workers

Scale the MachineDeployment:

```sh
kubectl scale machinedeployment lab-workers --replicas 2
```

A new worker installs and joins as the first did, in about four minutes. Scaling down deletes a
Machine, and its pre-terminate hook retires the worker's name before CAPK deletes the VM, as
[Removing Machines](https://github.com/trevex/cluster-api-provider-chalkos#removing-machines)
describes. A control plane does that with its built-in hook `revoke`, a write hook that needs the
admin role: it adds the retired name to the API server's admission policy and deletes the name's
Node, so the old kubelet can neither register again nor write anything in the cluster, as
[A retired name's kubelet can write nothing](../how-it-works/kubernetes/certificates.md#a-retired-names-kubelet-can-write-nothing)
explains. The external Cluster API provider needs an update to call `revoke` in place of the node
API's removed `RevokeNode`.

### Scale the control plane to three

```sh
kubectl scale chalkoscontrolplane lab --replicas 3
```

The control plane takes an odd number of replicas. It adds one Machine at a time, each after the
one before it joined etcd, about three minutes each. Scaling back to one removes Machines one at a
time, oldest first, and each leaves etcd before `revoke` retires its name.
[Run a highly available control plane](../kubernetes/ha-control-plane.md) explains etcd's quorum on chalkos.

### Upgrade

To move to a newer chalkos release, resolve `IMAGE`, `DISK` and `VERSION` again with the new
`CHALKOS_VERSION`, as in [Resolve the chalkos image](#resolve-the-chalkos-image). Then change the
control plane's image and version:

```sh
kubectl patch chalkoscontrolplane lab --type merge \
  -p "{\"spec\":{\"version\":\"$VERSION\",\"image\":\"$IMAGE\"}}"
```

The control plane replaces its Machines one at a time, oldest first. With `maxSurge: 1`, the
default, it creates the replacement first and deletes the old Machine once the replacement joined
etcd, so the infrastructure needs room for one VM more. With three replicas or more,
`spec.rollout.strategy.rollingUpdate.maxSurge: 0` deletes first and needs no spare room. A new
Machine boots the containerDisk of the machine template and is installed from `spec.image`, so the
template can keep the old disk. A version more than one Kubernetes minor ahead, or a change of a
field that every node holds alike, such as the cluster's domain, is refused before any Machine is
created.

Workers keep the image and documents they were installed with. Give the MachineDeployment a new
ChalkosConfigTemplate with the new image, named `lab-workers-2` here, and the new version:

```sh
kubectl apply -f - <<EOF
apiVersion: bootstrap.cluster.x-k8s.io/v1alpha1
kind: ChalkosConfigTemplate
metadata:
  name: lab-workers-2
  namespace: default
spec:
  template:
    spec:
      image: "$IMAGE"
EOF
kubectl patch machinedeployment lab-workers --type merge -p "$(cat <<EOF
spec:
  template:
    spec:
      version: "$VERSION"
      bootstrap:
        configRef:
          apiGroup: bootstrap.cluster.x-k8s.io
          kind: ChalkosConfigTemplate
          name: lab-workers-2
EOF
)"
```

The MachineDeployment then replaces its workers as for any Cluster API provider. Editing the
template `lab-workers` in place would replace none of them. A worker of a newer minor than the
control plane waits until the control plane's upgrade is done.
[Rolling out changes](https://github.com/trevex/cluster-api-provider-chalkos#rolling-out-changes)
describes the rolls and their guards.

### Replace unhealthy control planes

A MachineHealthCheck that selects the control-plane Machines leaves the remediation to the
ChalkosControlPlane. This one replaces a control plane whose Node stops reporting, or whose etcd
member is not healthy, for a while:

```yaml title="health-check.yaml"
apiVersion: cluster.x-k8s.io/v1beta2
kind: MachineHealthCheck
metadata:
  name: lab-control-plane
  namespace: default
spec:
  clusterName: lab
  selector:
    matchLabels:
      cluster.x-k8s.io/control-plane-name: lab
  checks:
    nodeStartupTimeoutSeconds: 1800
    unhealthyNodeConditions:
    - type: Ready
      status: Unknown
      timeoutSeconds: 900
    unhealthyMachineConditions:
    - type: EtcdMemberHealthy
      status: "False"
      timeoutSeconds: 600
```

```sh
kubectl apply -f health-check.yaml
```

Keep both timeouts longer than a Machine takes to install and join, because a new Machine's
`EtcdMemberHealthy` is `False` until its member is a voter. The control plane remediates one
Machine at a time, and only while the others keep etcd's quorum, so a one-replica control plane is
not remediated. A MachineHealthCheck of the workers works as with any Cluster API provider.
[Remediating control planes](https://github.com/trevex/cluster-api-provider-chalkos#remediating-control-planes)
lists the conditions and the retry limits.

### Rotate CAs and keys

An entry of `spec.rotations` replaces one of the cluster's CAs or keys on every node while the
cluster runs, workers included. A rotation goes through four phases: accept makes every node trust
the new value besides the old one, switch issues or signs with the new value, refresh issues again
what the old value issued, and finish removes the old value. The kinds are `os-ca`, `node-ca`,
`kubernetes-ca`, `service-account-key` and `encryption-key`.

A rotation pauses where people outside the cluster must act, and the entry's `proceed` says which
pauses it passes: `accept` stops at the first pause, `switch` at the pause after refresh, and
`finish` at none. This entry rotates the Kubernetes CAs and stops at the pause after accept:

```sh
kubectl patch chalkoscontrolplane lab --type merge \
  -p '{"spec":{"rotations":[{"id":"kubernetes-ca-1","kind":"kubernetes-ca","proceed":"accept"}]}}'
kubectl wait chalkoscontrolplane lab --timeout 15m \
  --for jsonpath='{.status.conditions[?(@.type=="Rotating")].reason}'=WaitingForProceed
```

The condition `Rotating` says what the rotation does or waits for, and `status.rotation` holds the
running rotation's id, kind and phase. At a pause, the condition's message names what to do:

```sh
kubectl get chalkoscontrolplane lab \
  -o jsonpath='{.status.rotation}{"\n"}{.status.conditions[?(@.type=="Rotating")].message}{"\n"}'
```

At this pause every node trusts the old and the new CAs, and the servers still present
certificates of the old ones. Outside a lab, issue again the kubeconfigs that people and tools
hold, and restart the workloads that read the CAs only when they start. Then raise `proceed`
to go on. `finish` passes the remaining pause:

```sh
kubectl patch chalkoscontrolplane lab --type json \
  -p '[{"op": "replace", "path": "/spec/rotations/0/proceed", "value": "finish"}]'
kubectl wait chalkoscontrolplane lab --for condition=Rotating=False --timeout 30m
kubectl get chalkoscontrolplane lab -o jsonpath='{.status.rotations}{"\n"}'
```

`proceed` can only be raised. Once the rotation is done, `Rotating` is `False` and
`status.rotations` lists it with the time it finished. In the lab the accept phase takes under a
minute and the rest of the rotation about a minute and a half. A finished id never runs again, so
the entry may stay in `spec.rotations`. The control plane issues the Secret `lab-kubeconfig` again
at every phase, so it trusts the CA that the API server presents. The copy in `lab.kubeconfig`
trusts only the old CA and holds a client certificate of it, so kubectl now refuses the API
server's certificate. Write the copy again with the commands of
[Reach the API server from the host](#reach-the-api-server-from-the-host), and list the nodes:

```sh
kubectl --kubeconfig lab.kubeconfig get nodes
```

The control plane can also start rotations itself. `spec.rotationPolicy.rotateBeforeSeconds`,
between a day and three years, rotates a CA that expires within that time, with
`proceed: finish`. The policy is off by default; this turns it on for CAs that expire within 180
days:

```sh
kubectl patch chalkoscontrolplane lab --type merge \
  -p '{"spec":{"rotationPolicy":{"rotateBeforeSeconds":15552000}}}'
```

Such a rotation passes every pause, so clients that trust only the old CA stop working at its
finish. Without the policy, watch `status.certificates`, which lists when each CA expires, and the
condition `CertificatesExpiring`, which turns `True` a year before a CA expires.
[Rotate the Kubernetes CAs and keys](../kubernetes/rotate-kubernetes-cas.md) explains the phases
on the nodes.
[Rotating CAs and keys](https://github.com/trevex/cluster-api-provider-chalkos#rotating-cas-and-keys)
in the provider README lists the pauses of each kind, the waits before a finish, and how to rotate
with chalkctl as a break-glass when the control plane cannot.

### Delete the cluster

```sh
kubectl delete cluster lab
```

The control plane waits until the workers are deleted, then deletes its own Machines. No node
leaves etcd or is revoked, since the whole cluster goes. The secrets Secret goes with the
ChalkosControlPlane. The Service `lab-api` is yours and stays; delete it with
`kubectl delete service lab-api` if you keep the management cluster. Delete the management cluster
when you are done:

```sh
kind delete cluster --name chalkos-lab
```

## Troubleshooting

Start with the conditions. `clusterctl describe cluster lab --show-conditions all` shows them for
every object, and this lists them for the providers' objects and the VMs:

```sh
kubectl get chalkoscontrolplanes,chalkosconfigs,machines,kubevirtmachines,virtualmachines
kubectl -n bootstrap-chalkos-system logs deployment/bootstrap-chalkos-controller-manager --tail 200
kubectl -n control-plane-chalkos-system logs deployment/control-plane-chalkos-controller-manager --tail 200
```

### The VMs run, but no install starts

The bootstrap provider cannot reach chalkd at the Machine's address. Check that proxy ARP is on in
the kind node, as in [Create the management cluster](#create-the-management-cluster), and set it
again after the node restarted. The VM's console shows chalkd's mode, fingerprint and addresses:

```sh
kubectl get virtualmachines
virtctl console <vm>
```

`<vm>` is a VM's name, which CAPK takes from its Machine. Leave the console with `Ctrl+]`.

### The DataVolumes never finish importing

CDI pulls the containerDisk from `ghcr.io`. Check that the kind node reaches it, and that `DISK`
names the disk by digest alone, `repository@sha256:...`, without a tag. The import's pod in the
`default` namespace logs the error.

### The ChalkosConfig reports ImageRefused

The image's OS CA differs from the cluster's secrets. A released image carries no OS CA, so this
happens with your own images: build them with the `secrets.pub.json` of the Secret
`lab-chalkos-secrets`.

### kubectl apply fails right after clusterctl init

CAPK's webhook is not ready yet. Apply the manifest again a few seconds later.

### The host does not reach the API server

kube-proxy opens the NodePort a moment after the Service `lab-api` exists. Check that the kubeconfig
names the kind node's address on the `kind` network and that `--tls-server-name` is the endpoint's
address. A connection to the ClusterIP from the host never answers.

### NodeCertificatesRenewed is False

The control plane could not renew a worker's node certificate, with the reason `RenewalFailed`.
The condition's message names each such worker and why, and the event
`NodeCertificateRenewalFailed` says the same. The control plane tries again five minutes later.
A worker that does not answer is not a failure; a MachineHealthCheck watches its health. A worker
whose certificate already expired no longer verifies, and only
[`chalkctl node renew`](../reference/cli/chalkctl_node_renew.md) with the cluster's secrets
brings it back. The provider README's
[Node certificates](https://github.com/trevex/cluster-api-provider-chalkos#node-certificates)
lists the workers the control plane does not renew.

### The nodes boot slowly or time out

Without `/dev/kvm` KubeVirt emulates the VMs. Check that `/dev/kvm` exists on the host and that
the KubeVirt resource has no `useEmulation`.

## What next

- The [provider README](https://github.com/trevex/cluster-api-provider-chalkos#readme) is the full
  reference of the providers' API, their security model, rolls, remediation and rotations.
- [Plan a cluster](../kubernetes/plan.md) explains the choices behind a cluster's documents.
- [Chain of trust](../how-it-works/node/trust.md) and
  [A node in maintenance mode is trusted by its fingerprint](../how-it-works/node/security.md#a-node-in-maintenance-mode-is-trusted-by-its-fingerprint)
  explain what the providers rely on when they install a node.
- [Release your own images](release-your-images.md) builds images with the cluster's OS CA.

---
title: "Kubernetes certificates"
description: "The Kubernetes CAs and keys, the certificates a control plane and the kubelets run on, how the CAs and keys are rotated, and how a node is revoked"
---

# Kubernetes certificates

A Kubernetes cluster on chalkos takes its CAs and keys from the cluster's secrets file instead of
`kubeadm init`. Each node receives its part as materials at install, and a control plane issues
its own certificates from the CAs among them at every boot. The last field of a control
plane's Kubernetes line in `chalkctl status` says whether the control plane runs on them:

```text
kubernetes controlplane: bootstrapped, node ready: True, vip holder, control plane current
kubernetes versions: API server 1.37.2, kubelet 1.37.2, control-plane pods current
```

`control plane current` means that the API server and etcd serve the current certificates and the
API server answers ready.

## The CAs and keys of a cluster come from the secrets file

The secrets file holds four CAs and two keys for Kubernetes, beside the OS CA and the node CA
that [Certificates](../node/certificates.md) describes:

- the Kubernetes CA, which issues the certificates of the API server, the controllers and chalkd,
  the kubelets' client certificates, and admin kubeconfigs;
- the front-proxy CA, which issues the certificate the API server presents to aggregated API
  servers;
- the etcd CA, which issues etcd's server and peer certificates and those of its clients;
- the kubelet serving CA, which issues the kubelets' serving certificates. The API server alone
  trusts it, when it connects to a kubelet;
- the service-account key, which signs service-account tokens with ES256;
- the encryption key, with which the API server encrypts Secrets in etcd, using secretbox.

The CAs live ten years and the keys have no expiry. A control plane holds all of them with their
keys, and a worker holds two CA certificates, as
[Each node holds its materials on STATE](#each-node-holds-its-materials-on-state) lists.
[Certificates](../../reference/certificates.md) in the reference lists their lifetimes and the
status notes about them.

The CAs that grant different access must not share a key, and the secrets file is refused when
two of them do. An etcd CA that was also the Kubernetes CA would give every certificate the
Kubernetes CA issues full access to etcd. A kubelet serving CA that was also the Kubernetes CA
would let a kubelet's serving certificate pass as the API server's.

Kubeconfigs, the `kube-root-ca.crt` ConfigMap that pods read, and every other client of the API
server trust the Kubernetes CA alone. A kubelet serving certificate, even one approved by mistake,
therefore never verifies as the API server for the names it carries.

The diagram shows what each Kubernetes CA issues.

```mermaid
flowchart TD
    kca["Kubernetes CA"] --> cp["control plane: API server, controller-manager, scheduler, chalkd"]
    kca --> kubelet["kubelet client certificates"]
    kca --> admin["admin kubeconfigs"]
    fpca["front-proxy CA"] --> fp["front-proxy client"]
    etcdca["etcd CA"] --> etcd["etcd server, peer and client certificates"]
    ksca["kubelet serving CA"] --> serving["kubelet serving certificates"]
```

## Each node holds its materials on STATE

The Kubernetes image declares the CAs and keys as managed materials in its `secrets.json`, with
two shares: one for nodes of the coordinator role, which are the control planes, and one for every
other node. chalkctl cuts each node's materials from the secrets file by its role, as
[Declare managed materials](../../build/pass-secrets.md#declare-managed-materials) describes for
any image, and delivers them at install and with `chalkctl config apply`.

| Material | Type | A control plane holds | A worker holds |
| --- | --- | --- | --- |
| `ca` | `x509-ca` | the Kubernetes CA's certificate and key | the certificate |
| `frontProxyCA` | `x509-ca` | the certificate and key | nothing |
| `etcdCA` | `x509-ca` | the certificate and key | nothing |
| `kubeletServingCA` | `x509-ca` | the certificate and key | the certificate |
| `serviceAccountKey` | `signing-key` | the private key | nothing |
| `encryptionKey` | `named-symmetric-key` | the key and its name | nothing |
| `nodeCA` | `x509-ca` | the node CA's certificate and key | nothing |
| `kubeletClient` | leaf of `ca` | nothing | its kubelet client certificate and key |

chalkd keeps each material in a directory of its own below `/state/materials`, such as
`/state/materials/ca/cert.pem` and `key.pem`. While a rotation replaces a CA, an `accepted.pem`
beside them holds the certificates the node still trusts. `/state/materials/materials.json` names the
cluster and each material's digest.
[The image layout](../../reference/image-layout.md#files-on-state) lists every file. The Kubernetes flavor
also records the kind of node the materials are for and their digests in
`/state/kubernetes/materials.json`, the fact `materials` that the
[change rules](../node/config-pipeline.md) read.

A worker holds no CA key, so it issues nothing itself. It uses the kubelet serving CA's
certificate only to name the issuer of its kubelet's serving certificate in its status.

chalkctl issues the `kubeletClient` leaf from the Kubernetes CA when it cuts a worker's materials:
common name `system:node:<node>`, organisation `system:nodes`, client use alone, valid for one year.
Every delivery of materials carries a new one.

## A control plane issues its certificates at every boot

A control plane issues these certificates from the CAs among its materials at every boot:

| Certificate | Issued from |
| --- | --- |
| the API server's serving certificate, which names the cluster endpoint, every VIP, the node's addresses and the `kubernetes` service names | the Kubernetes CA |
| the API server's client of the kubelets, `apiserver-kubelet-client` | the Kubernetes CA |
| the API server's client of etcd, `apiserver-etcd-client` | the etcd CA |
| the front-proxy client | the front-proxy CA |
| etcd's server and peer certificates | the etcd CA |
| the certificates in the kubeconfigs of the controller-manager and the scheduler | the Kubernetes CA |
| its own kubelet's client certificate | the Kubernetes CA |

Each lives one year. They are written to `/run/chalkos/kubernetes/pki`, a tmpfs that is mounted
into the static pods as `/etc/kubernetes/pki`, so they never reach a disk.

chalkd renews the whole set once two thirds of the lifetime of the one that expires first have
passed, and replaces the directory in one step. The previous set stays in
`/run/chalkos/kubernetes/pki.old`, because running containers keep the directory they mounted.
Each static pod carries a hash of the certificates it mounts in the annotation
`chalkos.dev/certificates`. A renewal changes the hash, so the kubelet starts each pod again on
the new files.

chalkd's own clients of the API server and of etcd are certificates it issues itself in memory,
from the Kubernetes CA and the etcd CA, valid for one hour and replaced at half their lifetime. The API server client is in
`system:masters`, because chalkd creates the RBAC bindings everything else depends on.

## Kubelets renew their own certificates

A kubelet authenticates with a client certificate for `system:node:<node>` in the group
`system:nodes`. A worker receives the first one as its `kubeletClient` material at install,
issued for its name, and its kubelet registers at the cluster endpoint with it. A control plane
issues its own at every boot. The kubelet renews the certificate itself, once 70 to 90% of its lifetime have passed,
through a certificate request. The controller-manager approves such a request for a node that
renews its own, through the RBAC binding chalkd applies for it.

Every kubelet also requests a serving certificate, which the API server checks when it fetches
logs or runs `kubectl exec`. The controller-manager signs it with the kubelet serving CA, and the
API server verifies it against that CA's bundle, `kubelet-serving-ca.crt`, alone. chalkd on the
control planes approves such a request when all of these hold:

- the node asks for its own name;
- the certificate is for server use only;
- its addresses are ones the node's Node object lists as internal or external IPs;
- its DNS names are the node's name or the host name its Node object lists.

A kubelet writes its Node object's addresses itself, so chalkd also refuses a request that names
an address or a name standing for the cluster or for another node:

- an address in the cluster's pod or service ranges;
- a VIP of the cluster;
- the cluster endpoint's host, a name or an address. An endpoint address is allowed when the
  cluster has no VIP: it is then the address of a control plane, whose own certificate holds it;
- the cluster domain and every name below it, every name below `.svc`, and `kubernetes` and the
  names below it, such as `kubernetes.default`;
- an address or a name that another Node object lists.

The check proves that no other node and no cluster service claims the address. It does not prove
that the node owns the address: a node can still claim an unused address of its network.

chalkd leaves every other request pending. The approver runs from the moment the API server is
ready, beside the apply of the add-ons. Both kubelet certificates live in `/var/lib/kubelet/pki`
on VAR.

A worker that lost VAR falls back to the kubelet client certificate in its materials, which may
have expired since they were delivered. Its status then shows
`expired; deliver a new one with chalkctl config apply <node> --materials`. `--materials` delivers
the node's materials even when they are current and its config is unchanged, and chalkctl issues a
new kubelet client certificate for it:

```sh
chalkctl config apply <node> --materials --secrets=secrets.age
```

A plain `config apply` delivers materials only when the node lacks them or holds other values of
the CAs and keys, so it leaves an expired leaf in place.
[Deliver a node's materials](../../operate/change-config.md#deliver-a-nodes-materials) lists when
it does.

## Admin kubeconfigs carry the group chalkos:cluster-admins

[`chalkctl kubeconfig`](../../reference/cli/chalkctl_kubeconfig.md) writes an admin kubeconfig from
the secrets file, for the cluster endpoint. Its client certificate is in the group
`chalkos:cluster-admins`, which chalkd's RBAC add-on binds to `cluster-admin`. It is valid for a
day unless `--ttl` says otherwise. The group is used instead of `system:masters` because RBAC can
take a group's access away, which it cannot do for `system:masters`.
[Get a kubeconfig](../../kubernetes/bootstrap.md#get-a-kubeconfig) describes its flags.

## A rotation replaces the Kubernetes CAs and keys

[`chalkctl rotate`](../../reference/cli/chalkctl_rotate.md) rotates three Kubernetes kinds in the
same four phases as the OS CA, accept, switch, refresh and finish, which
[A rotation replaces a CA in four phases](../node/certificates.md#a-rotation-replaces-a-ca-in-four-phases)
explains:

- `cas` replaces the Kubernetes, front-proxy, etcd and kubelet serving CAs. The kubelets
  request new serving certificates, which the new kubelet serving CA signs. The rotation pauses
  after the accept and the refresh phases.
- `serviceAccountKey` replaces the key that signs service-account tokens. It pauses after the
  refresh.
- `encryptionKey` replaces the key that encrypts Secrets in etcd. The refresh rewrites every
  encrypted object under the new key. It pauses after the refresh.

The finish has guards. A service-account key is removed only once the cluster's token lifetime and
a minute for clock skew have passed after every control plane applied the switch. The lifetime is
`serviceAccount.maxTokenExpirationSeconds` of the `Cluster` document, one hour by default. The API
server caps every token at it and runs with `--service-account-extend-token-expiration=false`.
Otherwise it would give the tokens of projected volumes, which ask for 3607 seconds by default, a
lifetime of a year whenever the cap allows 3607 seconds. With the cap in force, every token the old
key signed has expired by the time the guard passes, and the kubelets, which renew a token at 80%
of its lifetime, have replaced the tokens of running pods. `--now` removes the key earlier and
refuses the tokens not renewed yet. An encryption key is removed only once every control plane runs
on the files that encrypt with the new key and etcd then holds no object encrypted with the old
one.

A kubeconfig holds the CA certificates it verifies the API server with, and a rotation cannot reach
it. Kubeconfigs from before a `cas` rotation stop verifying the API server at the switch
and are refused at the finish. Kubeconfigs issued after the accept phase carry both CAs and keep
working through the rotation and after it. They still trust the old CA after the finish, so whoever
holds the old CA's key could pose as the API server to them, until they are issued again.

Rotating `cas` is also how a leaked kubeconfig is revoked, and it retires every other
kubeconfig of the old CA. The default validity of a day limits how long a leak matters.
[Rotate the Kubernetes CAs and keys](../../kubernetes/rotate-kubernetes-cas.md) gives the steps.

## Revocation reaches Kubernetes through retired names

The revocation lists are core: chalkd on every node enforces them, as
[Revocation lists refuse certificates by name](../node/trust.md#revocation-lists-refuse-certificates-by-name)
describes. The Kubernetes API server reads neither list: it accepts a kubelet client certificate of
the Kubernetes CA until the certificate expires. The Kubernetes flavor therefore takes part in a
revocation only for a retired name, through its built-in hook `revoke`, and a cutoff leaves the
API server as it was.

### A cutoff leaves the kubelet's client certificates valid

A cutoff refuses the node's old node certificate on every chalkd, so the old machine can renew
nothing through a control plane: the `issue-node-certificate` hook never runs for a caller the
cutoff refuses. The machine's kubelet client certificate is signed by the Kubernetes CA, and the
API server accepts it until it expires. `chalkctl node revoke` says so, with the latest time such
a certificate can expire, the cutoff plus the kubelet client certificate's lifetime:

```text
chalkctl: warning: cluster lab (kubernetes): a time cutoff can't block kubelet client certificates by name; w1's kubelet client certificates issued before the cutoff stay valid at the API server until they expire (at most 2027-12-04T09:14:00Z). If w1 may be compromised, rotate the Kubernetes CAs: chalkctl rotate lab/cas
```

The name stays usable, so a node reinstalled under it gets a new kubelet client certificate and
registers its Node again. A cutoff therefore fits a machine that is reinstalled. A rotation of the
cluster's `cas` ends the old kubelet client certificates, but not a kubelet that renewed through
the API server's certificate signing requests while the old CA still verified, which a node may do
for its own name. A machine that may be compromised therefore leaves under a retired name.

### A retired name's kubelet can write nothing

`chalkctl node revoke --retire` has the first control plane that answers run the hook `revoke`
with the name. The control plane adds the name to the ConfigMap
`kube-system/chalkos-revoked-nodes`, applies the API server's admission policy again and deletes
the name's Node:

```text
kubernetes (lab): revoke on cp1: w1 added to the admission-policy list; its Node deleted
```

The list takes effect in two places:

- The ValidatingAdmissionPolicy `chalkos-revoked-nodes` denies every create, update, delete and
  connect by the user `system:node:<name>` of a retired name, on subresources too. The kubelet can
  neither register its Node again nor request a new client certificate:
  `nodes "w1" is forbidden: ValidatingAdmissionPolicy 'chalkos-revoked-nodes' with binding 'chalkos-revoked-nodes' denied request: node w1 is retired`.
- chalkd's approver leaves the name's kubelet serving certificate requests pending.

A control plane lists the retired names in its status:

```text
retired names:
  w1
```

The policy takes no parameters. chalkd writes the retired names into the policy's CEL expression
itself, and the policy fails closed. Every control plane compares the ConfigMap's resource version
with the one it last applied the policy from, about every 10 seconds, and applies the policy again
when they differ or its last apply failed. So the policy follows a ConfigMap edited by hand within
about 10 seconds. The API server of the control plane that ran the hook denies the node's writes
within seconds, and the other control planes' API servers pick up the policy shortly after.

A hook that fails, because no control plane answers or its API server is down, leaves the
revocation pending in the secrets file. The cluster's next command, `chalkctl rotate` and
`chalkctl node prune-revoked` run it again first. In the meantime chalkd refuses the retired name
on every node that has received the new lists, since that part needs no control plane. A node that
was unreachable keeps its older lists, and accepts the name, until a later delivery reaches it.

Retired names are never dropped, so the list only grows. The API server compiles no expression
longer than 100,000 characters, so a control plane refuses a name that would make the policy's
list longer than 90,000: about 6,000 names of ten characters, or 350 names of 253 characters, the
longest Kubernetes allows. The refusal carries the reason
`kubernetes.chalkos.dev/REVOKED_LIST_FULL`, and `chalkctl status` warns once the list is more than
80% full:

```text
retired names:
  w1
  ...
  the list is 83% full; retired names are never dropped
```

### A retired name's reads and certificates stay valid

Retiring a name shuts out the kubelet's writes and the node's renewals. Beside the gaps that
[A node's access ends with its certificate](../node/security.md#a-nodes-access-ends-with-its-certificate)
lists for every node, it leaves these:

- The API server's admission sees writes alone. The kubelet can still read what every kubelet
  may: Services, Endpoints and EndpointSlices, and a few cluster-scoped kinds such as Nodes and
  RuntimeClasses. The Secrets and ConfigMaps of the pods bound to the node stay readable until the
  pod garbage collector deletes those pods, shortly after their Node is gone.
- A control plane's disk holds the Kubernetes CA's key beside the node CA's. Rotating `os-ca`,
  the cluster's `node-ca` and its `cas` cuts off a former control plane, or a stolen copy of its
  disk. Its etcd and front-proxy certificates, and any kubelet serving certificate it signs with
  the kubelet serving CA's key, stay valid until the `cas` rotation has finished.
- A cluster-admin can edit or delete the ConfigMap and the policy with kubectl. The policy
  follows the ConfigMap within about 10 seconds. An edited or deleted policy stays so until the
  ConfigMap changes or chalkd restarts. The secrets file's list stays the authority for chalkd,
  and `chalkctl node revoke <name> --retire` adds a missing name again.
- The cluster registry refuses a revoked or retired certificate with HTTP 403 by the lists of the
  node's `trust.json`. It reads them when it starts, and its unit restarts when chalkd replaces the
  file, so a registry node that has not received the new lists still serves the certificate.

## The cluster registry serves the node certificate

The [cluster registry](overview.md#the-cluster-registry-serves-images-from-the-control-planes)
serves HTTPS, TLS 1.3 at least, with the node's node certificate, which names the node's static
addresses. Its endpoints are such addresses, so containerd and chalkctl verify an endpoint by the
OS CA, as they verify chalkd.

chalkos-registry runs as a user of its own, which cannot read STATE. systemd hands it copies of
`/state/chalkd/node.pem` and `/state/chalkd/ca.crt` as credentials of its unit, and the registry
reads them once as it starts. A path unit watches both files. When chalkd renews the node
certificate, or a rotation changes the OS CAs, it restarts the registry, which then serves the new
certificate. containerd passes over the endpoint to the next one while it restarts.

The registry takes a client certificate when the client offers one, and checks it per request:

- A pull, any GET or HEAD request, the catalog included, needs a certificate of the OS CA: a
  node's or a client file's of any role. containerd presents the node certificate, which the
  `hosts.toml` of each mirrored host names as `client` beside the OS CAs as `ca`, and reads both
  files again for every pull, so a renewed node certificate takes effect at the next pull
  without a restart of containerd. The registry drops an `Authorization` header from a read, so
  credentials containerd sends along mean nothing there.
- Every other request needs a client certificate of the admin role: a push, a delete, and
  garbage collection through `POST /chalkos/v1/gc`. The registry verifies the certificate against
  the OS CAs again at the time of each request, after the handshake did, and reads its role as
  chalkd does. A certificate the node CA issued is a node's, whatever its Organization, so no node
  writes.

A client certificate that does not verify against the OS CAs fails the TLS handshake, before any
request. A request without a certificate, or with one that no longer verifies when the request
comes, such as one that expired on a kept connection, gets 401; a write with a certificate of
another role gets 403. The message of a refused read starts with
`reading the registry needs a certificate of the OS CA`, that of a refused write with
`writing to the registry needs a client certificate of the admin role`. `chalkctl registry list`
reads with the client file or the secrets file like any other command. `chalkctl registry push`,
`delete` and `gc` authenticate with the one-hour admin certificate chalkctl issues from the secrets
file, or with an admin client file.

## Limits

- Nothing revokes a single kubeconfig. It works until its certificate expires or the Kubernetes CA
  is rotated.
- The approver of kubelet serving certificates checks a request against the addresses the Node
  object lists. A kubelet reports those addresses itself. The approver refuses the cluster's
  addresses and names and those of the other nodes, but a node can still claim an unused address
  of its network. Only the API server trusts such a certificate, when it connects to a kubelet.
- A control plane holds every Kubernetes CA key. Taking one over gives full access to the
  cluster's Kubernetes.

## Related pages

- [Certificates](../node/certificates.md): the OS CA, the node CA and how a rotation runs.
- [Certificates](../../reference/certificates.md) in the reference: every CA and certificate with
  its lifetime.
- [The control plane](control-plane.md): the static pods that run on these certificates.
- [Security model](../node/security.md): what a node's certificates grant and how its access ends.
- [Add and remove nodes](../../operate/add-remove-nodes.md#revoke-a-nodes-old-certificates): revoking a node and retiring its name.
- [Rotate the Kubernetes CAs and keys](../../kubernetes/rotate-kubernetes-cas.md).

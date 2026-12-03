---
title: "Kubernetes"
description: "The components of each node type, the flags chalkos refuses, the add-ons it applies and the Kubernetes status states"
---

# Kubernetes

This page is for operators of a cluster with the Kubernetes flavor who read a node's units and pods,
a refusal of `chalkctl validate` or the Kubernetes line of `chalkctl status`. It lists what runs
on each type of node, the flags chalkos refuses in `extraArgs` and `kubeletExtraArgs`, the
objects the control planes apply and the states of the Kubernetes line.
[How Kubernetes runs on a node](../how-it-works/kubernetes/overview.md) explains the mechanism.

## Components by node type

`spec.type` of a node's `Node` document sets its type.

| Type | Runs |
| --- | --- |
| `controlplane` | containerd, the kubelet, and etcd, the API server, the controller-manager and the scheduler as static pods |
| `worker` | containerd and the kubelet |
| none, on an image without Kubernetes | No Kubernetes at all; the image leaves it out |

## Protected API server flags

`extraArgs.kube-apiserver` of the `Cluster` document refuses every flag chalkos sets on the API
server, also spelt with `_` for `-`. These flags set who may do what, which certificates and keys
the API server trusts, where it finds etcd and the kubelets, its service range and how long
service-account tokens live.

| Flag | chalkos sets |
| --- | --- |
| `anonymous-auth` | Left out: anonymous requests reach only `/livez`, `/readyz` and `/healthz`, through the authentication configuration |
| `authentication-config` | The API server's authentication configuration, which chalkos writes |
| `authorization-mode` | `Node,RBAC` |
| `enable-bootstrap-token-auth` | `false` |
| `client-ca-file` | The Kubernetes CA |
| `kubelet-certificate-authority` | The kubelet serving CA |
| `requestheader-client-ca-file`, `requestheader-allowed-names`, `requestheader-*-headers`, `requestheader-extra-headers-prefix` | The front proxy CA and its client |
| `service-account-issuer`, `service-account-key-file`, `service-account-signing-key-file` | The issuer below the cluster domain and the service account key |
| `service-account-max-token-expiration`, `service-account-extend-token-expiration` | `serviceAccount.maxTokenExpirationSeconds` of the `Cluster` document, and `false`, so no token outlives the cap |
| `encryption-provider-config` | The encryption of Secrets in etcd |
| `advertise-address`, `secure-port`, `service-cluster-ip-range`, `allow-privileged` | The node's address, port 6443, the service range and `true` |
| `etcd-*`, `kubelet-client-*`, `proxy-client-*`, `tls-cert-file`, `tls-private-key-file` | The node's etcd member and the API server's certificates |

Three flags chalkos sets take your value: `kubelet-preferred-address-types`, `profiling` and
`tls-min-version`. Every flag chalkos does not set, such as `v`, `audit-log-path` or
`feature-gates`, passes as well.

`enable-admission-plugins` adds its plugins to chalkos's `NodeRestriction`, so
`enable-admission-plugins: PodSecurity` runs the API server with
`--enable-admission-plugins=NodeRestriction,PodSecurity`. `disable-admission-plugins` must not name
`NodeRestriction`, which keeps each kubelet to its own Node and pods, or
`ValidatingAdmissionPolicy`, which runs the revoked nodes' policy.

## Protected kubelet flags

`kubeletExtraArgs` of a `Node` document refuses these flags, also spelt with `_` for `-`. They set
where the kubelet finds its configuration, credentials, credential provider and static pods, the
node's name, addresses, provider ID, labels and taints, and who may use the kubelet's API. A
refused `node-labels` or `register-with-taints` names the `Node` document's `labels` and `taints`
instead, and a refused `provider-id` names its `providerID`.

- `anonymous-auth`
- `authentication-token-webhook`
- `authorization-mode`
- `bootstrap-kubeconfig`
- `cert-dir`
- `client-ca-file`
- `config`
- `config-dir`
- `hostname-override`
- `image-credential-provider-bin-dir`
- `image-credential-provider-config`
- `kubeconfig`
- `node-ip`
- `node-labels`
- `pod-manifest-path`
- `provider-id`
- `read-only-port`
- `register-with-taints`
- `rotate-certificates`
- `tls-cert-file`
- `tls-private-key-file`

A kubelet flag's name and value also hold no whitespace, quotes, control characters or
backslashes, because the flags reach the kubelet through an environment file that systemd splits
at whitespace and strips quotes from.

## Conflicting API server flags

The API server refuses to start with these flags next to flags chalkos sets, so
`extraArgs.kube-apiserver` refuses them too.

| Flags | Conflict with |
| --- | --- |
| `oidc-issuer-url`, `oidc-client-id`, `oidc-ca-file`, `oidc-username-claim`, `oidc-username-prefix`, `oidc-groups-claim`, `oidc-groups-prefix`, `oidc-signing-algs`, `oidc-required-claim` | `authentication-config` |
| `authorization-config`, `authorization-policy-file`, `authorization-webhook-config-file` | `authorization-mode=Node,RBAC` |
| `admission-control` | `enable-admission-plugins` |
| `service-account-signing-endpoint` | `service-account-signing-key-file` and `service-account-key-file` |

## Add-ons

A bootstrapped control plane applies these objects in this order, with server-side apply as field
manager `chalkd`. chalkd renders the first four from the node's cluster.

| Order | Objects |
| --- | --- |
| 1 | RBAC: `chalkos:cluster-admins` binds the group `chalkos:cluster-admins` of admin kubeconfigs to `cluster-admin`; `chalkos:selfnodeclient` lets kubelets renew their own client certificates; `chalkos:apiserver-kubelet` gives the API server access to the kubelets |
| 2 | kube-proxy, as a DaemonSet in nftables mode |
| 3 | The pod network: flannel, unless `chalkos.cni.provider` is `none` |
| 4 | CoreDNS, at the primary family's address of `dnsIPs` |
| 5 | The objects of the `Addon` documents: each document's `spec.objects` in their order, and the documents in the order of their names |

The admission policy `chalkos-revoked-nodes` is not among these objects. A control plane applies it
whenever the list of revoked nodes changes.

## Kubernetes status states

The Kubernetes line of `chalkctl status` names the node's kind and one of these states.

| State | Meaning |
| --- | --- |
| `no share` | The node holds no Kubernetes share yet; it gets one at install or with `chalkctl config apply --kubernetes-share` |
| `preparing` | The preparation of the node's addresses, certificates and kubelet flags runs |
| `waiting for the cluster at <endpoint>; bootstrap only the first control plane of a new cluster` | A control plane that found no cluster to join yet |
| `joining the cluster at <endpoint>: <step>` | A join that runs, with its step or its last error |
| `bootstrapped` | A control plane that is an etcd voter, by bootstrap or join |
| `bootstrapped: <problem>` | A control plane whose etcd member belongs to another cluster than the other control planes' members |
| `joined` | A worker |
| `joined: <problem>` | A worker whose Node lacks a pod range of one of the cluster's families |
| `preparation failed: <reason>` | The preparation stopped, for example because no address matched |
| `left etcd; reinstall the node to join the cluster again` | A control plane after `chalkctl etcd leave` |
| `etcd data missing: restore etcd or reinstall the node` | A bootstrapped control plane whose etcd data is gone, as after VAR was lost |

After the state, the line shows whether the node's Node is Ready. A control plane adds its VIP
role, `vip holder` or `vip standby`, and `control plane current` when its API server and etcd
serve the current certificates and the API server answers ready.

Sources: `pkg/kubernetes/cluster.go`, `pkg/kubernetes/manifests/manifests.go`,
`pkg/kubernetes/addons/addons.go`, `pkg/chalkd/flavors/kubernetes/status.go`,
`pkg/chalkd/flavors/kubernetes/join.go` and `modules/node/kubernetes`.

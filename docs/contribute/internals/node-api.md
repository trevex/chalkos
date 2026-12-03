---
title: "The node API in code"
description: "Where the node API and the flavors' APIs are defined, how chalkd serves them and where their permissions live"
---

# The node API in code

[chalkd checks the role of every request](../../how-it-works/node/security.md#chalkd-checks-the-role-of-every-request) explains the API's roles; this page maps the API to the code.

## Four proto files define the APIs

The API is defined in four files below `api/chalkos/`:

| File | What it holds |
| --- | --- |
| `node/v1/node.proto` | NodeService, which every image serves. |
| `kubernetes/v1/kubernetes.proto` | The Kubernetes flavor's API. |
| `router/v1/router.proto` | The router flavor's API. |
| `check/v1/check.proto` | What chalkd and an image's checker exchange. No client calls it, and the API reference leaves it out. |

`buf generate` writes the Go code below `pkg/api/`. Comments in the proto files become the
[Node API](../../reference/api.md) page, so they are written for users.

chalkd serves NodeService over Connect on TCP port 50000 with mutual TLS. It mounts the service of each
flavor plugin it is built with beside it.

## Each method has a permission entry

One table per API says which client role may call a method, and in which mode. NodeService's is
`permissions` in `pkg/chalkd/server.go`. Each flavor plugin has its own `Permissions`, such as that
of `pkg/chalkd/flavors/kubernetes`.

```go
nodev1connect.NodeServiceInfoProcedure: {Modes: rpc.AnyMode, Role: pki.RoleReader},
kubernetesv1connect.KubernetesServiceBootstrapProcedure: {Modes: rpc.NormalOnly, Role: pki.RoleAdmin},
```

A new method needs an entry there, because the authoriser refuses a method without one. For a
method of a flavor the image lacks, the authoriser answers `UNIMPLEMENTED` before it checks the
mode. A handler of a flavor's method therefore runs only on a node in normal mode whose image
carries that flavor. It does not check for a missing flavor itself.

One check sits outside the tables. `Upgrade` needs the admin role when its header carries config
or a fallback secret, as `ApplyConfig` does. The table cannot see the header, so `Upgrade` checks
the role itself.

## Fencing tokens order the executors

A call that changes a node in normal mode carries a fencing token in the `chalkos-fence` header,
such as `lab/43`: the cluster its executor runs and a generation, where higher is newer. chalkd
keeps the newest token it accepted in `chalkd/fence.json` on STATE. The authoriser checks a call's
token after its role:

| Node holds | Call carries | Result |
| --- | --- | --- |
| nothing | nothing | admitted |
| nothing or `lab/42` | `lab/43` | `lab/43` stored, then admitted; a failed write refuses the call |
| `lab/43` | `lab/43` | admitted |
| `lab/43` | `lab/42` | `FAILED_PRECONDITION`, `chalkos.dev/STALE_FENCE` |
| `lab/43` | nothing | `FAILED_PRECONDITION`, `chalkos.dev/FENCE_REQUIRED` |

`Fenced` in `rpc.Permission` marks the procedures, and a flavor plugin marks its own. Reads,
maintenance mode and the console's socket are never fenced. `NodeService.Fence` raises the fence
without changing anything else, and `Status.fence` reports it. An install writes the installing
call's token to the new STATE.

Only generations order tokens. The cluster name is a label: chalkd keeps it for messages, and
chalkctl names its run file after it. A node that holds `lab/43` admits `staging/44` and then
holds `staging/44`, so its stored cluster changes.

A call is checked when it is admitted and again before it changes anything; once it has begun
changing the node, it finishes. The second check matters because a call may wait. Say `lab/5`
sends `ApplyConfig` while another change holds chalkd's lock. `lab/6` arrives, raises the fence,
and runs first. Once `lab/5`'s call takes the lock, the check refuses it with `STALE_FENCE`, and it
changes nothing. The authoriser keeps the newest token in memory, next to the file, and puts the
check on the call's context. A handler calls it once it holds the lock that serialises its changes:

```go
func (p *Plugin) EtcdLeave(ctx context.Context, req *kubernetesv1.EtcdLeaveRequest) (*kubernetesv1.EtcdLeaveResponse, error) {
	p.node.Changes().Lock()
	defer p.node.Changes().Unlock()
	if err := rpc.FenceStill(ctx); err != nil {
		return nil, err // STALE_FENCE, or FENCE_REQUIRED for a call admitted without a token
	}
	// ...
}
```

`rpc.FenceStill` passes calls that were not admitted by a token, such as the console's. `Upgrade`
checks once more before it activates the image it wrote: refused then, the image and its config
stay staged, and `ActivateImage` can activate them later. That includes an `ActivateImage` of the
same root hash from a newer executor, which then activates the config the stale executor sent. A
newer executor that did not stage the image itself first sends its config for it, with `Upgrade`
and `stage_only` or with `ApplyConfig` and `staged`, so the node activates that config. A call
without a token, admitted while the node held no fence, is refused with `FENCE_REQUIRED` when a
fence was raised while it waited.

`DrainNode` of the Kubernetes flavor waits for pods for minutes, and checks the token before each
round of evictions. A drain whose executor was replaced stops with `STALE_FENCE` and leaves the
node cordoned.

### Fences are per node

Each node keeps its own fence, and nothing spreads a token from one node to another. An executor
fences, before it acts, every node it may act through and every node its cluster-level effects
reach: for Kubernetes, every control plane it may send `DrainNode`, `RevokeNode` or an etcd call
to, and every node whose membership or workloads those calls change. A node it never fenced still
admits the older executor.

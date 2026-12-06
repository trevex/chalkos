---
title: "The node API in code"
description: "Where the node API is defined, how chalkd serves it and a flavor's API, and where their permissions live"
---

# The node API in code

[chalkd checks the role of every request](../../how-it-works/node/security.md#chalkd-checks-the-role-of-every-request) explains the API's roles; this page maps the API to the code.

## Three proto files define the APIs

The API is defined in three files below `api/chalkos/`:

| File | What it holds |
| --- | --- |
| `node/v1/node.proto` | NodeService, which every image serves. |
| `hook/v1/hook.proto` | HookService, which runs a flavor's hooks, and what chalkd and a hook program exchange. |
| `check/v1/check.proto` | What chalkd and an image's checker exchange. No client calls it, and the API reference leaves it out. |

`buf generate` writes the Go code below `pkg/api/`. Comments in the proto files become the
[Node API](../../reference/api.md) page, so they are written for users.

chalkd serves NodeService and HookService over Connect on TCP port 50000 with mutual TLS. A flavor
with an API of its own defines it in its own repository and serves it through its chalkd plugin;
chalkd mounts the service of each flavor plugin it is built with beside its own.

## Each method has a permission entry

One table per API says which client role may call a method, and in which mode. NodeService's is
`permissions` in `pkg/chalkd/server.go`. Each flavor plugin has its own `Permissions`.

```go
nodev1connect.NodeServiceInfoProcedure:        {Modes: rpc.AnyMode, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
nodev1connect.NodeServiceApplyConfigProcedure: {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true, Unfenced: dryRunRequest},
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
| `lab/43` from `chalkctl/alice@x1#3f9a` | `lab/43` from `chalkctl/alice@x1#3f9a` | admitted |
| `lab/43` from `chalkctl/alice@x1#3f9a` | `lab/43` from another executor, or without `chalkos-executor` | `FAILED_PRECONDITION`, `chalkos.dev/STALE_FENCE` |
| `lab/43` | `lab/42` | `FAILED_PRECONDITION`, `chalkos.dev/STALE_FENCE` |
| `lab/43` | nothing | `FAILED_PRECONDITION`, `chalkos.dev/FENCE_REQUIRED` |

An equal token passes only from the executor that sent it first, named by the `chalkos-executor`
header. Two executors that read the same fences take the same generation, and without this rule
both would run. The first to reach a node holds the generation there, and the other is refused:

```text
fence lab/43 is held by chalkctl/alice@x1#3f9a, which node1 accepted at 2026-12-02T10:44:31Z; take a newer one
```

A call without the header never matches, so a tool that calls `NodeService.Fence` or any other
fenced procedure sends an executor of its own, unique to each of its runs. chalkctl appends a random
suffix to `chalkctl/<user>@<host>` for each invocation.

`Fenced` in `rpc.Permission` marks the procedures, and a flavor plugin marks its own.
`Permission.Unfenced` exempts the requests of a fenced procedure that change nothing: an
`ApplyConfig` dry run is admitted without a token, or with any token, and leaves the fence as it
was. The authoriser admits such a procedure's calls once it has read the request. Reads,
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
func (p *Plugin) Backup(ctx context.Context, req *acmedbv1.BackupRequest) (*acmedbv1.BackupResponse, error) {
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

A call that waited while the console cleared the fence passes the check, and chalkd does not store
its token again: the node holds no fence until the next call that carries one.

A flavor's method that waits for minutes, such as a drain of the node's workloads, checks the token
before each round of work. A drain whose executor was replaced then stops with `STALE_FENCE` and
leaves the node as the last round left it.

### Fences are per node

Each node keeps its own fence, and nothing spreads a token from one node to another. An executor
fences, before it acts, every node it may act through and every node its cluster-level effects
reach: for a flavor with coordinators, every coordinator it may send a hook call or a flavor's
method to, and every node whose membership or workloads those calls change. A node it never fenced still
admits the older executor.

### A fence nobody can satisfy

chalkd refuses every fenced call while `chalkd/fence.json` cannot be read, and the error names the
file:

```text
read the fence: /state/chalkd/fence.json: unexpected end of JSON input; w2 refuses every
change until the console's "Clear the fence" action removes /state/chalkd/fence.json
```

The way out is physical access. The console's **Clear the fence** action calls
`Fence` with `clear: true` on the console's socket, which removes the file, readable or not. chalkd
refuses `clear` from anywhere else with `PERMISSION_DENIED`. The authoriser admits such a call
first, so a newer token it carries raises the fence before the refusal. The same action recovers a
node whose fence belongs to an executor that no longer exists, such as a lost laptop's.

The console offers the action only while the image allows the console's actions. An image built
with `chalkos.console.actions.enable = false`, or without the console, has no way to clear the
fence: maintenance mode is the installer's, and an installed node never runs it. The error says
so:

```text
read the fence: /state/chalkd/fence.json: unexpected end of JSON input; w2 refuses every
change until it is reinstalled from the installer, as its image turns off the console's action
that removes /state/chalkd/fence.json
```

[Reinstall a node on its machine](../../operate/add-remove-nodes.md#reinstall-a-node-on-its-machine)
gives the steps; everything on the node's disks is lost.

A client sets the token once on its context, and every call made with that context carries the
header:

```go
ctx = client.WithFence(ctx, client.Fence{Cluster: "lab", Generation: 44, Executor: "acme-tool#" + runID})
_, err := conn.Reboot(ctx, &nodev1.RebootRequest{})
if client.IsReason(err, reason.StaleFence) {
	// another executor took over the cluster; stop
}
```

## HookService runs a flavor's hooks

`HookService.Run` runs one hook of the image's hook table, `/etc/chalkos/hooks.json`. The handler
is `hookService` in `pkg/chalkd/hooks.go`. Its permission sits in `Server.gates`, not in
`permissions`, because it reads the hook table: normal mode only, the reader role, the console
allowed, and fenced, with `Unfenced` set for the running image's read hooks and for a hook the
table lacks, which `Run` refuses. A read hook is admitted without a token. A write hook and a
staged call are fenced as every change is: they need a token while the node holds a fence, and
pass without one while it holds none. A staged call is fenced whatever its hook does, as its hook
is the staged image's, whose effect the authoriser does not read. Each hook declares its own role in the
table, `operator` unless it says otherwise. `Run` checks that role itself, as `RunDiagnostic`
checks a diagnostic's. The console passes every role.

The authoriser checks the role once before it admits a fenced call's token, so a caller that may
not run the hook cannot raise the node's fence with it: the hook's role from the running image's
table, or `operator` for a staged call, whose hook's role it does not read.

`Run` handles a call in this order:

1. It finds the hook in the table and checks the caller's role.
2. For a write hook, it checks the fence again, reserves the run's step, so a second call of the
   step waits until the first has recorded its result, and looks for a recorded result. A result
   file that cannot be read fails the call with `INTERNAL`, as the step may have run.
3. It checks the arguments against the hook's schema.
4. For a write hook, it takes the node's change lock, the one `ApplyConfig`, upgrades and
   rollbacks hold, and keeps it until the hook answers, so no delivery changes the node under the
   hook. While another change holds the lock, it answers `RESULT_RETRY` after 5 seconds, naming the
   change, without running the hook or recording a result.
5. It checks the fence once more, just before the hook starts, and refuses the call with the
   fence's reason when a newer token was admitted meanwhile. It runs the hook: a built-in hook in chalkd's process, a program as a transient unit
   ([Hook units](sandbox.md#hook-units)). A staged call holds the lock of upgrades while it runs,
   so the inactive slot stays as it is, and leaves the node's other changes free.
6. It checks the answer: it came within the hook's timeout, a result is given and is one of
   `RESULT_OK`, `RESULT_RETRY` and `RESULT_DENIED`, `RESULT_RETRY` has a delay, a `RESULT_DENIED` reason
   is one the hook declares, and the facts match their schema. A reason without a domain gets the
   flavor's name as its domain.
7. For a write hook, it records a final result before it answers, and releases the step.

While the hook runs, chalkd writes each line of its log to the journal
([Logs of hooks and command facts](sandbox.md#logs-of-hooks-and-command-facts)). chalkd passes on
the log, the message, the facts and the reason's metadata as the hook gave them, and records them
so, so a hook must not put a secret in any of them.

A write hook's call names its run and step, each at most 238 bytes once path-escaped, so the temporary file a result is written to fits a
file name. chalkd keeps
a final result, `RESULT_OK` or `RESULT_DENIED` but not `RESULT_RETRY`, with the hook's name in
`<STATE>/hooks/results/<run>/<step>.json`. A later call of the same hook, run and step gets that
result with `replayed` set, and the hook does not run again; a call of another hook for that step
is refused with `HOOK_ARGS`. This
covers an executor that lost an answer and asks again. chalkd removes results older than 7 days
when it starts and once a day after that, and the run directories they leave empty unless a result
is being written into one.

These reasons tell a caller's mistake from a hook's failure. All are `chalkos.dev` reasons:

| Reason | Code | When |
| --- | --- | --- |
| `HOOK_ARGS` | `INVALID_ARGUMENT` | The image declares no such hook, the arguments do not match its schema, the call ID is malformed, or a write hook's run and step are missing, too long, or hold another hook's result. The hook did not run. |
| `HOOK_FAILED` | `INTERNAL` | The hook ran and failed: its program exited non-zero, ran past its timeout or answered after it, printed no response or more than one, or answered against its schema. The metadata names the call ID, whose journal holds the hook's log. |
| `DELIVERY_BUSY` | `ABORTED` | `ApplyConfig` or `Install` only: the image's delivery check answered `RESULT_RETRY`. Nothing changed. The metadata names the hook and `retryAfter`, a Go duration after which the caller delivers again. |

A hook that answers `RESULT_DENIED` has not failed. The call succeeds, and the answer carries the
reason and the last lines of the hook's log.


## The contract carries the orchestration

`Contract` (`pkg/chalkd/contract.go`) serves the image's `orchestration.json` and `hooks.json` as
bytes, empty when the image has none, and `descriptor_digest`, the SHA-256 of both files in that
order, which `orchestration.Digest` computes for chalkd and the SDK alike. With
`ContractRequest.staged` it serves the contract of the image staged in the inactive slot: under the
Server's lock, as `GetConfig` reads a staged slot, it reads the schemas, `os-release`, the flavor
file, the two files and the flavor's facts from the staged image's store through
`imageSlots.Read`. Without a staged image the call is `NOT_FOUND`.

`LogsRequest.call_id` streams the lines of one hook call: `journalArgs` matches
`CHALKOS_CALL_ID=<id>` instead of a unit, after `Logs` checked the ID is 8 to 32 lower-case hex
digits, so no other journalctl argument can pass through it. `chalkctl node hook` chooses the call
ID itself and follows the call's lines while it calls `HookService.Run`: chalkd answers `Logs`
once the call has a line, and journalctl starts at the boot's first line, so none is missed. It
stops at the line chalkd ends every call with.

A flavor of hook programs alone has no chalkd plugin. `flavor.NewRegistry` takes whether the image
declares hooks, from `/etc/chalkos/hooks.json`, and serves such an image with no active plugin;
`Registry.Flavor` still names its flavor, which `Info` and `Contract` report.

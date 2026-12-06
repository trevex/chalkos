---
title: "Write a hook"
description: "Write a flavor's gates, actions and checks as a Go hook program, and test it with the conformance kit"
---

# Write a hook

This page is for a flavor author whose cluster needs more than reboots in order: a gate that waits
until a replica has caught up, an action that moves a leader away from a node before it reboots,
a check that reports the cluster's health. At the end the flavor has a hook program written in Go
with `pkg/hook`, and a test that checks the program keeps the hook protocol. The examples use a
database flavor, `acmedb`, whose nodes run one leader and replicas.

## What a hook is

A hook is one step of a flavor's orchestration that the flavor writes itself:

| Hook | What it does | Example |
| --- | --- | --- |
| gate | waits until something holds, or refuses | a replica has caught up with the leader |
| action | changes something | move the leader away from a node |
| facts | reports values a later step reads | which node leads |
| health | reports whether the cluster or a node is healthy | every replica is connected |
| plan | lists the steps a change takes | the order to upgrade the nodes in |

chalkd runs every hook on a node, through `HookService.Run` of the
[hook API](../reference/api.md#hookservice). A hook is built in or a program. A built-in hook is
Go code in chalkd's flavor plugin and runs in chalkd's own process. A hook program ships in the
image, and chalkd starts it once per call in a transient systemd unit. Both are written with the
same Go package, `pkg/hook`.

Each hook declares its effect:

- A read hook only reads: gates, facts, health and plan hooks. A caller may run it any number of
  times.
- A write hook may change something: actions. A call of a write hook carries the run's fence, so
  a caller that lost the run cannot act. chalkd runs a write hook under the node's change lock, so
  no delivery changes the node while it runs, and answers `RESULT_RETRY` itself while a delivery
  holds the lock. chalkd keeps a write hook's final answer per run and step for 7 days, and answers
  a repeated call with it without running the hook again. Keep a write hook short: a long one
  holds off the node's deliveries and answers `RESULT_RETRY` until it is done.

Every call ends with one of three results:

| Result | Meaning | What the caller does |
| --- | --- | --- |
| `RESULT_OK` | done, with facts a later step may read | continues |
| `RESULT_RETRY` | not done yet | calls again after `retryAfter` |
| `RESULT_DENIED` | the run must not go on, for a declared reason | stops the run and shows the reason |

A hook that fails, such as a program that exits with an error, gives none of these. chalkd answers
the call with an error, and the run stops at that step until the operator resumes it.

## The protocol

chalkd writes one `ProgramRequest` as JSON to the program's standard input. Here it asks the
`leader-transfer` hook to move the leader away from `db-1` before `db-1` reboots:

```json
{"apiVersion":"hook.chalkos.dev/v1","method":"METHOD_RUN","callId":"7f3a91c2",
 "deadline":"2026-12-04T09:41:33Z","self":"db-1",
 "run":{"hook":"leader-transfer","cluster":"db-a","run":"db-a-20261204-3",
        "step":"upgrade/db-1/beforeReboot/leader-transfer","target":"db-1",
        "args":{"away":"db-1"},"attempt":3}}
```

`self` is the node the program runs on and `target` the node the hook is about. `attempt` counts
the calls of the same step, from 1. `peer` names the client whose call runs the hook, as chalkd
verified its certificate: its `role`, `commonName`, `dnsNames`, `ipAddresses`, `fingerprint` and,
for another node of the cluster, `cluster`. A hook of the `node` role reads it to learn which node
asks. A call on the console and chalkd's own calls, such as the node health hooks, carry no
`peer`. In Go, `hook.Call.Peer` holds it, nil without one. `method` is `METHOD_RUN` for a call of a hook and
`METHOD_DESCRIBE` for the program's description, which lists its hooks and their arguments.

The program writes exactly one `ProgramResponse` to standard output, as one JSON document, and
exits 0. This one says the transfer has started and is not done:

```json
{"run":{"result":"RESULT_RETRY","retryAfter":"2s","message":"transferring leadership from db-1"}}
```

Anything else on standard output makes the call fail. Logs go to standard error, one line each.
chalkd writes each line to the journal with the call's ID as soon as the hook writes it, and cuts a
line at 4 KiB. chalkd writes the line as it is and does not look for secrets in it, so a hook must
not log a password, a token or a key. The last 20 lines come back in the answer's `log_tail` when
the hook denies, and at the end of the error when it fails.

The exit status says how the call ended:

| Status | Meaning |
| --- | --- |
| 0 | The program wrote its response. |
| 1 | The hook failed or panicked. chalkd answers the call with an error. |
| 3 | The call's deadline passed before the hook started. |
| 64 | The program cannot serve the request: no JSON, another protocol version or a hook it lacks. |

A bad request exits 64, `EX_USAGE`, because Go exits 2 when a program crashes. A program ignores
fields of the request it does not know, so a newer chalkd can call it.

chalkd also sets these variables in the program's environment:

| Variable | Value |
| --- | --- |
| `CHALKOS_CALL_ID` | the call's ID in the journal, as `callId` |
| `CHALKOS_FLAVOR` | the image's flavor |
| `CHALKOS_HOOK` | the hook called |
| `CHALKOS_RUN`, `CHALKOS_STEP` | the run and step of the call |
| `CHALKOS_ATTEMPT` | the attempt, as `attempt` |

## Write one in Go

A hook's arguments and facts are Go structs. `pkg/hook` derives their JSON Schema from the types,
so the program's description always matches its code. This program has three hooks:

```go title="main.go"
package main

import (
	"context"
	"time"

	"github.com/trevex/chalkos/pkg/hook"

	"example.com/acmedb/client"
)

type awayArgs struct {
	Away string `json:"away"`
}

type leaderFacts struct {
	Leader string `json:"leader"`
}

func main() {
	hook.Serve(
		hook.Write("leader-transfer", leaderTransfer, hook.Timeout(5*time.Minute)),
		hook.Read("caught-up", caughtUp, hook.Reasons("LAGGING", "acmedb.example/WAL_CORRUPT")),
		hook.Read("facts", facts),
	)
}

// leaderTransfer moves leadership away from a node. It looks before it acts and answers RETRY
// until the transfer it started has finished.
func leaderTransfer(ctx context.Context, c hook.Call, a awayArgs) hook.Result[leaderFacts] {
	st, err := client.Status(ctx)
	if err != nil {
		return hook.Retry[leaderFacts](5*time.Second, "status: %v", err)
	}
	if st.Leader != a.Away {
		return hook.OK(leaderFacts{Leader: st.Leader}, "leader is %s", st.Leader)
	}
	if err := client.TransferLeadership(ctx, a.Away); err != nil {
		return hook.Retry[leaderFacts](5*time.Second, "transfer: %v", err)
	}
	return hook.Retry[leaderFacts](2*time.Second, "transferring leadership from %s", a.Away)
}

func caughtUp(ctx context.Context, c hook.Call, _ hook.None) hook.Result[hook.None] {
	lag, err := client.Lag(ctx)
	if err != nil {
		return hook.Retry[hook.None](5*time.Second, "lag: %v", err)
	}
	if lag > 1<<20 {
		return hook.Denied[hook.None]("LAGGING", "replication lag %d bytes", lag)
	}
	return hook.OK(hook.None{}, "caught up")
}
```

`client` stands for the database's own client library. `facts` is left out; it is written the
same way.

`hook.Serve` reads the request until standard input ends, calls the hook it names and writes the
response. A panic while the hook runs exits 1 with the panic and its stack on standard error.
`SIGTERM` cancels the hook's context. `hook.Serve` sets the process's `slog` default logger, and
with it the `log` package's output, to write JSON lines to standard error, so
`slog.Info("lag", "bytes", lag)` becomes a journal line with a `bytes` field. `c.Log`, the call's
logger, writes to the same place. A built-in hook of a chalkd plugin logs through `c.Log`, because
chalkd's default logger is not the call's: `c.Log.Info("lag", "bytes", lag)` works in both.

### Arguments and facts

The schema follows what `encoding/json` writes:

- Each field is required unless its `json` tag has `omitempty` or `omitzero`, or the field is a
  pointer.
- A nil slice, map or pointer is written as `null`, so the schema allows `null` for these fields
  unless `omitempty` or `omitzero` leaves them out. A pointer that `omitempty` leaves out when nil
  may still point to a nil slice or map, so `*[]string` with `omitempty` may be `null`.
- A type with a `MarshalText` method, such as `time.Time` or `netip.Addr`, is a string. A
  `[]byte` is a base64 string.
- An `any` field accepts any JSON value, `null` included. Use it for values whose shape the hook
  doesn't know, such as the `spec` of a document a plan hook is given.
- An embedded field, a type that contains itself, a type with its own `MarshalJSON` and the
  `string` tag option have no schema. Writing a hook with one panics.

A call with an unknown argument, a value of the wrong type or a `null` the schema does not allow
fails before the hook runs. Facts travel as JSON numbers, which hold an integer exactly only up
to ±2^53, so a hook that answers with a larger integer fact fails; give such a value as a string.
`hook.None` is the arguments or facts of a hook that takes or gives none.

Tag a string field `chalkos:"credential"` when it holds a password or a token:

```go
type loginArgs struct {
	User     string `json:"user"`
	Password string `json:"password" chalkos:"credential"`
}
```

The hook's description then lists `/args/password` among its credentials, so a client can hide
the value in what it shows. chalkd passes the value to the hook as it is, and writes the hook's
log, message and facts as the hook gave them: keep the value out of all three. A credential in a
list or a map is listed with `*` for any element, as `/args/users/*/token`. A `/` or `~` in a
field's name is escaped as `~1` or `~0`, as in any JSON pointer. Only arguments take the tag;
writing a hook whose facts have a credential field panics.

### Options

- `hook.Timeout(d)` bounds one call; `d` must be positive. Without it a call may run 30 seconds.
  A caller's own deadline can be shorter.
- `hook.Reasons(...)` lists the reasons the hook may deny with. A reason without a domain, as
  `LAGGING`, is in the flavor's domain: chalkd answers `acmedb/LAGGING`. A reason of another
  domain is written `domain/NAME`, as `acmedb.example/WAL_CORRUPT`. A hook that denies with a
  reason it does not list fails.

A hook's name is lower case, with digits and dashes, as `leader-transfer`; a reason's name is
upper case, as `LAGGING`. `hook.Retry` takes a positive delay. A hook that breaks one of these
rules is a bug in the program: writing it panics, or its call fails.

### Make write hooks safe to repeat

chalkd keeps a write hook's final answer, `RESULT_OK` or `RESULT_DENIED`, per run and step. A
`RESULT_RETRY` is not kept, so the next call runs the hook again. An answer lost on its way back,
when a node or the caller restarts, also runs the hook again. Write every action so that it first
checks whether its work is already done, as `leaderTransfer` checks who leads before it transfers
anything. A second call then reports the state the first one reached.

## Test it

`pkg/hook/hooktest` runs a built program as chalkd would and checks that it keeps the protocol:

- Its description lists the protocol version, unique hook names, an effect and a positive timeout
  for each hook, schemas that compile and credentials under `/args/`.
- It refuses a hook it lacks and input that is no JSON with exit status 64, a call past its
  deadline with exit status 3, and writes nothing on standard output for any of them.
- Each call you give answers the result you expect, with exactly one JSON document on standard
  output, facts that match the hook's schema and a declared reason when it denies.

Give `hooktest.Conform` the program's path and the calls to make:

```go title="hooks_test.go"
func TestConformance(t *testing.T) {
	hooktest.Conform(t, hooktest.Program{
		Path:  os.Getenv("ACMEDB_HOOKS"),
		Calls: []hooktest.Call{
			{Hook: "caught-up", Want: "RESULT_OK"},
			{Hook: "leader-transfer", Args: map[string]any{"away": "db-1"}, Want: "RESULT_OK"},
		},
	})
}
```

`Attempt` sets a call's attempt, 1 when left out, for a hook whose answer depends on it.
`hooktest.Check` returns the problems as lines instead of failing the test.

A program in the same Go module as its test needs no separate build. The test binary serves as
the program when a variable is set:

```go title="hooks_test.go"
func TestMain(m *testing.M) {
	if os.Getenv("ACMEDB_HOOKS_SERVE") == "1" {
		hook.Serve(hooks()...)
	}
	os.Exit(m.Run())
}

func TestConformance(t *testing.T) {
	hooktest.Conform(t, hooktest.Program{
		Path:  os.Args[0],
		Env:   []string{"ACMEDB_HOOKS_SERVE=1"},
		Calls: []hooktest.Call{{Hook: "caught-up", Want: "RESULT_OK"}},
	})
}
```

Here `hooks()` returns the handlers that `main` passes to `hook.Serve`. `hook.Serve` exits, so a
run as the program never reaches `m.Run`.

## Declare it in the image

The flavor's module names each hook in `chalkos.hooks` with `chalkosLib.hook`: its program, or
`builtin = true` for a hook of chalkd's plugin for the flavor, and the role a caller needs.
Schemas, effects and reasons come from the program's own description, so the module repeats none
of them:

```nix title="modules/acmedb.nix"
{ chalkosLib, pkgs, ... }:
let
  program = pkgs.callPackage ./hooks { };
in
{
  chalkos.flavor = "acmedb";
  chalkos.hooks = {
    caught-up = chalkosLib.hook { inherit program; role = "reader"; };
    facts = chalkosLib.hook { inherit program; role = "reader"; };
    leader-transfer = chalkosLib.hook {
      inherit program;
      sandbox = chalkosLib.sandbox.hardened // {
        RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ];
      };
    };
  };
}
```

| Argument | Default | Meaning |
| --- | --- | --- |
| `program` | `null` | the hook program, a package or a list of a program and its arguments |
| `builtin` | `false` | a built-in hook of chalkd's plugin for the image's flavor; give it or `program` |
| `role` | `"operator"` | the role a caller needs: `reader`, `operator`, `admin`, or `node` for the cluster's other nodes |
| `sandbox` | `chalkosLib.sandbox.hardened` | the hook unit's settings on top of chalkd's floor |
| `materials` | `[ ]` | materials of `chalkos.secrets`, and `node` for the node's own certificate and key, the program gets as its credentials `material_<material>.<file>`, as a granted unit does |

chalkd runs each call of a program in a transient unit with no capabilities, no devices, a private
`/tmp` and STATE hidden behind an empty read-only tmpfs. The sandbox widens that where the hook
needs it: `CapabilityBoundingSet`, `DeviceAllow`, `PrivateTmp = false`, or `BindReadOnlyPaths` and
`BindPaths` for a directory below STATE. `hardened` allows Unix sockets alone, so a hook that talks
to its database over TCP widens `RestrictAddressFamilies`, as `leader-transfer` does above.

The image's build runs the program's `Describe` and checks every hook the module names against it.
A hook the program does not describe fails the build:

```text
hook leader-transfer: its program describes no hook called leader-transfer (it describes:
  caught-up, facts)
```

The image then carries `/etc/chalkos/hooks.json`, the hook table chalkd serves the hooks from. The
flavor's orchestration descriptor calls the hooks; [Orchestrate a flavor](orchestrate-a-flavor.md)
shows it.

## Run it on a node

`chalkctl node hook` runs one hook on a node through `HookService.Run` and prints the call's
journal lines and its answer:

```text
$ chalkctl node hook db-1 caught-up
  09:42:01 caught-up attempt 1: lag
db-1  caught-up  DENIED  "replication lag 50331648 bytes" acmedb/LAGGING
```

Each `--arg KEY=VALUE` sets an argument. A value that parses as JSON, as `true`, `3` or `["a"]`, is
that value; any other value is a string. chalkd checks the arguments against the hook's schema and
the caller's role against the hook's. A write hook takes a fence first, as every command that
changes a node does. `--staged` runs the hook from the image staged in the node's inactive slot
and takes a fence whatever the hook's effect: chalkd does not read the staged hook's effect, so it
admits a staged call fenced alone.
The command exits 1 when the hook denies, and prints the facts a hook gave as JSON after its
answer:

```text
$ chalkctl node hook db-1 leader-transfer --arg away=db-1
  09:43:10 leader-transfer attempt 1: transferring
db-1  leader-transfer  RETRY  "transferring leadership from db-1" (retry in 2s)
```

Each call has an ID, which every journal line of the call carries as `CHALKOS_CALL_ID`, beside
`CHALKOS_HOOK`. On the node, `journalctl CHALKOS_CALL_ID=7f3a91c2` shows one call's lines, and
`journalctl CHALKOS_HOOK=caught-up` every call of a hook. chalkd ends a call's lines with one that
names the answer, as `caught-up answered RESULT_DENIED: replication lag 50331648 bytes`.

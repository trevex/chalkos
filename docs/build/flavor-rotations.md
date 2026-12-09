---
title: "Rotations in a flavor"
description: "Declare what a rotation of a flavor's material does in each phase through the flavor's hooks, and the finish guards that hold the old value until nothing needs it"
---

# Rotations in a flavor

This page is for a flavor author whose materials need more than a delivery when they rotate: a
service to restart, tokens to renew, stored data to encrypt again. The descriptor's `rotations`
entry says what each phase of a rotation does through the flavor's hooks, and which guards the
finish waits for before it drops the old value. At the end `chalkctl rotate` and the chalkos
controller run the flavor's hooks in each phase and report each guard that holds.

The examples use the database flavor `acmedb` of [Orchestrate a flavor](orchestrate-a-flavor.md),
whose materials [Materials and stale outputs](materials.md) declares.
[Rotations](../operate/rotations.md) is the operator's side.

## Before you begin

You need a flavor with materials, as [Materials and stale outputs](materials.md) declares them, and
the hooks a rotation calls, as [Write a hook](write-a-hook.md) writes them.

## Declare a rotation

`chalkctl rotate <cluster>/<target>` rotates a material, or a group of materials, that the
flavor's images declare in `chalkos.secrets`. Without an entry in `rotations`, the target rotates
generically: each phase delivers every holder its materials, one node at a time, and the finish
waits only for stale outputs. An entry says what else each phase does, through the flavor's hooks,
and what the finish waits for:

| Field | Meaning |
| --- | --- |
| `each` | CEL over `node` and `role`: the nodes that take each phase one at a time, in the order chalkctl passes them, coordinators first; every node when unset |
| `before` | a read hook that must answer `OK` on a node before its turn |
| `hooks` | hooks that run on a node in its turn, after its materials are delivered; a `RETRY` is asked again after its delay |
| `gate` | a read hook that must answer `OK` on a node before it counts and the next node's turn comes |
| `refresh` | a hook on `on.anyOf` or `on.each` that runs once every node applied the refresh |
| `finishAfter` | CEL over `cluster` and `rotation` giving a duration: the finish waits that long after the switch |
| `finishGuards.<name>` | a read hook on `on.anyOf` or `on.each` that the finish waits for until it answers `OK`, with `expectWithin`, `timeout`, `refreshOnRetry` and `overridable` |

The nodes `each` leaves out still get their materials in every phase, side by side, once the nodes
in turn are through. A node's hooks run only when its materials change, so in the accept, the
switch and the finish; the refresh, which delivers no new value, runs `refresh` instead. `gate`
and `before` answering `RETRY` or `DENIED` keep the rotation waiting for the node, until
`chalkctl rotate --timeout`. A hook of `hooks` that answers `DENIED`, or fails, stops the rotation
at the node; `chalkctl rotate <target> --resume` continues it. `done` works as in phases.

A rotation runs every phase and stops only at a node that stops it or at the guards of its finish.
What has to happen before the old value goes, such as replacing files it issued or restarting what
holds it, is a guard that holds the finish until it is done.

## Finish guards

A guard is a condition the finish waits for, because the finish removes the old value. The driver
asks every guard at once and reports each one that holds. A guard is of one of three kinds:

| Kind | Name | Comes from | Passes |
| --- | --- | --- | --- |
| Time | `clientCertificates` (the cluster CA's), `finishAfter` | the switch's time plus a duration | at that time |
| Hook | the key under `finishGuards` | a read hook on the nodes | once the hook answers `OK`, on every node for `on.each` |
| Outputs | `outputs` | the caller's tracked outputs of the rotated materials | once none of them is stale |

`finishAfter` is evaluated at each call, over the documents of the nodes as they are then, so a
token lifetime raised after the switch counts. The Outputs guard needs no entry: the driver adds it
for every rotation of materials, and it holds while an output of an operation whose
[`derivesFrom`](materials.md#outputs-that-derive-from-materials) names a rotated material is stale.

A Hook guard's hook answers one of three ways, and a hook that does not answer counts as a fourth.
None of them fails the rotation: a guard reports a state, where a phase's `gate` that answers
`DENIED` stops the phase.

| Answer | Meaning | The guard | chalkctl prints |
| --- | --- | --- | --- |
| `OK` | the condition holds | passes | nothing |
| `RETRY` | the cluster gets there on its own: pods restart, clients renew tokens | holds, asked again after the hook's delay | `tokensCurrent (tokens-current on cp1): RETRY "…"` |
| `DENIED` with a reason | someone must act first, as the message says | holds | `podsRestarted (pods-restarted on cp1): DENIED NEEDS_RESTART "…"` |
| the hook failed, ran out of time, or reached no node | unknown | holds as `UNANSWERED` | `encryptedCurrent (encrypted-current on cp1): UNANSWERED: cp1: hook failed: …` |

Four settings shape a guard:

- `expectWithin`, a duration, is how long after the refresh was applied the guard usually passes.
  Past it the guard is reported overdue, and still holds.
- `timeout` bounds one call of the hook, one minute when unset and at most `chalkctl rotate
  --timeout`. A call that runs out of time holds the guard as `UNANSWERED`.
- `refreshOnRetry` runs the rotation's `refresh` again after a `RETRY`, at most once per
  `--timeout`, for a guard that waits for what the refresh started.
- `overridable`, true by default, says whether `--finish-now` and an `Operation`'s
  `spec.rotate.finishNow` pass the guard. Set it to false for a guard that keeps data readable:
  `--finish-now` then asks it like any other, and the finish waits until it answers `OK`.

The guard's hook sees the CEL of the rotation's steps. `rotation.switched` and
`rotation.refreshed` are when the switch and the refresh were applied, so a hook can tell what
started before the switch. A flavor whose kubelets renew service-account tokens, and whose
encryption key protects stored objects, declares:

```nix
chalkos.orchestration.rotations = {
  serviceAccountKey = {
    each = cel "role.coordinator";
    refresh = hooks.restart-addons.on (on.anyOf (cel "role.coordinator")) { };
    finishAfter = cel "duration('1h')";
    finishGuards.tokensCurrent =
      hooks.tokens-current.on (on.anyOf (cel "role.coordinator")) {
        args.since = cel "string(rotation.switched)";
      }
      // {
        expectWithin = "2h";
      };
  };
  encryptionKey = {
    refresh = hooks.reencrypt.on (on.anyOf (cel "role.coordinator")) { };
    finishGuards.encryptedCurrent = hooks.encrypted-current.on (on.anyOf (cel "role.coordinator")) { } // {
      refreshOnRetry = true;
      overridable = false;
      timeout = "5m";
    };
  };
};
```

The descriptor carries each guard as a step with its settings:

```json
"finishGuards": {
  "tokensCurrent": {
    "hook": "tokens-current",
    "on": { "anyOf": "role.coordinator" },
    "args": { "since": "string(rotation.switched)" },
    "expectWithin": "2h"
  }
}
```

A guard's hook is an ordinary read hook, as [Write a hook](write-a-hook.md) describes. It answers
`DENIED` for what only someone can fix and `RETRY` for what passes on its own:

```go
type tokensArgs struct {
	Since time.Time `json:"since"`
}

// tokensCurrent answers whether every client holds a token of the new key: a token Secret that
// nothing signs again needs someone; a pod's projected token is renewed by its kubelet.
func tokensCurrent(ctx context.Context, _ hook.Call, a tokensArgs) hook.Result[hook.None] {
	t, err := client.Tokens(ctx, a.Since)
	if err != nil {
		return hook.Retry[hook.None](30*time.Second, "tokens: %v", err)
	}
	switch {
	case len(t.Secrets) > 0:
		return hook.Denied[hook.None]("RECREATE", "%d Secrets hold tokens of the old key that nothing signs again; recreate them: %s",
			len(t.Secrets), strings.Join(t.Secrets, ", "))
	case len(t.Pods) > 0:
		return hook.Retry[hook.None](max(time.Until(t.RenewedBy), time.Second), "%d pods may hold tokens of the old key until %s, when their kubelets renew them",
			len(t.Pods), t.RenewedBy.UTC().Format(time.RFC3339))
	}
	return hook.OK(hook.None{}, "every pod's token and every token Secret is of the new key")
}
```

It is served with `hook.Read("tokens-current", tokensCurrent, hook.Reasons("RECREATE"))`.

## What chalkctl does at the guards

chalkctl keeps asking while every guard that holds can pass on its own within `--timeout`: a Hook
guard that answered `RETRY`, or a Time guard whose time comes sooner. Otherwise it prints each guard
and how to go on, and exits with status 0:

```text
$ chalkctl rotate lab/tokenKey
…
lab/tokenKey: every node applied the refresh phase
rotation lab/tokenKey: the finish waits for 4 guards:
  finishAfter: the old value is in use until 2026-12-09T11:16:13Z, 1h0m0s after the switch
  encryptedCurrent (encrypted-current on cp1): UNANSWERED: cp1: hook failed: etcd is unreachable
  podsRestarted (pods-restarted on cp1): DENIED NEEDS_RESTART "1 pod started before the switch: default/report-7c9f5d-x2lq"
  tokensCurrent (tokens-current on cp1): RETRY "14 pods may hold projected tokens of the old key until their kubelets renew them"
chalkctl rotate lab/tokenKey --resume finishes the rotation once they pass; --finish-now finishes it now.
```

`--finish-now` passes the overridable guards without asking them and names them; it asks the others,
which still hold:

```text
$ chalkctl rotate lab/tokenKey --finish-now
rotation lab/tokenKey: the finish waits for 1 guard:
  encryptedCurrent (encrypted-current on cp1): UNANSWERED: cp1: hook failed: etcd is unreachable
encryptedCurrent cannot be overridden. chalkctl rotate lab/tokenKey --resume finishes the rotation once they pass.

$ chalkctl rotate lab/tokenKey --finish-now
rotation lab/tokenKey: --finish-now passes 3 guards without waiting for them:
  finishAfter: the old value is in use until 2026-12-09T11:16:13Z, 1h0m0s after the switch
  podsRestarted: not asked
  tokensCurrent: not asked
lab/tokenKey: the finish phase
…
rotation lab/tokenKey is finished: every holder has the new value only; …
```

[What does the finish wait for?](../operate/rotations.md#what-does-the-finish-wait-for) shows the
operator's side, the Outputs guard's refresh commands included.

## How the controller reports guards

The chalkos controller runs a rotation as an `Operation` and reports each guard that holds in the
Operation's status, with `spec.rotate.finishNow` in place of `--finish-now`. Its
[documentation](https://controller.chalkos.dev/) describes the Operation's fields and how it refreshes
stale outputs.

## The fixture's rotation

The test images' `chalktest` flavor declares the group `fixture` and its rotation:

```nix
chalkos.secrets = {
  materials = {
    fixtureCA = { type = "x509-ca"; subject.commonName = "chalktest fixture"; group = "fixture"; };
    fixtureKey = { type = "random"; group = "fixture"; };
  };
  shares = [ { to = cel "true"; key = [ "fixtureCA" "fixtureKey" ]; } ];
};

chalkos.orchestration.rotations.fixture = {
  hooks = [ hooks.settle ];
  gate = hooks.echo.on on.target { args.message = cel "rotation.phase"; };
  finishAfter = cel "duration('10m')";
  finishGuards.echoed = hooks.echo.on (on.anyOf (cel "true")) { args.message = cel "'finish'"; } // {
    expectWithin = "10m";
  };
};
```

`chalkctl rotate lab/fixture` then runs `settle` on each node after its delivery and waits for
`echo` on it, and finishes ten minutes after the switch, once `echo` answers `OK` on a node. The
ten minutes end within the default `--timeout`, so chalkctl waits for them and finishes in the same
command. Each hook call names the rotation's run, `rotate-<cluster>-<target>-<begin>`, and its
step, `<phase>/<field>`, so a write hook called again in the same phase gets the answer it gave,
replayed.

A rotation the descriptor of a running rotation no longer matches, as one whose materials an image
change regrouped since it began, continues generically. A cluster whose nodes run images with
different descriptors does not rotate a material until they run one image.

## What next

- [Test an extension](test-an-extension.md#test-orchestration) simulates a rotation with
  `chalkosLib.simulation`.
- [Orchestration descriptor](../reference/orchestration.md) lists the descriptor's other elements.

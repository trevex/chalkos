---
title: "Runs, fencing and resuming"
description: "Find the record of an upgrade, node reboot or config apply, continue a run that stopped with --resume, and read what fencing tokens tell"
---

# Runs, fencing and resuming

This page is for an operator whose upgrade, node reboot or config delivery stopped part way, or
who shares a cluster with other operators and tools. A run is one `chalkctl upgrade`,
`chalkctl node reboot` or `chalkctl config apply` of several nodes. chalkctl records each run in
a file, so a run that failed or was stopped can be continued with its recorded inputs, and takes a
fencing token for it, so that of two runs on one cluster the newer one wins. Fencing works per
node: a newer run raises each node to its token as it reaches the node, and until then an older run
can still change a node that has not refused it.

The examples follow a cluster `db` of three nodes, `db-1` to `db-3`, whose image carries the
database flavor `acmedb` of [Orchestrate a flavor](../build/orchestrate-a-flavor.md). Its
descriptor upgrades the voters `db-1` and `db-2` one at a time and the leader `db-3` last, treats
`leader` as the coordinator role and `voter` as the member role, and says with
`holdNote = "drained"` how a held voter stays.

In short:

```sh
chalkctl status
chalkctl runs describe --secrets=db.age
chalkctl upgrade --resume --secrets=db.age
```

## Where are the run files?

Each cluster has up to four run files in the run directory, named after the cluster files' cluster:

- `<cluster>.json` is the record of the cluster's last run.
- `<cluster>.trail.jsonl` is that run's trail: every line the run printed, with its time, one
  JSON object per line.
- `<cluster>.lock` is the run lock, which a command holds while it changes the cluster's nodes.
- `<cluster>.outputs.json` is the outputs record: the files `chalkctl run` wrote from the
  cluster's materials, as [Which outputs does chalkctl track?](#which-outputs-does-chalkctl-track)
  describes. It exists once such a run wrote a file.

The run directory is `--runs-dir`, else `$CHALKOSRUNSDIR`, else `runs/` beside the secrets file.
With a client file, or a secrets file read from standard input or a provider URI, it is
`$XDG_STATE_HOME/chalkos/runs`, by default `~/.local/state/chalkos/runs`. Where chalkctl may not
write `runs/` beside the secrets file, as on a read-only file system, and neither `--runs-dir` nor
`$CHALKOSRUNSDIR` is set, it uses `$XDG_STATE_HOME/chalkos/runs` instead. Run every command for one
cluster with the same run directory, so that each sees the others' lock and record. Without cluster
files, the files are named `default`.

## What does a run record hold?

The record holds the run's ID, the command that ran it, its inputs, its plan and where each node
stands. The ID is the cluster, the day and the fencing token's generation, as `db-20261203-43`.
A shortened record of an upgrade that failed on its second voter:

```json
{
  "apiVersion": "engine.chalkos.dev/v1alpha1",
  "id": "db-20261203-43",
  "cluster": "db",
  "kind": "upgrade",
  "executor": "chalkctl/alice@x1#3f9a",
  "fence": {"cluster": "db", "generation": 43, "executor": "chalkctl/alice@x1#3f9a"},
  "state": "Failed",
  "inputs": {
    "command": "chalkctl upgrade --max-unavailable 1",
    "until": "reboot", "maxUnavailable": 1, "timeout": "30m0s",
    "images": {"c3e8d1a0b2f4 (v1.5.0, a1b2c3d4e5f6)": {"nodes": ["db-1", "db-2", "db-3"], "to": "c3e8d1…"}},
    "documents": {"db-1": "e1c2…", "db-2": "e1c2…", "db-3": "5b2d…"}
  },
  "plan": [{
    "stage": "upgrade", "delivery": "reboot", "state": "Failed",
    "waves": [["db-1"], ["db-2"], ["db-3"]],
    "nodes": {
      "db-1": {"role": "member", "state": "Done"},
      "db-2": {"role": "member", "state": "Failed", "step": "ensure-booted", "held": true,
             "error": "db-2: its boot of c3e8d1a0b2f4 settled and is not healthy: ..."},
      "db-3": {"role": "coordinator", "state": "Pending"}
    }
  }],
  "trail": {"last": "db-2: its boot is not healthy yet: units failed: acmedb.service", "entries": 41},
  "open": ["db-2: drained"]
}
```

A run's state is `Running`, `Paused`, `Stopped`, `Failed`, `Fenced`, `RolledBack` or `Succeeded`.
`Running` also marks a run whose process ended without recording why, as after a crash.
`RolledBack` is a delivery whose trial was not confirmed and was rolled back, by chalkctl or by the
node at the trial's deadline: the node runs the config from before the trial, and the run leaves
nothing to resume. `Stopped` has a reason:
`until` for a run that reached its `--until`, `requested` for one stopped with Ctrl-C. `Paused`
has one too, `ClusterDegraded` or `GateTimeout`, and the health observation that paused it, as
[What does a paused run do?](#what-does-a-paused-run-do) shows. A node's
state and step say which of the
[ensure steps](../how-it-works/node/upgrades.md#runs-and-ensure-steps) it reached. `open` lists
what a failed or interrupted run left on its nodes: a node its flavor still holds, an image staged
that no reboot booted, a config trial still open.

The record stays until the cluster's next run replaces it, and the trail is replaced with it.

## How is a failed run named?

A run that fails ends with a line that names its record and the node and step it stopped at:

```text
chalkctl: db-2: its boot of c3e8d1a0b2f4 settled and is not healthy: units failed: acmedb.service; it stays drained; run the command again to wait for it and release it
chalkctl: run db-20261203-43 failed at db-2: ensure-booted; chalkctl upgrade --resume --secrets db.age continues it, chalkctl runs describe --cluster db --secrets db.age shows its trail
```

`chalkctl status` without a node names the run too, after the table of nodes:

```text
CLUSTER  FLAVOR  NODE  IMAGE                                BOOT     CONFIG            FENCE  PROBLEMS
db       acmedb  db-1  c3e8d1a0b2f4 (v1.5.0, a1b2c3d4e5f6)  healthy  cluster files'  db/43  0
db       acmedb  db-2  81bd02c4a9e1 (v1.4.0, 0f1e2d3c4b5a)  healthy  cluster files'  db/43  1
db       acmedb  db-3  81bd02c4a9e1 (v1.4.0, 0f1e2d3c4b5a)  healthy  cluster files'  db/43  0
run db-20261203-43 (chalkctl/alice@x1#3f9a, fence db/43): failed at db-2: ensure-booted; resume with --resume
```

The `FENCE` column is the fencing token each node holds, `-` for a node that holds none. A run
that succeeded, or stopped where `--until` asked it to, gets no line. `chalkctl status -o json`
carries each node's token in its status's `fence`.

## How does runs describe show a run?

`chalkctl runs describe` prints the record of the cluster files' cluster: a line on the run, its
times, the command, a line per node and the trail. `-c` or `$CHALKOSCLUSTER` names another
cluster, and `-o json` prints the record and the trail as stored, as `{"record": {...}, "trail": [...]}`.

```console
$ chalkctl runs describe --secrets=db.age
run db-20261203-43 (upgrade by chalkctl/alice@x1#3f9a, fence db/43): failed at db-2: ensure-booted
started 2026-12-03T10:41:07Z, updated 2026-12-03T10:58:31Z
command: chalkctl upgrade --max-unavailable 1 --secrets=db.age
open on db-2: drained
NODE  ROLE         STATE    STEP
db-1  member       Done     -
db-2  member       Failed   ensure-booted
db-3  coordinator  Pending  -
db-2: its boot of c3e8d1a0b2f4 settled and is not healthy: units failed: acmedb.service; ...
trail:
  2026-12-03T10:49:12Z  db-1: runs c3e8d1a0b2f4 (v1.5.0, a1b2c3d4e5f6), found healthy
  ...
  2026-12-03T10:58:30Z  db-2: its boot is not healthy yet: units failed: acmedb.service
```

`runs describe` reads files alone, so it needs no credentials, only the run directory: the
secrets file's path or `--runs-dir`.

## Should a stopped run be run again or resumed?

Running the same command again is the usual way on. A rerun plans afresh from the cluster files
and from what the nodes report, so it skips nodes that are done and continues the others, as
[Running the command again
continues](../how-it-works/node/upgrades.md#running-the-command-again-continues) describes. It
replaces the unfinished record and names it:

```text
chalkctl: replacing run db-20261203-43 (upgrade, failed at db-2: ensure-booted)
```

`--resume` continues the recorded run itself. It runs with the inputs the run recorded: its
nodes, images, config versions, flavor options, `--until` and `--max-unavailable`, and for a
delivery `--try` and `--no-confirm`. `--timeout` may change. A resume keeps the run's ID, takes a
new fencing token and adds an entry to the record's `resumes`. The nodes a run's hooks chose, such
as the node a step `on.anyOf` picked, are chosen again. `upgrade`, `node reboot` and
`config apply` take `--resume`:

```sh
chalkctl upgrade --resume --secrets=db.age
chalkctl node reboot db-2 --resume --secrets=db.age
chalkctl config apply db-1 db-2 db-3 --resume --secrets=db.age
```

`node reboot` and `config apply` name the same nodes as the run did; `upgrade` names none.

`--resume` continues only while the nodes' images and config still match what the run recorded, and
refuses otherwise, before any node is changed. These stop it: a node that would get another image or
config than the run recorded, or no config where the run recorded one; a node the run did not plan,
as one an upgrade of every node finds in the cluster files now; and a node the run did not finish
that the plan now leaves out. An upgrade that withheld config, as an operator's does, withholds it
again when resumed, whatever the credentials. A run that stopped at its `--until` went as far as it
was asked to, so `--resume` refuses it too: `chalkctl config confirm` keeps a trial it left open,
and the command without `--resume` takes the nodes on.

```text
$ chalkctl upgrade --resume
chalkctl: no unfinished run of db in runs/db.json; the last one, db-20261203-43, succeeded
$ chalkctl upgrade --resume --image images/node-next
chalkctl: --resume continues db-20261203-43 with the image it recorded (c3e8d1a0b2f4 (v1.5.0, a1b2c3d4e5f6)); --image goes without it
$ chalkctl upgrade --resume
chalkctl: db-2 gets config 7a41… now, and run db-20261203-43 recorded config e1c2…; rerun without --resume to plan afresh
```

`--resume` refuses the flags that change inputs: `--image`, `--until`, `--max-unavailable`,
`--recover`, `--retry-failed`, `--rollback`, `--no-drain`, `--try`, `--no-confirm`,
`--allow-disruption`, `--set`, `--allow-degraded`, `--max-pause`, the flavors' option flags,
`--materials`, the `--ignore-*` flags, `--staged`, `--diff` and `--dry-run`.

The record keeps no value of `--materials`, `--ignore-unit`, `--ignore-readiness` and
`--ignore-revoked`. It names those a delivery was given, and `--resume`
refuses such a run: `run db-20261203-43 used --ignore-readiness; rerun it without --resume`.

A resume sends nothing again that the run sent. Before the waves continue, chalkctl reads each node
the run delivered a config trial to, or sent a reboot:

- A trial still open is confirmed once the flavor finds the node serving with the config, also one
  whose delivery the run sent without recording the node's answer.
- A trial the node rolled back by itself is reported as
  `db-1: config 5b2d… was rolled back by the node before the run confirmed it`, and the node gets
  the config again.
- A trial the run had started rolling back is rolled back, or recorded rolled back once the node
  runs the previous config, and never confirmed. The trial's failure stands, so the resume ends
  with it, as the run would have.
- A node that took the reboot the run sent, or answered it and has not gone down yet, is not held
  or rebooted again. chalkctl waits for its boot to be found healthy and releases it, as
  `db-2: was sent its reboot before the run was resumed; waiting for it to boot c3e8d1a0b2f4 (v1.5.0, a1b2c3d4e5f6)`
  says.
- A node the reboot recorded done, as when chalkctl ended before it recorded the run's end, is not
  rebooted again: `db-2: rebooted before the run was resumed`.

The ensure steps find a blessed boot, or a node that fell back, by themselves.

## What does a paused run do?

A run of a flavor whose descriptor names cluster health refuses to start while that health is
not OK. `--allow-degraded=<reason>` starts it anyway, and the record keeps the reason as
`degraded`:

```text
$ chalkctl upgrade
chalkctl: db: cluster health DENIED acmedb/LAGGING "db-1: 40 MiB behind"; the run starts on a healthy cluster, or with --allow-degraded=<why> to start anyway
$ chalkctl upgrade --allow-degraded="db-3 is being replaced"
```

A cluster that degrades while the run runs pauses it at its next safe point: before the next
wave, or before a node's hold. The record says `Paused` while the run waits, and the run resumes
by itself once health has been OK for the descriptor's `settle`. A gate whose phase pauses on its
timeout pauses the run the same way, before the node's hold, and the phase runs again after it.

A pause that lasts `--max-pause`, 30 minutes unless set, stops the run at its safe point. The
record keeps `Paused` and the last unhealthy look:

```json
"state": "Paused",
"reason": "ClusterDegraded",
"health": {"result": "DENIED", "reason": "acmedb/LAGGING",
           "message": "db-1: 40 MiB behind", "since": "2026-12-04T10:12:40Z"}
```

chalkctl exits 1 with the command that continues it, and `runs describe` and `status` name the
run paused:

```console
$ chalkctl runs describe --secrets=db.age
run db-20261204-43 (upgrade by chalkctl/alice@x1#3f9a, fence db/43): paused
started 2026-12-04T10:02:11Z, updated 2026-12-04T10:42:41Z
command: chalkctl upgrade --secrets=db.age
paused: ClusterDegraded since 2026-12-04T10:12:40Z: DENIED acmedb/LAGGING "db-1: 40 MiB behind"
...
```

`--resume` continues a paused run with the `--allow-degraded` and `--max-pause` it recorded, and
refuses both flags. A resume on a cluster that is still degraded starts, and pauses at its first
safe point until health settles.

## What does Ctrl-C do to a run?

The first Ctrl-C stops the run at its next safe point. The nodes of the wave that runs finish:
each is released by its flavor's `afterReboot` actions, and a trial ends. The run then stops
before the next wave and says how to continue it:

```text
^C
chalkctl: stopping at the next safe point (press Ctrl-C again to stop now)
db-1: runs c3e8d1a0b2f4 (v1.5.0, a1b2c3d4e5f6), found healthy
chalkctl: stopped db-20261203-43 after db-1; resume with: chalkctl upgrade --resume --secrets db.age
```

The command it names carries the `--file`, `--secrets`, `--config` and `--runs-dir` the run
was given, so it finds the run's record.

A second Ctrl-C stops the run at once. The release of a node the run holds still runs, as it does
after any stop, and the run names what it left open:

```text
^C^C
chalkctl: db-2: ... context canceled
chalkctl: stopped now; open on db-2: staged c3e8d1a0b2f4 (v1.5.0, a1b2c3d4e5f6)
chalkctl: run db-20261203-43 stopped at db-2: ensure-staged; chalkctl upgrade --resume --secrets db.age continues it, chalkctl runs describe --cluster db --secrets db.age shows its trail
```

A run paused for its cluster's health, or waiting for it to settle, is at a safe point already,
so the first Ctrl-C stops it at once, as `Stopped`, and names that point:

```text
^C
chalkctl: stopping at the next safe point (press Ctrl-C again to stop now)
chalkctl: stopped db-20261204-43 after db-1; resume with: chalkctl upgrade --resume --secrets db.age
```

A third Ctrl-C ends chalkctl without waiting. Before the run starts, while chalkctl plans or asks
for a confirmation, the first Ctrl-C ends the command. SIGTERM, as a service manager or `timeout`
sends it, stops the run at once, as a second Ctrl-C does: it waits for no safe point.

## Which outputs does chalkctl track?

chalkctl tracks the files that `chalkctl run` writes for a flavor operation whose outputs derive
from the cluster's materials, such as a client certificate or a kubeconfig issued from a CA. A
rotation of such a material makes the files stale, and `chalkctl rotate` waits at its finish until
they are refreshed, as [What does the finish wait for?](secrets.md#what-does-the-finish-wait-for)
shows. A flavor declares which materials an operation's outputs derive from with `derivesFrom`;
[Commands and operations](../build/orchestrate-a-flavor.md#outputs-that-derive-from-materials)
describes it.

Each run of such an operation that writes a file ends with the line that records it:

```text
$ chalkctl run acmedb client-cert --user backup --cert /home/op/db/backup.pem --secrets=db.age
issue   leaf from db/replicationCA, CN=backup, 720h          OK  sha256:860092c560b2… (credential, redacted)
wrote /home/op/db/backup.pem (mode 0600)
recorded in /home/op/db/runs/db.outputs.json: derives from replicationCA, issued by sha256:3e73a893b600
```

The record keeps one entry per operation and set of files: the operation, its arguments, the
files by absolute path, the versions of the materials it read, when it ran, and when the first
certificate it issued expires. A material version is the SHA-256 fingerprint of the value that
issues, as `sha256:` and 12 hex digits, and those of every value trusted for it. They are public
values alone. A new run that writes the same files replaces the entry:

```json
{
  "cluster": "db",
  "outputs": [
    {
      "operation": "acmedb/client-cert",
      "args": { "user": "backup" },
      "files": { "cert": "/home/op/db/backup.pem" },
      "materials": [
        { "name": "replicationCA", "issuer": "sha256:3e73a893b600", "trust": ["sha256:3e73a893b600"] }
      ],
      "ran": "2026-12-09T10:16:11Z",
      "expires": "2027-01-08T10:16:11Z"
    }
  ]
}
```

These runs are not recorded:

- a run that failed, so the entry of the last good run stays, and with it the versions that make
  the file stale;
- an output written to standard output with `-`, since no file is left to refresh, which chalkctl
  says: `the cert went to standard output; chalkctl tracks outputs written to files alone`;
- a run of an operation without `derivesFrom`.

`chalkctl runs outputs` lists the record. `STATE` compares each entry with the secrets file:
`current`, `expired`, or `stale` with the value each changed material issues from now. It needs the
secrets file, because the versions follow the rotation that file records:

```text
$ chalkctl runs outputs --cluster db --secrets=db.age
OUTPUT                  OPERATION           MATERIALS      RAN                   EXPIRES               STATE
/home/op/db/backup.pem  acmedb/client-cert  replicationCA  2026-12-09T10:16:11Z  2027-01-08T10:16:11Z  stale: replicationCA issues from sha256:bee4a1546767 now
```

An entry goes stale twice in a rotation: when every node accepts the new value, which then issues,
and at the finish, which drops the old value from what the entry trusts. Only the first holds the
finish. `-o json` prints the record as stored.

An entry whose files are all gone is dropped the next time chalkctl reads the record, with the line
`forgot acmedb/client-cert /home/op/db/old.pem: the file is gone`. `chalkctl runs forget` drops the
entries that wrote the files named, so no rotation waits for them:

```text
$ chalkctl runs forget --cluster db /home/op/db/backup.pem
forgot acmedb/client-cert /home/op/db/backup.pem
```

chalkctl writes the record under the cluster's run lock, which `chalkctl run` takes for the write
alone. The record is per run directory. With the run directory `runs/` beside a shared secrets
file, everyone who runs chalkctl against that file shares the record, and a rotation waits for
everyone's files. An operator with a run directory of their own tracks only their own files, and a
copy of a file moved away from its recorded path is not tracked.

## What are fencing tokens?

A fencing token is the cluster's name and a generation, such as `db/43`. Every chalkctl command
that changes nodes takes a generation above every token the nodes hold and above the record's,
and sends it with each call. A node keeps the newest token it accepted and refuses calls with an
older one, so of two runs on a cluster, the older one stops at its next call to a node the newer
one reached. A run raises every node of the cluster to its token before it starts; a one-off
command, such as `config confirm`, raises only the nodes it changes.

The run lock keeps two commands on one machine apart; tokens do the same across machines, run
directories and copies of the secrets file, one node at a time: the older run changes a node until
the newer one raises it. In the example below, Alice upgrades `db` from her
laptop and closes it during the voters' waves. Bob, with his own copy of the secrets file, runs the
upgrade again. A node holds a token his run directory does not know, so chalkctl names it before
the run starts:

```text
bob$ chalkctl upgrade --max-unavailable 2
chalkctl: db-1 accepted fence db/43 from chalkctl/alice@x1#3f9a at 10:52:02; this run takes db/44
db-1: runs c3e8d1a0b2f4 (v1.5.0, a1b2c3d4e5f6), found healthy
...
upgraded 2 nodes to c3e8d1a0b2f4 (v1.5.0, a1b2c3d4e5f6)
```

Alice's laptop wakes, and her run sends its next call. The node refuses it, and her command ends
with exit status 75:

```text
alice$ chalkctl upgrade --max-unavailable 2
...
chalkctl: db-2: fence db/43 is older than db/44, which db-2 accepted at 2026-12-03T11:02:14Z
chalkctl: another run took over this cluster (fence db/44); this run sent nothing else.
  chalkctl runs describe --cluster db shows what it did
alice$ echo $?
75
```

Her record ends `Fenced`, with the newer token as its reason. Her run releases no node after the
refusal: the newer run owns them. A one-off command, such as `config confirm`, keeps no record, so it
ends without the `runs describe` line. The node's refusal carries the reason `STALE_FENCE`.

A client that takes no token, such as a script that calls the node API directly, is refused with
the reason `FENCE_REQUIRED` once the node accepted a token:

```text
db-2 accepted fence db/44 at 2026-12-03T11:02:14Z; a change needs a fence of db/44 or newer, which chalkctl takes for every command and other clients take with NodeService.Fence
```

Such a client calls `NodeService.Fence` with a newer token first, as chalkctl does; the
[node API](../reference/api.md) describes the call and the headers that carry the token.

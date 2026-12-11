---
title: "Rotations"
description: "Replace the cluster CA, the node issuer or a flavor's material on running nodes with chalkctl rotate: the four phases, the finish guards, stale outputs, --resume and --finish-now"
---

# Rotations

This page is for an operator who replaces a CA or a key that a cluster's nodes use, while the
nodes keep running. `chalkctl rotate` takes one target, moves every node through four phases, and
finishes once nothing needs the old value any more. At the end every node uses the new value alone,
and the secrets file holds it. Every command on this page needs the secrets file, which holds each
CA's key.

In short:

```sh
chalkctl rotate site/node-issuer --secrets=site.age
chalkctl rotate site/ca --secrets=site.age
chalkctl rotate site/ca --resume --secrets=site.age
chalkctl rotate site/ca --finish-now --secrets=site.age   # after a leak
```

The examples follow the cluster `site` of three servers, whose image has no flavor, and the
cluster `db`, whose image carries the database flavor `acmedb` of
[Orchestrate a flavor](../build/orchestrate-a-flavor.md) with the materials `replicationCA`,
`clusterToken` and `tokenKey`.

## Before you begin

You need the workstation that [Set up your workstation](workstation.md) describes, with the secrets
file of the cluster and its cluster files. A rotation needs every node of the cluster running and
reachable, because each phase waits until every node confirms it.

[Certificates](../how-it-works/node/certificates.md) shows the CAs a rotation changes and what each
one issues, and [Certificate lifetimes](../reference/certificates.md) lists their lifetimes and when
status warns about them.

## Choose what to rotate

`chalkctl rotate` replaces one target across the cluster:

| Target | What it replaces | What it cuts off |
| --- | --- | --- |
| `<cluster>/ca` | The cluster CA, cross-signed by the old one; the new one signs the node issuer anew, and every node gets a new certificate | Every client file issued before, once the finish is applied, and the node certificates of nodes outside the rotation |
| `<cluster>/node-issuer` | The node issuer, and every node certificate | Node peers with a certificate of the old node issuer |
| `<cluster>/<material>` | A material the cluster's images declare, such as `db/clusterToken`, and what it issued | What the old value signed or issued |
| `<cluster>/<group>` | The materials of a group together, such as `db/replication` when the flavor gives its materials the `group` `replication` | What the old values signed or issued |

With cluster files of one cluster, or with `-c` or a [context](contexts.md), the name alone names the
target, as in `chalkctl rotate node-issuer`. A material that belongs to a group rotates with its
group. A leaf is issued per node and never rotated by name: rotate the material that issues it.

Rotate when a key may have leaked, when someone who held a client file should lose access, or well
before a CA expires. The cluster CA is valid for ten years and the node issuer for five, and status
warns ahead of each, as [Rotations due](#rotations-due) shows. To cut off one node or one client
file without replacing a CA, revoke its name instead, as [Revocation](revocation.md) describes.
[Materials and stale outputs](../build/materials.md) describes the materials an image declares.

## Follow a rotation

A rotation moves through four phases: accept, switch, refresh and finish. Every node confirms a
phase before the next one starts, so no node presents a certificate that another node does not
trust yet. The cluster CA's rotation runs through them without stopping, and its finish waits at
the guard `clientCertificates` until the old cluster CA's client certificates have expired:

```mermaid
flowchart TD
    start["chalkctl rotate site/ca"] --> accept["Accept: every node trusts both cluster CAs"]
    accept --> switch["Switch: the new cluster CA issues; the nodes that hold the node issuer get it signed by the new one"]
    switch --> refresh["Refresh: every node gets a certificate of it and serves the cross certificate"]
    refresh --> wait(["Wait: the old cluster CA's client certificates expire"])
    wait -->|"--resume, or --finish-now"| finish["Finish: every node trusts the new cluster CA alone"]
```

At the accept phase the old cluster CA signs a cross certificate of the new one. From the refresh
on, every node serves it after its own certificate, so client files that trust the old cluster CA
alone keep verifying the nodes, and the nodes keep accepting their certificates until the finish.
Nobody needs a new client file during the rotation.

The finish waits for the longest certificate lifetime after the switch: a year, or the longest
`--ttl` that `chalkctl client new` issued if that is longer. By then every client certificate of
the old cluster CA has expired, and its holders have issued new client files, which trust the new
cluster CA, as they do at every expiry. `chalkctl rotate site/ca --resume` finishes once that time
has passed. `--finish-now` finishes at once, after a leak of the old CA's key, and the nodes refuse
the old CA's client certificates from then on.

The secrets file records the rotation's phase. chalkctl rewrites it in place after every step and
rewrites `site.pub.json` beside it. `site.age.prev` keeps the version from before the
rotation until the next change after it. An encrypted
file is encrypted again to the recipients it records, unless `--recipient` replaces them. `--out`
and `--public-out` write new files instead and leave the old ones as they are. Then continue the
rotation with `--secrets` naming the new file, because only that file knows the phase. One rotation
runs at a time, and one chalkctl command at a time changes the file, holding `site.age.lock`.
With `--secrets -`, no file is locked, so start no second rotation of the cluster while one runs.

A phase that cannot finish, because a node is down or a step timed out, stops with what failed and
the command to continue:

```text
chalkctl: the accept phase of rotation site/ca stopped: node1: ...; once that is fixed, continue with chalkctl rotate site/ca --resume
```

Applying a phase again redoes nothing that is done, so `--resume` can run as often as needed.
`--timeout` sets how long each node has for a phase, 10 minutes by default.

## Rotate the node issuer

Each cluster's node issuer issues the node certificates of that cluster. It is valid for five years,
and no node certificate outlives it. With the secrets file, `chalkctl status` names its rotation
once it is due, as [Rotations due](#rotations-due) describes.

`chalkctl rotate site/node-issuer` issues a new node issuer for the cluster `site` from its cluster CA, has
every node of the cluster accept it besides the old one, delivers it to the nodes that hold the node
CA, if the image's flavor gives any node one, gives every node a certificate of it, and then has
every node accept it alone. With cluster files of one cluster, `chalkctl rotate node-issuer` names it:

```console
$ chalkctl rotate site/node-issuer --secrets=site.age
site.age records rotation site/node-issuer; the previous version is site.age.prev; site.pub.json holds the new public half
site/node-issuer: the accept phase
  node1 trusts the 1 cluster CA and the 2 node issuers of the secrets
...
  no node renews node certificates itself; chalkctl node renew issues them from the new node issuer
...
  node1 serves a certificate of the new node issuer
...
rotation site/node-issuer is finished: every node serves a certificate of the new node issuer and accepts node peers of it alone; the version from before the rotation is site.age.prev; site.pub.json holds the new public half
```

The rotation runs in one go, without pausing. It reaches the nodes that hold the node issuer first,
then the other nodes by name. Once its finish is applied, the nodes of the cluster refuse node
peers with a certificate of the old node issuer, so a removed node that kept one is cut off as a node.
A node that could not be reached stops the rotation, and
`chalkctl rotate site/node-issuer --resume` continues it.

On a cluster where no node holds the node issuer, as on one whose image has no flavor, the switch
prints the line `no node renews node certificates itself`, and every node still gets a
certificate of the new node issuer.

chalkctl writes the secrets file once per phase. `site.age.prev` keeps the version from before
the rotation while the phases run and after the finish, until the first command that changes the
file after the rotation finished.

A config or image rollback after a node issuer rotation takes no extra step. Node certificates belong to
the node and stay through either rollback, and every node trusts the cluster CA that both node issuers
chain to.

## Rotate the cluster CA

The cluster CA is the root every node and client file of the cluster trusts. Rotating it signs the
node issuer anew and gives every node a new certificate. Start the rotation:

```console
$ chalkctl rotate site/ca --secrets=site.age
site.age records rotation site/ca; the previous version is site.age.prev; site.pub.json holds the new public half
site/ca: the accept phase
  node1 trusts the 2 cluster CAs and the 1 node issuer of the secrets
  node2 trusts the 2 cluster CAs and the 1 node issuer of the secrets
site/ca: every node applied the accept phase
site/ca: the switch phase
  no node renews node certificates itself; chalkctl node renew issues them from the new node issuer
site/ca: every node applied the switch phase
site/ca: the refresh phase
  node1 serves a certificate of the new node issuer
  node2 serves a certificate of the new node issuer
site/ca: every node applied the refresh phase
rotation site/ca: the finish waits for 1 guard:
  clientCertificates: the finish waits until 2027-12-09T10:14:02Z, when the last client certificate of the old cluster CA expires (longest certificate lifetime 8760h0m0s)
chalkctl rotate site/ca --resume finishes the rotation once they pass; --finish-now finishes it now.
```

The command exits with status 0 there. The guard passes at the time it names, so `--resume`
before then prints the same lines again.

The switch gives the node issuer, signed by the new cluster CA, to the nodes that renew node
certificates, if the image's flavor gives any node that task. The refresh gives every node a
certificate of it. A node renewed earlier shows `serves a certificate of the new node issuer
already`.

Commit the new `site.pub.json`. Running nodes need no new image, and client files need nothing.
Once the time has passed, finish:

```sh
chalkctl rotate site/ca --resume --secrets=site.age
```

After a leak of the old cluster CA's key, finish at once instead. `--finish-now` names the guard it
passed:

```console
$ chalkctl rotate site/ca --finish-now --secrets=site.age
rotation site/ca: --finish-now passes 1 guard without waiting for it:
  clientCertificates: the finish waits until 2027-12-09T10:14:02Z, when the last client certificate of the old cluster CA expires (longest certificate lifetime 8760h0m0s)
site/ca: the finish phase
  node1 trusts the 1 cluster CA and the 1 node issuer of the secrets
  node2 trusts the 1 cluster CA and the 1 node issuer of the secrets
site/ca: every node applied the finish phase
rotation site/ca is finished: every node trusts the new value alone; the version from before the rotation is site.age.prev; site.pub.json holds the new public half
Client files issued before the switch whose certificates have not expired, as after a finish forced before then, are refused now; those issued during the rotation still trust the old cluster CA besides the new one when they verify the nodes, so whoever holds the old CA's key could pose as a node to them. After a leak of the old CA's key, issue them again with chalkctl client new --cluster site.
```

`--finish-now` also works when the rotation begins, so after a leak one command,
`chalkctl rotate site/ca --finish-now`, runs the whole rotation. The finish names what it cannot
reach. Client files issued during the
rotation still trust the old cluster CA when they verify the nodes, so after a leak of the old key,
issue them again with `chalkctl client new --cluster site`. A forced finish also refuses the client
files issued before the switch whose certificates have not expired; chalkctl names `chalkctl client
new` when one of them fails. The switch signed the revocation lists with the new cluster CA, so the
nodes keep refusing what they refused before.

Images with a Bootstrap CA of their own need nothing: the rotation leaves their Bootstrap CA and
its clients as they are. An image whose Bootstrap CA is the old cluster CA refuses the new admin
certificate in maintenance mode, so build it again with the new certificate before the next
install, as [Use the cluster CA instead](bootstrap-ca.md#use-the-cluster-ca-instead) describes.

A config or image rollback restores no trust: the cluster CAs are the node's own, kept apart from
its config and its image. A node rolled back after the finish still trusts the new cluster CA alone,
so it takes the client files and the secrets file from after the rotation, and refuses a client file
issued before it.

## Rotate a flavor's material

A flavor's images declare materials of their own, such as `db`'s `replicationCA` and
`clusterToken`. Rotate one by name, or a group of them by the group's name:

```console
$ chalkctl rotate db/replication --secrets=db.age
db.age records rotation db/replication; the previous version is db.age.prev; db.pub.json holds the new public half
db/replication: the accept phase
  db-1 applied the accept phase
…
db/replication: every node applied the refresh phase
db/replication: the finish phase
…
rotation db/replication is finished: every holder has the new value only; the version from before the rotation is db.age.prev; db.pub.json holds the new public half
```

Without an entry in the flavor's descriptor, the target rotates generically. In each phase
chalkctl delivers every node that holds the material its materials, one node at a time: accept adds
the new value to the node's `accepted` files, switch makes it current with the old one accepted,
refresh delivers again, and finish drops the old value. A node confirms a phase only once no unit
granted the material is pending, so a unit that still runs with the old value holds the rotation
back. The finish waits only for the outputs that `chalkctl run` issued from the old value.

The secrets file holds the new values and the phase reached, and `--resume` and `--finish-now` read
the rotation's state from it. The `.prev` file holds the bundle from before the rotation. It is one
backup for the whole file: restoring it undoes the rotation and every other change since. Keep
`.prev` and `.lock` out of version control. For SOPS, use version 3.11 or newer: chalkctl updates
the file in place, using its existing SOPS keys and encryption settings. Native JSON and age
bundles also support `--out`, which a rotation from standard input needs.

### What the file records

A rotation is recorded in the file's `rotation`, with its target and the materials it changes. Until the
switch, each material that rotates holds its new value in `next`; nodes accept the new value besides
the current one. The switch makes it current and keeps the old value in `accepted`, and the finish
drops it. The node issuer keeps its old certificate in `accepted` until the rotation ends. An `x509-ca`
whose declaration sets `crossSign` also has its new CA, signed by the old one, recorded in
`rotation.crossSigned` from the begin to the finish.

The new value is generated from the material's declaration as the cluster's images declare it now.
A rotation therefore adopts a changed subject, lifetime or algorithm, which `chalkctl secrets sync`
reports as `rotate to adopt`, and the material takes the new declaration's digest.

### Rotations a flavor declares

A flavor's descriptor may say what a rotation of one of its materials or groups does besides
delivering the new values: which nodes take each phase one at a time, which hooks run on them, and
which guards the finish waits for.
[Rotations in a flavor](../build/flavor-rotations.md) describes the entry. A target
without one rotates generically, as above, and its finish waits only for the outputs that
[the outputs record](operations.md#track-the-outputs) lists.

chalkctl reads the descriptor from the images of the cluster's nodes, so rotate a declared target
once every node runs one image.

## What does the finish wait for?

A guard is a condition the finish waits for. The finish removes the old value, so each guard holds
while something still needs that value. A guard is of one of three kinds:

| Kind | Name | Passes |
| --- | --- | --- |
| Time | `clientCertificates`, the cluster CA's; `finishAfter`, the descriptor's | when its time has come, such as the end of the old cluster CA's client certificates or of tokens the old key signed |
| Hook | the name the descriptor's `finishGuards` gives it, such as `tokensCurrent` | when the flavor's read hook answers `OK` |
| Outputs | `outputs` | when every output that [the outputs record](operations.md#track-the-outputs) tracks of the rotated materials is refreshed, expired or forgotten |

chalkctl asks every guard at once and prints the ones that hold. While each guard that holds can
pass on its own within `--timeout`, as a Hook guard that answers `RETRY` or a Time guard whose time
comes sooner, chalkctl waits for it. Otherwise it prints one line per guard and how to go on, and
exits with status 0:

```text
$ chalkctl rotate db/tokenKey --secrets=db.age
db.age records rotation db/tokenKey; the previous version is db.age.prev; db.pub.json holds the new public half
db/tokenKey: the accept phase
  db-1: gate current on db-1: OK ""
  db-1 applied the accept phase
…
db/tokenKey: every node applied the refresh phase
rotation db/tokenKey: the finish waits for 4 guards:
  finishAfter: the old value is in use until 2026-12-09T11:16:13Z, 1h0m0s after the switch
  encryptedCurrent (encrypted-current on db-1): UNANSWERED: db-1: hook failed: the store is unreachable
  sessionsMoved (sessions-moved on db-1): DENIED PINNED "1 session started before the switch: report-7c9f"
  tokensCurrent (tokens-current on db-1): RETRY "14 clients may hold tokens of the old key until they renew them"
chalkctl rotate db/tokenKey --resume finishes the rotation once they pass; --finish-now finishes it now.
```

Each line says what to do:

| Line | Meaning | What to do |
| --- | --- | --- |
| `<name>: the old value is in use until <time>` | a Time guard | wait until then, then `chalkctl rotate <target> --resume` |
| `<name> (<hook> on <node>): RETRY "<message>"` | the cluster gets there on its own | wait, then `--resume` |
| `<name> (<hook> on <node>): DENIED <reason> "<message>"` | someone must act first, as the message says | act on the message, then `--resume` |
| `<name> (<hook> on <node>): UNANSWERED: <error>` | the hook failed, ran out of time, or reached no node | fix what the error names, then `--resume` |
| `outputs: <n> outputs derived from <material> were issued by the old value…` | outputs of `chalkctl run` were made from the old value | run the commands printed below the line, then `--resume` |

None of these fails the rotation. `--resume` asks every guard again and finishes once none holds.

## Refresh the outputs a rotation makes stale

Files that `chalkctl run` wrote from a rotated material, such as client certificates issued from a
CA, go stale once every node accepts the new value: from then on the CA issues from the new value,
which is the only one the finish keeps. chalkctl names them at that point, waits for them at the
finish, and prints the command that refreshes each:

```text
$ chalkctl rotate db/replication --secrets=db.age
…
db/replication: every node applied the accept phase
db/replication: 1 output derives from replicationCA, which issues from its new value now; refresh it before the finish:
  chalkctl run acmedb client-cert --cluster db --user backup --cert /home/op/db/backup.pem --overwrite --secrets db.age
db/replication: the switch phase
…
db/replication: every node applied the refresh phase
rotation db/replication: the finish waits for 1 guard:
  outputs: 1 output derived from replicationCA was issued by the old value, which the finish stops trusting; refresh it:
    chalkctl run acmedb client-cert --cluster db --user backup --cert /home/op/db/backup.pem --overwrite --secrets db.age
chalkctl rotate db/replication --resume finishes the rotation once they pass; --finish-now finishes it now.
```

Run the printed command, then continue:

```text
$ chalkctl run acmedb client-cert --cluster db --user backup --cert /home/op/db/backup.pem --overwrite --secrets db.age
issue   leaf from db/replicationCA, CN=backup, 720h          OK  sha256:b6208602750b… (credential, redacted)
wrote /home/op/db/backup.pem (mode 0600)
recorded in /home/op/db/runs/db.outputs.json: derives from replicationCA, issued by sha256:bee4a1546767
$ chalkctl rotate db/replication --resume --secrets=db.age
db/replication: the finish phase
…
rotation db/replication is finished: every holder has the new value only; the version from before the rotation is db.age.prev; db.pub.json holds the new public half
1 output still trusts the old value of replicationCA besides the new one; refresh it to drop it:
  chalkctl run acmedb client-cert --cluster db --user backup --cert /home/op/db/backup.pem --overwrite --secrets db.age
```

The output refreshed during the rotation keeps working after the finish, since the new value issued
it. It still trusts the old value besides the new one, so the advice after the end refreshes it once
more to drop that trust. No rotation waits for this second refresh.
[Which outputs does chalkctl track?](operations.md#track-the-outputs) describes the
record and `chalkctl runs outputs`.

## Finish now after a leak

`--finish-now` passes every guard that allows it without asking it, and names each one it passed.
It works on a rotation the secrets file records and when the rotation begins, so after a leak one
command runs the whole rotation:

```text
$ chalkctl rotate db/replication --finish-now --secrets=db.age
db.age records rotation db/replication; the previous version is db.age.prev; db.pub.json holds the new public half
db/replication: the accept phase
…
db/replication: every node applied the refresh phase
rotation db/replication: --finish-now passes 1 guard without waiting for it:
  outputs: 1 output derived from replicationCA stops working at the finish; refresh it afterwards:
    chalkctl run acmedb client-cert --cluster db --user backup --cert /home/op/db/backup.pem --overwrite --secrets db.age
db/replication: the finish phase
…
rotation db/replication is finished: every holder has the new value only; …
```

A Hook guard that `--finish-now` passes is listed as `not asked`. Whatever the guards waited for
breaks at the finish: outputs issued by the old value stop working, and clients that still hold
tokens of the old key are refused.

A flavor can declare a guard that `--finish-now` never passes, for a guard that keeps data
readable, such as one that waits until no object is encrypted with the old key. chalkctl still asks
it, and the finish waits until it answers `OK`:

```text
$ chalkctl rotate db/tokenKey --finish-now --secrets=db.age
rotation db/tokenKey: the finish waits for 1 guard:
  encryptedCurrent (encrypted-current on db-1): UNANSWERED: db-1: hook failed: the store is unreachable
encryptedCurrent cannot be overridden. chalkctl rotate db/tokenKey --resume finishes the rotation once they pass.
```

## Rotations of several clusters

Each cluster runs one rotation at a time, and rotations of different clusters run at once, each on
its own secrets file. A rotation holds its cluster's run lock, `runs/<cluster>.lock`, for its whole
run, and locks the secrets file only for each write. Each write puts the rotation's part of the
file into the file as it is at that moment, so a command that changes the rest of the file, such
as `chalkctl client new`, writes between its saves. If the rotation's part changed since the
rotation read it, the save is refused, and `--resume` continues from the file as it is.

A rotation waits for the cluster's run lock while another command holds it, saying so:

```text
waiting for the run of db (chalkctl rotate db/clusterToken (pid 41377))
```

With `--out`, or with the secrets from standard input, it holds the secrets file's lock for the
whole command, so it does not wait: it fails naming the holder, and you run it again once that
command ended.

`chalkctl node revoke`, `node unrevoke`, `node remove` and `node prune-revoked` change the trust
generation and the revocation lists. They take the cluster's run lock the same way and wait for
it while another command holds it, so no rotation runs while they change the lists. They then lock the secrets file for each write alone. A secrets file from standard input
can't be written back, so they refuse it. A node issuer rotation moves the trust generation as well:
its save raises the file's generation to its own when the file's is lower.

A cluster CA rotation does not begin while the cluster's node issuer rotates, nor the converse, since
both change the node issuer.

## Rotations due

With the secrets file, `chalkctl status` lists the rotations that run and those due. A rotation is
due from the renewal window of the CA it replaces, two thirds into its lifetime:

```text
rotation running: db/clusterToken, phase refresh (applied)
rotation due: db/replicationCA expires 2027-03-01 (renewal window since 2026-12-01); run chalkctl rotate db/replicationCA
```

A Cluster's `rotationPolicy` says whether the [chalkos controller](https://controller.chalkos.dev/)
rotates its targets by itself. Without one it does, as with `{auto: true}`; `{auto: false}` leaves
the rotations to an operator. `status` says which applies. chalkctl never rotates by itself, so a
cluster without the controller runs the rotations `status` names with `chalkctl rotate`.

## Check that it worked

`chalkctl status` lists what a node trusts under `trust:`, by the first 16 hex digits of each
fingerprint. During a cluster CA rotation a node trusts two:

```console
$ chalkctl status node1
...
trust:
  cluster CA  <old fingerprint>, <new fingerprint>
...
```

After the finish, the line shows one fingerprint again. The `certificates:` section shows each
certificate's expiry, and a problem beside it when one needs doing, such as a renewal that fails.

## If it fails

- `another chalkctl command is changing site.age; wait for it to end, then run this one again`:
  another command holds the lock, such as a rotation still waiting for a node.
- `site.age changed since chalkctl read it and was left as it is; look at what changed it, then
  run the command again`: an editor or a `git checkout` changed the file during the command.
- `rotation site/ca is in its accept phase; finish it first`: a rotation started earlier is not
  finished. Continue it with `chalkctl rotate site/ca --resume`, or `--finish-now`, before you
  start another, such as `chalkctl rotate site/node-issuer`.
-  A node that stays unreachable blocks every phase. Remove it from the cluster files, or
  reinstall it, before you resume. A rotation skips a node whose certificate its name's cutoff
  revokes, or whose name is retired, and names it once:
  `skipping node1: revoked: its certificate was issued 2026-11-20T10:02:44Z, before the cutoff 2026-12-04T09:14:00Z`.
  A run resumed after the switch of a cluster CA rotation skips a revoked node too, although the
  node trusts only the old CA and refuses the run's admin certificate: the node presents its own
  certificate before it refuses. The run counts that certificate only when it passes the run's
  check of the node, so a certificate that fails the check, such as a self-signed one, makes the
  run wait for the node.
  `--ignore-revoked` skips no node, so a revoked node still in the cluster files receives the new
  CA and its certificates. Remove revoked nodes from the cluster files first; chalkctl warns of
  this at each run.
- `the secrets file is stale: trust generation 6 is older than 8, which node1 and node2 hold. ...`:
  another copy of the secrets file went on with a rotation or a revocation. Use that copy, as
  [The trust generation refuses a stale secrets file](../how-it-works/node/trust.md#the-trust-generation-refuses-a-stale-secrets-file)
  explains.
- A node unrevoked while a rotation waits at its finish or stopped at a node takes part from the
  next run on, but it missed the earlier phases, and the rotation may stop at it. Unrevoke nodes before or after a rotation.

## What next

- [Revocation](revocation.md) cuts off one name without a rotation.
- [Rotations in a flavor](../build/flavor-rotations.md) declares what a rotation of a flavor's
  material does and what its finish waits for.
- [Security model](../how-it-works/node/security.md) explains what each CA and key protects.
- [`chalkctl rotate`](../reference/cli/chalkctl_rotate.md) lists every flag.

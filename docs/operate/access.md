---
title: "Manage access and certificates"
description: "Give and revoke access to the nodes, keep node certificates valid, and rotate the cluster CA and the node issuer"
---

# Manage access and certificates

This page is for an operator who decides who may run chalkctl against the nodes and keeps the
cluster's certificates valid. At the end each person holds a client file of the role they need,
node certificates renew before they expire, and the cluster CA and the node issuer can be replaced while
the nodes keep running. Every command on this page needs the secrets file, which holds each CA's
key.

## Before you begin

You need the workstation that [Set up your workstation](workstation.md) describes, with the secrets
file `site.age` of the cluster `site` and the cluster files. A rotation also needs every node of the
cluster running and reachable, because each phase waits until every node confirms it.

[Certificates](../how-it-works/node/certificates.md) shows the CAs this page changes and what each
one issues, and [Certificates](../reference/certificates.md) in the reference lists their lifetimes
and when status warns about them.

## Issue a client file per person

A client file holds a certificate of one role, its key and the cluster CA. It lets a person run
chalkctl without the secrets file. Issue one per person with `chalkctl client new`:

```sh
chalkctl client new --cluster site --name alice --role operator --ttl 2160h --out alice.json --secrets=site.age
```

`--role` is reader, operator or admin. Give each person the least role their work needs.
[Choose a role for each client file](workstation.md#choose-a-role-for-each-client-file) says what each role
may do and where the file goes, and
[Pass the secrets file or a client file](workstation.md#pass-the-secrets-file-or-a-client-file)
lists the role each command needs.

The certificate is valid for 30 days with the admin role, 90 days with the operator role and a
year with the reader role, unless `--ttl` gives another validity. chalkctl warns during the last
third of a client file's lifetime. Hand the file over as you would a private key, because it
holds one.

## Take access away

A client file keeps working until its certificate expires, its name is revoked, or the nodes no
longer trust the cluster CA it chains to. To take access away:

- Revoke the file's name, the `--name` it was issued with. Every node of the cluster then refuses
  the certificates of that name issued until now:

    ```console
    $ chalkctl node revoke grafana --reason "laptop lost" --secrets=site.age
    revocations v3: certificates of grafana issued before 2026-12-04T10:02:00Z are revoked
    trust generation 9 → 10
    pushed to 4 of 4 nodes
    ```

    A file issued later under the same name works. A node that was unreachable refuses the old
    file once it gets the list with its next delivery. The cutoff comes from your workstation's
    clock, so a file issued just before the revoke by a machine whose clock runs ahead can pass
    it. When the old file must stop working for certain, retire the name with `--retire` or
    rotate the cluster CA.
- Let the file expire. A short `--ttl` limits how long a file works.
- Rotate the cluster CA, as [Rotate the cluster CA](#rotate-the-cluster-ca) describes, and finish
  it with `--finish-now`. Every client file issued before the rotation's switch stops working at
  the finish. Files issued during the rotation keep working, so issue new ones then to everyone who
  keeps access.

## Renew node certificates

Each node serves a node certificate, which chalkctl verifies. It is valid for a year, and never
beyond the node issuer that issued it.

An image's flavor can renew the node certificate on the node: chalkd then checks about every hour,
and once two thirds of the certificate's lifetime have passed, it creates a new key and asks the
flavor for a certificate. A failed attempt keeps the current certificate and retries later.

An image without a flavor, or with one that does not renew it, renews nothing on its own. Renew its
certificate with `chalkctl node renew` once a year, before it expires:

```console
$ chalkctl node renew node1 --secrets=site.age
node1 serves a new node certificate; it expires <date>
```

`<date>` is a year from the renewal, in RFC 3339 form. chalkd checks the certificate on such a
node too. Once two thirds of its lifetime have passed, the node's status shows
`the node certificate expires on <date>; this image cannot renew it on its own; run chalkctl node renew node1`,
with `expired on` once it has expired.

`chalkctl node renew` refuses a revoked node unless `--ignore-revoked` is given, and then moves the
node's cutoff past the new certificate, so the node stays revoked:

```text
chalkctl: node1 stays revoked: its cutoff moves to 2026-12-04T11:30:01Z, past the certificate it gets (trust generation 11)
```

`chalkctl node renew` also renews a node whose certificate has expired, such as a node switched off
for months. To reach it, chalkctl trusts the node's old key, so someone who stole that key and sits
in the node's network path could receive the new certificate. Renewing before expiry avoids that.
[Recover a node](recover-node.md) covers a node that cannot renew.

## Rotate the node issuer before it expires

Each cluster's node issuer issues the node certificates of that cluster. It is valid for five years,
and no node certificate outlives it. With the secrets file, `chalkctl status` names its rotation
once it is due, as [Rotations due](secrets.md#rotations-due) describes.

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

## Choose what to rotate

`chalkctl rotate` replaces one of three kinds of value across the cluster:

| Target | What it replaces | What it revokes |
| --- | --- | --- |
| `<cluster>/ca` | The cluster CA and the node issuer, and every node certificate | Every client file issued before, and the node certificates of nodes outside the rotation |
| `<cluster>/node-issuer` | The node issuer, and every node certificate | Nothing |
| `<cluster>/<material>` | A material, or a group of materials, that the cluster's images declare, and what it issued | What the old value signed or issued |

Rotate when a key may have leaked, when someone who held a client file should lose access, or well
before a CA expires. The cluster CA is valid for ten years, and status warns a year ahead.
[Declare managed materials](../build/pass-secrets.md#declare-managed-materials) describes the
materials an image declares, and
[Rotate the cluster secrets file in place](secrets.md#rotate-the-cluster-secrets-file-in-place)
how their rotations run.

## Choose between revocation and a rotation

`chalkctl node revoke` cuts off one name, a node's or a client file's, at once, on every node of
the cluster. The cluster keeps running as it is, and no CA changes. A rotation replaces a CA and
with it every certificate it issued, so it cuts off everyone who holds an old one. Choose by what
was lost:

| What was lost | What cuts it off |
| --- | --- |
| A node that is reinstalled under its name | `chalkctl node revoke`; when the old machine may be compromised, reinstall it under a new name and retire the old one instead |
| A node that leaves for good | `chalkctl node revoke --retire` |
| A node whose disk held the node issuer | `chalkctl node revoke --retire`, then `chalkctl rotate <cluster>/ca` and `chalkctl rotate <cluster>/node-issuer` |
| A client file | `chalkctl node revoke` with the file's name, or `chalkctl rotate <cluster>/ca` |

A node that holds the node issuer's key can issue certificates of new names, so it needs the
rotations. `chalkctl rotate <cluster>/node-issuer` cuts off, as a node peer, every node whose
certificate the old node issuer issued.

A cutoff lets a node reinstalled under the name back in, since the install issues a certificate
after the cutoff. A retired name is never issued again, and a new machine needs a new name.
[Add and remove nodes](add-remove-nodes.md#revoke-a-nodes-old-certificates) shows both commands.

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

Images with a Bootstrap CA of their own, from `chalkbuild bootstrap-ca new`, need nothing: the
rotation leaves their Bootstrap CA and its clients as they are. An image whose Bootstrap CA is the
old cluster CA refuses the new admin certificate in maintenance mode. Before you install from such
an image, extract the new certificate with `jq -r '.ca[0]' site.pub.json > bootstrap-ca.pem` and
build it again.

A config or image rollback restores no trust: the cluster CAs are the node's own, kept apart from
its config and its image. A node rolled back after the finish still trusts the new cluster CA alone,
so it takes the client files and the secrets file from after the rotation, and refuses a client file
issued before it.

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

## If something goes wrong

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

- [Security model](../how-it-works/node/security.md) explains what each CA and key protects.
- [`chalkctl rotate`](../reference/cli/chalkctl_rotate.md) lists every flag.

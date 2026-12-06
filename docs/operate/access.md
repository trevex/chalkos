---
title: "Manage access and certificates"
description: "Give and revoke access to the nodes, keep node certificates valid, and rotate the OS CA and the node CA"
---

# Manage access and certificates

This page is for an operator who decides who may run chalkctl against the nodes and keeps the
cluster's certificates valid. At the end each person holds a client file of the role they need,
node certificates renew before they expire, and the OS CA and the node CA can be replaced while
the nodes keep running. Every command on this page needs the secrets file, which holds each CA's
key.

## Before you begin

You need the workstation that [Set up your workstation](workstation.md) describes, with the secrets
file `secrets.age` and the fleet documents. A rotation also needs every node of the cluster running
and reachable, because each phase waits until every node confirms it.

[Certificates](../how-it-works/node/certificates.md) shows the CAs this page changes and what each
one issues, and [Certificates](../reference/certificates.md) in the reference lists their lifetimes
and when status warns about them.

## Issue a client file per person

A client file holds a certificate of one role, its key and the OS CA. It lets a person run chalkctl
without the secrets file. Issue one per person with `chalkctl client new`:

```sh
chalkctl client new --name alice --role operator --ttl 2160h --out alice.json --secrets=secrets.age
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
longer trust the OS CA it chains to. To take access away:

- Revoke the file's name, the `--name` it was issued with. Every node of the fleet then refuses
  the certificates of that name issued until now:

    ```console
    $ chalkctl node revoke grafana --reason "laptop lost" --secrets=secrets.age
    revocations v3: certificates of grafana issued before 2026-12-04T10:02:00Z are revoked
    trust generation 9 → 10
    pushed to 4 of 4 nodes
    ```

    A file issued later under the same name works. A node that was unreachable refuses the old
    file once it gets the list with its next delivery. The cutoff comes from your workstation's
    clock, so a file issued just before the revoke by a machine whose clock runs ahead can pass
    it. When the old file must stop working for certain, retire the name with `--retire` or
    rotate the OS CA.
- Let the file expire. A short `--ttl` limits how long a file works.
- Rotate the OS CA, as [Rotate the OS CA](#rotate-the-os-ca) describes. Every client file issued
  before the rotation stops working. Issue new files at the rotation's first pause to everyone who
  keeps access.

!!! note "With the Kubernetes flavor, kubeconfigs are revoked with the Kubernetes CA"

    A kubeconfig chains to the Kubernetes CA, which an OS CA rotation does not touch.
    [Revoke Kubernetes access](../kubernetes/rotate-kubernetes-cas.md#revoke-kubernetes-access)
    covers kubeconfigs and service-account tokens.

## Renew node certificates

Each node serves a node certificate, which chalkctl verifies. It is valid for a year, and never
beyond the node CA that issued it.

With the Kubernetes flavor, a node renews its own certificate. chalkd checks about every hour.
Once two thirds of the certificate's lifetime have passed, it creates a new key and asks a
control plane at the cluster endpoint for a certificate. A control plane signs its own with the
node CA it holds. A failed attempt keeps the current certificate and retries later. Nothing needs
doing until `chalkctl status` reports a problem on the `node` line under `certificates:`.

A worker renews through a control plane's hook `issue-node-certificate`, which refuses a retired
name and a name whose cutoff lies in the future. chalkd refuses a node whose certificate its
name's cutoff revokes before the hook runs, so a revoked node renews nothing. `chalkctl node renew`
renews a node's certificate from the secrets file without asking the control planes, for example
while no control plane answers. It refuses a revoked node unless `--ignore-revoked` is given, and
then moves the node's cutoff past the new certificate, so the node stays revoked:

```text
chalkctl: w1 stays revoked: its cutoff moves to 2026-12-04T11:30:01Z, past the certificate it gets (trust generation 11)
```

A node whose image runs no Kubernetes has no control plane to ask. Renew its certificate with
`chalkctl node renew` once a year, before it expires:

```console
$ chalkctl node renew w1 --secrets=secrets.age
w1 serves a new node certificate; it expires <date>
```

`<date>` is a year from the renewal, in RFC 3339 form. chalkd checks the certificate on such a
node too. Once two thirds of its lifetime have passed, the node's status shows
`the node certificate expires on <date>; this image cannot renew it on its own; run chalkctl node renew w1`,
with `expired on` once it has expired.

`chalkctl node renew` also renews a node whose certificate has expired, such as a node switched off
for months. To reach it, chalkctl trusts the node's old key, so someone who stole that key and sits
in the node's network path could receive the new certificate. Renewing before expiry avoids that.
[Recover a node](recover-node.md) covers a node that cannot renew.

## Rotate the node CA before it expires

Each cluster's node CA issues the node certificates of that cluster, and with the Kubernetes flavor
the control planes hold it to renew them. It is valid for five years. No node certificate outlives
it, so control planes warn once less than 18 months remain, with
`node CA expires <date>; run chalkctl rotate lab/node-ca`.

`chalkctl rotate lab/node-ca` issues a new node CA for the cluster `lab` from the OS CA, has every
node of the cluster accept it besides the old one, delivers it to the nodes that hold the node CA,
gives every node a certificate of it, and then has every node accept it alone. On a fleet of one
cluster, `chalkctl rotate node-ca` names it:

```console
$ chalkctl rotate lab/node-ca --secrets=secrets.age
secrets.age records the rotation of the node CA; the previous version is secrets.age.prev; secrets.pub.json holds the new public half
node-ca: the accept phase
  cp1 trusts the 1 OS CA and the 2 node CAs of the secrets
...
  cp1 renews node certificates with the new node CA
...
  w1 serves a certificate of the new node CA
...
the rotation of the node CA is finished: every node serves a certificate of the new node CA and accepts node peers of it alone; the version from before the rotation is secrets.age.prev; secrets.pub.json holds the new public half
```

The rotation runs in one go, without pausing. It reaches the control planes first, then the other
nodes by name. Once its finish is applied, the nodes of the cluster refuse node peers with a
certificate of the old node CA, so a removed node that kept one is cut off as a node. A node that
could not be reached stops the rotation, and `chalkctl rotate lab/node-ca --resume` continues it.

On a cluster without Kubernetes, such as a pair of routers, no node holds the node CA. The switch
then prints
`no node renews node certificates itself; chalkctl node renew issues them from the new node CA`,
and every node still gets a certificate of the new node CA.

chalkctl writes the secrets file once per phase. `secrets.age.prev` keeps the version from before
the rotation while the phases run and after the finish, until the first command that changes the
file after the rotation finished.

A config or image rollback after a node CA rotation takes no extra step. Node certificates belong
to the node and stay through either rollback, and every node trusts the OS CA that both node CAs
chain to.

## Choose what to rotate

`chalkctl rotate` replaces one of five kinds of value across the cluster. Three of them exist only
on the Kubernetes flavor:

| Kind | What it replaces | What it revokes |
| --- | --- | --- |
| `os-ca` | The OS CA and the node CA, and every node certificate | Every client file issued before, and the node certificates of nodes outside the rotation |
| `node-ca` | The node CA, and every node certificate | Nothing |
| `cas` (Kubernetes) | The Kubernetes, front-proxy, etcd and kubelet serving CAs, and every certificate they issued | Every kubeconfig issued before |
| `serviceAccountKey` (Kubernetes) | The key that signs service-account tokens | Tokens signed with the old key |
| `encryptionKey` (Kubernetes) | The key that encrypts Secrets in etcd | Nothing; old data is encrypted again |

Rotate when a key may have leaked, when someone who held a client file should lose access, or well
before a CA expires. The OS CA is valid for ten years, and status warns a year ahead.
[Rotate the Kubernetes CAs and keys](../kubernetes/rotate-kubernetes-cas.md) covers the three
Kubernetes kinds.

## Choose between revocation and a rotation

`chalkctl node revoke` cuts off one name, a node's or a client file's, at once, on every node of
the fleet. The clusters keep running as they are, and no CA changes. A rotation replaces a CA and
with it every certificate it issued, so it cuts off everyone who holds an old one. Choose by what
was lost:

| What was lost | What cuts it off |
| --- | --- |
| A node that is reinstalled under its name | `chalkctl node revoke`; with the Kubernetes flavor, when the old machine may be compromised, reinstall it under a new name and retire the old one instead |
| A node that leaves for good | `chalkctl node revoke --retire` |
| A control plane, or its disk | `chalkctl etcd leave` or `chalkctl etcd remove-member`, `chalkctl node revoke --retire`, then `chalkctl rotate os-ca`, `chalkctl rotate <cluster>/node-ca` and `chalkctl rotate <cluster>/cas` |
| A client file | `chalkctl node revoke` with the file's name, or `chalkctl rotate os-ca` |
| A kubeconfig | `chalkctl rotate <cluster>/cas` |

A control plane needs the rotations because its disk holds the node CA's and the Kubernetes CA's
keys, with which it can issue certificates of new names. `chalkctl rotate <cluster>/node-ca` cuts
off, as a node peer, every node whose certificate the old node CA issued.

A cutoff lets a node reinstalled under the name back in, since the install issues a certificate
after the cutoff. A retired name is never issued again, and a new machine needs a new name.
[Add and remove nodes](add-remove-nodes.md#revoke-a-nodes-old-certificates) shows both commands,
and [Kubernetes certificates](../how-it-works/kubernetes/certificates.md#revocation-reaches-kubernetes-through-retired-names)
lists what a revoked node can still do in Kubernetes.

## Act at the pauses of a rotation

A rotation moves through four phases: accept, switch, refresh and finish. Every node confirms a
phase before the next one starts, so no node presents a certificate that another node does not
trust yet. The OS CA's rotation pauses twice, after accept and after refresh, for you to act:

```mermaid
flowchart TD
    start["chalkctl rotate os-ca"] --> accept["Accept: every node trusts both OS CAs"]
    accept --> pause1(["Pause: issue new client files"])
    pause1 -->|resume| switch["Switch: control planes get the new node CA"]
    switch --> refresh["Refresh: every node gets a certificate of the new node CA"]
    refresh --> pause2(["Pause: build images and installer again"])
    pause2 -->|finish| finish["Finish: every node trusts the new OS CA alone"]
    finish --> reissue(["Issue the new client files again"])
```

The diagram shows the phases in order and the three points, drawn round, where you act:

1. After accept, issue new client files. Files issued then carry both OS CAs, so they keep working
   through the rotation and after it. Files from before the rotation stop verifying the nodes from
   the switch on.
2. After refresh, build the images and the installer again from the new `secrets.pub.json`.
   Images carry the OS CA that maintenance mode accepts, so an install from an older image fails.
3. After the finish, issue the client files once more. Files issued during the rotation still trust
   the old OS CA when they verify the nodes, so whoever holds the old key could pose as a node to
   them.

`chalkctl rotate os-ca --resume` continues after the first pause, and
`chalkctl rotate os-ca --finish` runs the finish after the second.

The secrets file records the rotation's phase. chalkctl rewrites it in place after every step and
rewrites `secrets.pub.json` beside it. `secrets.age.prev` keeps the version from before the
rotation until the next change after it. An encrypted
file is encrypted again to the recipients it records, unless `--recipient` replaces them. `--out`
and `--public-out` write new files instead and leave the old ones as they are. Then continue the
rotation with `--secrets` naming the new file, because only that file knows the phase. One rotation
runs at a time, and one chalkctl command at a time changes the file, holding `secrets.age.lock`.
With `--secrets -`, no file is locked, so start no second rotation of the cluster while one runs.

A phase that cannot finish, because a node is down or a step timed out, stops with what failed and
the command to continue:

```text
chalkctl: the accept phase of the rotation of the OS CA stopped: w1: ...; once that is fixed, continue with chalkctl rotate os-ca --resume
```

Applying a phase again redoes nothing that is done, so `--resume` can run as often as needed.
`--timeout` sets how long each node has for a phase, 10 minutes by default.

## Rotate the OS CA

The OS CA is the root every node and client file trusts. Rotating it replaces the node CA too and
gives every node a new certificate. Start the rotation:

```console
$ chalkctl rotate os-ca --secrets=secrets.age
secrets.age records the rotation of the OS CA; the previous version is secrets.age.prev; secrets.pub.json holds the new public half
os-ca: the accept phase
  cp1 trusts the 2 OS CAs of the secrets
  w1 trusts the 2 OS CAs of the secrets
os-ca: every node applied the accept phase
Every node trusts the old and the new OS CA. Issue new client files now with chalkctl client new: they carry both OS CAs and work throughout the rotation and after it. Client files from before the rotation stop verifying the nodes from the switch on and are refused at the finish. Then continue with chalkctl rotate os-ca --resume, which makes the new OS CA issue.
```

Issue a new client file for everyone who keeps access, with `chalkctl client new`. Then resume:

```console
$ chalkctl rotate os-ca --resume --secrets=secrets.age
os-ca: the switch phase
  cp1 renews node certificates with the new node CA
os-ca: every node applied the switch phase
os-ca: the refresh phase
  cp1 serves a certificate of the new node CA
  w1 serves a certificate of the new node CA
os-ca: every node applied the refresh phase
Every node serves a certificate of the new node CA and trusts the old and the new OS CA. Client files from before the rotation cannot verify the nodes any more and are refused after the finish: issue new ones with chalkctl client new. Build images and installer media again from secrets.pub.json; older ones trust the old OS CA alone, and installing from them fails. Then remove the old OS CA with chalkctl rotate os-ca --finish.
```

The switch gives the new node CA to the nodes that renew node certificates: with the Kubernetes
flavor, the control planes. The refresh gives every node a certificate of it. A node renewed earlier
shows `serves a certificate of the new node CA already`.

Commit the new `secrets.pub.json`, and have the installer and the images you keep for installs built
again. Running nodes need no new image. The next image built carries the new OS CA, which gives it
a new root hash like any other change. Then finish:

```sh
chalkctl rotate os-ca --finish --secrets=secrets.age
```

The finish ends with
`the rotation of the OS CA is finished: every node trusts the new value alone`, followed by where
the files went and the reminder to issue the client files again. The switch signed the revocation
lists with the new OS CA, so the nodes keep refusing what they refused before.

A config or image rollback restores no trust: the OS CAs are the node's own, kept apart from its
config and its image. A node rolled back after the finish still trusts the new OS CA alone, so it
takes the client files and the secrets file from after the rotation, and refuses a client file
issued before it.

## Check that it worked

`chalkctl status` lists what a node trusts under `trust:`, by the first 16 hex digits of each
fingerprint. During an OS CA rotation a node trusts two:

```console
$ chalkctl status w1
...
trust:
  OS CA  <old fingerprint>, <new fingerprint>
...
```

After the finish, the line shows one fingerprint again. The `certificates:` section shows each
certificate's expiry, and a problem beside it when one needs doing, such as a renewal that fails.

## If something goes wrong

- `another chalkctl command is changing secrets.age; wait for it to end, then run this one again`:
  another command holds the lock, such as a rotation still waiting for a node.
- `secrets.age changed since chalkctl read it and was left as it is; look at what changed it, then
  run the command again`: an editor or a `git checkout` changed the file during the command.
- `a rotation of the OS CA runs, in its accept phase; continue it with chalkctl rotate os-ca
  --resume or --finish`: a rotation started earlier is not finished. Finish it before you start
  another, such as `chalkctl rotate lab/node-ca`.
-  A node that stays unreachable blocks every phase. Remove it from the fleet documents, or
  reinstall it, before you resume. A rotation skips a node whose certificate its name's cutoff
  revokes, or whose name is retired, and names it once:
  `skipping w1: revoked: its certificate was issued 2026-11-20T10:02:44Z, before the cutoff 2026-12-04T09:14:00Z`.
  `--ignore-revoked` skips no node, so a revoked node still in the fleet documents receives the new
  CA and its certificates. Remove revoked nodes from the fleet documents first; chalkctl warns of
  this at each run.
- `the secrets file is stale: trust generation 6 is older than 8, which cp1 and cp2 hold. ...`:
  another copy of the secrets file went on with a rotation or a revocation. Use that copy, as
  [The trust generation refuses a stale secrets file](../how-it-works/node/trust.md#the-trust-generation-refuses-a-stale-secrets-file)
  explains.
- A node unrevoked while a rotation is paused takes part from the next run on, but it missed the
  earlier phases, and the rotation may stop at it. Unrevoke nodes before or after a rotation.

## What next

- [Rotate the Kubernetes CAs and keys](../kubernetes/rotate-kubernetes-cas.md) replaces what the
  API server and etcd trust.
- [Security model](../how-it-works/node/security.md) explains what each CA and key protects.
- [`chalkctl rotate`](../reference/cli/chalkctl_rotate.md) lists every flag.

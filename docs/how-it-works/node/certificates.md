---
title: "Certificates"
description: "The cluster CA, the node issuer and the certificates of the node API, how they are renewed and rotated, and why the clock matters"
---

# Certificates

`chalkctl status` lists the certificates a node holds and the CAs it trusts. For a node whose node
certificate is due for renewal, it prints lines such as these. `<date>` is
an expiry date, `<fingerprint>` the first 16 hex digits of the CA certificate's SHA-256
fingerprint, `<server>` the time server the clock follows and `<offset>` the clock's offset from
it in seconds.

```text
certificates:
  node        expires <date>  the node certificate expires on <date>; this image cannot renew it on its own; run chalkctl node renew w1
  cluster CA  expires <date>
trust:
  cluster CA  <fingerprint>
time: synchronised to <server>, offset <offset> s
```

Two certificate authorities of each cluster authenticate the node API that chalkd serves: the
cluster CA and the node issuer below it.
`chalkctl gen secrets` generates them once and keeps them in the cluster's secrets file. This
page explains what each one issues, how the certificates are renewed, how a CA is replaced, and
why a node's clock decides what it accepts. [Certificates](../../reference/certificates.md) in the
reference lists every CA and certificate with its lifetime and renewal point.

## The cluster CA issues clients and the cluster's node issuer

The cluster CA is the root of a cluster's node API. Its subject names the cluster and the month
it was made, such as `chalkos cluster CA lab 2026-12`. It lives ten years and issues two things:

- client certificates, with the role in their Organization;
- the cluster's node issuer, an intermediate that lives five years.

A node issuer issues the node certificates of its cluster and nothing else. Its subject names the
cluster and the month it was made, such as `chalkos node issuer lab 2026-12`, so a log line or a
refusal tells the node issuers apart. It exists so that the nodes a flavor lets hold it can renew node
certificates without holding the cluster CA's key. Its extended key usages allow TLS servers and
clients alone, and its path length of 0 forbids any CA below it. A node that holds the node issuer
and is taken over can therefore issue node certificates, but no client certificate of a role and
no CA. chalkd gives any certificate that chains through the node issuer the role `node`, whatever its subject says,
as [Security model](security.md#chalkd-checks-the-role-of-every-request) explains.

The diagram shows the branches below the cluster CA of the cluster `lab`: its node certificates
through its node issuer, and client certificates directly.

```mermaid
flowchart TD
    osca["cluster CA lab"] --> labca["node issuer lab"]
    labca --> labcert["node certificates of lab"]
    osca --> client["client certificates: client files, chalkctl's admin certificate"]
```

## A node accepts node peers of its own cluster alone

Each node's trust names its cluster and that cluster's node issuer, as
[Trust](trust.md#the-trust-bundle-names-the-nodes-cluster) describes. chalkd accepts a peer with
the role `node` only when its certificate comes from one of those node issuers, and logs the refusal
otherwise:

```text
chalkd[812]: rejected peer n9 (issuer chalkos node issuer db-a 2026-12): a node of cluster lab must
  present a certificate from node issuer lab
```

chalkctl checks the same in the other direction: with the secrets
file, a node must present a certificate of the node issuer of the cluster the cluster files put it
in. Client certificates come from the cluster CA and reach the nodes of that cluster alone.

Every CA has an ECDSA P-256 key, and no two CAs of a secrets file may share one. Every certificate
chalkos issues is capped at its CA's own expiry and backdated by exactly an hour, so a node whose
clock lags slightly still accepts it. A certificate's issuance time is therefore its `notBefore`
plus an hour; no extension carries it. The one exception is a certificate signed by a clock that
lags the CA's: it starts with its CA, and its issuance time reads as the CA's, later than the
signer's clock and no later than the real signing.

## A node certificate carries the node's name

A node's node certificate is what chalkd serves and what it presents to renew itself. Its subject is
the node's name in the cluster files, which chalkd takes as the node's name. It also names the
host name the node's `Host` document gives and the node's addresses. It lives one year and is stored
with its key and the node issuer's certificate in one file on STATE, `/state/chalkd/node.pem`. chalkctl
issues the first one at install.

Client certificates come from the cluster CA directly. A client file from
[`chalkctl client new`](../../reference/cli/chalkctl_client_new.md) holds one, valid by default
(`--ttl`) for 30 days with the admin role, 90 days with the operator role and a year with the
reader role. A command that reads the secrets file issues itself an admin certificate that
lives one hour and exists only in memory.

## Who renews a node certificate

chalkd checks its node certificate about hourly on every node in normal mode. Once two thirds of
its lifetime have passed, the certificate is due, and chalkd renews it in the first way that
applies:

1. The node holds its cluster's node issuer with its key, as a flavor's `chalkos.secrets.shares` gives
   it to some of a cluster's nodes. chalkd checks that its own certificate is not revoked and that
   its name is still issued, and signs the renewal itself.
2. The image names, in `chalkos.nodeCertificate.renewVia`, an `Endpoint` to renew through. chalkd
   asks chalkd at the Endpoint's addresses, in order, never its host name, presenting its current
   certificate, and accepts only a peer of its own cluster. That node signs with the node issuer it
   holds through `NodeService.IssueNodeCertificate`, for the names of the caller's current
   certificate, whatever the request names.
3. Otherwise the node reports it, as below.

```nix
# A flavor whose control planes hold the node issuer; its workers renew through the API endpoint.
chalkos.secrets.shares = [
  { to = cel "role.controlPlane"; key = [ "nodeIssuer" ]; }
];
chalkos.nodeCertificate.renewVia = {
  endpoint = cel ''config["acme.example/v1"].Cluster["main"].spec.endpoint.name'';
  port = "chalkd";
};
```

```text
chalkd[812]: node certificate renewed
```

A renewal that fails keeps the current certificate and tries again after a minute, then up to
hourly; the status shows `renewal failing: <why>; expires <date>`.

On a cluster whose flavor holds no node issuer, chalkctl renews instead. Every run of
[`config apply`](../../reference/cli/chalkctl_config_apply.md),
[`upgrade`](../../reference/cli/chalkctl_upgrade.md) and
[`node reboot`](../../reference/cli/chalkctl_node_reboot.md) with the secrets file gives a node
whose certificate is due a new one from the cluster's node issuer, after the node's other steps.
`chalkctl node renew --cluster <cluster>` renews every due node of a cluster without a run.

A node that holds no node issuer, on an image that names no Endpoint to renew through, does not renew
its node certificate by itself.
Once the certificate is due, chalkd logs `node certificate is due for renewal and expires <time>; nothing on this node renews it` once,
and the status shows the line above with the expiry date, or `expired on` after it.
[`chalkctl node renew`](../../reference/cli/chalkctl_node_renew.md) issues a new certificate from
the secrets file and delivers it, and the next run renews it too.

[`chalkctl node certificate`](../../reference/cli/chalkctl_node_certificate.md) shows the
certificate a node presents, with its issuance time and renewal date:

```text
$ chalkctl node certificate n2
subject     CN=n2,O=node
issuer      CN=chalkos node issuer lab 2026-12
notBefore   2026-12-02T08:15:03Z   (backdated 1h for clock skew)
issuedAt    2026-12-02T09:15:03Z   (notBefore + 1h)
notAfter    2027-12-02T09:15:03Z   renewal from 2027-08-02T17:15:03Z
```

`chalkctl node renew` also renews a node whose certificate expired, for example after a year
switched off. Such a node cannot renew itself, because its expired certificate no longer
authenticates it to a node that holds the node issuer. To reach it, chalkctl verifies the expired
certificate as of its start date, so it trusts the node's old key. Someone who holds a leaked, expired key of that
node and sits in its network path could receive the new certificate instead. A node that renews
before expiry never needs this.
[Renew node certificates](../../operate/recurring-tasks.md#renew-node-certificates)
gives the steps.

## Status reports the certificates of materials and services

Besides its node certificate and the cluster CAs, a node reports in `Status` each x509-ca material it
holds as `material <name>` and each leaf as `leaf <name>`, with the material that issued it. A CA
warns in its last year, a leaf once less than a third of its lifetime remains.

A flavor's services keep certificates of their own, such as those a cluster's own CA issues
them. The image declares their files, and chalkd reads them whenever `Status` asks:

```nix
chalkos.certificates.apiserver = {
  file = "/var/lib/acmedb/pki/apiserver.crt";
  optional = true;   # absent until the service first writes it
};
chalkos.trusts.acmedb-ca = {
  files = [ "/var/lib/acmedb/pki/ca.crt" ];
  issuingLeaf = "/var/lib/acmedb/pki/apiserver.crt";
};
```

A file that cannot be read is the certificate's problem, unless the certificate is optional and
the file missing. The names of the node's own certificates and the `material ` and `leaf `
prefixes are reserved, which the image's build checks.

## The clock decides whether a certificate is valid

Certificates are checked against the node's clock, so a node whose clock is off refuses valid
certificates and accepts expired ones. Nodes keep time with chrony, from the servers
[Networking](networking.md#chrony-keeps-the-clock-with-authenticated-servers) describes.

chrony steps a clock that is more than a second off during its first three updates, instead of
slewing it for hours. Until then, chalkd may refuse certificates that are valid. NTS authenticates the time servers with certificates too, so chrony skips their time check
until it has set the clock once. The hour by which every certificate is backdated covers a clock
that lags a little.

The status reports the clock as `time: synchronised to <source>, offset <seconds> s`, or as
`time: not synchronised; certificates are checked against this clock`.

## A rotation replaces a CA in four phases

[`chalkctl rotate lab/ca`](../../reference/cli/chalkctl_rotate.md) replaces the cluster CA of the
cluster `lab` and signs its node issuer anew with the new cluster CA, keeping the node issuer's key, so node
certificates issued before stay valid under the new root. It runs in four phases. Every node
confirms a phase in its status before the next one starts, so no node ever presents a certificate
that another node does not trust yet:

1. Accept: every node trusts the new cluster CA besides the old one, and the old cluster CA's cross
   certificate of the new one.
2. Switch: the new cluster CA and the node issuer it signed issue.
3. Refresh: every node gets a node certificate chained to the new cluster CA, and serves the cross
   certificate after it.
4. Finish: the old cluster CA and the cross certificate are removed, and whatever the old cluster
   CA issued is refused from then on.

A node first passed in a later phase, such as one added during the rotation, gets what it missed
of the earlier phases before it counts as confirming the phase, as long as the credentials of the
secrets as they are then still reach it. At the cluster CA's finish the secrets no longer trust the
old cluster CA, so a node that still serves only a certificate chained to it cannot be reached and
keeps the finish from being applied. Include every node in the rotation before the old cluster CA
is removed.

The cross certificate carries the new cluster CA's subject and key, signed by the old cluster CA.
A client that trusts the old cluster CA alone verifies a node's chain, node certificate, node issuer
and cross certificate, up to the old root; one that trusts the new cluster CA stops at it. A
cluster CA's path length of 2 allows that chain. So client files issued before the rotation keep
working through it, and none needs issuing again.

The rotation runs every phase without stopping. Its finish waits at the guard
`clientCertificates` until every client certificate of the old cluster CA has expired: the longest certificate lifetime after the switch, a year, or
the longest `--ttl` that `chalkctl client new` recorded. Clients are issued from the new cluster
CA once every node accepts it, so none of the old one's is issued after the switch.

```mermaid
stateDiagram-v2
    state "Waiting for old client certificates to expire" as Waiting
    [*] --> Accept: chalkctl rotate lab/ca
    Accept --> Switch: every node confirms
    Switch --> Refresh: every node confirms
    Refresh --> Waiting: every node confirms
    Waiting --> Finish: --resume once the time passed, or --finish-now
    Finish --> [*]: every node confirms
```

```sh
chalkctl rotate lab/ca
chalkctl rotate lab/ca --resume       # once the old client certificates have expired
chalkctl rotate lab/ca --finish-now   # after a leak of the old cluster CA's key
```

`--finish-now` removes the old cluster CA before its client certificates expire, so the nodes
refuse them from then on. It can also be given when the rotation begins. The SDK's rotation driver
reports the wait as a Time guard, which `Request.FinishNow` passes; a controller steps the rotation
again when the guard's time comes. A flavor's rotations add guards of their own, and stale outputs
add one more, as [What does the finish wait for?](../../operate/rotations.md#what-does-the-finish-wait-for)
describes.

The secrets file records the phase reached, so a rotation that stopped, at an unreachable node for
example, continues with `--resume`. Each cluster runs one rotation at a time under its run lock, and
rotations of different clusters run at once, each on its cluster's secrets file. A rotation locks
the secrets file, `<file>.lock`, only while it writes. A rotation that writes to a new file with
`--out`, or reads the secrets from standard input, holds the lock for the whole command, and other
commands that change the file wait for it. The file is updated in place and its previous version
kept as `<file>.prev`, unless `--out` names a new file. An encrypted file is encrypted again to the
recipients recorded inside it.

chalkctl runs a rotation through the rotation driver of chalkos's SDK, which the chalkos
controller runs too. Each step of the driver checks every node against the secrets as they are now
and records at most one change of the rotation. A step that stops, at a node that does not answer
for example, loses nothing: the next step finds the phase on the nodes and in the secrets.

A node that holds the materials of a phase confirms it only once the units granted them run with
them. A unit that failed, that started before its files last changed, or whose files differ from
the materials the node holds, is pending in the node's status. The driver waits only for the
pending units granted a material of the rotation, or a leaf issued from one; in the node issuer's
phases also for those granted `node`, which present a certificate of the node issuer. For a node
whose image declares no materials it waits for every pending unit. It delivers the materials again, which restarts the pending units, and waits for them. Within one run it delivers to a node again only after its timeout, so the retry is
`--resume`: a new run delivers again at once. If the units stay pending until the timeout,
`chalkctl rotate` stops and names the node and the units. Read their journals with `chalkctl logs <node> --unit=<unit>`, fix the cause and
continue with `--resume`.

[`chalkctl rotate lab/node-issuer`](../../reference/cli/chalkctl_rotate.md) replaces the node issuer of the
cluster `lab` alone, in one go, on every kind of node of that cluster. With cluster
files of one cluster, `chalkctl rotate node-issuer` names it. The accept has every node of the cluster
accept node peers of the new node issuer besides the old one. The switch delivers the new node issuer to the
nodes a flavor names as its holders; on a cluster of chalkos's own images no node holds it. The
refresh issues every node a certificate of it from the secrets file, the holders first, then the
other nodes by name. The finish gives a node that missed the refresh its certificate, then has every
node accept the new node issuer alone. From then on, node certificates of the old node issuer are refused as
node peers.

chalkctl writes the secrets file once per phase. A write that replaces a file recording a rotation
leaves `<file>.prev` as it is, so from the rotation's start until the next change after its finish
`<file>.prev` holds the version from before the rotation. Restoring it undoes the rotation and
every change made to the file since.

The cluster CAs and the node certificate are STATE's, outside any config slot and any image, so
neither a config rollback nor an image rollback restores them. A node rolled back after a cluster CA
rotation's finish still trusts the new cluster CA alone, and one rolled back after a node issuer
rotation's finish accepts node peers of the new node issuer alone.

## Material CAs can be cross-signed too

A flavor's `x509-ca` material rotates in the same four phases, and its holders serve certificates of
the new CA from the switch. A client that trusts the old CA alone, such as a kubeconfig issued before
the rotation, would stop verifying them until it is refreshed. A material whose declaration sets
`crossSign` closes that gap as the cluster CA does: from the begin to the finish, the secrets file
records the new CA cross-signed by the old one in `rotation.crossSigned`, under the material's name,
and each holder gets it as `cross.pem` beside `cert.pem` and `accepted.pem`. The flavor's service
serves it after its chain, so a client of the old CA verifies the new chain up to the old root
until the finish, by which time the finish guards have waited for the client to be refreshed.

The two cross certificates differ in their path length, because the chains below them differ:

| CA | Chain a holder serves | Path length of the CA | Path length of its cross certificate |
| --- | --- | --- | --- |
| cluster CA | node certificate, node issuer, cross certificate | 2 | 1 |
| material with `crossSign` | leaf, cross certificate | 1 | 0 |

A material CA without `crossSign` has a path length of zero, so a chain through a cross certificate
would not verify under it. A CA made before `crossSign` was set is such a CA: its first rotation
records no cross certificate and warns, and the next one cross-signs the new CA it made.
[Pass secrets to a service](../../build/pass-secrets.md) shows the declaration.

## A rotation leaves client files behind

A client file holds the cluster CA certificates it verifies the nodes with, and a rotation cannot
reach it. Client files from before a cluster CA rotation stop verifying the nodes at the switch and
are refused at the finish. Files issued after the accept phase carry both cluster CAs. Images and
installer media whose Bootstrap CA is the cluster CA carry it too, so after the rotation the images
you install from are built again from the new `lab.pub.json`, and older ones fail to install.
Images with a Bootstrap CA of their own, from `chalkbuild bootstrap-ca new`, are not affected.

Files issued during a rotation still trust the old cluster CA when they verify the nodes after the
finish, so whoever holds the old CA's key could pose as a node to them until they are issued
again.

## A revocation list refuses certificates by name

Every node holds two lists from the secrets file, both signed with the cluster CA's key: the
revocations, a cutoff time per name, and the retired names. chalkd refuses a node or client
certificate whose subject name is retired, or whose name has a cutoff and which was issued before
it. A certificate issued after the cutoff passes, so a node reinstalled under its name works again.
[`chalkctl node revoke`](../../reference/cli/chalkctl_node_revoke.md) sets a cutoff, or retires a
name with `--retire`, and pushes the lists to every node of the cluster.
[Revocation lists and the trust generation](trust.md#revocation-lists-refuse-certificates-by-name)
explains the lists and how chalkd enforces them.

A leaked client file is cut off by revoking its name: the name of a client certificate is the
`--name` it was issued with. Its certificate is refused on every node that holds the new list. A
node that did not get the list, because it was unreachable, gets it with its next delivery. Rotating
the cluster CA refuses every client file of the old cluster CA at once. Short `--ttl` values on
client files limit how long a leak matters.

`chalkctl rotate <cluster>/node-issuer` retires the node certificates of the cluster's old node issuer as
node peers once its finish is applied: every node of the cluster then accepts the new node issuer
alone.

## Limits

- There is no revocation of a single certificate. A cutoff refuses every certificate of a name
  issued before it, and rotating a CA refuses every certificate it issued.
- The CAs are not renewed automatically. A CA in its last year shows in the status, the node issuer
  in its last 18 months, and a rotation replaces it.
- Nodes that hold no node issuer, on an image that names no Endpoint to renew through, renew their
  node certificates only when chalkctl runs on their cluster with the secrets file, or through
  `chalkctl node renew`.
- Recovering a node whose certificate expired trusts the node's old key.
- A node that holds its cluster's node issuer, as a flavor may have it, lets an attacker who takes it
  over issue node certificates of that cluster, but no client certificate of the node API and no
  node certificate another cluster accepts.

## Related pages

- [Security model](security.md): client roles, the secrets file and client files.
- [Certificates](../../reference/certificates.md) in the reference: every CA and certificate, its
  lifetime and the status notes.
- [Manage access and certificates](../../operate/client-files.md) and
  [Recover a node](../../operate/recover-node.md).
- [`chalkctl rotate`](../../reference/cli/chalkctl_rotate.md) and
  [`chalkctl node renew`](../../reference/cli/chalkctl_node_renew.md).

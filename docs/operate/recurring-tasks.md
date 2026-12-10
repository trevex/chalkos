---
title: "Recurring tasks"
description: "What expires when, how to check it, what to back up, and how to move a cluster to a newer chalkos"
---

# Recurring tasks

A cluster's certificates and CAs expire, and a few of its files exist only where you keep them.
This page lists what to do and when, and how to move the cluster to a newer chalkos. It links to
the task pages for each step.

In short:

```sh
chalkctl status <node>          # the certificates: section shows what expires when
chalkctl client new --context site --secrets=site.age  # reissue the client of a context
chalkctl rotate site/node-issuer --secrets=site.age  # the cluster's node issuer
nix flake update chalkos        # after changing the input's tag; then rebuild, validate and upgrade
```

## Before you begin

You need the cluster's secrets file and a workstation set up as
[Set up your workstation](workstation.md) describes.

## Check what expires

`chalkctl status <node>` lists each certificate the node holds with its expiry, and adds a note
when something needs doing, such as `node issuer expires <date>; run chalkctl rotate node-issuer`.
chalkctl itself warns about a client file in the last third of its lifetime.

| What | Lifetime | Renewed by | What you do |
| --- | --- | --- | --- |
| Client file | 30 days (admin), 90 days (operator), 1 year (reader), or `--ttl` | nobody | Issue a new one before it expires. |
| Node certificate | 1 year | chalkd, on a node whose image's flavor issues node certificates | Run `chalkctl node renew <node>` on any other node. |
| Node issuer | 5 years | nobody | Rotate it in its last 18 months. |
| Cluster CA | 10 years | nobody | Rotate it in its last year. |
| CAs and keys the images declare as managed materials | as declared | nobody | Rotate them before they expire. |
| Secure Boot certificates | 20 years | nobody | Nothing: firmware does not check their validity. |

[Certificates](../reference/certificates.md) lists every certificate, its renewal point and the
notes status shows.

## Renew what does not renew itself

- Issue a new client file with
  [Issue a client file per person](client-files.md#issue-a-client-file-per-person). `--overwrite` replaces
  an existing file.
- Renew the node certificate of a node that cannot renew it on its own with
  [Renew node certificates](#renew-node-certificates), before it expires.
- Rotate the node issuer with
  [Rotate the node issuer before it expires](rotations.md#rotate-the-node-issuer), and the
  cluster CA with [Rotate the cluster CA](rotations.md#rotate-the-cluster-ca).
- Rotate the materials the images declare with `chalkctl rotate <cluster>/<name>`, as
  [Choose what to rotate](rotations.md#choose-what-to-rotate) describes.

Put the dates in a calendar when you install the cluster. A rotation runs in phases that every
node confirms, so plan it for a time when every node is up.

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
[Recover a node](recover-node.md) covers a node that cannot renew. A revoked node's cutoff is
described in [Revocation](revocation.md).

## Back up what you cannot rebuild

A node can be reinstalled and an image built again, but some files exist only where you keep them.
Back up these files to a place apart from the workstation:

- The secrets file and the age or SSH identities of its recipients, the offline backup key
  included. Without an identity the file cannot be decrypted. A rotation changes the secrets
  file, so back it up again after each one.
- The directory of the Secure Boot keys, PK, KEK and db, which
  [Sign images for Secure Boot](../build/sign-images.md) creates. Every machine's firmware trusts
  their certificates, so new keys mean enrolling new certificates on each machine.
-  The repository: the cluster files, the config files, `site.pub.json`, `bootstrap-ca.pem` and
  `flake.lock`, which pins the chalkos revision every image is built from.
- The image directory of the image the nodes ran before an upgrade, until the new image has
  proven itself. For an image the nodes pull from a registry, keep its digest in the registry
  instead; the cluster files' earlier commit names it. `chalkctl upgrade --rollback` boots the
  previous image from the nodes' inactive slots until the next upgrade writes over them. After
  that, an upgrade to the kept image is the way back, as
  [Go back to the previous image](upgrade.md#go-back-to-the-previous-image) describes.
- The password of each node whose encryption fallback is a password. Nothing else holds it.

chalkos backs up no workload data. Back up what the workloads keep in VAR and in volumes with a
tool that suits them.

## Upgrade chalkos itself

The image flake names a chalkos release in its `chalkos` input, such as
`github:chalkos-dev/chalkos/vX.Y.Z`, and `flake.lock` pins its commit. A newer chalkos reaches the
nodes as new images:

1. In `flake.nix`, change the input's tag to the new release, which
   [Releases](../get-started/releases.md) lists, then update the pin in the image flake's
   directory:

    ```sh
    nix flake update chalkos
    ```

2. Read the changelog of every release between the two, on the
   [releases page](https://github.com/chalkos-dev/chalkos/releases). Before 1.0 a release can change a
   kind without a migration of its documents.
3. Enter the flake's development shell again, so chalkctl comes from the new release:

    ```sh
    nix develop
    ```

4. Build each image again into the directory the cluster files name, and check every node's
   config against them:

    ```sh
    nix build .#<image> -o images/<image>
    chalkctl validate
    ```

    `<image>` is an image's name, such as `node-metal`.

    Fix each document `validate` refuses before you go on.

5. Commit `flake.lock` with the changed config, and roll the images out as
   [Upgrade nodes](upgrade.md) describes, one node first.

## Check that it worked

`chalkctl status <node>` shows no note about an expiring certificate or CA, and each node runs
the image the cluster files name for it.

## If it fails

- `the client of context <name> expired on <date>; reissue it with chalkctl client new --context <name>`:
  the client of the context expired. Reissue it with the secrets file; `client new --context`
  keeps its name and role. A client file named with `--client` says
  `the certificate of <path> expired on <date>; issue a new one with chalkctl client new`.
- A node's own certificate expired: `chalkctl node renew <node>` issues a new one, also after
  expiry. [Renew node certificates](#renew-node-certificates) explains the risk.
- `chalkctl validate` refuses documents after an update: a kind changed. The refusal names the
  document and field; change the YAML to the new schema in
  [Config kinds](../reference/kinds.md).

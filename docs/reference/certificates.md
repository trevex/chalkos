---
title: "Certificates"
description: "Every CA, key and certificate of a cluster, with its lifetime, its renewal point and the status notes about it"
---

# Certificates

This page is for operators who plan rotations or read the `certificates:` section of
`chalkctl status`. It lists every CA and key of a cluster, every certificate chalkos issues with
its lifetime and the point at which it is renewed, and the notes status shows about them.
[Certificates](../how-it-works/node/certificates.md) in How chalkos works explains how they chain.

Every CA has an ECDSA P-256 key. Every certificate chalkos issues is capped at its CA's own expiry
and backdated by one hour. No two CAs of a secrets file may share a key: the file is refused with
`<CA> and <CA> share a key; every CA needs its own`.

## CAs and keys

`chalkctl gen secrets` generates each of these once, into the secrets file.

| CA or key | Lifetime | Issues or does | Held by | Status warns |
| --- | --- | --- | --- | --- |
| Cluster CA, one per cluster, `chalkos cluster CA <cluster> <yyyy-mm>` | 10 years | Client certificates, the cluster's node issuer and, during its rotation, the cross certificate of its successor; path length 2 | The secrets file; its certificate is on every installed node of the cluster and in every image built with it as `bootstrapCA` | in its last year |
| Node issuer, one per cluster, `chalkos node issuer <cluster> <yyyy-mm>` | 5 years | The node certificates of its cluster, for TLS servers and clients only; path length 0 | The secrets file, and the nodes of its cluster that the cluster's flavor shares it with, key and all | in its last 18 months |

The secrets file also holds the recovery secret, from which each node's recovery key is derived,
and the materials the images' flavor declares in
[`chalkos.secrets`](extension-api.md#managed-secrets): CAs, signing keys, symmetric keys and random
values, each with the lifetime, holders and renewal point its declaration gives.
`chalkctl secrets sync` generates those an image declares and the file lacks, and
`chalkctl rotate <cluster>/<material>` replaces one.

## Certificates

| Certificate | Issued by | Lifetime | Renewed | Kept in |
| --- | --- | --- | --- | --- |
| Node certificate | chalkctl at install, from the node issuer of the node's cluster; later chalkctl, or a node of the cluster that holds the node issuer | 1 year | once two thirds of its lifetime have passed: by any chalkctl run on its cluster with the secrets file, or by chalkctl node renew; on an image whose flavor issues node certificates through a hook, also by chalkd, checked about hourly | `/state/chalkd/node.pem` on STATE, with its key and the node issuer's certificate |
| Client certificate of a client file | chalkctl client new | 1 year, or `--ttl` | by issuing a new client file | the client file |
| chalkctl's admin certificate | chalkctl, from the secrets file, for one command | 1 hour | never; each command issues its own | memory |

A flavor's declaration also lists its leaves, the certificates chalkctl issues for each node from
the flavor's CAs, with their lifetimes.

A failed renewal of a node certificate keeps the current certificate and retries after a minute,
doubling the wait up to an hour. chalkctl warns about a client file during its last 30 days and
refuses it once it expired.

## Status notes

`chalkctl status` lists each certificate a node holds with its expiry, and the CAs it trusts by the
first 16 hex digits of their fingerprints, the issuing one marked `(issues)`. A certificate line
carries a note when something needs doing:

| Note | Shown for |
| --- | --- |
| `less than a third of its lifetime remains` | A node certificate, or a leaf of a flavor, whose renewal is due |
| `the node certificate expires on <date>; this image cannot renew it on its own; run chalkctl node renew <node>` | A node certificate on a node whose image cannot renew it, whose renewal is due; `expired on` once it expired |
| `renewal failing: <reason>; expires <date>` | A renewal that failed |
| `<CA> expires <date>` | A CA in its last year |
| `node issuer expires <date>; run chalkctl rotate <cluster>/node-issuer` | A cluster's node issuer in its last 18 months |
| `expired`, `<CA> expired <date>` | A certificate or CA past its end |

The node issuer is reported six months before the other CAs because no node certificate outlives it,
so the certificates it issues get shorter in its last year.

Every chalkos issuer backdates a certificate's `notBefore` by exactly an hour, so its issuance
time is `notBefore` plus an hour; `chalkctl node certificate` prints both. A certificate signed by
a clock that lags its CA's starts with its CA instead.

The clock's line is `time: synchronised to <source>, offset <seconds> s`, or
`time: not synchronised; certificates are checked against this clock`.

Sources: `pkg/pki`, `pkg/clustersecrets`, `pkg/materials`, `pkg/chalkd/renew.go`,
`pkg/chalkd/renewal`, `pkg/chalkd/certstatus.go`, `pkg/sdk/engine/certificate.go`,
`pkg/chalkctl/credentials.go` and `pkg/chalkctl/certificates.go`.

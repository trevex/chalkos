---
title: "chalkctl rotate"
description: "Rotate a cluster's CA, its node issuer, or a material or group of materials of it"
---

# chalkctl rotate

```sh
chalkctl rotate <target> [flags]
```

Rotates a cluster's CA, its node issuer, or a material or group of materials of a cluster from
the secrets file, in phases every node confirms in its status before the next one starts: accept,
switch, refresh and finish. A rotation that stopped, at an unreachable node for example, or that
waits before its finish continues with --resume. A target that pauses after its refresh finishes
with --finish. See
[A rotation replaces a CA in four phases](../../how-it-works/node/certificates.md#a-rotation-replaces-a-ca-in-four-phases).

The target is &lt;cluster>/ca, the cluster CA; or &lt;cluster>/node-issuer, the node issuer; or
&lt;cluster>/&lt;name>, a material or a group of materials the cluster's images declare, such as
lab/cas, a group of CAs, or lab/tokenKey. On cluster files of one cluster, or with --cluster, the
name alone does. A material is generated anew from its declaration as the images declare it now,
so a rotation adopts a changed subject, lifetime or algorithm. A material no flavor rotates itself
is delivered to its holders in each phase, without a pause.

The cluster CA's rotation runs without a pause. The old cluster CA cross-signs the new one, which
signs the node issuer anew with its key; from the refresh on, nodes serve the cross certificate
after their chain, so client files that trust the old cluster CA alone keep verifying them. The
finish waits until every client certificate of the old cluster CA has expired, the longest
certificate lifetime after the switch: rotate then says when, and --resume finishes once that
time has passed. The deadline covers the client lifetimes the secrets file records, which client
new refuses to exceed where it can't record a longer one. After a leak of the old CA's key,
--finish-now finishes at once and the nodes refuse the old CA's client certificates from then on.

Each cluster runs one rotation at a time: a rotation holds its cluster's run lock and locks the
secrets file only for each write, writing its part into the file as it is then. With --out or the
secrets from standard input it holds the secrets file's lock for its life.

Use a dedicated cluster secrets file. It records the phase reached and is updated in place, keeping
the version from before the rotation as &lt;file>.prev. SOPS files use their existing keys and support
in-place updates only. For native JSON and age bundles, --out can name a new file, and the secrets
file then stays locked for the command's life, and --recipient can change the age recipients. With
--secrets - and --out, rotate reads the secrets from standard input and locks no file, so it cannot
tell when another rotation of the same cluster runs: run one at a time.

Nodes whose names are retired, and nodes whose certificates were issued before their names' cutoffs,
are skipped and named; a node whose name has a cutoff waits until its certificate can be read.
--ignore-revoked rotates every node, revoked or not. Remove revoked nodes from the cluster files
first. The cluster's pending revocations run first. The finish waits while a target asks it to, as
the cluster CA does for its old client certificates and a signing key may until the tokens it signed
have expired since its switch; --finish-now finishes all the same.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of NODE=ADDR | each node's address in the cluster files | Address of a node's chalkd as NODE=ADDR, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster } | string | the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | $CHALKOSFILE, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--finish`{ #flag-finish } | boolean | `false` | Remove the old value from every node and the secrets file. |
| `--finish-now`{ #flag-finish-now } | boolean | `false` | Finish now although the target asks to wait, as the cluster CA does until its old client certificates have expired and the service-account key until the cluster's token lifetime has passed since its switch. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Rotate every node of the cluster, revoked and retired ones included. |
| `--out`{ #flag-out } | string | — | New file to write the changed secrets file to, instead of updating the secrets file in place. |
| `--public-out`{ #flag-public-out } | string | — | New file to write the public half to, instead of updating &lt;cluster>.pub.json beside the secrets file in place. |
| `--recipient`{ #flag-recipient } | list of string | — | Age recipient to encrypt the changed secrets file to instead of those it records; may be repeated. A plaintext secrets file is encrypted only to a new .age file given with --out. |
| `--resume`{ #flag-resume } | boolean | `false` | Continue the rotation the secrets file records. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--timeout`{ #flag-timeout } | duration | `10m0s` | How long to wait for each node to apply a phase. |

## Examples

```sh
# Rotate the CAs of the group cas of the cluster lab. A flavor that rotates them itself may pause
# after the accept phase, so clients can trust the new CAs before they issue certificates, and
# again after the refresh.
chalkctl rotate lab/cas --secrets lab.age
chalkctl rotate lab/cas --secrets lab.age --resume
chalkctl rotate lab/cas --secrets lab.age --finish

# Rotate the node issuer of the cluster lab. It runs in one go: every node of lab trusts the new
# one, gets a certificate of it, and then trusts it alone.
chalkctl rotate lab/node-issuer --secrets lab.age

# Rotate the cluster CA of lab. It runs up to the finish, which waits until the old CA's client
# certificates have expired; --resume finishes once they have.
chalkctl rotate lab/ca --secrets lab.age
chalkctl rotate lab/ca --secrets lab.age --resume

# After a leak of the old cluster CA's key, finish at once.
chalkctl rotate lab/ca --secrets lab.age --finish-now
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

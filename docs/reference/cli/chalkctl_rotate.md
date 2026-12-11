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
switch, refresh and finish. A rotation runs every phase and stops only at the guards of its finish
or at a node that stops it. --resume continues a rotation that stopped. See
[A rotation replaces a CA in four phases](../../how-it-works/node/certificates.md#a-rotation-replaces-a-ca-in-four-phases).

The target is &lt;cluster>/ca, the cluster CA; or &lt;cluster>/node-issuer, the node issuer; or
&lt;cluster>/&lt;name>, a material or a group of materials the cluster's images declare, such as lab/cas,
a group of CAs, or lab/tokenKey. On cluster files of one cluster, or with -c/--cluster or
a context's cluster, the name alone does. A material is generated anew from its declaration as the
images declare it now, so a rotation adopts a changed subject, lifetime or algorithm. A material no
flavor rotates itself is delivered to its holders in each phase, and its finish waits for nothing.

The finish waits for every guard that holds: a time, such as the one in which the old cluster CA's
client certificates expire, and the read hooks a flavor declares for it, such as one that answers
whether every pod holds a token of the new key. While each guard that holds may pass on its own
within --timeout, as a hook that answers RETRY, rotate waits for it; otherwise it prints one line
per guard and exits, and --resume finishes the rotation once they pass. --finish-now passes every
guard that allows it, from the begin or on a rotation the secrets file records, and names the
guards it passed. A guard that keeps data readable may refuse it, and holds until it passes.

The finish also waits for the outputs chalkctl run wrote from the rotated materials before every
node accepted the new value, which runs outputs lists: they were issued by or trust the old value
alone, which the finish stops trusting. rotate names them with the commands that refresh them once
the accept phase is applied and at the finish, and after the end names those that still trust the
old value besides the new one.

The cluster CA's rotation never waits before its finish. The old cluster CA cross-signs the new one, which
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
are skipped and named, also a revoked node that refuses the run's admin certificate because it
trusts only the cluster CA before a rotation's switch. A node whose name has a cutoff waits until
its certificate can be read.
--ignore-revoked rotates every node, revoked or not. Remove revoked nodes from the cluster files
first. The cluster's pending revocations run first.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of NODE=ADDR | each node's address in the cluster files | Address of a node's chalkd as NODE=ADDR, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--finish-now`{ #flag-finish-now } | boolean | `false` | Finish without waiting for the guards that allow it, as the cluster CA's old client certificates after a leak of its key; begins the rotation or continues the one the secrets file records. |
| `--identity`{ #flag-identity } | list of string | the identities SOPS finds | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Rotate every node of the cluster, revoked and retired ones included. |
| `--out`{ #flag-out } | string | — | New file to write the changed secrets file to, instead of updating the secrets file in place. |
| `--public-out`{ #flag-public-out } | string | — | New file to write the public half to, instead of updating &lt;cluster>.pub.json beside the secrets file in place. |
| `--recipient`{ #flag-recipient } | list of string | — | Age recipient to encrypt the changed secrets file to instead of those it records; may be repeated. A plaintext secrets file is encrypted only to a new .age file given with --out. |
| `--resume`{ #flag-resume } | boolean | `false` | Continue the rotation the secrets file records. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |
| `--timeout`{ #flag-timeout } | duration | `10m0s` | How long to wait for each node to apply a phase. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Rotate the CAs of the group cas of the cluster lab. A flavor that rotates them itself may hold
# the finish at guards, as until every pod trusts the new CAs; --resume finishes once they pass.
chalkctl rotate lab/cas --secrets lab.age
chalkctl rotate lab/cas --secrets lab.age --resume

# After a leak of a key of the group, rotate it in one go, past every guard that allows it.
chalkctl rotate lab/cas --secrets lab.age --finish-now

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

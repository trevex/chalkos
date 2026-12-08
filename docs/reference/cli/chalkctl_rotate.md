---
title: "chalkctl rotate"
description: "Rotate the OS CA, a cluster's node CA, or a material or group of materials of a cluster"
---

# chalkctl rotate

```sh
chalkctl rotate <target> [flags]
```

Rotates the OS CA, a cluster's node CA, or a material or group of materials of a cluster from the
secrets file, in phases every node confirms in its status before the next one starts: accept,
switch, refresh and, with --finish, finish. A rotation that stopped, at an unreachable node for
example, or paused for the operator continues with --resume. See
[A rotation replaces a CA in four phases](../../how-it-works/node/certificates.md#a-rotation-replaces-a-ca-in-four-phases).

The target is os-ca, the OS CA, which runs over the nodes of the cluster --cluster names, or of
the cluster files' only cluster, and signs its node CA anew with its key; it refuses a secrets
file that holds other clusters too, whose nodes it would leave behind. Or &lt;cluster>/node-ca, the
node CA of one cluster; or &lt;cluster>/&lt;name>, a material or a group of materials the cluster's
images declare, such as lab/cas, a group of CAs, or lab/tokenKey. On cluster files of one
cluster, or with --cluster, the name alone does. A material is generated anew from its declaration as the
images declare it now, so a rotation adopts a changed subject, lifetime or algorithm. A material
no flavor rotates itself is delivered to its holders in each phase, without a pause.

Each cluster runs one rotation at a time, and rotations of different clusters run at once: a
rotation holds its cluster's run lock and locks the secrets file only for each write, writing its
cluster's part into the file as it is then. os-ca takes the cluster's run lock first, and waits,
naming the holder, for a command that holds it; it does not begin while a node CA rotates. With --out or the secrets from standard input it holds the secrets file's lock for its
life, so it does not wait: it fails naming the holder; run it again once that command ended.

Use a dedicated cluster secrets file. It records the phase reached and is updated in place, keeping
the version from before the rotation as &lt;file>.prev. SOPS files use their existing keys and support
in-place updates only. For native JSON and age bundles, --out can name a new file, and the secrets
file then stays locked for the command's life, and --recipient can change the age recipients. With
--secrets - and --out, rotate reads the secrets from standard input and locks no file, so it cannot
tell when another rotation of the same cluster runs: run one at a time.

Nodes whose names are retired, and nodes whose certificates were issued before their names' cutoffs,
are skipped and named; a node whose name has a cutoff waits until its certificate can be read.
--ignore-revoked rotates every node, revoked or not. Remove revoked nodes from the cluster files
first. Each cluster's pending revocations run first. --finish refuses while a target asks to wait,
as a signing key may until the tokens it signed have expired since its switch; --finish --now
finishes all the same.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of NODE=ADDR | each node's address in the cluster files | Address of a node's chalkd as NODE=ADDR, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster } | string | the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | $CHALKOSFILE, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--finish`{ #flag-finish } | boolean | `false` | Remove the old value from every node and the secrets file. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Rotate every node of the cluster, revoked and retired ones included. |
| `--now`{ #flag-now } | boolean | `false` | With --finish, finish now although the target asks to wait, as the service-account key does until the cluster's token lifetime has passed since its switch. |
| `--out`{ #flag-out } | string | — | New file to write the changed secrets file to, instead of updating the secrets file in place. |
| `--public-out`{ #flag-public-out } | string | — | New file to write the public half to, instead of updating secrets.pub.json beside the secrets file in place. |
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
chalkctl rotate lab/cas --secrets secrets.age
chalkctl rotate lab/cas --secrets secrets.age --resume
chalkctl rotate lab/cas --secrets secrets.age --finish

# Rotate the node CA of the cluster lab. It runs in one go: every node of lab trusts the new
# one, gets a certificate of it, and then trusts it alone.
chalkctl rotate lab/node-ca --secrets secrets.age
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

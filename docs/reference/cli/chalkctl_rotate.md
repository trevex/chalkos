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

The target is os-ca, the OS CA every cluster trusts, which runs over the nodes of every cluster
and signs each cluster's node CA anew with its key; &lt;cluster>/node-ca, the node CA of one
cluster; or &lt;cluster>/&lt;name>, a material or a group of materials the cluster's images declare,
such as lab/cas, the four Kubernetes CAs, or lab/serviceAccountKey. On a fleet of one cluster, or
with --cluster, the name alone does. A material is generated anew from its declaration as the
images declare it now, so a rotation adopts a changed subject, lifetime or algorithm. A material
no flavor rotates itself is delivered to its holders in each phase, without a pause.

Each cluster runs one rotation at a time, and rotations of different clusters run at once: a
rotation holds its cluster's run lock and locks the secrets file only for each write, writing its
cluster's part into the file as it is then. os-ca takes every cluster's run lock first, in dependsOn
order, and waits, naming the holder, for a command that holds one; it does not begin while a node CA
rotates. With --out or the secrets from standard input it holds the secrets file's lock for its
life, so it does not wait: it fails naming the holder; run it again once that command ended.

Use a dedicated cluster secrets file. It records the phase reached and is updated in place, keeping
the version from before the rotation as &lt;file>.prev. SOPS files use their existing keys and support
in-place updates only. For native JSON and age bundles, --out can name a new file, and the secrets
file then stays locked for the command's life, and --recipient can change the age recipients. With
--secrets - and --out, rotate reads the secrets from standard input and locks no file, so it cannot
tell when another rotation of the same cluster runs: run one at a time.

Nodes revoked with chalkctl node revoke are skipped and named; rotate stops while a flavor cannot
say which nodes are revoked, as when no Kubernetes control plane answers, unless none was
bootstrapped yet. --ignore-revoked rotates every node, revoked or not; after each phase it
refreshes the revocations of those read as revoked before it, so they stay revoked until what
they got expires. A phase whose refresh fails is applied, but rotate fails and names what to run,
and the secrets file records the revocations not refreshed. Every run refreshes the recorded ones
first. Without --ignore-revoked, it skips and names a node whose revocation is still recorded,
though the revoked nodes may have dropped it, and while one is recorded the finish prunes
nothing. Remove revoked nodes from the fleet documents first. --finish refuses while a target asks
to wait, as the service-account key does until the cluster's token lifetime has passed since its
switch; --finish --now finishes all the same. Once every node confirmed the finish of a rotation
of the OS CA or the Kubernetes CAs, a Kubernetes control plane drops from the revoked nodes those
whose certificates expired and those revoked before both CAs; rotate warns if it cannot.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of NODE=ADDR | each node's address in the fleet documents | Address of a node's chalkd as NODE=ADDR, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster } | string | the cluster of the nodes named, else every cluster, or the only one | Cluster of the fleet documents to operate. |
| `--finish`{ #flag-finish } | boolean | `false` | Remove the old value from every node and the secrets file. |
| `--fleet`{ #flag-fleet } | string | $CHALKOSFLEET, else chalkos.yaml in the current directory, when it exists | Fleet documents, a file or a directory of *.yaml files, naming the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Rotate every node, revoked ones included, as while no flavor can say which are revoked, and refresh the revoked ones' revocations after each phase. |
| `--now`{ #flag-now } | boolean | `false` | With --finish, finish now although the target asks to wait, as the service-account key does until the cluster's token lifetime has passed since its switch. |
| `--out`{ #flag-out } | string | — | New file to write the changed secrets file to, instead of updating the secrets file in place. |
| `--public-out`{ #flag-public-out } | string | — | New file to write the public half to, instead of updating secrets.pub.json beside the secrets file in place. |
| `--recipient`{ #flag-recipient } | list of string | — | Age recipient to encrypt the changed secrets file to instead of those it records; may be repeated. A plaintext secrets file is encrypted only to a new .age file given with --out. |
| `--resume`{ #flag-resume } | boolean | `false` | Continue the rotation the secrets file records. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--timeout`{ #flag-timeout } | duration | `10m0s` | How long to wait for each node to apply a phase. |

## Examples

```sh
# Rotate the Kubernetes CAs of the cluster lab. It pauses after the accept phase, so kubeconfigs
# and workloads can trust the new CAs before they issue certificates. It pauses again after the
# refresh.
chalkctl rotate lab/cas --secrets secrets.age
chalkctl rotate lab/cas --secrets secrets.age --resume
chalkctl rotate lab/cas --secrets secrets.age --finish

# Rotate the node CA of the cluster lab. It runs in one go: every node of lab trusts the new
# one, gets a certificate of it, and then trusts it alone.
chalkctl rotate lab/node-ca --secrets secrets.age
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

---
title: "chalkctl rotate"
description: "Rotate os-ca, node-ca, kubernetes-ca, service-account-key or encryption-key"
---

# chalkctl rotate

```sh
chalkctl rotate [<cluster>/]<kind> [flags]
```

Rotates a CA or key of the cluster from the secrets file, in phases every node confirms in its
status before the next one starts: accept, switch, refresh and, with --finish, finish. A rotation
that stopped, at an unreachable node for example, or paused for the operator continues with
--resume. See
[A rotation replaces a CA in four phases](../../how-it-works/node/certificates.md#a-rotation-replaces-a-ca-in-four-phases).

Each cluster has a node CA of its own: &lt;cluster>/node-ca rotates that cluster's, and node-ca alone
the node CA of the fleet's only cluster or of the one --cluster names. A flavor's kind takes the
cluster the same way. os-ca rotates the OS CA every cluster shares and signs each cluster's node
CA anew with its key.

Use a dedicated cluster secrets file. It records the phase reached and is updated in place,
keeping the version from before the rotation as &lt;file>.prev. SOPS files use their existing keys
and support in-place updates only. For native JSON and age bundles, --out can name a new file
and --recipient can change the age recipients. One chalkctl command at a time changes the
secrets file, holding &lt;file>.lock. With --secrets - and --out, rotate reads the secrets from
standard input and locks no file, so it cannot tell when another rotation of the same cluster
runs: run one at a time.

Nodes revoked with chalkctl node revoke are skipped and named; rotate stops while a flavor cannot
say which nodes are revoked, as when no Kubernetes control plane answers, unless none was
bootstrapped yet. --ignore-revoked rotates every node of the cluster, revoked or not; after each
phase it refreshes the revocations of those read as revoked before it, so they stay revoked until
what they got expires. A phase whose refresh fails is applied, but rotate fails and names what to
run, and the secrets file records the revocations not refreshed. Every run refreshes the recorded
ones first. Without --ignore-revoked, it skips and names a node whose revocation is still
recorded, though the revoked nodes may have dropped it, and while one is recorded the finish
prunes nothing. Remove revoked nodes from the fleet documents first. --finish refuses while a kind asks
to wait, as the service-account key does until the cluster's token lifetime has passed since its
switch; --finish --now finishes all the same. Once every node confirmed the finish of a rotation
of the OS CA or the Kubernetes CA, a Kubernetes control plane drops from the revoked nodes those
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
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Rotate every node of the cluster, revoked ones included, as while no flavor can say which are revoked, and refresh the revoked ones' revocations after each phase. |
| `--now`{ #flag-now } | boolean | `false` | With --finish, finish now although the kind asks to wait, as the service-account key does until the cluster's token lifetime has passed since its switch. |
| `--out`{ #flag-out } | string | — | New file to write the changed secrets file to, instead of updating the secrets file in place. |
| `--public-out`{ #flag-public-out } | string | — | New file to write the public half to, instead of updating secrets.pub.json beside the secrets file in place. |
| `--recipient`{ #flag-recipient } | list of string | — | Age recipient to encrypt the changed secrets file to instead of those it records; may be repeated. A plaintext secrets file is encrypted only to a new .age file given with --out. |
| `--resume`{ #flag-resume } | boolean | `false` | Continue the rotation the secrets file records. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--timeout`{ #flag-timeout } | duration | `10m0s` | How long to wait for each node to apply a phase. |

## Examples

```sh
# Rotate the Kubernetes CA. It pauses after the accept phase, so kubeconfigs and workloads can
# trust the new CA before it issues certificates. It pauses again after the refresh.
chalkctl rotate kubernetes-ca --secrets secrets.age
chalkctl rotate kubernetes-ca --secrets secrets.age --resume
chalkctl rotate kubernetes-ca --secrets secrets.age --finish

# Rotate the node CA of the cluster lab. It runs in one go: every node of lab trusts the new
# one, gets a certificate of it, and then trusts it alone.
chalkctl rotate lab/node-ca --secrets secrets.age
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

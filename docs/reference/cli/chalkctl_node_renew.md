---
title: "chalkctl node renew"
description: "Issue a node, or the due nodes of a cluster, a new node certificate, also once its own expired"
---

# chalkctl node renew

```sh
chalkctl node renew [<node>] [flags]
```

Issues the node a new node certificate and key from its cluster's node CA and delivers them, also
once the node's own certificate expired. Without a node, it renews every node of the cluster, the
one --cluster names or the fleet's only one, whose certificate is in its renewal window: two
thirds into its lifetime. A run of config apply, upgrade or node reboot renews those nodes too,
unless the cluster's flavor holds the node CA and renews them itself, as Kubernetes does. Such a node is verified by the OS CA as of its certificate's
start, so chalkctl trusts the node's old key: someone holding a leaked, expired key of the node
and sitting in its network path could receive the new certificate in its place. That is inherent
to recovering a node; renewing node certificates before they expire avoids it.

A node revoked with chalkctl node revoke is refused, as is any node while a flavor cannot say
which nodes are revoked: in a Kubernetes cluster the control planes are asked first, and one
whose own certificate expired cannot answer. --ignore-revoked renews without asking whether to:
it reads which nodes are revoked beforehand, and after the delivery, also a failed one, has a
control plane refresh the revocation of the node if it was revoked, so that it stays revoked
until the new certificate expires. A node dropped from the list in between is revoked again.
When the refresh fails, the command fails, naming what to run, and the secrets file records the
revocation as not refreshed: chalkctl prunes no revoked node while it does, and rotate, node
prune-revoked and the next command run with --ignore-revoked refresh it first.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the fleet documents | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster } | string | the cluster of the nodes named, else every cluster, or the only one | Cluster of the fleet documents to operate. |
| `--fleet`{ #flag-fleet } | string | $CHALKOSFLEET, else chalkos.yaml in the current directory, when it exists | Fleet documents, a file or a directory of *.yaml files, naming the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Renew without asking whether the node is revoked. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |

## Examples

```sh
chalkctl node renew w1

# Renew the nodes of the cluster lab whose certificates are due.
chalkctl node renew --cluster lab
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

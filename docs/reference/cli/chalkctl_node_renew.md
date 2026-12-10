---
title: "chalkctl node renew"
description: "Issue a node, or the due nodes of a cluster, a new node certificate, also once its own expired"
---

# chalkctl node renew

```sh
chalkctl node renew [<node>] [flags]
```

Issues the node a new node certificate and key from its cluster's node issuer and delivers them,
also once the node's own certificate expired. Without a node, it renews every node of the cluster,
the one -c/--cluster or the context names or the cluster files' only one, whose certificate is
in its renewal window: two thirds into its lifetime. A run of config apply, upgrade or node reboot
renews those nodes too, unless the cluster's flavor holds the node issuer and renews them itself.
Such a node is verified by the cluster CA as of its certificate's start, so chalkctl trusts the
node's old key: someone holding a leaked, expired key of the node and sitting in its network path
could receive the new certificate in its place. That is inherent to recovering a node; renewing node
certificates before they expire avoids it.

A node whose certificate was issued before its name's cutoff, which chalkctl node revoke sets,
is refused, and so is every node of a cluster whose cluster files list a retired name.
--ignore-revoked renews a revoked node all the same: the cutoff moves past the new certificate in
the secrets file, so the node stays revoked, and the other nodes get the moved cutoff.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Renew a node whose certificate its name's cutoff revokes; the cutoff moves past the new certificate, so it stays revoked. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl node renew w1

# Renew the nodes of the cluster lab whose certificates are due.
chalkctl node renew -c lab
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

---
title: "chalkctl node unrevoke"
description: "Drop a name's cutoff on every node of the fleet"
---

# chalkctl node unrevoke

```sh
chalkctl node unrevoke <name> [flags]
```

Drops a name's cutoff from the revocation list and pushes the list to
every node of the fleet. A retired name stays retired: a replacement node needs a new name.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the fleet documents | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster } | string | the cluster of the nodes named, else every cluster, or the only one | Cluster of the fleet documents to operate. |
| `--fleet`{ #flag-fleet } | string | $CHALKOSFLEET, else chalkos.yaml in the current directory, when it exists | Fleet documents, a file or a directory of *.yaml files, naming the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |

## Examples

```sh
chalkctl node unrevoke cp2
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

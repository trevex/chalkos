---
title: "chalkctl logs"
description: "Show a node's journal"
---

# chalkctl logs

```sh
chalkctl logs <node> [flags]
```

Prints a node's journal of the current boot, of every unit or of --unit alone; with --follow it
keeps printing new entries until interrupted, starting with the last 100 entries. --lines starts
with that many of the last entries, or with the whole boot at 0. A node in maintenance mode is
reached with --fingerprint or --insecure as well.

The command needs a reader client file or the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--bootstrap-client`{ #flag-bootstrap-client } | list of string | — | PEM file of a bootstrap client, a client certificate of a Bootstrap CA and its key as chalkbuild bootstrap-ca client writes it, to present to a node in maintenance mode whose image carries that CA, besides those of the Cluster's spec.bootstrapClients; may be repeated. |
| `--client`{ #flag-client } | string | the context's credentials, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--fingerprint`{ #flag-fingerprint } | string | — | SHA-256 fingerprint the node prints on its console in maintenance mode. |
| `--follow`{ #flag-follow } | boolean | `false` | Keep printing new entries. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--insecure`{ #flag-insecure } | boolean | `false` | Accept any certificate and print the node's fingerprint. |
| `--lines`{ #flag-lines }, `-n` | uint32 | 100 with --follow, else the whole boot | How many of the boot's last entries to start with, 0 for the whole boot. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--unit`{ #flag-unit } | string | — | Unit whose entries alone are printed. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Follow chalkd's log on cp1.
chalkctl logs cp1 --unit chalkd.service --follow

# The last 20 entries of the boot.
chalkctl logs cp1 -n 20
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

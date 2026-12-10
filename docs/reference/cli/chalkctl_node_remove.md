---
title: "chalkctl node remove"
description: "Remove a node from its cluster: run its flavor's remove phase, then retire its name"
---

# chalkctl node remove

```sh
chalkctl node remove <node> [flags]
```

Removes a node from its cluster: runs the actions of the remove phase of the
cluster's flavor about the node, such as moving its work away and leaving the cluster's
membership, and then retires its name on every node of the cluster, as chalkctl node revoke --retire
does. A remove phase that fails retires nothing; run the command again. Then delete it from its
MachinePool, or delete its Machine document.

--keep-name keeps the name, for a node reinstalled under it: revoke the name with chalkctl node
revoke before the install, and the next chalkctl config apply brings the node back.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--keep-name`{ #flag-keep-name } | boolean | `false` | Keep the name, for a node reinstalled under it: revoke it with chalkctl node revoke before the install. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Remove w7, which leaves for good; then delete it from its pool.
chalkctl node remove w7

# Remove cp3 before its reinstall under the same name.
chalkctl node remove cp3 --keep-name
chalkctl node revoke cp3 --reason "reinstalling"
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

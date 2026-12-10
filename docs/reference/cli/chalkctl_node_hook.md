---
title: "chalkctl node hook"
description: "Run one hook of a node's flavor"
---

# chalkctl node hook

```sh
chalkctl node hook <node> <hook> [flags]
```

Runs one hook of the flavor of a node's image, as the image's hooks.json names it, through the
node's HookService, and prints the call's journal lines and its answer: OK, RETRY with the delay
the hook asks for, or DENIED with its reason, then the facts the hook gave as JSON. Each --arg sets
an argument: a value that parses as JSON is that value, any other value is a string. The node
checks the arguments against the hook's schema and the role the hook declares. A write hook takes
a fence first, as every command that changes a node does. With --staged the hook runs from the
image staged in the node's inactive slot and takes a fence whatever its effect, as the node admits
a staged call fenced alone. The command exits 1 when the hook denies.

The command needs a reader client file or the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--arg`{ #flag-arg } | list of string | — | An argument of the hook as KEY=VALUE; a VALUE that parses as JSON, such as true, 3 or ["a"], is that value, any other a string (repeatable). |
| `--client`{ #flag-client } | string | the context's credentials, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--staged`{ #flag-staged } | boolean | `false` | Run the hook of the image staged in the node's inactive slot. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl node hook db-1 caught-up
chalkctl node hook db-1 quorum --arg excluding=db-2
chalkctl node hook db-1 plan --staged
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

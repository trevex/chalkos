---
title: "chalkctl config confirm"
description: "Confirm a node's config on trial"
---

# chalkctl config confirm

```sh
chalkctl config confirm <node> [flags]
```

Confirms the open trial of a node's config, as config apply --try does without --no-confirm, so
the node keeps the config. A trial stays open after config apply --try --no-confirm, after
config apply --until deliver, and when chalkctl was interrupted.

chalkctl first waits for the image's flavor to find the node serving with the config; when it
does not by the deadline, chalkctl rolls the config back at once. It then confirms over a
new connection once the node is healthy, trying until the trial's deadline while it is not, or for
two minutes past it after a failed rollback, which the node still lets a confirmation end. A
rollback that failed after it changed the node can no longer be confirmed: config rollback
finishes it.

When the cluster's run record holds the run that left the trial open, the command records the
node's delivery as done. Once it rolled the config back, it records the node pending again and a
run that succeeded as rolled back; a run stopped at --until deliver stays stopped.

The node keeps the config on trial, so the command needs no cluster files.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | the identities SOPS finds | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Keep a trial open while you test by hand, then keep the config.
chalkctl config apply w1 --secrets lab.age --try 30m --no-confirm
chalkctl config confirm w1 --secrets lab.age
```

## See also

- [chalkctl config](chalkctl_config.md): Deliver a node's config and act on its trial or pending config

---
title: "chalkctl config rollback"
description: "Deliver a node's previous config again"
---

# chalkctl config rollback

```sh
chalkctl config rollback <node> [flags]
```

Delivers a node's previous config again: the config the running image ran before the last
delivery, which the node keeps. It goes through the same checks, storage changes and restarts as
any delivery, so the image's rules may refuse it, as when the config it replaces added a volume.
The config it replaces becomes the previous one, so a second rollback undoes the first. It restores
the config documents alone: the cluster CAs, the node certificate and the node's materials stay as
they are. An upgrade's image starts without a previous config. --diff
prints what the rollback changes and changes nothing.

During a trial, the rollback goes to the config from before the trial at once and ends the trial.
It also finishes a rollback at a trial's deadline that failed after it changed the node. After a
trial's rollback, the config on trial is the node's previous config, which the command delivers
again without a trial. When the cluster's run record holds the run that left the trial open, the
command records the node pending again and a run that succeeded as rolled back; a run stopped at
--until deliver stays stopped.

The node keeps the config it rolls back to, so the command needs no cluster files.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--diff`{ #flag-diff } | boolean | `false` | Print what the rollback changes in the node's config, document by document and field by field, and change nothing. |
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
# Show what undoing w1's last config delivery changes, then undo it.
chalkctl config rollback w1 --secrets lab.age --diff
chalkctl config rollback w1 --secrets lab.age
```

## See also

- [chalkctl config](chalkctl_config.md): Deliver a node's config and act on its trial or pending config

---
title: "chalkctl runs describe"
description: "Print a cluster's run record and its trail"
---

# chalkctl runs describe

```sh
chalkctl runs describe [flags]
```

Prints the record of a cluster's last run: its ID, kind, executor and fence, where it stands, the
command that ran it, a line per node with its role, state and the step it is in, and the run's
trail, the lines it printed with their times. -o json prints both as stored, as {"record": …,
"trail": […]}. The cluster is the one -c/--cluster names, else the context's, else
the cluster files' only cluster.

The command needs no secrets file or client file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--output`{ #flag-output }, `-o` | format | `text` | Format to print: text, or json for programs. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | — | Cluster secrets path, beside which the run directory runs/ is. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# The record of the cluster files' cluster, beside the secrets file.
chalkctl runs describe --secrets lab.age

# Another cluster's, from a run directory of its own.
chalkctl runs describe --cluster prod --runs-dir ~/ops/runs
```

## See also

- [chalkctl runs](chalkctl_runs.md): Show a cluster's run record and the outputs chalkctl tracks

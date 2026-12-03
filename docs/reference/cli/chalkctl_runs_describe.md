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
"trail": […]}. The cluster is the inventory's, unless --cluster names another.

The command needs no secrets file or client file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster } | string | the inventory's name, else default | Cluster whose record to print. |
| `--inventory`{ #flag-inventory } | string | $CHALKOSINVENTORY, else chalkos.yaml in the current directory, when it exists | Inventory naming the cluster's nodes, their addresses and their config files. |
| `--output`{ #flag-output }, `-o` | format | `text` | Format to print: text, or json for programs. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | — | Cluster secrets path, beside which the run directory runs/ is. |

## Examples

```sh
# The record of the inventory's cluster, beside the secrets file.
chalkctl runs describe --secrets secrets.age

# Another cluster's, from a run directory of its own.
chalkctl runs describe --cluster prod --runs-dir ~/ops/runs
```

## See also

- [chalkctl runs](chalkctl_runs.md): Show the record of a cluster's last run

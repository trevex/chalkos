---
title: "chalkctl runs"
description: "Show a cluster's run record and the outputs chalkctl tracks"
---

# chalkctl runs

Shows the record of a cluster's last run. Every upgrade, node reboot and config apply records its
run in runs/&lt;cluster>.json beside the secrets file, with its trail in runs/&lt;cluster>.trail.jsonl:
its inputs, its waves of nodes, where each node stands and the fencing token it took. --runs-dir or
$CHALKOSRUNSDIR name another directory; with a client file the records are in
$XDG_STATE_HOME/chalkos/runs. A run that failed, was stopped or was fenced out continues with
--resume, which keeps the inputs it recorded; a failed or stopped run's last line names the
command. An upgrade resumes without its nodes and --image, config apply and node reboot with the
same nodes.
Some runs do not resume. A delivery stopped at its --until leaves its trial for config confirm or
config rollback. A run that used a flag its record does not keep, such as --ignore-readiness, or
whose images or config changed since, refuses --resume. Run the command again without --resume to
plan afresh from what the nodes report.
Beside the run record, runs/&lt;cluster>.outputs.json tracks the files chalkctl run wrote for
operations whose outputs derive from the cluster's materials; runs outputs lists them and runs
forget drops them.

runs outputs needs the secrets file; runs describe and runs forget need no secrets file or client
file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl runs describe --secrets lab.age
chalkctl runs outputs --secrets lab.age
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl runs describe](chalkctl_runs_describe.md): Print a cluster's run record and its trail
- [chalkctl runs forget](chalkctl_runs_forget.md): Stop tracking outputs chalkctl wrote to files
- [chalkctl runs outputs](chalkctl_runs_outputs.md): List the outputs of flavor operations chalkctl tracks, and whether a rotation made them stale

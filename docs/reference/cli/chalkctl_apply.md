---
title: "chalkctl apply"
description: "Deliver nodes' config from the cluster files: short for config apply"
---

# chalkctl apply

```sh
chalkctl apply [<node>...] [flags]
```

chalkctl apply is the short form of chalkctl config apply: it takes the same nodes and flags and
does the same.

Delivers a node's config from the cluster files to the installed node. chalkctl checks it against the
contract of the image the node runs, and the node checks it again, replaces its config as a whole,
applies additive storage changes and restarts the units that read what changed. Several nodes get
it one after the other, and a node that runs it already is left alone, so the command run again
continues a run that stopped. A config that changes a version a flavor bounds across the cluster
runs ordered: the nodes that act for the others first, each on trial. See
[Change a node's config](../../operate/change-config.md).

--diff prints what the config changes and checks nothing on the node; --dry-run has the node check
it as for a delivery, prints the plan and changes nothing. See
[Check the change on the node](../../operate/change-config.md#check-the-change-on-the-node).

--staged delivers to the image staged in the inactive slot alone, or without one holds the config
pending for the next upgrade. See
[A node keeps one config slot per image](../../how-it-works/node/config.md#a-node-keeps-one-config-slot-per-image).

--try applies the config on trial: unless chalkctl confirms it in time, the node rolls it back by
itself. See
[A trial rolls a config back unless it is confirmed](../../how-it-works/node/config.md#a-trial-rolls-a-config-back-unless-it-is-confirmed).

The command needs the secrets file.

## Details

chalkctl checks the config with the image's change rules that read no facts. When the image's
rules refuse a change, the node refuses the whole config and names the remedy. chalkctl prints the
changes and the units it restarts, and warns of each image reference in the config that names a
tag but no digest, and delivers the config all the same. With cluster files, chalkctl refuses a
config that disagrees with another node of the cluster on a field that the image or the other
node's image marks as held alike by every node of a cluster; it does not compare a node whose
config cannot be read. When another node's image cannot be read, chalkctl compares the config with
that node only on the fields the config's own image marks, and warns of it. See
[Change rules decide which changes a node accepts](../../how-it-works/node/config.md#change-rules-decide-which-changes-a-node-accepts).

With several nodes, config apply stops at the first that fails; a node named twice gets the config
once. --address gives each node's address as NODE=ADDR where it is not the cluster files'. chalkctl
checks every node's status and config before the first node gets anything. --staged, --diff and
--no-confirm take one node.

In an ordered run the flavor reads the versions every node runs and refuses a config that breaks
its bounds, such as a version skew policy. The nodes that act for the others, its coordinators,
go one at a time, each held by its flavor and on trial, for --try or
else 10 minutes, until its flavor finds it serving with the config; then the other nodes. The first
failure rolls that node's trial back at once, and chalkctl prints which nodes run which version.
--until deliver leaves the first node's trial open for config confirm. An ordered run goes without
--materials. See [Change a node's config](../../operate/change-config.md).

--dry-run prints the diff, the config the node would run, the outputs that would change, the
effects with what fires each, the storage changes, and the staged or pending config the delivery
writes; a refusal exits 1. --dry-run takes several nodes, and without a node it checks every node
a delivery would take: each node of the cluster that is not locked. Its error names the nodes whose
config is refused apart from those it could not check, such as a node on trial or one whose
certificate its cutoff revokes, which gets no config, as with a delivery. It goes without
--diff, --try, --no-confirm, --ignore-unit and --materials. With --staged the plan
has no outputs or effects, which that image takes when it boots.

For config delivered to the running image, --ignore-readiness makes failed runtime readiness
checks warnings and lets their effects continue. It still runs the probes, validates the config,
requires prerequisite actions to succeed, and uses the usual trial health checks. A dry run says
that failed checks would be ignored, without running the probes.

Each image on a node keeps its own config, which it checks itself. A delivery to the running image
goes to the staged image too, which checks it before anything changes; once the running image
applied it, the node writes the staged image's config, except that of a rollback's image while its
boot is not found healthy. When that write fails, the command fails naming it, and running it
again writes it. With --staged nothing restarts. A config --staged holds pending is taken by the
next upgrade unless that carries config of its own. chalkctl checks it against the node's image
in the cluster files; the node only parses it, as no image is there to check it against. A pending
config carries no fallback secret. A delivery to the running image replaces a pending config too,
and config discard drops it.

--try takes a duration from 10s to 24h. chalkctl confirms over a new connection, once the node is
healthy and its flavor finds it serving with the config; --ignore-unit leaves a unit out of the
health check, one unit per flag, and chalkctl warns of units that failed before the trial. When
the config is not confirmed, or the answer to its delivery is lost, chalkctl waits up to two
minutes after the deadline for the node's rollback, reports it and exits non-zero. Interrupting
chalkctl leaves the trial open. A trial delivers config alone and is refused for a config that
changes the node's storage; while it is open, the node refuses other deliveries, upgrades and
image rollbacks. --no-confirm leaves the trial open for config confirm, and config rollback ends
it at once.

A node whose image declares managed materials gets them, cut from the secrets file for its role,
when it does not hold them yet or holds older ones: another cluster's, or another value of a
material other than its leaves. --materials delivers them, fresh leaves included, even when the
node holds them and its config is unchanged. A node whose certificate was issued before its
name's cutoff, which chalkctl node revoke sets, is refused unless --ignore-revoked, which delivers
to it but renews no node certificate of it, with a warning, and a cluster whose cluster files
list a retired name gets nothing. The cutoff covers the node certificate alone: a revoked node
that gets its materials with --ignore-revoked, as with --materials, gets fresh leaves, which the
cluster's own software accepts. The cluster's pending revocations run first.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd as NODE=ADDR, or as ADDR alone when the command names one node, where ADDR is host or host:port; may be repeated. |
| `--allow-degraded`{ #flag-allow-degraded } | string | — | REASON: start the run although its cluster's health is not OK; the reason goes into the run's record. |
| `--allow-disruption`{ #flag-allow-disruption } | boolean | `false` | Go ahead where a flavor's gate says the cluster loses availability, such as its quorum while one of few coordinators reboots; the run prints each reason before it starts. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--diff`{ #flag-diff } | boolean | `false` | Print the diff against the node's config and change nothing; the node checks nothing. |
| `--dry-run`{ #flag-dry-run } | boolean | `false` | Have the node check the config as for a delivery and print the diff and plan; changes nothing. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | the identities SOPS finds | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-readiness`{ #flag-ignore-readiness } | boolean | `false` | Make failed runtime readiness checks of a delivery to the running image warnings, and let their effects continue. |
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Deliver to a node whose certificate its name's cutoff revokes; it stays revoked. |
| `--ignore-unit`{ #flag-ignore-unit } | list of string | — | With --try, leave the unit out of the health check the confirmation waits for, as the image's check leaves out the units it ignores. |
| `--materials`{ #flag-materials } | boolean | `false` | Deliver the nodes' materials, fresh leaves included, even when they hold them and their config is unchanged. |
| `--max-pause`{ #flag-max-pause } | duration | `30m0s` | How long the run may pause for its cluster's health before it stops, paused, for --resume to continue. |
| `--no-confirm`{ #flag-no-confirm } | boolean | `false` | With --try, leave the trial open for config confirm. |
| `--password-file`{ #flag-password-file } | string | — | File holding the password of a node whose fallback is a password. |
| `--resume`{ #flag-resume } | boolean | `false` | Continue the cluster's unfinished delivery to the nodes with the inputs it recorded: their config versions, the flavor options, --until, --try, --no-confirm, --allow-disruption, --set, --allow-degraded and --max-pause. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--set`{ #flag-set } | list of string | — | FLAVOR.FLAG=VALUE: set a flag of a flavor's orchestration descriptor, such as --set acmedb.skipVacuum=true; may be repeated. |
| `--staged`{ #flag-staged } | boolean | `false` | Deliver the config to the image staged in the inactive slot, which checks it after chalkctl checks it against the node's image in the cluster files; without one, the node holds it pending for the next upgrade; with --dry-run, the staged image checks it and nothing is kept; without one, --dry-run says what the node would hold pending. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |
| `--try`{ #flag-try } | duration | `0s` | Apply the config on trial for the duration, from 10s to 24h: the node rolls it back by itself unless chalkctl confirms it over a new connection once the node is healthy. |
| `--until`{ #flag-until } | step | `confirm` | How far the delivery goes: deliver delivers to the first node that does not run the config, on trial, and leaves the trial open for config confirm; confirm delivers to every node. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Apply w1's changed network and labels.
chalkctl apply w1 --secrets lab.age

# Give w1 its materials again, with new leaf certificates.
chalkctl apply w1 --secrets lab.age --materials

# Show what w1's config in the cluster files changes on the node, changing nothing.
chalkctl apply w1 --secrets lab.age --diff

# Have w1 and w2 check their config, renderers included, and show what a delivery would do.
chalkctl apply w1 w2 --secrets lab.age --dry-run

# Have every node of the cluster check its config, as before a delivery to all of them.
chalkctl apply --secrets lab.age --dry-run

# Deliver w1's config for the image an upgrade staged, or without one hold it pending for w1's
# next upgrade.
chalkctl apply w1 --secrets lab.age --staged

# Drop the config w1 holds pending.
chalkctl config discard w1 --secrets lab.age

# Undo w1's last config delivery.
chalkctl config rollback w1 --secrets lab.age

# Try w1's changed network for five minutes; w1 rolls it back unless chalkctl reaches it again.
chalkctl apply w1 --secrets lab.age --try 5m

# Keep a trial open while you test by hand, then keep the config.
chalkctl apply w1 --secrets lab.age --try 30m --no-confirm
chalkctl config confirm w1 --secrets lab.age

# Deliver the cluster's config to every node. When it changes what the flavor bounds, the
# coordinators get it first, one at a time, each on trial until the flavor finds it serving.
chalkctl apply cp1 cp2 cp3 w1 w2 --secrets lab.age

# Walk the coordinators by hand: deliver to the first that lacks the config, leave its trial
# open, check it, confirm it, and run the first command again for the next.
chalkctl apply cp1 cp2 cp3 --secrets lab.age --until deliver
chalkctl config confirm cp1 --secrets lab.age
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

---
title: "chalkctl upgrade"
description: "Install new images on the cluster's nodes, or boot their previous ones again"
---

# chalkctl upgrade

```sh
chalkctl upgrade [<node>...] [flags]
```

Installs a new image on the nodes named, or on every node of the cluster: first the nodes that act
for the others, the coordinators, one at a time, then the other nodes in batches
of --max-unavailable. Without --image each node gets the image its pool names; with
--image, the nodes named or else those running an image of its name get it. Each node stages the
image, activates it and reboots into it, held by its flavor until its boot was found healthy. A
node that falls back, or is not found healthy within --timeout, stops the run; the command run
again continues where it stopped. See [Upgrades](../../how-it-works/node/upgrades.md).

--until stage or --until activate stops each node after that step and holds no node. See
[Upgrade step by step](../../operate/upgrade.md#upgrade-step-by-step).

--recover recovers the nodes named when their cluster cannot serve an ordinary upgrade, leaving
the flavors out. It may interrupt workloads or lose a cluster's quorum. See
[Recover a node whose cluster is unavailable](../../operate/upgrade.md#recover-a-node-whose-cluster-is-unavailable).

--rollback boots the image the nodes ran before their last upgrade again instead of installing one.
See [A rollback boots the image before again](../../how-it-works/node/upgrades.md#a-rollback-boots-the-image-before-again).

The command needs an operator client file or the secrets file. It asks on the terminal before a run
that names no node changes the first node of the cluster, unless --diff or --until stage stops it
before a change; without a terminal it refuses unless --yes is given.

## Details

Each node goes through the steps the step-by-step path runs one at a time: the node stages the
image in its inactive slot once the image's own checker accepted its config, as upgrade --until
stage stops there; it activates the image, which then boots next, as chalkctl node activate does;
and it reboots into the image as chalkctl node reboot does. Its flavor holds it before the reboot
and release it once its boot was found healthy. A node that falls back to the image before stops the
run. A node not found healthy within --timeout stops it too and stays held; the command run again
waits for it and releases it, unless the node fell back meanwhile: like any node that fell back, it
then stays held until a run reboots it into a fixed image, or into the same image once more with
--retry-failed, finds that boot healthy and has its flavor release it. Staging or activating an
image does not release it, nor does a run with --recover, which leaves the flavors out.

Before any node gets its image, the image's flavor checks the versions it brings against what the
cluster runs and refuse an image that would break their bounds. An upgrade also refuses a config
that changes a version the flavors bound against the config a node runs: chalkctl config apply
delivers that change first, in the order the flavors need.

--recover skips cluster version checks, config rollout guards and flavor coordination: no flavor
role queries, holds or releases. It needs only the named nodes' chalkd
endpoints, processes them in --max-unavailable batches without coordinator ordering, and still
checks credentials, image integrity and config, and waits for the new boot to pass the node's
health checks. The node's protection of a fallback image while its running boot is unblessed still
applies. The flag is client-side and works with installed nodes that have no recovery option of
their own.

Each node gets its config with the image, checked against it before any node is held, and
chalkctl prints a line of what it changes and warns of each image reference in the config that
names a tag but no digest; --diff prints the whole diff and changes nothing. Delivering config needs
the admin role: with an operator client file, each node gives the image its pending config, else
carries its own config over. A new volume is enrolled with the recovery key, which only the secrets
file gives, or the password --password-file holds.

No node gets an image that declares a material the secrets file lacks. With a client file, chalkctl
decrypts the secrets file for this check alone when an image declares materials: the context's
secrets, else the Cluster's spec.secrets.file. Without one it warns that the check was skipped.

With --rollback the nodes' inactive slots still hold the image before with its config. Every node
named, or every node of the cluster, must roll back to the same image or run it already, or the
command refuses and asks for the nodes by name. The run holds and releases each node as an upgrade
does; it stages nothing, so it takes --until activate and reboot alone. Run again, it continues
with the same image, and an upgrade to the cluster files' image undoes it.

Run again, an upgrade continues where it stopped, and --retry-failed installs the image once more
on nodes that fell back from it. See
[Upgrades](../../how-it-works/node/upgrades.md).

A run that names no node takes every node of the cluster: the one -c/--cluster names, else the
context's, else the cluster files' only cluster. A context other than the one meant reaches another
cluster, so chalkctl prints the nodes of the run before it asks.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd as NODE=ADDR, or as ADDR alone when the command names one node, where ADDR is host or host:port; may be repeated. |
| `--allow-degraded`{ #flag-allow-degraded } | string | — | REASON: start the run although its cluster's health is not OK; the reason goes into the run's record. |
| `--allow-disruption`{ #flag-allow-disruption } | boolean | `false` | Go ahead where a flavor's gate says the cluster loses availability, such as its quorum while one of few coordinators reboots; the run prints each reason before it starts. |
| `--client`{ #flag-client } | string | the context's credentials, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--diff`{ #flag-diff } | boolean | `false` | Print what each node's config changes against the config of the image it runs, document by document and field by field, and change nothing; needs the admin role. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--image`{ #flag-image } | string | the image each node's pool names | Image to install on the nodes running an image of its name, or on the nodes named whatever they run: a raw image with repart-output.json next to it, or an image directory. |
| `--max-pause`{ #flag-max-pause } | duration | `30m0s` | How long the run may pause for its cluster's health before it stops, paused, for --resume to continue. |
| `--max-unavailable`{ #flag-max-unavailable } | integer | `1` | How many nodes upgrade at once after the nodes that act for the others, the coordinators, which upgrade one at a time. |
| `--password-file`{ #flag-password-file } | string | — | File holding the password of a node whose fallback is a password. |
| `--pool`{ #flag-pool } | list of string | — | POOL=IMAGE: the image the nodes of a pool upgrade to, as --image takes one; may be repeated. |
| `--recover`{ #flag-recover } | boolean | `false` | Recover explicitly named nodes without cluster version checks, quorum checks or flavor holds; still validate the image and config and wait for a healthy boot. |
| `--resume`{ #flag-resume } | boolean | `false` | Continue the cluster's unfinished upgrade or rollback with the inputs it recorded: its nodes, images, config versions, flavor options, --until, --max-unavailable, --allow-disruption, --set, --allow-degraded and --max-pause; --timeout may change. |
| `--retry-failed`{ #flag-retry-failed } | boolean | `false` | Install an image again, once, on nodes that fell back from it. |
| `--rollback`{ #flag-rollback } | boolean | `false` | Boot the image the nodes ran before their last upgrade again, which their inactive slots still hold, instead of installing an image. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--set`{ #flag-set } | list of string | — | FLAVOR.FLAG=VALUE: set a flag of a flavor's orchestration descriptor, such as --set acmedb.skipVacuum=true; may be repeated. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |
| `--timeout`{ #flag-timeout } | duration | `30m0s` | How long to wait for each node to come back healthy and for its flavor's hold. |
| `--until`{ #flag-until } | step | `reboot` | How far each node gets: stage installs its image and leaves it staged, which chalkctl node activate makes boot next, with the same --image when the run had one; activate makes it boot next, which chalkctl node reboot boots; reboot holds and reboots the node and waits until it is healthy. |
| `--yes`{ #flag-yes } | boolean | `false` | Go ahead without asking; without a terminal the command refuses unless it is given. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Upgrade the cluster files' only cluster, each node to the image its pool names.
chalkctl upgrade

# Upgrade the cluster lab of cluster files of several clusters.
chalkctl upgrade -c lab

# Upgrade w1 and w2.
chalkctl upgrade w1 w2

# Recover a node whose cluster cannot serve the upgrade.
chalkctl upgrade cp1 --recover

# Upgrade the nodes running an image of its name, two at a time, with an image chalkbuild signed.
chalkctl upgrade --image ./worker-image --max-unavailable 2

# Upgrade w1 step by step: stage its image, make it boot next, reboot into it.
chalkctl upgrade w1 --until stage
chalkctl node activate w1
chalkctl node reboot w1

# Boot the image w1 and w2 ran before their last upgrade again.
chalkctl upgrade w1 w2 --rollback
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

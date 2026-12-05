---
title: "chalkctl node reboot"
description: "Reboot a node, held by its flavor, and wait until it is healthy again"
---

# chalkctl node reboot

```sh
chalkctl node reboot <node> [flags]
```

Reboots a node as chalkctl upgrade does once the node's image is active: its flavor holds it
first, as Kubernetes keeps etcd's quorum while a control plane reboots and drains the node; then
the node reboots into the image it boots next, and chalkctl waits until that boot was found healthy
and its flavor releases it, as Kubernetes uncordons it once its Node is Ready. A node that falls back
or stays unhealthy stops the command and stays held; the command run again waits for it and
releases it. See [The node boots the new image on trial](../../how-it-works/node/upgrades.md#the-node-boots-the-new-image-on-trial).

--no-drain reboots the node without its flavor holding or releasing it, and still waits. A node in
maintenance mode, reached with --fingerprint or --insecure, reboots without more.

The command needs an operator client file or the secrets file.

## Details

The image the node boots next is one activated by chalkctl node activate, or else the one it ran.
The node checks the health of the new boot itself, also of a boot of an entry blessed before, which
the boot loader does not count. A node whose boot settled and stays unhealthy for a minute stops
the command: the boot settled once systemd finished starting it and the image's health timeout,
300 seconds by default, passed since. A check that fails once, such as etcd answering late, does
not stop the command, and a healthy look starts the minute over. When the node's status gave no ID
of the boot before the reboot, chalkctl cannot tell the new boot from that one and waits for
--timeout instead. A boot not found healthy within --timeout stops the command too and leaves the
node held. Draining a node goes through the cluster's control planes, which the fleet documents name.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the fleet documents | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--allow-degraded`{ #flag-allow-degraded } | string | — | REASON: start the run although its cluster's health is not OK; the reason goes into the run's record. |
| `--allow-disruption`{ #flag-allow-disruption } | boolean | `false` | Go ahead where a flavor's gate says the cluster loses availability, such as etcd's quorum while one of its few control planes reboots; the run prints each reason before it starts. |
| `--allow-downtime`{ #flag-allow-downtime } | boolean | `false` | Reboot a control plane of a cluster with one or two, whose etcd loses its quorum and API server is down while it reboots. |
| `--cluster`{ #flag-cluster } | string | the cluster of the nodes named, else every cluster, or the only one | Cluster of the fleet documents to operate. |
| `--config`{ #flag-config } | string | $CHALKOSCONFIG, else ~/.config/chalkos/config, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--delete-emptydir-data`{ #flag-delete-emptydir-data } | boolean | `false` | Evict pods with emptyDir volumes too, deleting their data. |
| `--fingerprint`{ #flag-fingerprint } | string | — | SHA-256 fingerprint the node prints on its console in maintenance mode. |
| `--fleet`{ #flag-fleet } | string | $CHALKOSFLEET, else chalkos.yaml in the current directory, when it exists | Fleet documents, a file or a directory of *.yaml files, naming the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--insecure`{ #flag-insecure } | boolean | `false` | Accept any certificate and print the node's fingerprint. |
| `--max-pause`{ #flag-max-pause } | duration | `30m0s` | How long the run may pause for its cluster's health before it stops, paused, for --resume to continue. |
| `--no-drain`{ #flag-no-drain } | boolean | `false` | Reboot the node without its flavor holding it before and releasing it after, such as without draining a Kubernetes node. |
| `--resume`{ #flag-resume } | boolean | `false` | Continue the cluster's unfinished reboot of the node with the inputs it recorded: --no-drain, the flavor options, --allow-disruption, --set, --allow-degraded and --max-pause; --timeout may change. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--set`{ #flag-set } | list of string | — | FLAVOR.FLAG=VALUE: set a flag of a flavor's orchestration descriptor, such as --set acmedb.skipVacuum=true; may be repeated. |
| `--timeout`{ #flag-timeout } | duration | `30m0s` | How long to wait for the node to come back healthy and for its drain. |

## Examples

```sh
# Drain w1, reboot it into the image it boots next and uncordon it once it is Ready.
chalkctl node reboot w1

# Reboot w1 without draining it first.
chalkctl node reboot w1 --no-drain
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

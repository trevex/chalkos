---
title: "chalkctl node reboot"
description: "Reboot a node, held by its flavor, and wait until it is healthy again"
---

# chalkctl node reboot

```sh
chalkctl node reboot <node> [flags]
```

Reboots a node as chalkctl upgrade does once the node's image is active: its flavor holds it
first, as a flavor keeps its cluster's quorum or moves the node's work away; then the node reboots
into the image it boots next, and chalkctl waits until that boot was found healthy and its flavor
releases it. A node that falls back
or stays unhealthy stops the command and stays held; the command run again waits for it and
releases it. See [The node boots the new image on trial](../../how-it-works/node/upgrades.md#the-node-boots-the-new-image-on-trial).

--no-drain reboots the node without its flavor holding or releasing it, and still waits. A node in
maintenance mode, reached with --fingerprint or --insecure, reboots without more.

The command needs an operator client file or the secrets file.

## Details

The image the node boots next is one activated by chalkctl node activate, or else the one it ran.
The node checks the health of the new boot itself, also of a boot of an entry blessed before, which
the boot loader does not count. A node whose boot settled and stays unhealthy for a minute stops the
command: the boot settled once systemd finished starting it and the image's health timeout, 300
seconds by default, passed since. A check that fails once, such as a service answering late, does
not stop the command, and a healthy look starts the minute over. When the node's status gave no ID
of the boot before the reboot, chalkctl cannot tell the new boot from that one and waits for
--timeout instead. A boot not found healthy within --timeout stops the command too and leaves the
node held. Holding a node may go through the cluster's coordinators, which the cluster files name.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--allow-degraded`{ #flag-allow-degraded } | string | — | REASON: start the run although its cluster's health is not OK; the reason goes into the run's record. |
| `--allow-disruption`{ #flag-allow-disruption } | boolean | `false` | Go ahead where a flavor's gate says the cluster loses availability, such as its quorum while one of few coordinators reboots; the run prints each reason before it starts. |
| `--bootstrap-client`{ #flag-bootstrap-client } | list of string | — | PEM file of a bootstrap client, a client certificate of a Bootstrap CA and its key as chalkbuild bootstrap-ca client writes it, to present to a node in maintenance mode whose image carries that CA, besides those of the Cluster's spec.bootstrapClients; may be repeated. |
| `--client`{ #flag-client } | string | the context's credentials, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--fingerprint`{ #flag-fingerprint } | string | — | SHA-256 fingerprint the node prints on its console in maintenance mode. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--insecure`{ #flag-insecure } | boolean | `false` | Accept any certificate and print the node's fingerprint. |
| `--max-pause`{ #flag-max-pause } | duration | `30m0s` | How long the run may pause for its cluster's health before it stops, paused, for --resume to continue. |
| `--no-drain`{ #flag-no-drain } | boolean | `false` | Reboot the node without its flavor holding it before and releasing it after. |
| `--resume`{ #flag-resume } | boolean | `false` | Continue the cluster's unfinished reboot of the node with the inputs it recorded: --no-drain, the flavor options, --allow-disruption, --set, --allow-degraded and --max-pause; --timeout may change. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--set`{ #flag-set } | list of string | — | FLAVOR.FLAG=VALUE: set a flag of a flavor's orchestration descriptor, such as --set acmedb.skipVacuum=true; may be repeated. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |
| `--timeout`{ #flag-timeout } | duration | `30m0s` | How long to wait for the node to come back healthy and for its flavor's hold. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Hold w1, reboot it into the image it boots next and release it once it is healthy.
chalkctl node reboot w1

# Reboot w1 without its flavor holding it first.
chalkctl node reboot w1 --no-drain
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

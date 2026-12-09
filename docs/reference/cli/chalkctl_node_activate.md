---
title: "chalkctl node activate"
description: "Make the image staged on a node boot next"
---

# chalkctl node activate

```sh
chalkctl node activate <node> [flags]
```

Makes the image staged on a node boot next, as chalkctl upgrade --until stage leaves it:
the node renames the image's UKI to its boot entry's name with the tries the image asks for, so
boot counting falls back to the running image should its boots fail. chalkctl names the image the
cluster files give the node, or with --image the image upgrade --image staged, by its root hash, and
the node refuses when it has no image staged or another one. With --image the command needs no
cluster files. The node checks the UKI again, and not the config: the image's own checker passed
the config before the image was staged. Asked again, the command says that the image boots next
already. The image boots with the node's next reboot, which chalkctl node reboot runs.

The command needs an operator client file or the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster }, `-c` | string | $CHALKOSCLUSTER when there are cluster files, else the only one | Cluster to operate, of those the cluster files name. |
| `--config`{ #flag-config } | string | $CHALKOSCONFIG, else ~/.config/chalkos/config, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--file`{ #flag-file }, `-f` | string | $CHALKOSFILE, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--image`{ #flag-image } | string | the image the node's pool names | Image to activate, as upgrade --image staged it: a raw image with repart-output.json next to it, or an image directory. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Examples

```sh
chalkctl upgrade w1 --until stage
chalkctl node activate w1
chalkctl node reboot w1

# Activate the image upgrade --image staged.
chalkctl upgrade w1 --image ./worker-image --until stage
chalkctl node activate w1 --image ./worker-image
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

---
title: "chalkctl node state"
description: "Write a container node's installed state into a directory"
---

# chalkctl node state

```sh
chalkctl node state <node> [flags]
```

Writes the STATE an install would leave on a node of the container platform into a directory,
without reaching the node: container nodes are never installed. A container that mounts the
directory at /state starts as the installed node.

The directory holds the node's key and a certificate from the secrets file's node issuer, the
cluster's CAs and trust, the fence of the cluster's last command, the storage section of the
node's SystemDisk, the node's config in the config slot of its image, and the installed marker.
The SystemDisk must set encryption mode none and fallback none. The node's materials follow with
its first config apply, as after an install.

The directory must not exist or be empty. Writing a node's state again gives the node a new
identity: remove the old directory and start a new container from the new one. See
[Run a node in a container](../../operate/container.md).

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | the identities SOPS finds | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--out`{ #flag-out } | string | required | Directory to write the state into, which the container mounts at /state; it must not exist or be empty. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl node state n1 --out state/n1
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

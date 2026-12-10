---
title: "chalkctl node revoke"
description: "Revoke a name's certificates issued until now, or retire the name, on every node of the cluster"
---

# chalkctl node revoke

```sh
chalkctl node revoke <name> [flags]
```

Revokes the certificates of a name issued until now on every node of the
cluster: the secrets file's revocation list gets a cutoff for the name, and chalkd refuses node and
client certificates of the name issued before it, on new connections and on those already open. A
certificate issued later is valid again, so a node reinstalled under its name works. --retire puts
the name on the retired list instead: no certificate is ever issued for it again, and the cluster's
own software may refuse it too.

The command runs on the cluster -c/--cluster names, else the context's, else the
cluster files' only cluster, and refuses a secrets file that holds other clusters too, whose nodes
would keep the old lists. It takes the cluster's run lock, waiting while another command holds it,
refuses a secrets file older than the trust the nodes hold, writes the lists, raises the trust
generation and pushes the new lists to every node that answers. A node that does not answer gets
them with its next delivery. The revoke phase of the flavor's descriptor runs when the cluster's
cluster files list the name; when it fails, the secrets file records it as pending, and the
cluster's next command, rotate and node prune-revoked run it again first. A name no cluster file
lists, as an old client certificate's, is revoked all the same.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--reason`{ #flag-reason } | string | — | Why the name is revoked, kept with its cutoff. |
| `--retire`{ #flag-retire } | boolean | `false` | Retire the name: no certificate is ever issued for it again, and the cluster's own software refuses it too. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Revoke cp2's certificates before its disk is replaced and the node reinstalled.
chalkctl node revoke cp2 --reason "disk replaced; reinstalling"

# Retire w7, which left for good; then remove it from the cluster files.
chalkctl node revoke w7 --retire
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

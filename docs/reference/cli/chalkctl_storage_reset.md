---
title: "chalkctl storage reset"
description: "Wipe and recreate one volume"
---

# chalkctl storage reset

```sh
chalkctl storage reset <node> <volume> [flags]
```

Wipes one volume of a node and creates it again, empty, the way the node's config defines it. Its
data is lost. A volume the config encrypts is sealed to the TPM again and, unless the node's
fallback is none, gets the second keyslot back: the node's recovery key or its password. A volume
the config leaves unencrypted is created without encryption. The command needs the cluster files, which
defines the volume. A node whose fallback is its recovery key needs the secrets file, from which the
key is derived. The reset refuses a config that changes another volume too, which a delivery carries
out, and runs once no config is on trial. A client that goes away does not stop a reset that has
begun.

The command needs an admin client file or the secrets file. It asks for the node's name on the
terminal before it wipes the volume; without a terminal it refuses unless --yes is given.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--client`{ #flag-client } | string | the context's credentials, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--password-file`{ #flag-password-file } | string | — | File holding the password of a node whose fallback is a password. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |
| `--yes`{ #flag-yes } | boolean | `false` | Go ahead without asking; without a terminal the command refuses unless it is given. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Recreate the data volume of w1.
chalkctl storage reset w1 data --secrets lab.age
```

## See also

- [chalkctl storage](chalkctl_storage.md): Manage a node's volumes

---
title: "chalkctl disks"
description: "List a node's disks"
---

# chalkctl disks

```sh
chalkctl disks [<node>] [flags]
```

Lists a node's disks with their use, the partitions on them, and the properties a storage definition
selects disks by: size, type, model, serial number and WWN. A node in maintenance mode is reached
with --fingerprint or --insecure as well.

The command needs a reader client file or the secrets file. A node that the cluster files do not name
yet is reached at --address, in maintenance mode, and needs one only when its image or installer
was built with a Bootstrap CA; one built without accepts any client. A bootstrap client of that CA,
from the Cluster's spec.bootstrapClients or --bootstrap-client, does instead.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--bootstrap-client`{ #flag-bootstrap-client } | list of string | — | PEM file of a bootstrap client, a client certificate of a Bootstrap CA and its key as chalkbuild bootstrap-ca client writes it, to present to a node in maintenance mode whose image carries that CA, besides those of the Cluster's spec.bootstrapClients; may be repeated. |
| `--client`{ #flag-client } | string | the context's credentials, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--fingerprint`{ #flag-fingerprint } | string | — | SHA-256 fingerprint the node prints on its console in maintenance mode. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--insecure`{ #flag-insecure } | boolean | `false` | Accept any certificate and print the node's fingerprint. |
| `--output`{ #flag-output }, `-o` | format | `text` | Format to print: text, or json for programs. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# The disks of an installed node.
chalkctl disks w1

# The disks of a machine that booted the installer and is not in the cluster files yet.
chalkctl disks --address 192.168.1.50 --insecure --secrets lab.age
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

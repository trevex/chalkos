---
title: "chalkctl secrets prune"
description: "Remove the materials no image of their cluster declares any more"
---

# chalkctl secrets prune

```sh
chalkctl secrets prune [flags]
```

Removes from the secrets file the materials marked orphaned, which no image of their cluster
declares any more, of the cluster -c/--cluster names, else of the context's, else of
the cluster files' only cluster. It reads what the cluster's images declare first: a material they
declare again keeps its value and loses the mark, and a cluster whose image is not built yet is
refused. It changes the secrets file in place, keeping its previous version as &lt;file>.prev. Prune
once no node runs an image that declares the material.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--out`{ #flag-out } | string | — | New file to write the changed secrets file to, instead of updating the secrets file in place. |
| `--public-out`{ #flag-public-out } | string | — | New file to write the public half to, instead of updating &lt;cluster>.pub.json beside the secrets file in place. |
| `--recipient`{ #flag-recipient } | list of string | — | Age recipient to encrypt the changed secrets file to instead of those it records; may be repeated. A plaintext secrets file is encrypted only to a new .age file given with --out. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl secrets prune --cluster lab
```

## See also

- [chalkctl secrets](chalkctl_secrets.md): Keep the secrets file in step with what the images declare

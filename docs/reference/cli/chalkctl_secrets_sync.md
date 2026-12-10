---
title: "chalkctl secrets sync"
description: "Add the materials the cluster's images declare to its secrets file"
---

# chalkctl secrets sync

```sh
chalkctl secrets sync [flags]
```

Generates every material the images of the cluster's pools declare that the cluster's secrets file
lacks. The cluster is the one -c/--cluster names, else the context's, else the
cluster files' only cluster, and the secrets file is its own: one of another cluster or another
flavor is refused. A material no image of its cluster declares any more is kept and marked orphaned,
until chalkctl secrets prune removes it. A material whose declared generation parameters changed,
such as a CA's subject, keeps its value; a rotation adopts the new parameters. A material whose
declared type changed is refused: declare it under a new name.

Every image of a cluster declares the same materials. The command reads them from each image's
directory, or from the contract of its OCI artifact, and names a cluster whose image is not built
yet. It changes the secrets file in place, keeping its previous version as &lt;file>.prev, and writes
it only when something changed. config apply, upgrade and install refuse an image that declares a
material the file lacks and name this command.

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
# After building the images, generate what they declare.
chalkctl secrets sync

# Sync the cluster db-a of cluster files of several clusters.
chalkctl secrets sync -c db-a
```

## See also

- [chalkctl secrets](chalkctl_secrets.md): Keep the secrets file in step with what the images declare

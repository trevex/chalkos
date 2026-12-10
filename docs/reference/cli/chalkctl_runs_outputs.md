---
title: "chalkctl runs outputs"
description: "List the outputs of flavor operations chalkctl tracks, and whether a rotation made them stale"
---

# chalkctl runs outputs

```sh
chalkctl runs outputs [flags]
```

Lists the outputs chalkctl tracks: the files chalkctl run wrote for flavor operations whose outputs
derive from the cluster's materials, as kubeconfigs issued from a CA. Each run of such an operation
that writes a file is recorded in runs/&lt;cluster>.outputs.json beside the run record, with its
arguments and the versions of the materials it read; outputs written to standard output are not.
STATE says whether an output is current, expired, or stale: a rotation changed a material it
derives from, so it was issued by or trusts the old value. chalkctl rotate waits at its finish for
the stale outputs and prints the commands that refresh them. An entry whose files are gone is
dropped. The secrets file says which versions are current, as they follow the rotation it records.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--output`{ #flag-output }, `-o` | format | `text` | Format to print: text, or json for programs. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl runs outputs --cluster lab --secrets secrets.age

# The record as stored.
chalkctl runs outputs --cluster lab --secrets secrets.age -o json
```

## See also

- [chalkctl runs](chalkctl_runs.md): Show a cluster's run record and the outputs chalkctl tracks

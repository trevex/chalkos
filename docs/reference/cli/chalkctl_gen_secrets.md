---
title: "chalkctl gen secrets"
description: "Generate a cluster's secrets file"
---

# chalkctl gen secrets

```sh
chalkctl gen secrets [flags]
```

Generates the secrets file of the cluster -c/--cluster names, else of the context's, which the
cluster files must declare, once: its cluster CA, the node issuer under it, the secret
that its nodes' recovery keys derive from, its signed lists, and, when the cluster files hold the
Cluster, the materials its images declare. The Cluster gives the flavor, else --flavor does. An
image not built yet declares nothing until it is: build the images, then run chalkctl secrets sync,
which adds what they declare. The secrets go to &lt;cluster>.age, encrypted to the age recipients
--recipient gives (age public keys, SSH public keys or age plugin recipients), or with --plaintext
to &lt;cluster>.json unencrypted. The public half, the cluster CA's and the node issuer's certificates,
goes to &lt;cluster>.pub.json, or to --public-out. See [Manage secrets](../../operate/secrets.md).

The command refuses to overwrite any of these files, because new secrets would lock out every
installed node. With --out - the secrets file goes to standard output, for a secret manager to
keep, the public half to --public-out, which --out - needs, and the command's messages to standard
error.

The command needs no secrets file or client file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the cluster files' only Cluster | Cluster the secrets are of, which names the files. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders, whose Cluster of the name gives the flavor and the materials its images declare. |
| `--flavor`{ #flag-flavor } | string | the Cluster's in the cluster files, else none | The cluster's flavor. |
| `--out`{ #flag-out } | string | `.` | Directory to write the files to, or - to write the secrets file alone to standard output. |
| `--plaintext`{ #flag-plaintext } | boolean | `false` | Write &lt;cluster>.json unencrypted, for files protected by other means. |
| `--public-out`{ #flag-public-out } | string | &lt;cluster>.pub.json in --out; required with --out - | New file to write the public half to. |
| `--recipient`{ #flag-recipient } | list of string | — | Age recipient to encrypt &lt;cluster>.age to: an age public key, an SSH public key, or an age plugin recipient; may be repeated. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Encrypt the secrets of the cluster prod to an age key and an SSH key.
chalkctl gen secrets --cluster prod \
  --recipient age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p \
  --recipient "$(cat ~/.ssh/id_ed25519.pub)"

# Write lab.json unencrypted, kept out of version control.
chalkctl gen secrets --cluster lab --plaintext

# Hand the encrypted secrets to a secret manager, which supplies them later with --secrets -.
chalkctl gen secrets --cluster prod \
  --recipient age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p \
  --out - --public-out prod.pub.json | pass insert --multiline chalkos/prod
```

## See also

- [chalkctl gen](chalkctl_gen.md): Generate files of a cluster

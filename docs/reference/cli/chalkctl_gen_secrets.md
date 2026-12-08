---
title: "chalkctl gen secrets"
description: "Generate the cluster's secrets file"
---

# chalkctl gen secrets

```sh
chalkctl gen secrets [flags]
```

Generates the fleet's secrets file once: the OS CA and the secret that nodes' recovery keys
derive from, and with cluster files the node CA of the cluster --cluster names, or of their only
cluster, and the materials its images declare.
An image not built yet declares nothing until it is: build the images, then run chalkctl secrets
sync, which adds what they declare. The secrets go to secrets.age, encrypted to the age recipients
--recipient gives (age public keys, SSH public keys or age plugin recipients), or with --plaintext
to secrets.json unencrypted. The public half goes to secrets.pub.json, or to --public-out, whose
OS CA chalkos.lib.osCAOf gives the bootstrapCA argument of mkImage and mkImages. See
[Manage secrets](../../operate/secrets.md).

The command refuses to overwrite any of these files, because new secrets would lock out every
installed node. With --out - the secrets file goes to standard output, for a secret manager to
keep, the public half to --public-out, which --out - needs, and the command's messages to standard
error.

The command needs no secrets file or client file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster } | string | the only one | Cluster to add, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | $CHALKOSFILE, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders, whose cluster gets its node CA and the materials its images declare. |
| `--out`{ #flag-out } | string | `.` | Directory to write the files to, or - to write the secrets file alone to standard output. |
| `--plaintext`{ #flag-plaintext } | boolean | `false` | Write secrets.json unencrypted, for files protected by other means. |
| `--public-out`{ #flag-public-out } | string | secrets.pub.json in --out; required with --out - | New file to write the public half to. |
| `--recipient`{ #flag-recipient } | list of string | — | Age recipient to encrypt secrets.age to: an age public key, an SSH public key, or an age plugin recipient; may be repeated. |

## Examples

```sh
# Encrypt the secrets to an age key and an SSH key.
chalkctl gen secrets --recipient age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p \
  --recipient "$(cat ~/.ssh/id_ed25519.pub)"

# Write secrets.json unencrypted, kept out of version control.
chalkctl gen secrets --plaintext

# Hand the encrypted secrets to a secret manager, which supplies them later with --secrets -.
chalkctl gen secrets --recipient age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p \
  --out - --public-out secrets.pub.json | pass insert --multiline chalkos/secrets
```

## See also

- [chalkctl gen](chalkctl_gen.md): Generate files of a cluster

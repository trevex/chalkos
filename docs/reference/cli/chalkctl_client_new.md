---
title: "chalkctl client new"
description: "Write a client file, which operates the cluster without the secrets file"
---

# chalkctl client new

```sh
chalkctl client new [flags]
```

Writes a client file: a new key with a certificate from the cluster CA for --name and --role,
and the cluster CA that nodes' certificates chain to. The file goes to ~/.config/chalkos/config
unless --out names another; commands read it from there, or from the path --config or
$CHALKOSCONFIG names. A client file names its cluster, whose CA issued it: a command on another
cluster refuses it, and a node of another cluster fails the TLS handshake, which chalkctl reports
as a node that does not accept the client file.

A client file works for disks, logs, node activate, node certificate, node diag, node hook, node
reboot, secureboot enroll, status, storage reset and upgrade; every other command needs the secrets
file or neither file.

A reader may read nodes' information, disks, status and logs; an operator may also upgrade,
activate staged images and reboot nodes; an admin may call every method of chalkd but the node's
own renewal. See
[chalkd checks the role of every request](../../how-it-works/node/security.md#chalkd-checks-the-role-of-every-request).

A --ttl longer than the longest client lifetime the secrets file records raises that record, which
a cluster CA rotation's finish waits for; from a secrets file chalkctl can't write, as one from
standard input, such a --ttl is refused.

The certificate is valid for --ttl, by default 30 days for an admin, 90 days for an operator and
a year for a reader. Issue a new file from the secrets file when it expires; chalkctl warns in
the last third of its lifetime. An existing file is replaced only with --overwrite. The command
needs no cluster files. A --ttl longer than a year and than every client's issued before is
recorded in the secrets file, so node prune-revoked keeps the name's cutoff until the file
expires. A secrets file from standard input can't record it: chalkctl warns, and a later prune
may drop the cutoff before the file expires; name a writable secrets file for such a --ttl.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster }, `-c` | string | $CHALKOSCLUSTER when there are cluster files, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | $CHALKOSFILE, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--name`{ #flag-name } | string | required | The user's name, which the certificate carries. |
| `--out`{ #flag-out } | string | ~/.config/chalkos/config | File to write. |
| `--overwrite`{ #flag-overwrite } | boolean | `false` | Replace an existing file. |
| `--role`{ #flag-role } | string | required | The role the certificate grants: admin, operator or reader. |
| `--secrets`{ #flag-secrets } | string | the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--ttl`{ #flag-ttl } | duration | 720h for an admin, 2160h for an operator, 8760h for a reader | Validity of the certificate. |

## Examples

```sh
# A reader's client file for a dashboard.
chalkctl client new --name grafana --role reader --ttl 720h --out grafana.json --secrets lab.age

# The operator's own client file, at ~/.config/chalkos/config.
chalkctl client new --name alice --role operator --secrets lab.age
```

## See also

- [chalkctl client](chalkctl_client.md): Manage client files

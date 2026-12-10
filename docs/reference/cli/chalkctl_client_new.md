---
title: "chalkctl client new"
description: "Issue a client, which operates the cluster without the secrets file, into a context"
---

# chalkctl client new

```sh
chalkctl client new [flags]
```

Issues a client: a new key with a certificate from the cluster CA for --name and --role, and the
cluster CA that nodes' certificates chain to. It goes to one of:

  a context (default)  the context --context names, else the context in effect when its cluster
                       is the command's, else the context named after the cluster. The client
                       file goes to clients/<context>.json beside the config file of contexts,
                       mode 0600; a new context also gets the command's cluster files and
                       cluster, and becomes the current one when it is the first. A client the
                       context holds is replaced in one step, without --overwrite, and gives
                       --name and --role their defaults, so chalkctl client new --context lab
                       reissues it. A context of another cluster is refused.
  --out FILE           a client file to hand over, which chalkctl context set --client imports.
  --certs-dir DIR      client.cert, client.key (mode 0600) and ca.crt in DIR, created 0700, as
                       containers' certs.d and skopeo's --dest-cert-dir read them.

The three are exclusive; --overwrite replaces an existing --out file or --certs-dir key. A client
names its cluster, whose CA issued it: a command on another cluster refuses it, and a node of
another cluster fails the TLS handshake, which chalkctl reports as a node that does not accept the
client file.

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
the last third of its lifetime, naming the context and the command that reissues it. The command
needs no cluster files. A --ttl longer than a year and than every client's issued before is
recorded in the secrets file, so node prune-revoked keeps the name's cutoff until the file
expires. A secrets file from standard input can't record it: chalkctl warns, and a later prune
may drop the cutoff before the file expires; name a writable secrets file for such a --ttl.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--certs-dir`{ #flag-certs-dir } | string | — | Directory to write client.cert, client.key and ca.crt to instead of a context, as containers' certs.d and skopeo's --dest-cert-dir read them. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--name`{ #flag-name } | string | the name of the client the context holds | The user's name, which the certificate carries. |
| `--out`{ #flag-out } | string | — | Client file to write instead of a context, to hand over. |
| `--overwrite`{ #flag-overwrite } | boolean | `false` | Replace an existing --out file or --certs-dir key. |
| `--role`{ #flag-role } | string | the role of the client the context holds | The role the certificate grants: admin, operator or reader. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--ttl`{ #flag-ttl } | duration | 720h for an admin, 2160h for an operator, 8760h for a reader | Validity of the certificate. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# The operator's own client, in the context named after the cluster.
chalkctl client new --name alice --role operator --secrets lab.age

# Reissue the client of the context lab, with its name and role.
chalkctl client new --context lab

# A reader's client file for a dashboard.
chalkctl client new --name grafana --role reader --ttl 720h --out grafana.json --secrets lab.age

# A short-lived admin certificate for pushing to the cluster registry with skopeo.
chalkctl client new --name push --role admin --ttl 8h --certs-dir registry-certs
```

## See also

- [chalkctl client](chalkctl_client.md): Manage client files

---
title: "Client files"
description: "Issue a client file per person with chalkctl client new, choose its role, pick which client file chalkctl uses, and take access away"
---

# Client files

This page is for an operator who decides who may run chalkctl against the nodes. A client file
holds a certificate of one role, its key and the cluster CA. It lets a person run chalkctl without
the secrets file. At the end each person holds a client file of the role they need, and chalkctl
picks the right one for each command.

In short:

```sh
chalkctl client new --cluster site --name alice --role operator --out alice.json --secrets=site.age
chalkctl context set site --file ~/clusters/site --client alice.json
chalkctl status --context site
```

## Before you begin

You need the workstation that [Set up your workstation](workstation.md) describes, with the secrets
file `site.age` of the cluster `site` and the cluster files. Issuing a client file needs the
secrets file, which holds the cluster CA's key.

## Issue a client file per person

A client file holds a certificate of one role, its key and the cluster CA. It lets a person run
chalkctl without the secrets file. Issue one per person with `chalkctl client new`:

```sh
chalkctl client new --cluster site --name alice --role operator --ttl 2160h --out alice.json --secrets=site.age
```

`--role` is reader, operator or admin. Give each person the least role their work needs, as
[Choose a role](#choose-a-role) describes. The file is written with mode 0600.

Your own client goes into a context without `--out`, and `chalkctl client new --context site`
reissues it with the same name and role:

```console
$ chalkctl client new --cluster site --name alice --role operator --secrets=site.age
context site: client alice with the operator role, expires on 2027-03-10; site is the current context
```

For a tool that reads a certificate directory, such as skopeo's `--dest-cert-dir` or a
container runtime's `certs.d`, `--certs-dir` writes `client.cert`, `client.key` with mode 0600 and
`ca.crt` into a directory it creates with mode 0700:

```sh
chalkctl client new --cluster site --name push --role admin --ttl 8h --certs-dir registry-certs --secrets=site.age
```

The certificate is valid for 30 days with the admin role, 90 days with the operator role and a
year with the reader role, unless `--ttl` gives another validity. chalkctl warns during the last
third of a client file's lifetime. Hand the file over as you would a private key, because it
holds one.

## Choose a role

- reader reads node information, disks, status and logs.
- operator may also reboot and upgrade nodes.
- admin may call every method chalkd serves, but for the one nodes renew their own
  certificates with.

[Commands](../reference/access.md#commands) lists the role each command needs, and
[Pass the secrets file or a client file](workstation.md#pass-the-secrets-file-or-a-client-file)
when a command needs the secrets file instead.

## Choose which client file chalkctl uses

The commands that need the secrets file read it from `--secrets`, else from the file the command's
Cluster names. chalkctl never looks for a secrets file on its own. The commands that accept a client file take the first credential they
find, in the order
[Where chalkctl finds its credentials](../reference/access.md#where-chalkctl-finds-its-credentials)
lists. With none of them, the command stops and says so.

`--client` names a client file for one command. A context keeps one for every command on its
cluster: `chalkctl context set --client` copies the file into
`$XDG_CONFIG_HOME/chalkos/clients/` with mode 0600, and `chalkctl context use` makes the context the
current one:

```sh
chalkctl context set site --file ~/clusters/site --client ~/clusters/site/alice.json
chalkctl context use site
chalkctl status
```

[Contexts](contexts.md) covers switching between clusters, which context applies, and the prompt.

A client file names its cluster, and chalkctl refuses it for a command on another cluster. A node
of another cluster fails the TLS handshake, and chalkctl says the node does not accept this client
file and asks whether it is another cluster's.

chalkctl writes client files and secrets files readable by their owner alone. A file copied or
checked out with other permissions still works, and chalkctl warns once per command, as for a
client file of mode 0644:
`chalkctl: warning: alice.json holds a private key and is readable by others (mode 0644); chmod 600 it`.
The same goes for an age identity that `--identity` names and for a plaintext secrets file. A file
of another owner, or one in the Nix store, draws no warning, as you cannot change its mode.

The secrets file, the client files and the images relate as follows:

```mermaid
flowchart LR
    keys["Age identities or SOPS keys"] -->|decrypt| secrets["Secrets file"]
    gen["chalkctl gen secrets"] -->|writes| secrets
    gen -->|writes| pub["site.pub.json"]
    pub -->|"jq, bootstrapCA, when the cluster CA is the Bootstrap CA"| images["Images and installer"]
    secrets -->|chalkctl client new| client["Client file of one role"]
    secrets -->|admin certificate for one run| chalkctl["chalkctl"]
    client -->|certificate of its role| chalkctl
    chalkctl -->|mutual TLS| chalkd["chalkd on each node"]
```

The diagram shows the secrets file at the centre. The keys of its recipients decrypt it. It
issues client files, and chalkctl issues itself a one-hour admin certificate from it for each
command. When the cluster CA is the images' Bootstrap CA, the public half reaches the images, so
their chalkd in maintenance mode accepts certificates of the cluster CA.

## Take access away

A client file keeps working until its certificate expires, its name is revoked, or the nodes no
longer trust the cluster CA it chains to. To take access away:

- Revoke the file's name, the `--name` it was issued with, as
  [Revoke a client file](revocation.md#revoke-a-client-file) shows. Every node of the cluster then
  refuses the certificates of that name issued until now.
- Let the file expire. A short `--ttl` limits how long a file works.
- Rotate the cluster CA and finish it with `--finish-now`, as
  [Rotate the cluster CA](rotations.md#rotate-the-cluster-ca) describes. Every client file issued
  before the rotation's switch stops working at the finish. Files issued during the rotation keep
  working, so issue new ones then to everyone who keeps access.

## Check that it worked

Run a command the role allows with the new file:

```console
$ chalkctl status node1 --client=alice.json
node1: healthy
...
```

A command the role does not allow fails with a message that names the role it needs, such as
`/chalkos.node.v1.NodeService/Reboot needs the operator role`. chalkctl warns during the last third
of a client file's lifetime; issue a new one from the secrets file then.

## What next

- [Contexts](contexts.md) keeps a client file per cluster and switches between them.
- [Revocation](revocation.md) cuts off a client file by its name.
- [Roles and credentials](../reference/access.md) lists the role each command and method needs.
- [`chalkctl client new`](../reference/cli/chalkctl_client_new.md) lists every flag.

---
title: "Contexts"
description: "Keep the cluster files, cluster and client file of each cluster in a named context, switch between clusters with chalkctl context use, and show the context in your prompt"
---

# Contexts

This page is for anyone who runs chalkctl against more than one cluster, or who wants to stop passing
`--file`, `--cluster` and `--client` on every command. A context names the cluster files, the
cluster and the credentials that commands on that cluster use. chalkctl keeps contexts in one file on
your workstation. At the end of this page each of your clusters has a context, and one command
switches between them.

In short:

```sh
chalkctl client new -c edge --name alice --role operator   # writes the context edge
chalkctl client new -c lab --name alice --role operator    # writes the context lab
chalkctl context use lab
chalkctl status
```

## Before you begin

You need chalkctl and the cluster files, as [Set up your workstation](workstation.md) describes.
To issue a client into a context, you need the cluster's secrets file. If an admin handed you a
client file, you need only that file.

## What a context holds

A context has a name and up to four fields. chalkctl keeps contexts in
`$XDG_CONFIG_HOME/chalkos/config.yaml`, by default `~/.config/chalkos/config.yaml`:

```yaml title="~/.config/chalkos/config.yaml"
version: 1
current: lab
contexts:
  edge:
    file: /home/alice/homelab/chalkos.yaml
    cluster: edge
    client: clients/edge.json
  lab:
    file: /home/alice/homelab/chalkos.yaml
    cluster: lab
    client: clients/lab.json
  site:
    file: /home/alice/site
    cluster: site
    secrets: /home/alice/site/site.age
```

| Field | Holds |
| --- | --- |
| `file` | The cluster files, a file or a folder, as an absolute path. |
| `cluster` | The cluster of those files. |
| `client` | A client file. A relative path is relative to the config directory. |
| `secrets` | A secrets file or a provider URI, as `--secrets` takes it. `-` is refused, because a later command cannot read standard input in its place. |

`current` names the context that chalkctl uses when a command names none. A context name is
lowercase letters, digits, dots and dashes, and starts with a letter or a digit.

A context names no nodes or addresses, because the cluster files hold them. The file holds names
and paths, never a key. Client files that chalkctl writes for a context go to `clients/` beside it.

## Create a context

There are three ways to create a context: issue a client into it, import a client file someone
handed you, or point it at a secrets file.

`chalkctl client new` writes into a context by default. Without `--context`, the context is named
after the cluster. The first context you create becomes the current one:

```console
$ cd ~/homelab
$ chalkctl client new -c edge --name alice --role operator
context edge: client alice with the operator role, expires on 2027-03-10; edge is the current context
$ chalkctl client new -c lab --name alice --role operator
context lab: client alice with the operator role, expires on 2027-03-10
```

To reissue a context's client, name the context. The new client keeps the name and role of the old
one:

```console
$ chalkctl client new --context lab
context lab: client alice with the operator role, expires on 2027-03-10 (replaced one that expires on 2027-03-10)
```

If an admin handed you a client file, `chalkctl context set --client` copies it into the context
with mode 0600. It checks that the client file belongs to the context's cluster:

```console
$ chalkctl context set bob-lab --file ~/homelab --client ~/Downloads/bob.json
copied /home/alice/Downloads/bob.json to /home/alice/.config/chalkos/clients/bob-lab.json (mode 0600); you may delete the original
context bob-lab: cluster lab of /home/alice/homelab, client bob with the reader role, expires on 2027-12-10
$ chalkctl context set x --client ~/Downloads/bob.json --cluster edge
chalkctl: /home/alice/Downloads/bob.json is a client of cluster lab, not edge
```

A context can hold a secrets file instead of a client. The commands that need the secrets file,
such as `install` and `config apply`, then take it from the context:

```console
$ chalkctl context set edge-admin --file ~/homelab/chalkos.yaml --cluster edge --secrets ~/homelab/edge.age
context edge-admin: cluster edge of /home/alice/homelab/chalkos.yaml, with the secrets file /home/alice/homelab/edge.age
```

`context set` on an existing context changes only the fields its flags name, and an empty value,
such as `--secrets ""`, removes a field.

`chalklab create` registers a context for each cluster of a lab and makes it current, as
[Labs of several clusters](../build/labs-of-several-clusters.md) shows.

## Switch between clusters

`chalkctl context list` marks the context in effect with `*`:

```console
$ chalkctl context list
CURRENT  NAME  CLUSTER  FILE                              CLIENT
*        edge  edge     /home/alice/homelab/chalkos.yaml  alice, operator, expires 2027-03-10
         lab   lab      /home/alice/homelab/chalkos.yaml  alice, operator, expires 2027-03-10
         site  site     /home/alice/site/chalkos.yaml     alice, operator, expires 2027-03-10
```

`chalkctl context use` changes the current context. Without a name, it lists the contexts on a
terminal and asks for one:

```console
$ chalkctl context use lab
current context: lab (cluster lab of /home/alice/homelab/chalkos.yaml)
```

`chalkctl context show` prints the context in effect, or the one you name, with its client's
certificate. It never prints a key. `--ca` prints the cluster CA of the context's client, which a
registry's `ca` or a `readerCAs` list takes:

```console
$ chalkctl context show
name:     lab (in effect)
file:     /home/alice/homelab/chalkos.yaml
cluster:  lab
client:   /home/alice/.config/chalkos/clients/lab.json
          alice with the operator role, expires on 2027-03-10
          cluster CA: chalkos cluster CA lab 2026-12 (sha256:d8263a0e2bc8…)
$ chalkctl context show lab --ca > lab-ca.pem
```

`--context` names a context for one command, and `$CHALKOSCONTEXT` names one for a shell. Both win
over the current context. `context list` marks the context they name, and says on standard error
when the variable chose it:

```console
$ chalkctl status --context edge
...
$ export CHALKOSCONTEXT=edge
$ chalkctl context list
chalkctl: $CHALKOSCONTEXT selects the context edge
CURRENT  NAME  CLUSTER  FILE                              CLIENT
*        edge  edge     /home/alice/homelab/chalkos.yaml  alice, operator, expires 2027-03-10
...
```

A context name that does not exist stops the command:
`chalkctl: context nope does not exist; chalkctl context list shows the contexts`.

## Which context applies

chalkctl takes the context in effect from the first of these:

1. `--context NAME`;
2. `$CHALKOSCONTEXT`;
3. `chalkos.yaml` in the working directory, when it is not the current context's cluster files. A
   repository's own cluster files then win over the current context, and no context is in effect;
4. the current context.

In a directory with other cluster files, `context current` prints `./chalkos.yaml` and
`context list` marks no context:

```console
$ cd ~/site
$ chalkctl context current
./chalkos.yaml
$ chalkctl context list
chalkctl: ./chalkos.yaml in the working directory overrides the current context lab
...
```

A command fills each setting that its flags leave open from the context in effect:

| Setting | Flag | From the context | Default |
| --- | --- | --- | --- |
| cluster files | `-f`, `--file` | `file` | `chalkos.yaml` in the working directory |
| cluster | `-c`, `--cluster` | `cluster`, unless `-f` is given | the cluster files' only cluster |
| credentials of commands a client may run | `--client` or `--secrets` | `client`, else `secrets` | the secrets file of the command's Cluster |
| secrets file of commands that need it | `--secrets` | `secrets` | the secrets file of the command's Cluster |

`-f` drops the context's cluster too, so `-f other/` alone runs on the only cluster of `other/`.
`-c` alone keeps the context's cluster files and picks another cluster of them. A command on
another cluster than the context's takes the credentials of the one context that holds that
cluster's files and cluster. [Where chalkctl finds its
credentials](../reference/access.md#where-chalkctl-finds-its-credentials) gives the full order.

## Show the context in your prompt

`chalkctl context current` prints the name of the context in effect, or nothing when no context is
in effect. It reads one small file, so a prompt can call it on every line:

```sh title="~/.bashrc or ~/.zshrc"
chalkos_ps1() { local c; c=$(chalkctl context current 2>/dev/null) && [ -n "$c" ] && printf '[%s] ' "$c"; }
PS1='$(chalkos_ps1)'"$PS1"
```

With zsh, also run `setopt PROMPT_SUBST`. For starship:

```toml title="starship.toml"
[custom.chalkos]
command = "chalkctl context current"
when = "test -f ${XDG_CONFIG_HOME:-$HOME/.config}/chalkos/config.yaml"
format = "[$output]($style) "
```

## Delete a context

`chalkctl context delete` deletes contexts and the client files that chalkctl keeps for them in
`clients/`. It leaves a client file elsewhere, such as a lab's, where it is. Deleting the current
context leaves no context current:

```console
$ chalkctl context delete bob-lab edge-admin
deleted context bob-lab and /home/alice/.config/chalkos/clients/bob-lab.json
deleted context edge-admin
```

## File modes

chalkctl writes `config.yaml` with mode 0600 and creates its directory, and `clients/` in it, with
mode 0700:

```console
$ find ~/.config/chalkos -printf '%m %P\n'
700
600 config.yaml
700 clients
600 clients/edge.json
600 clients/lab.json
600 clients/site.json
```

The same directory holds the age key `age.key` that chalkctl tries first to decrypt a secrets
file, as [Manage secrets](secrets.md#generate-a-clusters-secrets-with-age) describes. chalkctl
reads it and never writes it.

`config.yaml` holds no key. chalkctl refuses unknown fields in it, so a key pasted in by hand
stops every command that reads the file. The file can point chalkctl at other cluster files,
though, so chalkctl warns when others may write it. The client files in `clients/` hold private keys. Like every key file that
chalkctl reads, a client file that others may read draws a warning, as
[Client files](client-files.md#choose-which-client-file-chalkctl-uses) describes.

## What next

- [Client files](client-files.md) issues a client per person and chooses its role.
- [Cluster files](cluster-files.md) keeps several clusters in one repository.
- [`chalkctl context`](../reference/cli/chalkctl_context.md) lists every command and flag.

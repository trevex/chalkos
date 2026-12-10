---
title: "chalkctl context set"
description: "Create a context, or change the fields its flags name"
---

# chalkctl context set

```sh
chalkctl context set NAME [flags]
```

Creates the context of the name, or changes the fields its flags name; an empty value removes a
field. The first context created becomes the current one.

--client reads the client file, refuses one of another cluster than the context's, and copies it to
clients/&lt;name>.json beside the config file with mode 0600, whatever the original's mode; the
original may be deleted then. Without a cluster, the context takes the client file's. An expired
client file is taken with a warning, so a context can be prepared before a new one arrives.
--secrets takes what --secrets of every command takes but -, as a later command can't read
standard input in its place; a path is made absolute. Cluster files that read must declare the
cluster.

The command needs no secrets file or client file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--client`{ #flag-client } | string | — | Client file to copy into the context, which keeps it as clients/NAME.json with mode 0600; an empty value removes it. |
| `--cluster`{ #flag-cluster }, `-c` | string | — | Cluster of the context's cluster files (default the client file's, with --client); an empty value removes it. |
| `--file`{ #flag-file }, `-f` | string | — | Cluster files of the context, a file or a folder, made absolute; an empty value removes them. |
| `--secrets`{ #flag-secrets } | string | — | Secrets file or provider URI of the context, as --secrets takes it, but not -; an empty value removes it. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl context set site --file ~/site --cluster site --secrets ~/site/site.age
chalkctl context set bob-lab --file ~/homelab --client ~/Downloads/bob.json

# Remove the client file of a context.
chalkctl context set lab --client ""
```

## See also

- [chalkctl context](chalkctl_context.md): Select the cluster files, cluster and credentials commands use

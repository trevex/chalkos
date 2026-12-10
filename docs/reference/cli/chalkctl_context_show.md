---
title: "chalkctl context show"
description: "Show a context and its client's certificate"
---

# chalkctl context show

```sh
chalkctl context show [NAME] [flags]
```

Shows a context, by default the one in effect: its cluster files, cluster, client file with the
user, role, expiry and cluster CAs of its certificate, and secrets file; for a context with
neither credential, the secrets file its Cluster names. It never prints a key. -o json prints the
fields of chalkctl context list -o json, and secretsFrom, the Cluster that names the secrets file.
--ca prints the cluster CAs of the client file, PEM, as a Registry's ca and a cluster's readerCAs
take them; after a cluster CA rotation, print them again from a reissued client.

The command needs no secrets file or client file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--ca`{ #flag-ca } | boolean | `false` | Print the cluster CAs of the context's client file, PEM, as a Registry's ca and readerCAs take them. |
| `--output`{ #flag-output }, `-o` | format | `text` | Format to print: text, or json for programs. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl context show
chalkctl context show lab -o json

# The cluster CAs of the context edge, for another cluster's readerCAs.
chalkctl context show edge --ca > edge-ca.pem
```

## See also

- [chalkctl context](chalkctl_context.md): Select the cluster files, cluster and credentials commands use

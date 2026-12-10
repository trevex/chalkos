---
title: "chalkctl context list"
description: "List the contexts and mark the one in effect"
---

# chalkctl context list

```sh
chalkctl context list [flags]
```

Lists the contexts with their cluster, cluster files and credentials, and marks the context in
effect with *. A line on standard error says when $CHALKOSCONTEXT chose it, or when chalkos.yaml in
the current directory overrides the current context. -o json prints a list of objects with the
fields name, inEffect, file, cluster, client, clientPath, secrets, user, role, expires, clientCA
and problem.

The command needs no secrets file or client file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--output`{ #flag-output }, `-o` | format | `text` | Format to print: text, or json for programs. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl context list
```

## See also

- [chalkctl context](chalkctl_context.md): Select the cluster files, cluster and credentials commands use

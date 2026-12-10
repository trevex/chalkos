---
title: "chalkctl context use"
description: "Make a context the current one"
---

# chalkctl context use

```sh
chalkctl context use [NAME]
```

Makes the context of the name the current one. Without a name, it lists the contexts and asks for
a number or a name on the terminal; without a terminal it fails. $CHALKOSCONTEXT, when set,
overrides the current context in that shell, and chalkos.yaml in the current directory does when
it is other cluster files than the context's: use warns of both.

The command needs no secrets file or client file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl context use lab

# Pick one on the terminal.
chalkctl context use
```

## See also

- [chalkctl context](chalkctl_context.md): Select the cluster files, cluster and credentials commands use

---
title: "chalkctl context delete"
description: "Delete contexts and the client files chalkctl keeps for them"
---

# chalkctl context delete

```sh
chalkctl context delete NAME...
```

Deletes the contexts of the names and the client files chalkctl keeps for them in clients/. A client
file elsewhere, as one a lab keeps in its state directory, stays. Deleting the current context
leaves no context current.

The command needs no secrets file or client file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl context delete bob-lab
```

## See also

- [chalkctl context](chalkctl_context.md): Select the cluster files, cluster and credentials commands use

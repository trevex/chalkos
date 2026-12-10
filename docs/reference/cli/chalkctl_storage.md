---
title: "chalkctl storage"
description: "Manage a node's volumes"
---

# chalkctl storage

Manages the volumes of an installed node.

Its command needs an admin client file or the secrets file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl storage reset w1 data
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl storage reset](chalkctl_storage_reset.md): Wipe and recreate one volume

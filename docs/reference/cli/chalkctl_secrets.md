---
title: "chalkctl secrets"
description: "Keep the secrets file in step with what the images declare"
---

# chalkctl secrets

Keeps the secrets file in step with the cluster files and with the materials their images
declare in their secrets.json.

Its commands need the secrets file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl secrets sync
chalkctl secrets prune --cluster lab
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl secrets prune](chalkctl_secrets_prune.md): Remove the materials no image of their cluster declares any more
- [chalkctl secrets sync](chalkctl_secrets_sync.md): Add the materials the cluster's images declare to its secrets file

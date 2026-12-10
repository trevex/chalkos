---
title: "chalkctl gen"
description: "Generate files of a cluster"
---

# chalkctl gen

Generates the files a cluster starts from.

Its command needs no secrets file or client file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl gen secrets --cluster lab --plaintext
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl gen secrets](chalkctl_gen_secrets.md): Generate a cluster's secrets file

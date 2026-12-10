---
title: "chalkctl client"
description: "Manage client files"
---

# chalkctl client

Manages client files, which let a person operate the cluster without the secrets file.

Its command needs the secrets file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl client new --name alice --role operator --secrets lab.age --out alice.json
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl client new](chalkctl_client_new.md): Write a client file, which operates the cluster without the secrets file

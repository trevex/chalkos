---
title: "chalkctl cluster"
description: "Move a cluster between chalkctl and the chalkos controller"
---

# chalkctl cluster

Moves the management of one cluster between chalkctl and the chalkos controller without touching
a node. import hands the cluster to a controller in a Kubernetes namespace; export brings it back
as cluster files.

cluster import needs the secrets file; cluster export needs no secrets file or client file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl cluster import -c edge --to kubernetes://admin@lab/chalkos
chalkctl cluster export -c edge --from kubernetes://admin@lab/chalkos --out edge-files --recipient age1...
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl cluster export](chalkctl_cluster_export.md): Bring a cluster back from the chalkos controller as cluster files
- [chalkctl cluster import](chalkctl_cluster_import.md): Hand a cluster to the chalkos controller

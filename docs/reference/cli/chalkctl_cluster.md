---
title: "chalkctl cluster"
description: "Move a cluster between chalkctl and the chalkos controller"
---

# chalkctl cluster

Moves the management of one cluster between chalkctl and the chalkos controller without touching
a node. import hands the cluster to a controller in a Kubernetes namespace.

Its command needs the secrets file.

## Examples

```sh
chalkctl cluster import -c edge --to kubernetes://admin@lab/chalkos
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl cluster import](chalkctl_cluster_import.md): Hand a cluster to the chalkos controller

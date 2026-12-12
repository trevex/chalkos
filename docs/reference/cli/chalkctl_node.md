---
title: "chalkctl node"
description: "Manage one node: access, image, reboot and diagnostics"
---

# chalkctl node

Manages one node: renews its node certificate, makes the image staged on it boot next, reboots it
held by its flavor, lists and runs the diagnostics its image declares, and writes the installed
state of a node of the container platform. Flavors add commands of their own.

node prune-revoked, node remove, node renew, node revoke, node state and node unrevoke need the
secrets file; node activate and node reboot need an operator client file or the secrets file; node
certificate, node diag and node hook need a reader client file or the secrets file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl node renew w1
chalkctl node activate w1
chalkctl node reboot w1
chalkctl node diag w1 route-get address=2001:db8::1
chalkctl node state n1 --out state/n1
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl node activate](chalkctl_node_activate.md): Make the image staged on a node boot next
- [chalkctl node certificate](chalkctl_node_certificate.md): Show the node certificate a node presents
- [chalkctl node diag](chalkctl_node_diag.md): List or run a node's diagnostics
- [chalkctl node hook](chalkctl_node_hook.md): Run one hook of a node's flavor
- [chalkctl node prune-revoked](chalkctl_node_prune-revoked.md): Drop the cutoffs whose certificates have all expired
- [chalkctl node reboot](chalkctl_node_reboot.md): Reboot a node, held by its flavor, and wait until it is healthy again
- [chalkctl node remove](chalkctl_node_remove.md): Remove a node from its cluster: run its flavor's remove phase, then retire its name
- [chalkctl node renew](chalkctl_node_renew.md): Issue a node, or the due nodes of a cluster, a new node certificate, also once its own expired
- [chalkctl node revoke](chalkctl_node_revoke.md): Revoke a name's certificates issued until now, or retire the name, on every node of the cluster
- [chalkctl node state](chalkctl_node_state.md): Write a container node's installed state into a directory
- [chalkctl node unrevoke](chalkctl_node_unrevoke.md): Drop a name's cutoff on every node of the cluster

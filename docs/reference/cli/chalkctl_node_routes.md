---
title: "chalkctl node routes"
description: "Show a router's routes"
---

# chalkctl node routes

```sh
chalkctl node routes <node> [<prefix>] [flags]
```

Shows the routes of a node of a router image: the routes in its kernel, of the main table unless
--vrf names a VRF, whose table it shows, or --table names another table or all, and the paths
the BGP instance of that VRF selected, the best of a prefix marked *. A path the instance
imports from another VRF names that VRF as its peer. With a prefix, it shows the routes to that
range and to ranges within it; with --protocol, the kernel's routes of that protocol alone, and
BGP's paths only for bgp. --vrf and --table exclude each other, and --vrf fails on a node whose
image does not know VRFs. A router whose image carries no BGP shows the kernel's routes alone. It
shows at most 10,000 kernel routes and 10,000 paths and says so on standard error when it leaves
some out, as for a full Internet table without a prefix. A node of another image answers that
the router flavor is not in its image.

The command needs a reader client file or the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the fleet documents | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster } | string | the cluster of the nodes named, else every cluster, or the only one | Cluster of the fleet documents to operate. |
| `--config`{ #flag-config } | string | $CHALKOSCONFIG, else ~/.config/chalkos/config, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--inventory`{ #flag-inventory } | string | $CHALKOSINVENTORY, else chalkos.yaml in the current directory, when it exists | Fleet documents, a file or a directory of *.yaml files, naming the clusters, their nodes, the nodes' addresses and config files. |
| `--protocol`{ #flag-protocol } | string | — | Only the kernel's routes of this protocol, such as kernel, static, ra, dhcp or bgp. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--table`{ #flag-table } | string | main | The kernel's routing table: main, local, default, all or a number. |
| `--vrf`{ #flag-vrf } | string | — | A VRF, by the name of its VRF document, or default: its table and its BGP instance's paths. |

## Examples

```sh
# Every route of r1's main table and BGP's paths.
chalkctl node routes r1

# Every IPv6 route, in the kernel and in BGP.
chalkctl node routes r1 ::/0

# The routes of the VRF tenant: its table and its BGP instance's paths.
chalkctl node routes r1 --vrf tenant

# The routes zebra installed from BGP in every table, and BGP's paths.
chalkctl node routes r1 --protocol bgp --table all
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

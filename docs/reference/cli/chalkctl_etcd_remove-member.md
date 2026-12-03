---
title: "chalkctl etcd remove-member"
description: "Remove a node's etcd member, such as a stale one"
---

# chalkctl etcd remove-member

```sh
chalkctl etcd remove-member <node|id> [flags]
```

Removes another node's etcd member, named by its node or its member ID: for example the member
of a node that is gone. The removal is refused when the voters left would have fewer healthy
members than their quorum, unless --ignore-quorum is given, and etcd then accepts no writes until
enough members are healthy again. A control plane other than the removed one does the removal:
--via, or the first one that answers.

The command needs an admin client file or the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the fleet documents | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster } | string | the cluster of the nodes named, else every cluster, or the only one | Cluster of the fleet documents to operate. |
| `--config`{ #flag-config } | string | $CHALKOSCONFIG, else ~/.config/chalkos/config, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-quorum`{ #flag-ignore-quorum } | boolean | `false` | Remove the member even when the voters left would have no healthy quorum. |
| `--inventory`{ #flag-inventory } | string | $CHALKOSINVENTORY, else chalkos.yaml in the current directory, when it exists | Fleet documents, a file or a directory of *.yaml files, naming the clusters, their nodes, the nodes' addresses and config files. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--via`{ #flag-via } | string | the first other one that answers | Control plane that removes the member, which a bare --address reaches. |

## Examples

```sh
# Remove the member of cp3, whose machine failed.
chalkctl etcd remove-member cp3

# Remove a member by its ID.
chalkctl etcd remove-member 8e9e05c52164694d --via cp1
```

## See also

- [chalkctl etcd](chalkctl_etcd.md): Manage the cluster's etcd members

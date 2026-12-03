---
title: "chalkctl node prune-revoked"
description: "Drop the revoked nodes that nothing lets back in"
---

# chalkctl node prune-revoked

```sh
chalkctl node prune-revoked [flags]
```

Drops from the revoked nodes those that nothing lets back in: the nodes whose certificates have
all expired, and those revoked before both the OS CA and the Kubernetes CA that the control plane
trusts were made, as no CA it trusts vouches for their old certificates. Control planes drop no
revoked node by themselves: run this command to drop the expired ones, as when chalkctl status or
chalkctl node revoke warns that the list fills up. chalkctl rotate os-ca --finish and chalkctl
rotate kubernetes-ca --finish prune the same way once every node applied the finish; run this
command when that prune failed.

With the secrets file, the command refuses while the file records a rotation of the OS CA or the
Kubernetes CAs: a node that has not applied its finish may still trust the old CA. A client file
records no rotation, so make sure none runs. A command run with --ignore-revoked that handed a
revoked node certificates refreshes its revocation, so pruning keeps it; when that refresh failed,
the secrets file records the revocation as not refreshed. The command refreshes the recorded ones
first, and refuses while one is left; chalkctl node revoke --refresh and chalkctl node unrevoke
drop a node from the record. A client file holds no record, so refresh such nodes first.

A control plane prunes the revoked nodes: --via, or the first one that answers.

The command needs an admin client file or the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the fleet documents | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster } | string | the cluster of the nodes named, else every cluster, or the only one | Cluster of the fleet documents to operate. |
| `--config`{ #flag-config } | string | $CHALKOSCONFIG, else ~/.config/chalkos/config, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--inventory`{ #flag-inventory } | string | $CHALKOSINVENTORY, else chalkos.yaml in the current directory, when it exists | Fleet documents, a file or a directory of *.yaml files, naming the clusters, their nodes, the nodes' addresses and config files. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--via`{ #flag-via } | string | the first one that answers | Control plane that prunes the revoked nodes. |

## Examples

```sh
# Drop the expired revocations once chalkctl status warns that the list fills up, or prune after
# chalkctl rotate os-ca --finish warned that its prune failed.
chalkctl node prune-revoked
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

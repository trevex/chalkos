---
title: "chalkctl node unrevoke"
description: "Let a revoked node's name join the cluster again"
---

# chalkctl node unrevoke

```sh
chalkctl node unrevoke <node> [flags]
```

Removes a node from the revoked nodes, so a node of that name may join the cluster again. The old
node's certificates would work again too, so the control plane refuses while the OS CA or the
Kubernetes CA predates the revocation, and names the rotations missing. To reuse the name, run
chalkctl rotate os-ca and chalkctl rotate kubernetes-ca, each to its finish, first; a node
installed afresh under the name then joins as usual. See
[Revoking a node cuts off its writes and renewals](../../how-it-works/kubernetes/certificates.md#revoking-a-node-cuts-off-its-writes-and-renewals).

--allow-old-ca unrevokes the node anyway, and its old certificates work again until they expire. The
old node does not come back by itself: its kubelet registers its Node once as it starts, so reboot
it with chalkctl node reboot --no-drain, as its Node is gone and holds nothing to drain, or restart
its kubelet.

With the secrets file, the command also drops the node from the revocations the file records as
not refreshed, which would revoke it again, and does so for a node the list dropped already. The
secrets file from standard input cannot be written back and a client file holds no record, so
with either the command warns that the record may still hold the node.

A control plane unrevokes the node: --via, or the first one that answers.

The command needs an admin client file or the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the fleet documents | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--allow-old-ca`{ #flag-allow-old-ca } | boolean | `false` | Unrevoke the node although the OS CA or the Kubernetes CA predates its revocation, so its old certificates work again. |
| `--cluster`{ #flag-cluster } | string | the cluster of the nodes named, else every cluster, or the only one | Cluster of the fleet documents to operate. |
| `--config`{ #flag-config } | string | $CHALKOSCONFIG, else ~/.config/chalkos/config, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--inventory`{ #flag-inventory } | string | $CHALKOSINVENTORY, else chalkos.yaml in the current directory, when it exists | Fleet documents, a file or a directory of *.yaml files, naming the clusters, their nodes, the nodes' addresses and config files. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--via`{ #flag-via } | string | the first one that answers | Control plane that unrevokes the node. |

## Examples

```sh
# Reuse the name w1 once the rotations of os-ca and kubernetes-ca have finished.
chalkctl node unrevoke w1

# Let the old w1 back in, certificates and all.
chalkctl node unrevoke w1 --allow-old-ca
chalkctl node reboot w1 --no-drain
```

## See also

- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics

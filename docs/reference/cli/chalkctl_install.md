---
title: "chalkctl install"
description: "Install a node that waits in maintenance mode"
---

# chalkctl install

```sh
chalkctl install <node> [flags]
```

Installs a node that waits in maintenance mode: a machine that booted the installer, or a
node's image booted for the first time. The node serves a self-signed certificate in maintenance
mode, so chalkctl verifies it by the SHA-256 fingerprint the node prints on its console
(--fingerprint), or accepts any certificate with --insecure and prints the fingerprint it saw,
which can be checked against the console afterwards.

chalkctl sends the node its config, checked against the schemas of the image it installs, a node
certificate with the node's name in the fleet documents, the OS CA, the secret of its volumes' second
keyslot and the payloads of its flavor, such as a Kubernetes node's share. A node that runs its
image already installs in place. A node that runs the installer also gets the image --image names,
or the node's image in the fleet documents, and writes it to the disk its SystemDisk names: a disk on
which blkid finds no signature, one holding an unfinished install of the node, or any disk with
--wipe-disk. Once the image's store is on the disk, the image's own checker checks the config with
its rules, validators and renderers; a config it refuses leaves a disk that boots nothing, and the
next install of the image continues there. The node then reboots into the image. See
[An install turns a machine in maintenance mode into a node](../../how-it-works/node/overview.md#an-install-turns-a-machine-in-maintenance-mode-into-a-node).

A name revoked with chalkctl node revoke is refused, as is any node while a flavor cannot say which
names are revoked, as when a bootstrapped Kubernetes cluster's control planes do not answer;
--ignore-revoked installs without asking, then refreshes the revocation of a revoked name as node
renew does, reading the list as the check does. A control plane installed while no other one was
bootstrapped may hold the list itself, so the secrets file records its revocation as not
refreshed until a later command reads the list from it. chalkctl warns of each image reference in the config
that names a tag but no digest.

The command needs the secrets file. It asks for the node's name on the terminal before the installer
replaces what the target disk holds with --wipe-disk; without a terminal it refuses unless --yes is
given.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the fleet documents | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--cluster`{ #flag-cluster } | string | the cluster of the nodes named, else every cluster, or the only one | Cluster of the fleet documents to operate. |
| `--fingerprint`{ #flag-fingerprint } | string | — | SHA-256 fingerprint the node prints on its console in maintenance mode. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Install the node without asking whether its name is revoked. |
| `--image`{ #flag-image } | string | the node's image in the inventory: from its directory, or from a registry, which the installer pulls | Image to install when the node runs the installer: a raw image with repart-output.json and repart.d next to it, or an image directory, which chalkctl sends. |
| `--insecure`{ #flag-insecure } | boolean | `false` | Accept any certificate and print the node's fingerprint. |
| `--inventory`{ #flag-inventory } | string | $CHALKOSINVENTORY, else chalkos.yaml in the current directory, when it exists | Fleet documents, a file or a directory of *.yaml files, naming the clusters, their nodes, the nodes' addresses and config files. |
| `--password-file`{ #flag-password-file } | string | — | File holding the password of a node whose fallback is a password. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the Fleet's spec.secrets.file.path | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--wipe-disk`{ #flag-wipe-disk } | boolean | `false` | Let the installer replace whatever the target disk holds, including an installed node; without it, the installer continues an earlier install of the node or takes a disk on which blkid finds no signature, which counts as empty even when it holds data. |
| `--yes`{ #flag-yes } | boolean | `false` | Go ahead without asking; without a terminal the command refuses unless it is given. |

## Examples

```sh
# Install cp1, comparing the certificate with the fingerprint on its console.
chalkctl install cp1 --secrets secrets.age \
  --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08

# Install w1 at an address of the network it booted into, with an image chalkbuild signed.
chalkctl install w1 --secrets secrets.age --address 192.168.1.50 --insecure \
  --image ./worker-image
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

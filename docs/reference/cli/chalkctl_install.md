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

A node whose image carries a Bootstrap CA accepts in maintenance mode only clients that CA issued.
chalkctl offers the bootstrap clients of the Cluster's spec.bootstrapClients and of
--bootstrap-client, files that chalkbuild bootstrap-ca client writes, and last its admin
certificate; the node gets the first one its Bootstrap CA issued, and chalkctl says which.

chalkctl sends the node its config, checked against the schemas of the image it installs, a node
certificate with the node's name in the cluster files, the cluster CA and the secret of its volumes'
second keyslot. It sends no materials: the node gets them with the first config apply of its
cluster, which brings a cluster whose flavor declares a bootstrap up wave by wave. A node that runs its
image already installs in place. A node that runs the installer also gets the image --image names,
or the node's image in the cluster files, and writes it to the disk its SystemDisk names: a disk on
which blkid finds no signature, one holding an unfinished install of the node, or any disk with
--wipe-disk. Once the image's store is on the disk, the image's own checker checks the config with
its rules, validators and renderers; a config it refuses leaves a disk that boots nothing, and the
next install of the image continues there. The node then reboots into the image. See
[An install turns a machine in maintenance mode into a node](../../how-it-works/node/overview.md#an-install-turns-a-machine-in-maintenance-mode-into-a-node).

A retired name is refused: it is never issued again. A name with a cutoff, which chalkctl node
revoke sets, installs: the new certificate is issued after the cutoff, so the reinstalled node is
let in. --ignore-revoked keeps it revoked instead: the cutoff moves past the new certificate, and
the other nodes get the moved cutoff. chalkctl warns of each image reference in the config that
names a tag but no digest.

The command needs the secrets file. It asks for the node's name on the terminal before the installer
replaces what the target disk holds with --wipe-disk; without a terminal it refuses unless --yes is
given.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--bootstrap-client`{ #flag-bootstrap-client } | list of string | — | PEM file of a bootstrap client, a client certificate of a Bootstrap CA and its key as chalkbuild bootstrap-ca client writes it, to present to a node in maintenance mode whose image carries that CA, besides those of the Cluster's spec.bootstrapClients; may be repeated. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--fingerprint`{ #flag-fingerprint } | string | — | SHA-256 fingerprint the node prints on its console in maintenance mode. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--ignore-revoked`{ #flag-ignore-revoked } | boolean | `false` | Keep a revoked name revoked: its cutoff moves past the certificate the install issues, where an install otherwise lets the reinstalled node in. |
| `--image`{ #flag-image } | string | the image the node's pool names: from its directory, or from a registry, which the installer pulls | Image to install when the node runs the installer: a raw image with repart-output.json and repart.d next to it, or an image directory, which chalkctl sends. |
| `--insecure`{ #flag-insecure } | boolean | `false` | Accept any certificate and print the node's fingerprint. |
| `--password-file`{ #flag-password-file } | string | — | File holding the password of a node whose fallback is a password. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |
| `--wipe-disk`{ #flag-wipe-disk } | boolean | `false` | Let the installer replace whatever the target disk holds, including an installed node; without it, the installer continues an earlier install of the node or takes a disk on which blkid finds no signature, which counts as empty even when it holds data. |
| `--yes`{ #flag-yes } | boolean | `false` | Go ahead without asking; without a terminal the command refuses unless it is given. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Install cp1, comparing the certificate with the fingerprint on its console.
chalkctl install cp1 --secrets lab.age \
  --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08

# Install w1 at an address of the network it booted into, with an image chalkbuild signed.
chalkctl install w1 --secrets lab.age --address 192.168.1.50 --insecure \
  --image ./worker-image

# Install w2, whose image carries a Bootstrap CA the Cluster names no client of.
chalkctl install w2 --secrets lab.age --insecure --bootstrap-client prod-installer.pem
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

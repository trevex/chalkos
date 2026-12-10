---
title: "chalkctl secureboot enroll"
description: "Enrol Secure Boot keys in the firmware of a node in maintenance mode whose firmware is in Setup Mode"
---

# chalkctl secureboot enroll

```sh
chalkctl secureboot enroll [flags]
```

Enrols the Secure Boot keys of --keys in the firmware of a node in maintenance mode, which must be
in Setup Mode, as firmware is once its platform key is cleared in its setup. chalkctl signs the
updates of db, KEK and PK, which ends Setup Mode, and the node writes them, then reboots; chalkctl
waits until it answers with Secure Boot on. The node refuses keys that would not start the boot
loader and UKI it booted, so sign the installer or image with the db key first (chalkbuild sign)
and boot it. See [Enrol the keys in Setup Mode](../../operate/secure-boot.md#enrol-the-keys-in-setup-mode).

Option ROMs, the firmware of graphics, network and disk controller cards, need db to allow them:
--microsoft adds Microsoft's CAs, --option-roms the digests of the option ROMs the node loaded, and
--db-hash a digest of your own. The node refuses keys under which db would not allow every option
ROM it loaded; --skip-checks enrols them all the same. See
[Allow the cards' option ROMs](../../operate/secure-boot.md#allow-the-cards-option-roms).

The command needs an admin client file or the secrets file.

## Details

db and KEK are appended to what the firmware holds. chalkctl reads PK.key, PK.crt, KEK.key,
KEK.crt, db.crt and owner.txt from --keys; db.key, which signs images, may stay on the machine
that signs them. With --microsoft, db also gets Microsoft's UEFI CAs of 2011 and 2023 and its option
ROM CA of 2023, and KEK Microsoft's KEK CAs of 2011 and 2023; firmware needs them to start the
option ROMs of many graphics and network cards and boot loaders Microsoft signed.

The machine's firmware loads option ROMs at every boot. Under Secure Boot, db must allow each of
them, by a CA that signed it or by its digest. --option-roms asks the node for the SHA-256 digests
of the option ROMs its firmware loaded, as the TPM event log lists them, prints them and adds them
to db. --db-hash adds a digest of your own, such as that of an option ROM the machine did not load
this boot.

The node refuses the keys unless the boot loader and UKI it booted verify against db with the new
keys. It also refuses keys under which db would not allow every option ROM its TPM event log lists,
by its digest or by holding Microsoft's UEFI CA of 2011 or its option ROM CA of 2023, and option
ROMs dbx revokes. When the node cannot read its option ROMs, without a TPM for one, chalkctl says
so. --skip-checks skips both checks. A node that runs its image from its own disk deletes STATE,
which holds nothing before the install and which the TPM no longer unseals once the keys change,
and creates it again when it boots. The node writes PK last: when a write fails before it, the
firmware stays in Setup Mode and enroll can run again.

After the reboot the node makes a new certificate in maintenance mode, which chalkctl accepts
without verifying and prints the fingerprint of; compare it with the node's console before the
install. Like chalkctl disks, the command reaches the node by --address, with --fingerprint or
--insecure, and with a bootstrap client or its credentials when its image carries a Bootstrap CA.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | string | required | Address of the node's chalkd, host or host:port. |
| `--bootstrap-client`{ #flag-bootstrap-client } | list of string | — | PEM file of a bootstrap client, a client certificate of a Bootstrap CA and its key as chalkbuild bootstrap-ca client writes it, to present to a node in maintenance mode whose image carries that CA, besides those of the Cluster's spec.bootstrapClients; may be repeated. |
| `--client`{ #flag-client } | string | — | Client file of an admin to authenticate with instead of the secrets file. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--db-hash`{ #flag-db-hash } | list of string | — | Also enrol in db this SHA-256 Authenticode digest of an image, 64 hex digits, optionally after sha256: (repeatable). |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--fingerprint`{ #flag-fingerprint } | string | — | SHA-256 fingerprint the node prints on its console in maintenance mode. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--insecure`{ #flag-insecure } | boolean | `false` | Accept any certificate and print the node's fingerprint. |
| `--keys`{ #flag-keys } | string | required | Directory of the keys, as chalkctl secureboot new writes it. |
| `--microsoft`{ #flag-microsoft } | boolean | `false` | Also enrol Microsoft's KEK CAs and its UEFI and option ROM CAs, which sign the firmware of graphics and network cards and other boot loaders. |
| `--option-roms`{ #flag-option-roms } | boolean | `false` | Also enrol in db the SHA-256 digests of the option ROMs the node's firmware loaded, as its TPM event log lists them. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--skip-checks`{ #flag-skip-checks } | boolean | `false` | Enrol the keys even if Secure Boot would refuse the boot loader or UKI the node booted, or an option ROM it loaded, under them. |
| `--timeout`{ #flag-timeout } | duration | `10m0s` | How long to wait for the node to boot again with Secure Boot on. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Enrol the keys in a machine that booted the signed installer, then install it.
chalkctl secureboot enroll --keys keys --address 192.168.1.50 --insecure --secrets lab.age
chalkctl install w1 --secrets lab.age --address 192.168.1.50 --fingerprint <fingerprint>

# Enrol Microsoft's CAs too, for a graphics card's option ROM.
chalkctl secureboot enroll --keys keys --microsoft --address 192.168.1.50 \
  --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08

# Enrol the digests of the option ROMs the machine loaded instead of Microsoft's CAs.
chalkctl secureboot enroll --keys keys --option-roms --address 192.168.1.50 \
  --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
```

## See also

- [chalkctl secureboot](chalkctl_secureboot.md): Create Secure Boot keys and enrol them in a node's firmware

---
title: "chalkbuild bootstrap-ca new"
description: "Create a Bootstrap CA: its certificate, for mkImages, and its key, encrypted with age"
---

# chalkbuild bootstrap-ca new

```sh
chalkbuild bootstrap-ca new [flags]
```

Creates a Bootstrap CA, a self-signed ECDSA P-256 CA valid for ten years that issues client
certificates alone. It writes two files to --out: bootstrap-ca.pem, the certificate alone, which
mkImages's bootstrapCA names, and bootstrap-ca.key.age, the key, encrypted to the --recipient
keys with age. It prints the certificate's SHA-256 fingerprint; chalkd prints its first eight
digits in maintenance mode. Neither file may exist: a CA is created once, and images carry its
certificate. To replace it, create a new one in another directory and build images with both
certificates in bootstrapCA until no machine waits on an old image.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--name`{ #flag-name } | string | — | The CA's subject common name, which chalkd prints in maintenance mode, such as "acme bootstrap 2027" (required). |
| `--out`{ #flag-out } | string | `.` | Directory to write bootstrap-ca.pem and bootstrap-ca.key.age to. |
| `--recipient`{ #flag-recipient } | list of string | — | Age recipient to encrypt the CA's key to: an age public key, an SSH public key, or an age plugin recipient; may be repeated (required). |

## Examples

```sh
chalkbuild bootstrap-ca new --name "acme bootstrap 2027" --out bootstrap --recipient age1qyqs...

# Encrypt the key to two people, one with an SSH key.
chalkbuild bootstrap-ca new --name "acme bootstrap 2027" --out bootstrap \
  --recipient age1qyqs... --recipient "$(cat ~/.ssh/id_ed25519.pub)"
```

## See also

- [chalkbuild bootstrap-ca](chalkbuild_bootstrap-ca.md): Create a Bootstrap CA and issue its installer client certificates

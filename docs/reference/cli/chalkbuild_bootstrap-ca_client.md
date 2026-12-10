---
title: "chalkbuild bootstrap-ca client"
description: "Issue an installer's client certificate of a Bootstrap CA"
---

# chalkbuild bootstrap-ca client

```sh
chalkbuild bootstrap-ca client [flags]
```

Issues a client certificate of a Bootstrap CA for the installer of a cluster or team, and writes
it with its key to --out, a new file readable by its owner alone. chalkctl presents it to a node
in maintenance mode whose image carries the CA, when the Cluster's spec.bootstrapClients or
--bootstrap-client names the file; the chalkos controller reads it from a kubernetes.io/tls
Secret instead. The certificate is valid for a year unless --ttl says otherwise, and never beyond
the CA. A node in maintenance mode has no list of revoked certificates, so a client that leaks
installs machines until it expires; replace the CA then. --ca-key is decrypted with the --identity
files, or with chalkctl's default identities.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--ca`{ #flag-ca } | string | `bootstrap-ca.pem` | The Bootstrap CA's certificate. |
| `--ca-key`{ #flag-ca-key } | string | `bootstrap-ca.key.age` | The Bootstrap CA's key, age-encrypted as bootstrap-ca new writes it, or a PEM key. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519 and ~/.ssh/id_rsa, those that exist | Age identity file that decrypts --ca-key: age keys, one per line, or an SSH private key; may be repeated. |
| `--name`{ #flag-name } | string | — | The client's common name, such as prod-installer (required). |
| `--out`{ #flag-out } | string | — | New file to write the certificate and its key to, which a Cluster's spec.bootstrapClients or chalkctl --bootstrap-client names (required). |
| `--ttl`{ #flag-ttl } | duration | `8760h0m0s` | How long the certificate is valid; never beyond the CA. |

## Examples

```sh
chalkbuild bootstrap-ca client --ca bootstrap/bootstrap-ca.pem --ca-key bootstrap/bootstrap-ca.key.age \
  --name prod-installer --out prod-installer.pem

# A client for one day of installs.
chalkbuild bootstrap-ca client --ca bootstrap/bootstrap-ca.pem --ca-key bootstrap/bootstrap-ca.key.age \
  --identity ~/.config/chalkos/age.key --name lab-installer --ttl 24h --out lab-installer.pem
```

## See also

- [chalkbuild bootstrap-ca](chalkbuild_bootstrap-ca.md): Create a Bootstrap CA and issue its installer client certificates

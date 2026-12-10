---
title: "chalkbuild push"
description: "Push an OCI image layout to a registry"
---

# chalkbuild push

```sh
chalkbuild push <layout dir> <reference> [flags]
```

Pushes the chalkos image of an OCI image layout, as chalkbuild oci, chalkbuild sign or chalkbuild
pull --layout writes it, to a registry, and prints the reference of its manifest by digest,
&lt;repository>@sha256:&lt;digest>, which cluster files name as the image's oci source. The reference to
push to names its registry and a tag or a digest. Some registries, Quay among them, reject a
manifest of an artifact type they do not recognize unless an operator allow-lists it; the
registry's own documentation names the setting.

chalkbuild reads no cluster files, so the Mirror and Registry documents that tell nodes how to
pull play no part here. chalkbuild authenticates with the credentials docker login stores in
docker's config, or with its credential helpers. It reaches a
registry over plain HTTP at localhost with a port, at a name ending in .localhost, at 127.0.0.1, at
::1, or at a private (RFC 1918) address, after HTTPS fails there, and any other registry over HTTPS
alone. --ca names a PEM file of the CA certificates that verify the registry, in place of the
system's roots. --client-file names a client file, as chalkctl client new writes it, whose
certificate chalkbuild presents when the registry asks for one, as the chalkos-k8s cluster registry
does.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--ca`{ #flag-ca } | string | — | PEM file of the CA certificates that verify the registry, in place of the system's roots. |
| `--client-file`{ #flag-client-file } | string | — | Client file, as chalkctl client new writes it, whose certificate is presented to a registry that asks for one. |

## Examples

```sh
chalkbuild push oci/node-metal ghcr.io/example/node-metal:v1.5.0

# Push into a registry of a private CA that asks for a client certificate.
chalkbuild push --ca cluster-ca.pem --client-file admin.json oci/node-metal \
  192.168.1.11:5000/ghcr.io/example/node-metal:v1.5.0
```

## See also

- [chalkbuild](chalkbuild.md): Prepare the images Nix builds for a chalkos cluster's nodes

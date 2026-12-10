---
title: "chalkbuild pull"
description: "Pull an image from a registry into an image directory or an OCI image layout"
---

# chalkbuild pull

```sh
chalkbuild pull <reference> <dir> [flags]
```

Pulls the chalkos image a reference names, by tag or by digest, from its registry into a
directory, and prints the reference by digest the pull resolved it to. A tag is resolved once,
and every fetch after it names the digest.

Without --layout, the directory becomes an image directory as nix build makes it: the raw disk
image, repart-output.json, metadata.json, schemas, repart.d and facts. The cluster files' directory
source, install, upgrade, chalklab and chalkbuild read it as a built image of the same digest,
and two pulls of an image write the same bytes.
With --layout, the directory becomes the OCI image layout of the manifest the registry serves,
byte for byte, which chalkbuild push or another OCI tool pushes to another registry under the
same digest. The layout holds no cosign signatures.

The pull checks the image as a node does: its header against its manifest and contract, every
part against its digest and the store against its hash tree. The directory appears only once
the whole image is written and checked. It must not exist or be empty; one that holds the same
image already is left as it is, and one that holds anything else is refused.

chalkbuild reads no cluster files, so the Mirror and Registry documents that tell nodes how to
pull play no part here. chalkbuild authenticates with the credentials docker login stores in
docker's config, or with its credential helpers. It reaches a
registry over plain HTTP at localhost with a port, at a name ending in .localhost, at 127.0.0.1, at
::1, or at a private (RFC 1918) address, after HTTPS fails there, and any other registry over HTTPS
alone. --client-file names a client file, as chalkctl client new writes it, whose certificate
chalkbuild presents when the registry asks for one, as the chalkos-k8s cluster registry does. The
client file's cluster CA verifies the registry beside the system's roots, so a cluster's own
registry, whose certificate that CA issued, needs nothing more. --ca names a PEM file of the CA
certificates that verify the registry in place of both, for a registry of a private CA of its
own.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--ca`{ #flag-ca } | string | — | PEM file of the CA certificates that verify the registry, in place of the system's roots and the client file's cluster CA. |
| `--client-file`{ #flag-client-file } | string | — | Client file, as chalkctl client new writes it, whose certificate is presented to a registry that asks for one and whose cluster CA verifies the registry beside the system's roots. |
| `--layout`{ #flag-layout } | boolean | `false` | Write the OCI layout the registry serves, whose manifest keeps its digest, instead of an image directory. |

## Examples

```sh
# Pull an image for the cluster files' directory source at a site without a registry.
chalkbuild pull ghcr.io/example/node-metal:v1.2.0 images/node-metal

# Carry an image's layout into an air gap, and push it to the site's registry there.
chalkbuild pull --layout ghcr.io/example/node-metal:v1.2.0 oci/node-metal
chalkbuild push --client-file admin.json oci/node-metal \
  192.168.1.11:5000/ghcr.io/example/node-metal:v1.2.0
```

## See also

- [chalkbuild](chalkbuild.md): Prepare the images Nix builds for a chalkos cluster's nodes

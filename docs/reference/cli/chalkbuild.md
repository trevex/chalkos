---
title: "chalkbuild"
description: "Prepare the images Nix builds for a chalkos cluster's nodes"
---

# chalkbuild

chalkbuild prepares the images Nix builds for a chalkos cluster's nodes, on the machine that
holds the Secure Boot db key. Nix builds images unsigned, so the key never enters the Nix store or
a binary cache. chalkbuild sign signs a copy of an image directory or of an OCI image layout, which
chalkbuild oci and an image's oci attribute write, and chalkbuild push pushes a signed layout to a
registry. The cluster files name a signed image directory, or the reference push prints.
chalkbuild pull fetches an image from a registry into an image directory or a layout, such as to
carry it into an air gap. chalkbuild copy copies container images by digest between registries
and a directory, such as the images a cluster runs into its own registry. chalkbuild bootstrap-ca creates a Bootstrap CA, which limits who
installs the images, and issues its installers' client certificates. chalkbuild never talks to
nodes and reads no cluster files, and its commands need no secrets file.

## Examples

```sh
nix build .#node-metal -o images/node-metal
chalkbuild sign --key db.key --cert db.crt images/node-metal images/node-metal-signed

# Publish the image to a registry.
nix build .#node-metal-oci -o oci/node-metal
chalkbuild sign --key db.key --cert db.crt oci/node-metal oci/node-metal-signed
chalkbuild push oci/node-metal-signed ghcr.io/example/node-metal:v1
```

## See also

- [chalkbuild bootstrap-ca](chalkbuild_bootstrap-ca.md): Create a Bootstrap CA and issue its installer client certificates
- [chalkbuild completion](chalkbuild_completion.md): Write a shell completion script
- [chalkbuild copy](chalkbuild_copy.md): Copy container images by digest between registries and a directory
- [chalkbuild oci](chalkbuild_oci.md): Write an image directory as an OCI image layout
- [chalkbuild pull](chalkbuild_pull.md): Pull an image from a registry into an image directory or an OCI image layout
- [chalkbuild push](chalkbuild_push.md): Push an OCI image layout to a registry
- [chalkbuild sign](chalkbuild_sign.md): Sign a copy of an image directory or an OCI image layout for Secure Boot
- [chalkbuild version](chalkbuild_version.md): Print the version and the git revision of the build

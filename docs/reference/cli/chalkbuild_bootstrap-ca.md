---
title: "chalkbuild bootstrap-ca"
description: "Create a Bootstrap CA and issue its installer client certificates"
---

# chalkbuild bootstrap-ca

A Bootstrap CA limits who installs an image: a node that boots an image with one, through
mkImages's bootstrapCA, accepts in maintenance mode only clients whose certificate it issued. It
plays no part once the node is installed, so a cluster CA rotation leaves it, and the images, as
they are. The image builder keeps its key offline, encrypted with age, and issues a client
certificate to each cluster or team that installs the images. chalkctl presents the client the
node asks for, from the Cluster's spec.bootstrapClients or --bootstrap-client.

## Examples

```sh
chalkbuild bootstrap-ca new --name "acme bootstrap 2027" --out bootstrap --recipient age1qyqs...
chalkbuild bootstrap-ca client --ca bootstrap/bootstrap-ca.pem --ca-key bootstrap/bootstrap-ca.key.age \
  --name prod-installer --out prod-installer.pem
```

## See also

- [chalkbuild](chalkbuild.md): Prepare the images Nix builds for a chalkos cluster's nodes
- [chalkbuild bootstrap-ca client](chalkbuild_bootstrap-ca_client.md): Issue an installer's client certificate of a Bootstrap CA
- [chalkbuild bootstrap-ca new](chalkbuild_bootstrap-ca_new.md): Create a Bootstrap CA: its certificate, for mkImages, and its key, encrypted with age

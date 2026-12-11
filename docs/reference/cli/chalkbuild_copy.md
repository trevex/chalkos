---
title: "chalkbuild copy"
description: "Copy container images by digest between registries and a directory"
---

# chalkbuild copy

```sh
chalkbuild copy --to <dir or registry> [--from <dir>] [<reference>...] [flags]
```

Copies container images, by digest and with every platform of an index or a manifest list,
from their registries or from a directory to directories and registries. Each manifest, index
and manifest list keeps its bytes and its media type, Docker's included, so every digest stays
the one the references pin.

The references come as arguments and from --refs, a file with one per line or - for standard
input; blank lines and lines starting with # are skipped. Each names its digest, such as
registry.k8s.io/pause:3.10@sha256:&lt;digest>, so the copy is the image the cluster files pin. A
reference without a digest is refused unless --allow-tags is given; then copy reads what its tag
names now and prints the reference by that digest.

Without --from, copy reads each image from the registry its reference names, with the
credentials of docker's config. --from names a directory a copy wrote, and copy finds each image
there by its digest.

Each --to is a directory or a registry host. A --to without a slash that has a port, a dot or is
localhost, such as 192.168.1.11:5000 or [fd00::11]:5000, is a registry; anything else is a
directory. In a registry an image goes below the registry and repository its reference names, by
its tag if it has one and by its digest otherwise: registry.k8s.io/pause:3.10 goes to
&lt;host>/registry.k8s.io/pause:3.10, as the chalkos-k8s cluster registry serves it. Docker Hub's
images go below docker.io. A directory becomes one OCI image layout that holds every image copied
into it, each with its manifests as the registry served them and an entry in index.json that names
it in the io.containerd.image.name annotation. Layers a registry need not hold, such as the foreign
layers of Windows images, are left out, as a push leaves them out.

copy prints a line for each reference and destination: copied, or held already when the
destination has the digest under that name. It goes on after a failed copy, prints its error, and
exits with 1 once every copy has run. --ca and --client-file apply to the --to registries alone.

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
| `--allow-tags`{ #flag-allow-tags } | boolean | `false` | Copy a reference without a digest, as the digest its tag names now. |
| `--ca`{ #flag-ca } | string | — | PEM file of the CA certificates that verify the registry, in place of the system's roots and the client file's cluster CA. |
| `--client-file`{ #flag-client-file } | string | — | Client file, as chalkctl client new writes it, whose certificate is presented to a registry that asks for one and whose cluster CA verifies the registry beside the system's roots. |
| `--from`{ #flag-from } | string | — | Directory to copy from, as copy writes it, in place of the references' registries. |
| `--refs`{ #flag-refs } | string | — | File of references to copy, one per line, or - for standard input. |
| `--to`{ #flag-to } | list of string | required | Directory or registry host to copy to; repeat it for several. |

## Examples

```sh
# Copy a cluster's images into a directory, to carry them into an air gap.
yq 'select(.kind == "Cluster") | .spec.images[]' cluster/cluster.yaml >refs.txt
chalkbuild copy --refs refs.txt --to images/containers

# Push them to every endpoint of a cluster registry.
chalkbuild copy --from images/containers --refs refs.txt --client-file admin.json \
  --to '[fdc8:a1b2:c3d4:ff::11]:5000' --to '[fdc8:a1b2:c3d4:ff::12]:5000'

# Copy one image from its registry straight into a cluster registry.
chalkbuild copy --client-file admin.json --to 192.168.1.11:5000 \
  registry.k8s.io/pause:3.10@sha256:<digest>
```

## See also

- [chalkbuild](chalkbuild.md): Prepare the images Nix builds for a chalkos cluster's nodes

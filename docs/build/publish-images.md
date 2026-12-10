---
title: "Publish images to a registry"
description: "Build an image as an OCI layout, sign it if the nodes need it, push it and name its digest in the cluster files"
---

# Publish images to a registry

This page is for an image author who ships images through an OCI registry instead of a directory on
the operator's machine. At the end the image is in the registry, and the cluster files name it by
digest, so nodes pull it themselves on an install or an upgrade.

The registry holds the image as one OCI artifact, with the same parts as an image directory: the
store, its hash tree, the UKI, the boot loader and the contract, which describes the config the
image accepts. [`chalkctl validate`](../reference/cli/chalkctl_validate.md),
[`chalkctl config apply`](../reference/cli/chalkctl_config_apply.md) and
[`chalkctl status`](../reference/cli/chalkctl_status.md) read the image's header and contract from
the registry. [`chalkctl install`](../reference/cli/chalkctl_install.md) on a machine that runs the
installer and [`chalkctl upgrade`](../reference/cli/chalkctl_upgrade.md) have the node pull the
rest.

## Before you begin

You need:

- The flake of [Your first image flake](first-image.md).
- chalkbuild, from `nix shell github:chalkos-dev/chalkos#chalkbuild` or from
  `chalkos.packages.${system}.chalkbuild` in the cluster flake's dev shell.
- Push access to a registry, with credentials that `docker login` stored in docker's config or a
  credential helper. chalkbuild reads them from there.
- For machines that enforce Secure Boot, the db key and certificate of
  [Sign images for Secure Boot](sign-images.md).

## Expose the layout

An OCI image layout is the directory form of an OCI image, which registries and tools such as
skopeo copy. Each image `mkImages` returns carries its layout as `oci`, such as
`images.node-metal.oci`. Each layout is built only when something asks for it. Expose the one to
publish as a package of the cluster's flake, where `images` is the result of `mkImages`:

```nix
packages.x86_64-linux.node-metal-oci = images.node-metal.oci;
```

`chalkos.lib.ociOf images` returns every image's layout by the image's name.

## Build the layout

Build the layout and link it next to the image directory:

```sh
nix build .#node-metal-oci -o oci/node-metal
```

The `oci` outputs run [`chalkbuild oci`](../reference/cli/chalkbuild_oci.md) on the image
directory. The same image directory always makes the same layout, so the command gives the same
result outside Nix, from a directory that `nix build` already wrote:

```sh
chalkbuild oci images/node-metal oci/node-metal
```

The layout directory must not exist, as for every chalkbuild command that writes one.

## Sign the layout

Skip this step when the nodes do not enforce Secure Boot. Otherwise sign a copy of the layout with
the db key:

```sh
rm -rf oci/node-metal-signed
chalkbuild sign --key keys/db.key --cert keys/db.crt oci/node-metal oci/node-metal-signed
```

[`chalkbuild sign`](../reference/cli/chalkbuild_sign.md) signs copies of the UKI and boot-loader
layers, checks them against `--cert` and writes a new layout with them and a new manifest. The
store, hash tree and contract layers are copied as they are. The output directory must not exist,
so the `rm -rf` removes the signed layout of the previous build.

## Push the layout

[`chalkbuild push`](../reference/cli/chalkbuild_push.md) pushes a layout to a reference that names
the registry and a tag or a digest:

```sh
chalkbuild push oci/node-metal-signed ghcr.io/example/node-metal:v1.5.0
```

Push `oci/node-metal` instead when you skipped signing. The command prints the reference of the
pushed manifest by digest, `ghcr.io/example/node-metal@sha256:<digest>`.

chalkbuild reaches a registry over plain HTTP at `localhost` with a port, at a name ending in
`.localhost`, at `127.0.0.1`, at `::1`, or at a private (RFC 1918) address, and any other registry
over HTTPS. Only the push and `chalkctl image pull` make that exception. chalkd, chalkctl, chalklab
and the chalkos controller read the image over plain HTTP only when the nodes' config holds a
`Registry` of the host with `insecure: true`:

```yaml title="cluster/registry.yaml"
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: local}
spec:
  host: localhost:5000
  insecure: true
```

Without it, `chalkctl validate` fails with an error that says
`plain HTTP to localhost:5000 is refused: set insecure: true in the Registry of the host to allow it`.
[Registries and mirrors](../operate/registries.md#allow-a-registry-that-serves-plain-http) covers
the rest.

Some registries, Quay among them, reject a manifest of an artifact
type they do not recognise until an operator allow-lists `application/vnd.chalkos.image.v1`. The
layout is a standard OCI image layout, so any tool that copies one, such as skopeo or oras, can
push it too.

## Name the digest in the cluster files

The image's `source` in the Cluster's `images` takes the reference as `oci`, in place of
`directory`. Use the reference by digest that `chalkbuild push` printed:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: cluster}
spec:
  images:
    node-metal: {source: {oci: "ghcr.io/example/node-metal@sha256:<digest>"}}
  files: [cluster/*.yaml]
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: servers}
spec:
  clusterRef: {name: cluster}
  imageName: node-metal
  machines:
    node1: {address: 192.168.1.11, files: [nodes/node1.yaml]}
    node2: {address: 192.168.1.12, files: [nodes/node2.yaml]}
    node3: {address: 192.168.1.13, files: [nodes/node3.yaml]}
```

A reference by digest pins the image, so the cluster files change only when you push a new one.
The cluster files may name a tag instead, such as `ghcr.io/example/node-metal:v1.5.0`. chalkctl
resolves a tag to a digest once per command, so one command reads one image even when the tag moves
while it runs. [Config and cluster
files](../how-it-works/node/config.md#a-pool-names-the-image-its-nodes-run) covers the rest of
the Cluster's `images`.

## Record the release's tag in the image

Two tags are involved, and nothing compares them:

- The `tag` argument of `mkImages` records where the image came from. `metadata.json` and the
  artifact's header carry it, and chalkctl shows it beside the root hash, as in
  `3fa9c1e2b7d0 (v1.5.0, a1b2c3d4e5f6)`. It never reaches the store, so it changes no root hash.
- The tag in the reference that `chalkbuild push` takes names the manifest in the registry.
  chalkctl resolves it to a digest once per command.

Give both the same value, the release's git tag. Nix cannot read git tags, so the flake reads the
version from a file of the repository, `version.nix`, and the release's tag is `v` and that
version:

```nix
images = chalkos.lib.mkImages {
  revision = self.rev or self.dirtyRev or null;
  tag = "v${import ./version.nix}";
  images = [
    {
      name = "node-metal";
      platform = "metal";
      modules = [ ./. ];
    }
  ];
};
```

The tag never reaches the store, so the root hash stays the same whatever the tag. The header
changes with the tag, so the manifest's digest does too: two builds that differ only in their tag
have one root hash and two digests. A node identifies an image by its root hash, so both install
the same image. Signing writes a new manifest too, so pin the digest that the push of the signed
layout prints.

## Publish from a CI job

[Release your own images](release-your-images.md) runs the steps of this page on every
pushed tag: a GitHub Actions workflow builds each layout, signs it for Secure Boot, pushes it,
signs the pushed digest with cosign and lists the digests in the release notes. The guide shows
the same steps as a shell script for other CI systems, and keeps `version.nix` and the tag in
step.

## The artifact holds the image and its contract

The artifact is one manifest of the artifact type `application/vnd.chalkos.image.v1`. Its config
is the image's header: its ID, root hash, architecture, platform, revision and tag. Its layers are
the image's parts, uncompressed.
[Image and partition layout](../reference/image-layout.md#oci-artifact)
lists the media types and the header's fields.

## Install from the registry

`chalkctl install` without `--image`, on a machine that runs the installer, sends the installer
the image's reference by digest in place of the image:

```sh
chalkctl install node1 --secrets=site.age --address=<address> --fingerprint=<fingerprint>
```

It prints a line of this form, where `<serial>` is the system disk's serial, `<root-hash>` and
`<revision>` the first 12 hex digits of the image's root hash and git revision, and `<digest>` the
manifest's digest:

```text
installing node1 onto serial "<serial>": chalkos <root-hash> (<revision>), which the installer pulls from ghcr.io/example/node-metal@sha256:<digest>
```

The installer pulls the store, the hash tree, the UKI and the boot loader, and takes the image's
schemas, flavor facts and partition definitions from the artifact's contract layer. The machine
that runs the installer therefore needs a route and DNS to the registry or to an endpoint of its
`Mirror`, as [Ports and firewall](../reference/ports-and-firewall.md#connections-a-node-makes)
lists.

The installer checks the pulled layers as it checks a streamed image: their digests, the store
against the root hash, and the UKI and boot loader against the firmware's db and dbx when Secure
Boot is enforced. It reads the manifest and the contract before it touches the disk. When no
source serves them, because each is unreachable, refuses the credentials or lacks the digest, the
install fails with an error that names the reference, and the disk stays as it was. An install
that stops partway continues when the command runs again, by a pull or with `--image`.

## Upgrade from the registry

`chalkctl upgrade` resolves the cluster files' reference to a digest once and sends each node the
reference by that digest, so every node pulls the same image even when the tag moves during the
run:

```sh
chalkctl upgrade
```

chalkctl reads only the manifest, the header and the contract from the registry. Each node pulls
the store, the hash tree and the UKI itself, so a node needs a connection to the registry or to an
endpoint of its `Mirror`, as
[Ports and firewall](../reference/ports-and-firewall.md#connections-a-node-makes) lists. chalkd
checks the pulled header and layer digests against the ones chalkctl sent. Then it checks the
layers as it checks a streamed image: their SHA-256 sums, the store against the root hash, and
the UKI against the firmware's db and dbx when Secure Boot is enforced. A layer whose source stops
sending data for two minutes after it started stops that node's upgrade. A node that has the
image staged already gets it without contacting the registry.

A private registry needs credentials on each node, in a `Registry` document of its config.
[Registries and mirrors](../operate/registries.md) sets them up, and pulls through a mirror.

## Check that it worked

`chalkctl validate` reads the header and contract from the registry and checks each node's config
against them:

```sh
chalkctl validate
```

For each node whose config is valid it prints a line of this form, where `<root-hash>` is the
first 12 hex digits of the image's root hash and `<hash>` the hash of the node's config:

```text
node1: valid for the image node-metal at ghcr.io/example/node-metal@sha256:<digest> (node-metal on metal, root hash <root-hash>), config <hash>
```
 The digest is that of the manifest chalkctl read, so it names
the image that was checked even when the cluster files name a tag.

## What next

- [Release your own images](release-your-images.md) publishes the images from CI on
  every tag, signed and listed by digest.
- [Registries and mirrors](../operate/registries.md) gives the nodes the registry's credentials.
- [Test and roll out an image](test-and-roll-out.md) upgrades the nodes to the pushed image.
- [Upgrades](../how-it-works/node/upgrades.md) explains what each node checks before the image
  boots.

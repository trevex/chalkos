---
title: "Your first image flake"
description: "Write a flake that builds a cluster's image with mkImages, into the directory the cluster files name"
---

# Your first image flake

This page is for an image author who builds a cluster's images with Nix. At the end you have a
flake that builds unsigned images into the directories the cluster's cluster files name, such as
`images/node-metal`, and you know what the build writes there and what else `mkImages` returns.
The page follows a flake that builds one image for bare metal, `node-metal`, which three servers,
`node1` to `node3`, run.

## Before you begin

You need Nix with flakes enabled on an x86-64 Linux machine, and a git repository for the flake.
A flake sees only the files git tracks, so `git add` a new module before you build.

Nix is needed only on the machine that builds images. chalkctl and chalklab never evaluate the
flake: the cluster files name the directory a build was linked to, so the machine that runs
chalkctl needs that directory and no Nix.

## The flake calls mkImages

The flake builds the node image and the installer:

<!-- x-release-please-start-version -->
```nix title="flake.nix"
{
  description = "The images of a chalkos cluster";

  inputs.chalkos.url = "github:chalkos-dev/chalkos/v0.28.0";

  outputs =
    { self, chalkos, ... }:
    let
      system = "x86_64-linux";
      pkgs = chalkos.inputs.nixpkgs.legacyPackages.${system};
      images = chalkos.lib.mkImages {
        # The cluster CA of the cluster's secrets, which chalkctl gen secrets writes, is the
        # Bootstrap CA: the only CA whose clients may install a machine.
        bootstrapCA = ./bootstrap-ca.pem;
        # The commit the images are built from, which chalkctl shows beside an image's root hash.
        revision = self.rev or self.dirtyRev or null;
        images = [
          {
            name = "node-metal";
            platform = "metal";
            modules = [ ./node.nix ];
          }
        ];
      };
    in
    {
      # nix build .#node-metal -o images/node-metal: the image the cluster files name.
      packages.${system} = {
        inherit (images) node-metal installer;
      };

      # The image's evaluated NixOS system, whose build outputs build on their own, such as the
      # image's schemas:
      # nix build .#nixosConfigurations.node-metal.config.system.build.chalkosSchemas
      nixosConfigurations = chalkos.lib.nixosOf images;

      # nix flake check: the image's tests, chalkos.tests.
      checks.${system} = chalkos.lib.testsOf images;

      # nix develop: chalkctl and chalkbuild of the chalkos this flake pins.
      devShells.${system}.default = pkgs.mkShellNoCC {
        packages = [
          chalkos.packages.${system}.chalkctl
          chalkos.packages.${system}.chalkbuild
        ];
      };
    };
}
```
<!-- x-release-please-end -->

`node.nix` is a NixOS module of the image's own, which can start empty, as `{ }`. The pages that
follow add software, kinds and units to it.

The flake takes chalkos as an input and calls `chalkos.lib.mkImages`. `flake.lock` pins the
chalkos version, so the images change only when the lock file or the flake's own modules change.
The call sets three arguments:

- `bootstrapCA` is the Bootstrap CA, a PEM file of CA certificates. The image and the installer
  accept only clients of the Bootstrap CA in maintenance mode, so a machine that waits for its
  install accepts only those clients. Here `bootstrap-ca.pem` is the cluster CA's certificate from
  `site.pub.json`, the public half of the cluster's secrets that
  `chalkctl gen secrets --cluster site` writes, so the cluster's admin certificate installs the
  images. Generate the secrets before the first build, then extract the certificate and add it to
  git: `jq -r '.ca[0]' site.pub.json > bootstrap-ca.pem && git add bootstrap-ca.pem`. A rotation of
  the cluster CA then needs the images built again; a Bootstrap CA of the images' own, from
  `chalkbuild bootstrap-ca new`, avoids that, as
  [Tie the images to one cluster](images-and-platforms.md#tie-the-images-to-one-cluster) shows.
- `revision` is the commit the images are built from. chalkctl shows it beside an image's root
  hash.
- `images` lists the images to build, each with its name, its platform and its NixOS modules.
  `node-metal` is for bare metal and lists the module `node.nix`.

Every image carries chalkos's base: chalkd, the node API, storage, networking, time and upgrades.
An image's own modules may add a flavor, a name for what the image runs on top of the base: a
module sets `chalkos.flavor = "acmedb"` and declares the flavor's hooks and its orchestration, as
[Orchestrate a flavor](orchestrate-a-flavor.md) describes. An image carries one flavor at most,
and an image without one is a plain image.

`mkImages` returns each image by its name, such as `images.node-metal`, and the installer as
`images.installer`. The flake exposes them as packages of the same names. `chalkos.lib.testsOf`
collects each image's tests, which the flake exports as its checks, so `nix flake check` runs
them, as [Test an extension](test-an-extension.md) describes. The flake's shell, which
`nix develop` enters, holds chalkctl and chalkbuild of the chalkos that `flake.lock` pins. One
image serves every node the cluster files give it. What differs between nodes, from their
addresses to the cluster's endpoint, is their config: YAML documents that chalkctl delivers,
which [Config and cluster files](../how-it-works/node/config.md) describes.

## mkImages checks its arguments as module options

`mkImages` takes these arguments:

| Argument | Default | What it sets |
| --- | --- | --- |
| `images` | `[ ]` | The images to build, each with its `name`, `platform` and NixOS `modules` |
| `modules` | `[ ]` | NixOS modules every image carries, before its own |
| `bootstrapCA` | `null` | The Bootstrap CA, a PEM file whose clients alone the images and the installer accept in maintenance mode |
| `installer.modules` | `[ ]` | The installer's own NixOS modules |
| `nixpkgs` | the nixpkgs chalkos is tested against | The nixpkgs the images are evaluated and built from |
| `system` | `x86_64-linux` | The platform the images are built for, as Nix names it |
| `specialArgs` | `{ }` | Extra arguments for every image's modules, such as a flake's inputs |
| `revision` | `null` | The git revision the images are built from |
| `tag` | `null` | The git tag the images are built from, such as a release's |

The arguments are module options, so a misspelled argument fails the evaluation and names the
argument. The [mkImages reference](../reference/mkimages.md) documents each one.
[Images and platforms](images-and-platforms.md) covers `images`, `modules` and `bootstrapCA`.

`revision` and `tag` say where an image came from. Nix cannot read git tags, so whatever builds a
release passes the tag:

```nix
images = chalkos.lib.mkImages {
  revision = self.rev or self.dirtyRev or null;
  tag = "v1.5.0";
  images = [
    {
      name = "node-metal";
      platform = "metal";
      modules = [ ./node.nix ];
    }
  ];
};
```

`self` must be among the arguments of the flake's `outputs`, as in the flake above. Each image
directory's `metadata.json` records both values, and chalkctl shows them beside the root hash's
first 12 hex characters, as in `3fa9c1e2b7d0 (v1.5.0, a1b2c3d4e5f6)`. They never reach the
image's store, so they change no root hash, and nothing orders or refuses an image by them.

An image has no version to raise. Its identity is the root hash of its store: a changed module
changes the store, so the build is a new image. The build refuses `system.image.version`, because
systemd-boot would order boot entries by it.

## Build the image

Build the package and link the result where the cluster files looks for it:

```console
$ nix build .#node-metal -o images/node-metal
$ ls images/node-metal
chalkos.raw
facts
metadata.json
repart.d
repart-output.json
schemas
```

`images/node-metal` is a link into `/nix/store`. The cluster files name it as the image
`node-metal`, which the pool `servers` gives every node:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec:
  images:
    # nix build .#node-metal -o images/node-metal puts the image here.
    node-metal: {source: {directory: images/node-metal}}
  files: [cluster/*.yaml]
  secrets: {file: {path: site.age}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: servers}
spec:
  clusterRef: {name: site}
  imageName: node-metal
  machines:
    node1: {address: 192.0.2.11, files: [nodes/node1.yaml]}
    node2: {address: 192.0.2.12, files: [nodes/node2.yaml]}
    node3: {address: 192.0.2.13, files: [nodes/node3.yaml]}
```

A relative directory is relative to the cluster files' directory. The next build replaces the
link, so the cluster files name the newest image without an edit.

## The image directory holds the disk image and its contract

The build writes six entries:

- `chalkos.raw` is the raw disk image. Its slot A carries labels named after its root hash, which
  the build sets once systemd-repart has computed the hash.
- `repart-output.json` is systemd-repart's report of the partitions, with their offsets, sizes and
  the root hash. chalkctl reads the store, the hash tree and the UKI at those offsets.
- `repart.d` holds the partition definitions of the system region, which the installer lays out
  on a target disk.
- `metadata.json` names the image's root hash, name and platform, the revision and tag it was
  built from, its Bootstrap CA if it has one, and the kinds it accepts.
- `schemas` holds the JSON Schema of each kind the image accepts.
- `facts` holds `<flavor>.json` when the image's flavor declares facts, what the image fixes for
  the flavor's tools to read, such as the release of a database it runs. On a plain image, `facts`
  is empty.

chalkctl reads `metadata.json`, `schemas` and `facts` when it validates, installs or upgrades
a node whose image in the cluster files is this directory.
[Image and partition layout](../reference/image-layout.md#outputs-of-an-image-build) lists the
files in detail.

The image is unsigned. A node that does not enforce Secure Boot installs it as it is. Nodes that
enforce Secure Boot need a signed copy, which
[Sign images for Secure Boot](sign-images.md) makes on a machine that holds the key, so
the key never enters `/nix/store`.

chalkos does not wrap image conversion. `qemu-img convert -f raw -O qcow2` makes a qcow2 disk for
KVM, `zstd` compresses the raw image for transport, and `dd` or a USB writer puts it on a disk.

## An image carries its OCI layout, NixOS system and tests

The flake exposes its image and the installer by name. Each image `mkImages` returns is its
image directory, and carries the other forms of the image as attributes. Each is built only when
something asks for it:

```mermaid
flowchart LR
    flake["flake.nix and flake.lock"] -->|calls| mk["mkImages"]
    mods["Your NixOS modules"] -->|arguments| mk
    mk --> image["images.node-metal"]
    mk --> installer["images.installer"]
    image -->|nix build| dir["Image directory"]
    image -->|.oci| oci["OCI layout"]
    oci -->|chalkbuild push| registry["Registry"]
```

The diagram shows the flake and its modules passing through `mkImages` into each image and the
installer. The image directory is what the cluster files name; the OCI layout goes to a registry.

- `images.node-metal` is the image directory. Its `name` and `platform` are the entry's, and its
  `flavor` is the `chalkos.flavor` its modules set, or null.
- `images.node-metal.oci` is the same image as an OCI image layout, as `chalkbuild oci` writes
  it. [Publish images to a registry](publish-images.md) pushes it.
- `images.node-metal.nixos` is the evaluated NixOS system. It reads the image's options, such as
  `images.node-metal.nixos.config.chalkos.flavor`, and its
  `config.system.build` holds parts of the image that build on their own, such as its schemas,
  `chalkosSchemas`.
- `images.node-metal.sbom` is the image's SBOM, which lists its packages with their versions and
  licences. [Inspect what an image contains](add-software.md#inspect-what-an-image-contains)
  reads it.
- `images.node-metal.tests` builds the image's tests, its `chalkos.tests`.
- `images.installer` is one directory with a raw image and a hybrid ISO, which installs images of
  every platform. [Customise the installer](customise-installer.md) adds to it.

`chalkos.lib` has helpers that map over the images and leave the installer out. `ociOf`,
`nixosOf` and `testsOf` return each image's `oci`, `nixos` and `tests` by its name.
`selectImages` picks the images whose `platform` or `flavor` match, so a flake can expose every
image of its flavor as a package:

```nix
packages.x86_64-linux = chalkos.lib.selectImages { flavor = "acmedb"; } images;
```

`chalkos.lib` is the library a flake calls, with `mkImages` and these helpers. Image modules get
another one as a module argument, [`chalkosLib`](../reference/extension-api.md#chalkoslib), with
helpers such as `types`, `mkOption`, `render`, `validate` and `reloadOn`.

The flake exports the NixOS systems as `nixosConfigurations` and the tests as its
checks:

```nix
nixosConfigurations = chalkos.lib.nixosOf images;
checks.${system} = chalkos.lib.testsOf images;
```

The guides use the NixOS systems to build one part of an image without the rest, such as its
schemas with `nix build .#nixosConfigurations.node-metal.config.system.build.chalkosSchemas`.

## Check that it worked

`chalkctl validate` checks every node's config files against the schemas of the image the
cluster files name for it. It reaches no node and needs no secrets:

```sh
chalkctl validate
```

For the three servers it prints a line per node, with the image's root hash and the hash of the node's
config:

```text
node1: valid for the image node-metal (node-metal on metal, root hash 3b80d0bf1243), config 451b547e8373fe70683c9dbf95f7cc08916ae0e920702da6c1a2c3e85c6f4080
node2: valid for the image node-metal (node-metal on metal, root hash 3b80d0bf1243), config 10c35f7fe988679c3a54691ddf95e78267269d22297fb360ceae5527f5965d50
node3: valid for the image node-metal (node-metal on metal, root hash 3b80d0bf1243), config 55ed0b193224383f68d0bb4014e45885697279cd67dfa6fc9232627757cfbd44
```

A document of a kind the image does not declare, or a misspelled field, fails here. The image is
then ready to install on a machine with
[Install a node](../operate/install.md), or to roll out to running
nodes with [Upgrade nodes](../operate/upgrade.md).

## What next

- [Images and platforms](images-and-platforms.md) builds images for nodes that run other
  software or other machines.
- [Add software, drivers and kernel modules](add-software.md) adds to the image.
- [The image](../how-it-works/node/image.md) explains what the raw image holds and how it boots.

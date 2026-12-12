---
title: "mkImages"
description: "The arguments of chalkos.lib.mkImages, mkImage and mkInstaller, what they return, the helpers over their result and the flavors"
---

# mkImages

This page is for image authors who build images in a flake. `chalkos.lib.mkImages` builds a
cluster's images from a list of named images, and the installer. `chalkos.lib.mkImage` builds
one image and `chalkos.lib.mkInstaller` the installer. The options the images' NixOS modules set
are on [Image options](image-options.md) and [Extension API](extension-api.md).

A flake calls mkImages and exposes the images to build:

```nix title="flake.nix"
{
  inputs.chalkos.url = "github:chalkos-dev/chalkos";

  outputs =
    { chalkos, ... }:
    let
      images = chalkos.lib.mkImages {
        bootstrapCA = ./bootstrap-ca.pem;
        # Every image carries these.
        modules = [ ./site.nix ];
        images = [
          {
            name = "node-metal";
            platform = "metal";
            modules = [ ./acmedb ];
          }
          {
            name = "node-kvm";
            platform = "kvm";
            modules = [ ./acmedb ];
          }
          {
            name = "storage-metal";
            platform = "metal";
            modules = [ ./storage.nix ];
          }
        ];
        installer.modules = [ ./installer-network.nix ];
      };
    in
    {
      packages.x86_64-linux = images;
      nixosConfigurations = chalkos.lib.nixosOf images;
      # nix flake check runs the images' tests.
      checks.x86_64-linux = chalkos.lib.testsOf images;
    };
}
```

## Flavors { #flavors }

A flavor is the role an image's own modules give it, such as a database server. A module of the
image sets [`chalkos.flavor`](extension-api.md#chalkosflavor) to the flavor's name and declares
the flavor's [hooks](extension-api.md#chalkoshooks) and
[orchestration descriptor](extension-api.md#chalkosorchestration), through which chalkd and
chalkctl run the flavor's operations. An image carries one
flavor at most: two modules that set different names fail the image's evaluation, which names
both. An image without a flavor is a plain image and runs chalkos's base alone.

The image `node-metal` above carries the flavor `acmedb` from its module `./acmedb`:

```nix title="acmedb/default.nix"
{ chalkosLib, config, pkgs, ... }:
let
  program = pkgs.callPackage ./hooks { };   # a Go program built with pkg/hook
in
{
  imports = [ ./server.nix ];   # the database's own services and kinds
  chalkos.flavor = "acmedb";
  chalkos.hooks.facts = chalkosLib.hook { inherit program; role = "reader"; };
  chalkos.orchestration.facts = config.chalkos.hooks.facts;
}
```

The flavor's name reaches the image as `/etc/chalkos/flavor` and its image directory's
`metadata.json`, and a cluster of the [cluster files](cluster-files.md) names the flavor its
images carry. chalkos's own test images carry the flavor `chalktest`, whose module is
`modules/testing/hooks.nix`. [Write a hook](../build/write-a-hook.md) and
[Orchestrate a flavor](../build/orchestrate-a-flavor.md) write a flavor's hooks and descriptor.
Kubernetes and router distributions built with chalkos live in
[chalkos-k8s](https://k8s.chalkos.dev/) and
[chalkos-router](https://router.chalkos.dev/).

## Module order { #module-order }

An image is one NixOS system, evaluated from four lists of modules:

```mermaid
flowchart LR
    node["chalkos node modules"] --> system["NixOS system of the image"]
    platform["Platform modules"] --> system
    every["modules"] --> system
    own["The image's modules"] --> system
```

1. chalkos's node modules.
2. chalkos's modules of the platform, for `metal` and `kvm`.
3. `modules`, which every image of the mkImages call carries.
4. The image's own `modules`, with its flavor's module.

NixOS merges a value by priority, not by module order. A list such as `boot.kernelParams` holds
every module's entries, the image's own before those of `modules`. `lib.mkBefore` puts an entry
first and `lib.mkAfter` puts one last.

The installer is a system of its own, built from chalkos's node modules, its installer modules and
`installer.modules`, without [`modules`](#modules). It belongs to no platform: one installer
writes images of every platform.

## mkImage and mkInstaller { #mkimage }

mkImages builds each entry of `images` with `chalkos.lib.mkImage` and the installer with
`chalkos.lib.mkInstaller`. A flake can call them itself, with the same shared arguments:

```nix
let
  shared = {
    bootstrapCA = ./bootstrap-ca.pem;
    revision = self.rev or self.dirtyRev or null;
  };
in
{
  packages.x86_64-linux = {
    node-metal = chalkos.lib.mkImage (
      shared
      // {
        name = "node-metal";
        platform = "metal";
        modules = [ ./acmedb ];
      }
    );
    installer = chalkos.lib.mkInstaller (shared // { modules = [ ./installer-network.nix ]; });
  };
}
```

mkImage takes `modules` as the image's own, after its platform's. It returns the same image as
mkImages would.

## Return values { #return-values }

mkImage returns the image directory, built only when asked for, with these attributes:

- `name` and `platform`: the image's name and platform, as given.
- `flavor`: the flavor the image carries, the value of `chalkos.flavor`, such as `"acmedb"`, or null.
- `oci`: on an image of another platform than `container`, the image directory as an OCI image
  layout, as
  [`chalkbuild oci`](cli/chalkbuild_oci.md) writes it, built only when asked for;
  [Publish images to a registry](../build/publish-images.md) signs and pushes it. A `container`
  image has no `oci` attribute: its runnable OCI image is the file `oci` of its output.
- `containerDisk`: on a `kvm` image alone, the image's raw disk as a KubeVirt containerDisk, an
  OCI image layout that [Image layout](image-layout.md#container-disk) describes, built only when
  asked for.
- `nixos`: the evaluated NixOS system, to read the image's options, such as
  `images.node-metal.nixos.config.chalkos.kernel.moduleGroups`.
- `sbom`: the image's software bill of materials (SBOM) in SPDX 2.3 JSON, built only when asked
  for, with the image's nixpkgs. Its version is the image's `tag`, or `untagged` without one, and its creation time is
  the Unix epoch, so a rebuild writes the same file. `sbom.override { name; tag; created; }`
  changes the three, with `created` in RFC 3339.
  [Inspect what an image contains](../build/add-software.md#inspect-what-an-image-contains)
  reads it.
- `tests`: the image's tests, its `chalkos.tests`, as a derivation that builds when every test
  passes and fails with what each failed test got otherwise. The image build itself runs them
  only with `chalkos.testsOnBuild`.

mkInstaller returns the installer, a raw image and a hybrid ISO in one directory, which installs
images of every platform, with its evaluated NixOS system as `nixos`.

mkImages returns each image of its `images` by its name, and the installer as `installer`.

## Helpers { #helpers }

Each helper takes an attribute set of images, such as mkImages's result, and leaves out what
mkImage did not build, such as the installer:

- `selectImages { platform; flavor; } images`: the images that match every field given, such as
  `selectImages { flavor = "acmedb"; } images`. Either field may be left out; any other is
  refused.
- `ociOf images`, `nixosOf images` and `testsOf images`: each image's `oci`, `nixos` and
  `tests`; `ociOf` leaves out the `container` images. A flake exports `nixosOf` as `nixosConfigurations`, so that
  `nix build .#nixosConfigurations.node-metal.config.system.build.chalkosSchemas` builds one part
  of an image, its schemas here, without the rest. It exports `testsOf` as its checks, so that
  `nix flake check` runs the images' tests.

`bootstrap-ca.pem` is the certificate of the Bootstrap CA, a PEM file in the flake, for
[`bootstrapCA`](#bootstrapca): in maintenance mode the images accept only the clients it issued.
[`chalkbuild bootstrap-ca new`](cli/chalkbuild_bootstrap-ca_new.md) creates a Bootstrap CA of the
images' own, which outlives cluster CA rotations, and `chalkbuild bootstrap-ca client` issues the
bootstrap clients a Cluster's `spec.bootstrapClients` names. The cluster CA's certificate from the
public half of a cluster's secrets also does, and lets that cluster's admin certificate install
them, `jq -r '.ca[0]' prod.pub.json > bootstrap-ca.pem`, but the images then need a rebuild after
every rotation of that CA.

`e2eCheck`, beside them, defines a check that boots images in chalklab VMs and runs a Go test
package of end-to-end tests against them. [Write a flavor out of
tree](../build/write-a-flavor.md#run-end-to-end-tests-on-vms) lists its arguments.

`sbom { pkgs; }` returns the functions that build and check SBOMs with the packages of `pkgs`:

- `program package`: the CycloneDX JSON SBOM of a Go program, a `buildGoModule` package with
  `pname`, `version` and `meta.license`, whose binary is `bin/<pname>`. It lists the modules
  linked into the binary, with their licences, and its serial number derives from the binary's
  hash, so a rebuild writes the same file. The package needs `proxyVendor = true`, because the
  licences are read from the module proxy that `buildGoModule` sets up only then. chalkos builds
  the SBOMs of chalkctl and chalkbuild with it.
- `validate`: shell functions for a check. `validate-cyclonedx <file>` fails unless the file is
  a program's SBOM with a licence for every module, and `validate-spdx <file>` holds an image's
  SBOM to SPDX 2.3. The check needs `validateInputs` on its `PATH`.
- `image`: an image's SPDX SBOM, which mkImage attaches to each image as `sbom`.

A flake that ships a Go program attaches its SBOM and checks it:

```nix
let
  sbom = chalkos.lib.sbom { inherit pkgs; };
  program = pkgs.callPackage ./program.nix { };
in
{
  packages.${system}.program-sbom = sbom.program program;
  checks.${system}.sbom = pkgs.runCommand "program-sbom" {
    nativeBuildInputs = sbom.validateInputs;
  } ''
    ${sbom.validate}
    validate-cyclonedx ${sbom.program program}
    touch $out
  '';
}
```

mkImage takes the arguments below except `images` and `installer`, and one image's `name`,
`platform` and `modules` in place of `modules`. mkInstaller takes them except `images` and
`installer`, with the installer's modules as `modules`.

## mkImages arguments { #mkimages-arguments }

The arguments `chalkos.lib.mkImages` takes, each checked as a module option.

### `bootstrapCA` { #bootstrapca }

Type: path or null · Default: `null` · Declared in: [lib/images-arguments.nix](https://github.com/chalkos-dev/chalkos/blob/main/lib/images-arguments.nix)

A PEM file of one or more CA certificates, without keys: the bootstrap CA, which every
image and the installer carry, so chalkd in maintenance mode accepts only clients
with a certificate from it. It plays no part once a node is installed. null builds
images that accept any client until they are installed.

Example: `./bootstrap-ca.pem`

### `images` { #images }

Type: list of submodule · Default: `[ ]` · Declared in: [lib/images-arguments.nix](https://github.com/chalkos-dev/chalkos/blob/main/lib/images-arguments.nix)

The images, each built with mkImage from the arguments shared by every image and its
own `name`, `platform` and `modules`. Two images of one name are refused.

Example:

```nix
[
  {
    name = "node-metal";
    platform = "metal";
    modules = [ ./site.nix ];
  }
  {
    name = "node-kvm";
    platform = "kvm";
    modules = [ ./site.nix ];
  }
]
```

The options within each, by their path below `images`:

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `*.modules`{ #imagesmodules } | list of module | `[ ]` | NixOS modules of the image, after chalkos's modules of its platform. A flavor's module, which sets `chalkos.flavor`, may be one of them; an image carries one flavor at most. Example: `[ ./flavor.nix ./site.nix ]` |
| `*.name`{ #imagesname } | string | required | The image's name, matching `[a-z0-9][a-z0-9-]*`, which is its attribute in mkImages's result, `CHALKOS_IMAGE` in its os-release and `name` in its `metadata.json`. `chalkctl upgrade --image` without node names upgrades the nodes running an image of this name. |
| `*.platform`{ #imagesplatform } | string | required | The platform the image is built for, matching `[a-z0-9][a-z0-9-]*`, which becomes `CHALKOS_PLATFORM` in its os-release. chalkos has modules of its own for `metal`, `kvm` and `container`, which the image carries before its `modules`; any other name is a platform of the image's modules alone. A `container` image runs as an OCI container for tests and labs: its output holds the image directory, `image`, and the runnable OCI image, `oci`. An image carries one platform's drivers, agents and console; a node refuses an image of another platform than its own. |

### `installer.modules` { #installermodules }

Type: list of module · Default: `[ ]` · Declared in: [lib/images-arguments.nix](https://github.com/chalkos-dev/chalkos/blob/main/lib/images-arguments.nix)

NixOS modules of the installer: systemd-networkd with static addresses, VLANs and
bonds for the machines it boots on, further kernel module groups and firmware,
consoles. Secure Boot fixes the kernel command line, so what differs between machines
goes into the image, matched by MAC address or interface name.

### `modules` { #modules }

Type: list of module · Default: `[ ]` · Declared in: [lib/images-arguments.nix](https://github.com/chalkos-dev/chalkos/blob/main/lib/images-arguments.nix)

NixOS modules every image carries, after its platform's modules and before its own.
The installer does not carry them: it holds no config, so the extensions that read
config have nothing to do there; `installer.modules` are its own.

### `nixpkgs` { #nixpkgs }

Type: any · Default: the nixpkgs chalkos is tested against · Declared in: [lib/images-arguments.nix](https://github.com/chalkos-dev/chalkos/blob/main/lib/images-arguments.nix)

nixpkgs whose `lib.nixosSystem` evaluates the images and whose packages they are built from. chalkos's own programs are built with chalkos's Go toolchain, whichever nixpkgs this is.

### `revision` { #revision }

Type: string or null · Default: `null` · Declared in: [lib/images-arguments.nix](https://github.com/chalkos-dev/chalkos/blob/main/lib/images-arguments.nix)

The git revision the images are built from, which every image directory's and the
installer's `metadata.json` record and chalkctl shows beside an image's root hash. It
never reaches an image's store, so it changes no root hash, and nothing orders or
refuses images by it: a node identifies an image by its root hash alone.

Example: `self.rev or self.dirtyRev or null`

### `specialArgs` { #specialargs }

Type: map of any · Default: `{ }` · Declared in: [lib/images-arguments.nix](https://github.com/chalkos-dev/chalkos/blob/main/lib/images-arguments.nix)

Arguments every image's NixOS modules receive besides NixOS's own, such as a flake's inputs. `chalkosLib` is chalkos's own and refused.

Example: `{ inherit inputs; }`

### `system` { #system }

Type: string · Default: `"x86_64-linux"` · Declared in: [lib/images-arguments.nix](https://github.com/chalkos-dev/chalkos/blob/main/lib/images-arguments.nix)

Platform the images are built for, as Nix names it.

### `tag` { #tag }

Type: string or null · Default: `null` · Declared in: [lib/images-arguments.nix](https://github.com/chalkos-dev/chalkos/blob/main/lib/images-arguments.nix)

The git tag the images are built from, such as a release's, recorded and shown like
`revision`. Nix cannot read git tags, so whatever builds a release passes it.

Example: `"v1.5.0"`

Sources: the options of `lib/images-arguments.nix`, which check the arguments of mkImage,
mkInstaller and mkImages, through nixosOptionsDoc.

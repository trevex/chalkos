---
title: "Releases"
description: "What a chalkos release publishes, and how to download and verify chalkctl, chalkbuild, the installer and their SBOMs"
---

# Releases

This page is for operators and image authors who take chalkos's programs from a release. A release
is a tag `vX.Y.Z` of the chalkos repository with a GitHub release of the same name. It publishes
chalkctl, chalkbuild and the installer as downloads. Each of them is signed with cosign and has a
provenance attestation, so you can check that the release workflow of chalkos built it. Each
program also has a software bill of materials (SBOM), which lists its components with their
licences.

The [releases page](https://github.com/chalkos-dev/chalkos/releases) lists every release with its
changelog, which `CHANGELOG.md` in the repository collects. Before 1.0, a release with a new
feature or a breaking change raises the minor version, and a release of fixes alone raises the
patch version.

## What a release publishes

A release publishes no node images. A fleet builds its images with `mkImages` from the chalkos of a
release, which the flake's `flake.lock` pins, and pushes them to a registry of its own, as
[Release your own images](../guides/release-your-images.md) describes. Whether a later release
publishes an image without a flavor, for labs and tests, is still open.

The release's assets are these files:

| Asset | Holds |
| --- | --- |
| `chalkos-installer.iso` | The installer, to boot from a CD, from virtual media or from a USB stick. |
| `chalkos-installer.raw.zst` | The installer as a raw disk image, compressed with zstd. |
| `chalkctl-linux-amd64` | chalkctl for x86-64 Linux, a static binary. |
| `chalkbuild-linux-amd64` | chalkbuild for x86-64 Linux, a static binary. |
| `chalkctl-linux-amd64.cdx.json`, `chalkbuild-linux-amd64.cdx.json` | The SBOM of each program, in CycloneDX JSON. |
| `SHA256SUMS` | The SHA-256 checksum of each file above. |
| `<asset>.sigstore.json` | The cosign signature bundle of each file above and of `SHA256SUMS`. |

Run the chalkctl of the same release as the chalkos your images are built from, because before
1.0 the commands and the node API change between releases.

chalkos v0.15 is the last release with the Kubernetes and router flavors. Kubernetes and router
distributions built with chalkos live in [chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s)
and [chalkos-router](https://github.com/chalkos-dev/chalkos-router), which are frozen until they are
rebuilt on chalkos's coming format release. Labs and clusters that run them, and the images that
v0.15 and earlier releases published, stay on chalkos v0.15. Those images stay at
`ghcr.io/trevex/chalkos`, where the repository lived before it moved to `chalkos-dev/chalkos`, and
the files of those releases were signed by
`https://github.com/trevex/chalkos/.github/workflows/release.yml`: verify them with that identity in
place of the one below.

## The format release after v0.15

The release after v0.15.0 changes the formats chalkos writes and reads, and it reads none of
v0.15's. It ships without the Kubernetes and router flavors. Plan it as a new fleet, not an
upgrade:

- Its chalkctl refuses the files v0.15 and earlier releases wrote, such as their secrets file.
- Its chalkctl and chalkd refuse images built with v0.15, and nodes that run them: an upgrade from
  a v0.15 image to an image of the new release does not run.
- No tool converts the files. Set the fleet up again: write new fleet documents, generate a new
  secrets file with `chalkctl gen secrets`, build the images from the new release, and install
  every node with `chalkctl install`, as the [Quick start](quick-start.md) does.

```console
$ chalkctl gen secrets --recipient age1…
$ chalkctl install node1 --fingerprint 9f86…
```

Kubernetes and router images stay on chalkos v0.15, with the chalkctl of v0.15, until
[chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) and
[chalkos-router](https://github.com/chalkos-dev/chalkos-router) publish their own releases built on
the new chalkos. Keep the v0.15 chalkctl and secrets file for those fleets beside the new ones; the
two releases share no files.

## Download chalkctl and the installer

Download chalkctl, the checksums and the signature bundles from the release, and check each file
against `SHA256SUMS`:

<!-- x-release-please-start-version -->
```sh
release=https://github.com/chalkos-dev/chalkos/releases/download/v0.19.1
curl -fL -O "$release/chalkctl-linux-amd64" -O "$release/chalkctl-linux-amd64.sigstore.json" \
  -O "$release/SHA256SUMS" -O "$release/SHA256SUMS.sigstore.json"
sha256sum --check --ignore-missing SHA256SUMS
```
<!-- x-release-please-end -->

`sha256sum` prints `chalkctl-linux-amd64: OK`. Check that the release workflow signed the
checksums and the program:

```sh
for file in SHA256SUMS chalkctl-linux-amd64; do
  cosign verify-blob "$file" --bundle "$file.sigstore.json" \
    --certificate-identity https://github.com/chalkos-dev/chalkos/.github/workflows/release.yml@refs/heads/main \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com
done
gh attestation verify chalkctl-linux-amd64 --repo chalkos-dev/chalkos
```

Install the program as `chalkctl` on the `PATH`. It reads and writes the ESP of an image itself
and runs no other program:

```sh
install -m 0755 chalkctl-linux-amd64 ~/.local/bin/chalkctl
chalkctl version
```

`chalkctl version` prints the release's version and the commit it was built from. chalkbuild
downloads and checks the same way. Like chalkctl, it is a static binary that runs no other
program, `chalkbuild sign` included.

The installer downloads and checks the same way, as `chalkos-installer.iso` or
`chalkos-installer.raw.zst`. Decompress the raw image before writing it to a disk:

```sh
zstd -d chalkos-installer.raw.zst
```

[Install a node](../operate/install.md) boots a machine from the installer. The release's installer
has no OS CA; a cluster that needs one builds its own installer with `mkImages`.

--8<-- "docs/includes/no-os-ca.md"

## Fetch and verify an SBOM

A software bill of materials (SBOM) lists what a program is made of. chalkctl and chalkbuild each
have an SBOM in [CycloneDX](https://cyclonedx.org/) JSON, which lists the Go modules linked into
the binary with their versions and licences. A release publishes each SBOM in two places:

- As release assets, `chalkctl-linux-amd64.cdx.json` and `chalkbuild-linux-amd64.cdx.json`.
  `SHA256SUMS` lists them, and each has a `.sigstore.json` bundle, like the other assets.
- As a GitHub attestation of the binary with the predicate type `https://cyclonedx.org/bom`.

The GitHub CLI checks the attestation of the binary that you downloaded:

```sh
gh attestation verify chalkctl-linux-amd64 --repo chalkos-dev/chalkos \
  --predicate-type https://cyclonedx.org/bom
```

To take an SBOM from the release's assets instead, download it with `SHA256SUMS` and the bundles,
and check it as you would chalkctl:

<!-- x-release-please-start-version -->
```sh
release=https://github.com/chalkos-dev/chalkos/releases/download/v0.19.1
curl -fL -O "$release/chalkctl-linux-amd64.cdx.json" -O "$release/chalkctl-linux-amd64.cdx.json.sigstore.json" \
  -O "$release/SHA256SUMS" -O "$release/SHA256SUMS.sigstore.json"
sha256sum --check --ignore-missing SHA256SUMS
cosign verify-blob chalkctl-linux-amd64.cdx.json --bundle chalkctl-linux-amd64.cdx.json.sigstore.json \
  --certificate-identity https://github.com/chalkos-dev/chalkos/.github/workflows/release.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```
<!-- x-release-please-end -->

List the Go modules of the program with their versions:

```sh
jq -r '.components[] | [.name, .version] | @tsv' chalkctl-linux-amd64.cdx.json
```

An image you build has an SBOM in [SPDX](https://spdx.dev/) 2.3 JSON as its `sbom` attribute,
which lists each package of the image's NixOS system with its version and licence.
[Inspect what an image contains](../build/add-software.md#inspect-what-an-image-contains) builds
it, and [Release your own images](../guides/release-your-images.md) attaches it to the images a
fleet publishes.

## Licences and source

chalkos is licensed under the Apache License 2.0. The installer, and the images built with
chalkos, also contain third-party free software, such as the Linux kernel, systemd and the GNU C
Library, each under its own licence, among them the GNU GPL, the GNU LGPL and the MIT licence. An
image's SBOM lists its packages with their licences and the URLs of their source, as
[Fetch and verify an SBOM](#fetch-and-verify-an-sbom) describes.

The release's `flake.lock` fixes the corresponding source of every component, including the
patches that nixpkgs applies, and Nix fetches it from the components' upstreams or from the
mirrors `cache.nixos.org` and `tarballs.nixos.org`. To copy chalkos's source and every flake
input of a release, nixpkgs with its build instructions and patches included, to the Nix store:

```sh
nix flake archive github:chalkos-dev/chalkos/vX.Y.Z
```

To fetch the upstream source of one component, such as util-linux, from the nixpkgs the release
locks:

```sh
nix build --inputs-from github:chalkos-dev/chalkos/vX.Y.Z nixpkgs#util-linux.src
```

For three years after each release, the project also provides the complete corresponding source
of that release's third-party components to anyone who asks for it in an
[issue](https://github.com/chalkos-dev/chalkos/issues). The repository's
[`NOTICE`](https://github.com/chalkos-dev/chalkos/blob/main/NOTICE) file has the full
statement.

## Check that it worked

`cosign verify-blob` prints `Verified OK`, `gh attestation verify` prints that the verification
succeeded, and `chalkctl version` prints the release's version. A fetched SBOM is JSON whose
`bomFormat` is `CycloneDX`.

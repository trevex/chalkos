# chalkos

[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/chalkos-dev/chalkos/badge)](https://scorecard.dev/viewer/?uri=github.com/chalkos-dev/chalkos)

chalkos builds API-driven, immutable Linux distributions from NixOS modules. Nodes boot a
read-only image, have no logins and no shell, and are managed through an API over mutual TLS. A
Nix flake lists the images; each image carries the schemas of the config it accepts, so chalkctl
checks a node's YAML against the exact image the node runs before it sends anything. Nodes keep
their state on encrypted partitions sealed to the TPM, upgrade between A/B slots, and fall back to
the image before when a new one does not boot healthy.

chalkos is before 1.0; its options, commands and node API still change between releases.

Documentation: https://chalkos.dev/

## Try it

On an x86-64 Linux machine with Nix, flakes and `/dev/kvm`, the
[quick start](https://chalkos.dev/get-started/quick-start/) builds an image from a flake of your
own and installs it on a QEMU virtual machine with chalklab. With its `flake.nix`, cluster files
and lab file in a git repository, three commands run the node:

<!-- x-release-please-start-version -->
```sh
nix shell github:chalkos-dev/chalkos/v0.34.0#chalkctl \
  github:chalkos-dev/chalkos/v0.34.0#chalklab
chalkctl gen secrets --cluster quickstart --plaintext
nix build .#node-kvm -o images/node-kvm && chalklab create
```
<!-- x-release-please-end -->

> [!NOTE]
> The quick start keeps the secrets file in plain text for simplicity. The file holds the
> cluster's private keys, so a real deployment encrypts it with age or SOPS, as
> [Manage secrets](https://chalkos.dev/operate/secrets/) describes.

The Kubernetes and router flavors are distributions built with chalkos:
[k8s.chalkos.dev](https://k8s.chalkos.dev/) and [router.chalkos.dev](https://router.chalkos.dev/).
The [chalkos controller](https://controller.chalkos.dev/) runs clusters from Kubernetes.

## Releases

release-please cuts the releases from the Conventional Commits on main. Each release publishes
chalkctl, chalkbuild and the installer, with their checksums, cosign signature bundles, provenance
attestations and SBOMs. Verify a download:

```sh
cosign verify-blob chalkctl-linux-amd64 --bundle chalkctl-linux-amd64.sigstore.json \
  --certificate-identity https://github.com/chalkos-dev/chalkos/.github/workflows/release.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify chalkctl-linux-amd64 --repo chalkos-dev/chalkos
```

[Releases](https://chalkos.dev/get-started/releases/) lists every asset and how to verify each.

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) sets up the development shell, runs the tests and says how to
commit a change. Report a vulnerability privately, as [SECURITY.md](SECURITY.md) describes, never
in a public issue.

## Licence

chalkos is licensed under the [Apache License 2.0](LICENSE). The images and the installer of a
release also contain third-party software, each component under its own licence; [NOTICE](NOTICE)
says where to get their source.

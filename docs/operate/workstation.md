---
title: "Set up your workstation"
description: "Get chalkctl, lay out the repository, generate the cluster's secrets and pick each command's credentials"
---

# Set up your workstation

This page is for an operator who prepares the machine they run chalkctl on. At the end you have
chalkctl, a repository that holds the cluster files and config files, the
encrypted cluster secrets, and a client file for everyday commands. You also know which
credential each command needs.

## Before you begin

You need an x86-64 Linux machine with curl and cosign to download and check chalkctl, or Nix with
flakes enabled to run it from the chalkos flake.

[Manage secrets](secrets.md) covers the keys you need to encrypt and back up the cluster's secrets.

The images come from an image author, who builds them with Nix as
[Your first image flake](../build/first-image.md) shows. chalkctl needs the image directories the
builds write, and no Nix. Without an image author, build the images yourself, as the
[quick start](../get-started/quick-start.md) does for one node.

!!! note "If you are both operator and image author"

    The operator pages hand these edits of the cluster's `flake.nix` to the image author. Each is a
    line or two of Nix:

    - `bootstrapCA = ./bootstrap/bootstrap-ca.pem;` in the arguments of `mkImages` limits who
      installs the images and the installer, as [Bootstrap CA](bootstrap-ca.md#build-the-images-with-it)
      shows.
    - An image with `platform = "kvm";` runs the nodes as virtual machines, as
      [List the images](../build/images-and-platforms.md#list-the-images) shows.
    - `chalkos.debug.tools = true;` in an image's modules adds a shell and common tools for
      diagnosing a node, as [Add the debug tools](../build/add-software.md#add-the-debug-tools)
      shows.

## Get chalkctl

Take chalkctl from the chalkos release your images are built with, because before 1.0 its commands and
node API change between releases. In the commands below, `<tag>` is that release, the one the
image author's `flake.nix` names in its `chalkos` input.

chalkctl compares its release with that of chalkd on each node whose information it reads, and
warns once per command when they differ, as during an upgrade of the cluster's image:
`chalkctl: warning: node1 runs chalkd <old>, this chalkctl is <new>; use the chalkctl of the node's release`.
It warns and goes on. A call that the node answers with `unimplemented` adds the same hint.

### Download it from the release

Each release publishes chalkctl as `chalkctl-linux-amd64`, a static program that runs no other
program. Download it, the checksums and the signature bundles, and check the program against
`SHA256SUMS`:

```sh
release=https://github.com/chalkos-dev/chalkos/releases/download/<tag>
curl -fL -O "$release/chalkctl-linux-amd64" -O "$release/chalkctl-linux-amd64.sigstore.json" \
  -O "$release/SHA256SUMS" -O "$release/SHA256SUMS.sigstore.json"
sha256sum --check --ignore-missing SHA256SUMS
```

`sha256sum` prints `chalkctl-linux-amd64: OK`. Check with cosign that the release workflow signed
the checksums and the program:

```sh
for file in SHA256SUMS chalkctl-linux-amd64; do
  cosign verify-blob "$file" --bundle "$file.sigstore.json" \
    --certificate-identity https://github.com/chalkos-dev/chalkos/.github/workflows/release.yml@refs/heads/main \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com
done
```

Install the program as `chalkctl` on the `PATH`:

```sh
install -m 0755 chalkctl-linux-amd64 ~/.local/bin/chalkctl
chalkctl version
```

[Download chalkctl and the installer](../get-started/releases.md#download-chalkctl-and-the-installer)
also verifies the program's build attestation and downloads chalkbuild and the installer.

### Run it from the chalkos flake

With Nix, chalkctl is the package `chalkctl` of the chalkos flake, built for `x86_64-linux`. Run
it from a shell that has it on the `PATH`:

```sh
nix shell github:chalkos-dev/chalkos/<tag>#chalkctl
chalkctl --help
```

A cluster's flake can add chalkctl to its development shell instead, as the flake of the
[quick start](../get-started/quick-start.md) does, so that `nix develop` gives the chalkctl of the
pinned release.

## Lay out the repository

A cluster lives in one repository. The examples of these pages use a site of three bare-metal
servers, `node1` to `node3`. Its repository looks like this once its image and installer are built
and its secrets are generated:

```text
cluster/
├── .gitignore         keeps images/, the installer, the bootstrap client and result links out of git
├── flake.nix          the image author's flake, which builds the image and the installer
├── flake.lock         the chalkos revision the flake pins
├── chalkos.yaml       the cluster files
├── cluster/           config files every node gets
│   └── cluster.yaml
├── nodes/             each node's own config file
│   ├── node1.yaml
│   ├── node2.yaml
│   └── node3.yaml
├── images/            image directories, outside git
│   └── node-metal     the build, which nix build links here
├── installer          the installer's build, outside git
├── bootstrap/         the images' Bootstrap CA: bootstrap-ca.pem and its key, bootstrap-ca.key.age
├── site-installer.pem the cluster's bootstrap client, outside git
├── site.age           the secrets file, encrypted with age
└── site.pub.json      the public half of the secrets file
```

A repository of several clusters adds directories of its own, such as one per cluster with its own images and
secrets file.

The cluster files, `chalkos.yaml`, names the cluster's nodes, the address chalkctl reaches each
at, the image each runs and the config files each gets:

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
  # Presented to a machine whose image carries the Bootstrap CA that issued it.
  bootstrapClients:
    - file: {path: site-installer.pem}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: servers}
spec:
  clusterRef: {name: site}
  imageName: node-metal
  machines:
    node1: {address: 192.168.1.11, files: [nodes/node1.yaml]}
    node2: {address: 192.168.1.12, files: [nodes/node2.yaml]}
    node3: {address: 192.168.1.13, files: [nodes/node3.yaml]}
```

The Cluster names no flavor, so its nodes run images without one.

chalkctl reads `chalkos.yaml` in the current directory, so you run chalkctl from the repository's
root. [Cluster files](cluster-files.md) covers the cluster files, `--file`, several clusters and
`-c`, and [Write a node's config](node-config.md) the files they name.

`images/` holds the image directories. `nix build` links a build there, and
`chalkbuild sign` writes a signed copy beside it, such as `images/node-metal-signed`, for nodes
that enforce Secure Boot. Both are outside git: the repository's `.gitignore` lists `images/`, and
`site-installer.pem`, which holds a private key.

Commit the cluster files, the config files, `site.pub.json` and `bootstrap/`. A flake that names
`bootstrap/bootstrap-ca.pem` in `bootstrapCA` reads it, and a flake sees only the files git tracks.
`bootstrap-ca.key.age` is encrypted, so it may be committed, or kept offline with the image
author.
`site.age` may be committed too, as the next section explains.

## Generate the cluster's secrets with age

[`chalkctl gen secrets`](../reference/cli/chalkctl_gen_secrets.md) writes the secrets file,
of the cluster `--cluster` names, encrypted with age to each recipient, and its public half,
`site.pub.json`:

```console
$ chalkctl gen secrets --cluster site --recipient "$(cat ~/.ssh/id_ed25519.pub)"
encrypted site.age to ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKMcR1DCFPGSdWXphQ3We8UmkMp2KdufUzVxxC6Hvo9k alice@workstation
wrote site.age: cluster site, cluster CA chalkos cluster CA site 2026-12 (sha256:77ef09a1…)
wrote site.pub.json
```

[Manage secrets](secrets.md#generate-a-clusters-secrets-with-age) adds an offline backup
recipient, covers [generation with SOPS](secrets.md#generate-a-clusters-secrets-with-sops),
and shows how to keep the services' own secrets in
[`Secret` documents](secrets.md#keep-the-services-secrets-in-secret-documents).

## Give the images a Bootstrap CA

The images' Bootstrap CA decides who may install a machine. The image author creates one with
`chalkbuild bootstrap-ca new` and issues the cluster a bootstrap client of it, which
`spec.bootstrapClients` names, as the Cluster above does. [Bootstrap CA](bootstrap-ca.md) walks
through the choice, the commands and the install.

## Issue a client file

A client file holds a certificate of one role, its key and the cluster CA. It lets you run the
everyday commands without the secrets file. `chalkctl client new` issues one from the secrets file
into a context, which chalkctl reads it from:

```console
$ chalkctl client new --name alice --role operator --secrets=site.age
context site: client alice with the operator role, expires on 2027-01-21; site is the current context
```

Without `--out` or `--certs-dir`, the client goes into the context named after the cluster, or the
context in effect when it is of the cluster, as `clients/<context>.json` beside
`$XDG_CONFIG_HOME/chalkos/config.yaml`, with mode 0600. `chalkctl client new --context site`
reissues it later with the same name and role.
[Client files](client-files.md) covers the roles, files for other people, and taking access away.

## Pass the secrets file or a client file

Pass the secrets file with `--secrets` to the commands that issue certificates or deliver keys and
config: `install`, `config apply`, `client new`, `recovery-key`, `node renew` and `rotate`. Run the others with a client file of a high enough role, or with the secrets file,
which counts as admin. The examples of these pages pass `--secrets` only where a command needs the
secrets file or the admin role, and leave it off the commands your client file runs.
[Commands](../reference/access.md#commands) lists the credential each command needs. A command
that needs the secrets file says so when `--secrets` is missing.

[Manage secrets](secrets.md#read-the-secrets-file) lists the supported file formats
and provider URIs, and [Client files](client-files.md#choose-which-client-file-chalkctl-uses) the
order in which chalkctl looks for a client file.

`chalkctl upgrade` with an operator client file sends no config, and each node gives the new image
its pending config, else carries its own config over, as
[Operator upgrades carry no config](../how-it-works/node/upgrades.md#operator-upgrades-carry-no-config)
explains.

chalkd on each node enforces the roles. A call that the role does not allow fails
with a message that names the role it needs, such as
`/chalkos.node.v1.NodeService/Reboot needs the operator role`.
[Roles and credentials](../reference/access.md#methods) lists the role each method needs.

## Where chalkctl keeps flavor descriptors

chalkctl keeps the orchestration descriptor of every image it reads under
`$XDG_CACHE_HOME/chalkos/descriptors`, else `~/.cache/chalkos/descriptors`, by the descriptor's
digest. The help and completion read the cache to list the commands of the flavors of images in a
registry, so they work offline. Deleting the directory is safe: chalkctl writes it again the next
time it reads an image.

## Back up what you cannot rebuild

Some files exist only where you keep them: the secrets file and its recipients' keys, the Secure
Boot keys, the repository and the previous image.
[Back up what you cannot rebuild](recurring-tasks.md#back-up-what-you-cannot-rebuild) lists them.

## Check that it worked

`chalkctl validate` reads the cluster files, the config files and the image directories without
connecting to the nodes. Provider-backed service secrets require their provider's keys. Build
the image named by the cluster files, then run the command in the repository's root.

```sh
chalkctl validate
```

It prints a line per node, as [Write a node's config](node-config.md#check-that-it-worked) shows.
The lines show that chalkctl runs, finds the cluster files and reads the image directory. The
repository then holds your encrypted cluster secrets file and `site.pub.json`. Your client file
lives in the context `site`, in `~/.config/chalkos/clients/site.json`, and
[Contexts](contexts.md) switches between the clusters you work on.

If `validate` cannot open `chalkos.yaml`, run it in the repository's root, or name the cluster
files with `--file` or a context. If a command says that `no usable age identity
was found`, pass the key the secrets file or the age source was encrypted to with `--identity`, or
put it where [SOPS finds age identities](https://getsops.io/docs/usage/identities/age/), such as
`~/.config/sops/age/keys.txt`.

## What next

- [Write a node's config](node-config.md) describes the cluster files and the config documents of
  each node.
- [Install a node](install.md) installs the first node.
- [Security model](../how-it-works/node/security.md) explains the CAs, the roles and how a node
  in maintenance mode is trusted.

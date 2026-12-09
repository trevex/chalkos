---
title: "Quick start"
description: "Build a flavorless chalkos image with mkImages, install it on a QEMU virtual machine with chalklab and chalkctl, and change its config"
---

# Quick start

This tutorial builds one chalkos image from a flake of your own, installs it on a node that runs
as a QEMU virtual machine on your machine, changes the node's config and removes the node again.
The image carries no flavor: it is chalkos's base, which boots, takes its network, disks and time
servers from config and serves the node API. chalklab runs the virtual machine with UEFI firmware,
Secure Boot and a TPM, and installs the node with `chalkctl install`, so the node goes through the
same install as a real machine.

A release of chalkos publishes no node images, so the first build takes a while: Nix builds the
image or fetches its parts from the binary cache. The node runs within a few minutes after that.

## Before you begin

You need:

- an x86-64 Linux machine with [Nix](https://nixos.org/download/) and flakes enabled;
- read and write access to `/dev/kvm`, which most distributions give to members of the `kvm`
  group;
- about 2 GiB of free memory for the virtual machine, and about 15 GiB of free disk for
  `/nix/store` and the lab;
- git.

You do not need root. [Requirements](requirements.md#lab-host) lists the details.

## Terms you meet on this page

| Term | Meaning |
| --- | --- |
| image | A disk image that Nix builds from NixOS modules, with a read-only store and the schemas of the config it accepts. Its root hash identifies it. |
| cluster files | `chalkos.yaml`: the images, clusters and nodes chalkctl knows, with the address of each node and the files of its config. |
| secrets file | The file that holds a cluster's CA, its node issuer and every other key of the cluster, written once by `chalkctl gen secrets`. |
| cluster CA | The CA of the node API, one per cluster. chalkd and chalkctl trust only certificates that chain to it. |
| client file | A certificate of one role and its key, which lets chalkctl reach nodes without the secrets file. |
| maintenance mode | The mode chalkd runs in before a node is installed. It prints its certificate's fingerprint on the console. |

The [glossary](../reference/glossary.md) defines every other term.

## Write the flake

Create a directory and a git repository for the node's files. Nix evaluates a flake from the files
git tracks, so every file you add must be added to git before a build reads it:

```sh
mkdir quickstart && cd quickstart
git init
```

The flake calls `chalkos.lib.mkImages` with one image, `node-kvm`, for the `kvm` platform, which
writes its console to the serial port and runs the QEMU guest agent. The image lists no modules of
its own, so it runs chalkos's base alone:

<!-- x-release-please-start-version -->
```nix title="flake.nix"
{
  inputs.chalkos.url = "github:chalkos-dev/chalkos/v0.28.0";

  outputs =
    { self, chalkos, ... }:
    let
      system = "x86_64-linux";
      pkgs = chalkos.inputs.nixpkgs.legacyPackages.${system};
      images = chalkos.lib.mkImages {
        # The cluster CA of the secrets file is the Bootstrap CA: in maintenance mode, the
        # image accepts only the clients it issued.
        bootstrapCA = ./bootstrap-ca.pem;
        # The commit the image is built from, which chalkctl shows beside its root hash.
        revision = self.rev or self.dirtyRev or null;
        images = [
          {
            name = "node-kvm";
            platform = "kvm";
          }
        ];
      };
    in
    {
      packages.${system}.node-kvm = images.node-kvm;

      # nix develop: chalklab and chalkctl of the chalkos this flake pins, and jq.
      devShells.${system}.default = pkgs.mkShellNoCC {
        packages = [
          chalkos.packages.${system}.chalklab
          chalkos.packages.${system}.chalkctl
          pkgs.jq
        ];
      };
    };
}
```
<!-- x-release-please-end -->

`flake.lock`, which the first evaluation writes, pins the chalkos version, so the image and the
tools change only when the lock file or the flake changes. An image has no version of its own: the
root hash of its store identifies it. [Your first image flake](../build/first-image.md) explains
each argument of `mkImages` and what else it returns.

## Write the cluster files and the node's config

The cluster files name the image, a cluster and its node `node1`, the address chalkctl reaches
the node at, the files of its config and the cluster's secrets file, which a later step writes.
The cluster names no flavor, because its image carries none:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: quickstart}
spec:
  images:
    # nix build .#node-kvm -o images/node-kvm puts the image here.
    node-kvm: {source: {directory: images/node-kvm}}
  files: [cluster/*.yaml]
  # chalkctl gen secrets writes it below; chalklab installs the node with it.
  secrets: {file: {path: quickstart.json}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: vms}
spec:
  clusterRef: {name: quickstart}
  imageName: node-kvm
  machines:
    node1: {address: 192.168.123.11, files: [nodes/node1.yaml]}
```

The node's own file says which disk holds its system and gives it an address on the lab network, a
private network that chalklab runs between its virtual machines. A virtual machine's disk is
`/dev/vda`, and the `Network` document matches the network card by its MAC address:

```yaml title="nodes/node1.yaml"
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec:
  disk: {path: /dev/vda}
---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-lab}
spec:
  match: {macAddress: "52:54:00:7b:00:11"}
  network: {address: [192.168.123.11/24]}
```

`cluster/` stays empty for now; the last part of this tutorial adds a file to it. The lab file
names the node chalklab runs and gives its card on the lab network the MAC address that the
`Network` document matches:

```yaml title="chalklab.yaml"
apiVersion: chalklab.chalkos.dev/v1alpha1
kind: Lab
metadata: {name: quickstart}
spec:
  file: ./chalkos.yaml
  nodes:
    node1: {mac: "52:54:00:7b:00:11"}
```

chalklab gives the virtual machine 2048 MiB of memory, 2 CPUs and one 16 GiB disk unless the lab
file says otherwise. Keep the secrets and the build's links out of git, then add the files:

```sh
mkdir cluster
printf '%s\n' quickstart.json images/ runs/ > .gitignore
git add .
```

## Enter the development shell

The flake's development shell has chalklab and chalkctl of the chalkos version the flake pins,
and jq:

```sh
nix develop
```

Run every later command of this tutorial in this shell.

## Generate the secrets

[`chalkctl gen secrets`](../reference/cli/chalkctl_gen_secrets.md) writes the cluster's secrets
once: the cluster CA, the cluster's node issuer, and the secret that recovery keys derive from:

```console
$ chalkctl gen secrets --cluster quickstart --plaintext
quickstart: the image node-kvm is not built yet; run chalkctl secrets sync --cluster quickstart once it is
wrote quickstart.json: cluster quickstart, cluster CA chalkos cluster CA quickstart 2026-12 (sha256:77ef09a1…)
wrote quickstart.pub.json
warning: quickstart.json holds the cluster's secrets unencrypted; protect it by other means, for example keep it out of version control with a .gitignore entry
```

`quickstart.json` holds every secret in plain text, including the cluster CA's key, which grants
admin access to every node of the cluster; `.gitignore` keeps it out of git. A real cluster
encrypts its secrets with age: `--recipient` in place of `--plaintext` writes `quickstart.age`,
which can live in the repository. `quickstart.pub.json` is the public part. The flake makes the
cluster CA's certificate from it the image's Bootstrap CA, so the cluster's admin certificate
installs the image. That is the short path for a lab: a rotation of the cluster CA would need the
image built again. A real cluster gives its images a Bootstrap CA of their own with `chalkbuild
bootstrap-ca new`, as [The Bootstrap CA in the images](decisions.md#the-bootstrap-ca-in-the-images)
explains. Extract the certificate and add both files to git:

```sh
jq -r '.ca[0]' quickstart.pub.json > bootstrap-ca.pem
git add quickstart.pub.json bootstrap-ca.pem
```

## Build the image

Build the image and link it where the cluster files look for it:

```console
$ nix build .#node-kvm -o images/node-kvm
$ ls images/node-kvm
chalkos.raw
facts
metadata.json
repart.d
repart-output.json
schemas
```

`chalkos.raw` is the disk image, `schemas` holds the JSON Schema of each config kind the image
accepts, and `metadata.json` names its root hash, platform and the Bootstrap CA it was built with.
[Image and partition layout](../reference/image-layout.md#outputs-of-an-image-build) lists every
file.

An image declares the keys and certificates its flavor needs, and `gen secrets` could not read the
declarations before the build. Sync the secrets file with the built image. An image without a
flavor declares nothing, so the command adds nothing here, but it is the step to remember once an
image carries a flavor:

```sh
chalkctl secrets sync --secrets=quickstart.json --cluster quickstart
```

## Check the config against the image

[`chalkctl validate`](../reference/cli/chalkctl_validate.md) checks the node's config against the
schemas of the image the cluster files name, without a node:

```console
$ chalkctl validate
node1: valid for the image node-kvm (node-kvm on kvm, root hash <root hash>), config <config version>
```

A misspelled field or a document of a kind the image does not declare fails here, with the file,
the document and the field.

## Install the node

[`chalklab create`](../reference/cli/chalklab_create.md) starts the virtual machine and installs
the node. It reads `chalklab.yaml`, the cluster files it names and the secrets file that the
Cluster names in `spec.secrets`:

```console
$ chalklab create
creating the lab's Secure Boot keys in /home/alice/.local/state/chalklab/quickstart/keys
copying the image of node1 from /home/alice/quickstart/images/node-kvm
starting node1
waiting for node1 to come up in maintenance mode
node1 runs in maintenance mode with the certificate fingerprint ce61718d04526692d2b5112b38c7f6e272adc15fff22110409d5fab0a43e2ca2
installing node1 in place
node1 is installed and reboots
...

the lab quickstart runs node1; next:
  export CHALKOSCONFIG=/home/alice/.local/state/chalklab/quickstart/chalkctl.json
  export CHALKOSFILE=/home/alice/.local/state/chalklab/quickstart/chalkos.yaml
  chalkctl status node1
  chalklab status
  chalklab destroy
The lab's cluster files name unsigned images, which its firmware refuses; upgrade with a
copy signed by the lab's db key:
  chalklab sign <image dir> --out <signed dir>
  chalkctl upgrade --image <signed dir>
```

The output follows the life of a node:

1. chalklab creates Secure Boot keys for this lab, enrols them in the virtual machine's firmware,
   and signs a copy of the image with them, which becomes the node's disk. It writes an admin
   client file, `chalkctl.json`, and the lab's cluster files, `chalkos.yaml` in the lab's state.
2. The virtual machine boots the image in maintenance mode, where chalkd prints its certificate's
   fingerprint on the serial console. The image trusts the cluster CA in `bootstrap-ca.pem`, so
   chalkd accepts only clients of this cluster.
3. chalklab reads the fingerprint from the console and runs `chalkctl install --fingerprint`, so
   chalkctl talks only to that chalkd. The install creates the node's encrypted STATE and VAR
   partitions, sealed to its TPM, writes its config and certificates, and reboots it.

The lab keeps its state, the disk, keys and logs in `~/.local/state/chalklab/quickstart`, after the
lab file's `metadata.name`, or under `$XDG_STATE_HOME/chalklab` when that variable is set. A
supervisor process keeps the virtual machine running after the command returns.

The virtual machine has two network cards. One is on the lab network, with the address of the
node's `Network` document. Your machine is not on that network, so the other card, on QEMU's
user-mode network, carries chalkd's port, which chalklab forwards from `127.0.0.1` on your machine.
The lab's cluster files are a copy of yours that names the node at that forwarded port. Their
file paths are absolute, so an edit of `nodes/` or `cluster/` in this directory reaches both.

On a real machine, the same install happens with `chalkctl install` against the machine's address,
after it booted the installer or a disk written with the image, as
[Install a node](../operate/install.md) and
[Install a node in a VM](../operate/install-vm.md) describe.

## Look at the node

The node has no SSH and no login. chalkctl talks to chalkd on the node over mutual TLS instead.
Export the client file and the lab's cluster files, as `chalklab create` printed. chalkctl reads
the client file that `$CHALKOSCONFIG` names when a command passes neither `--config` nor
`--secrets`, and the cluster files that `$CHALKOSFILE` names when it passes no `--file`:

```sh
export CHALKOSCONFIG=~/.local/state/chalklab/quickstart/chalkctl.json
export CHALKOSFILE=~/.local/state/chalklab/quickstart/chalkos.yaml
```

[`chalkctl status`](../reference/cli/chalkctl_status.md) shows what the node runs:

```console
$ chalkctl status node1
node1: healthy
config <config version> (the cluster files')
platform kvm (the cluster files')
image <root hash>, booted from chalkos_1.efi
...
```

Three lines matter at first:

- `config ... (the cluster files')`: the node runs the config the cluster files give it.
- `platform kvm`: the node runs an image built for virtual machines.
- `image ..., booted from chalkos_1.efi`: the node runs the image whose root hash begins with the
  hash that `chalkctl validate` printed, from its first boot entry.

The lines below list the node's volumes, the files it renders from its config, its certificates,
the CAs it trusts and its clock. [Status, logs and the console](../operate/status-and-logs.md)
explains each of them.

[`chalklab status`](../reference/cli/chalklab_status.md) shows the lab itself: the virtual
machine, its forwarded port, its console log and the lab's files.
[`chalklab console`](../reference/cli/chalklab_console.md) prints the node's serial console, where
the firmware, the kernel and chalkd write, and follows it until you press Ctrl+C.

## Change the node's config

A node's config is the YAML of its files, which changes without a new image.
[`chalkctl config apply`](../reference/cli/chalkctl_config_apply.md) delivers it to a running
node, which applies it in place; `chalkctl apply` is its short form. Add a file to `cluster/` that
gives every node of the cluster another time server:

```yaml title="cluster/time.yaml"
apiVersion: time.chalkos.dev/v1alpha1
kind: TimeSync
metadata: {name: default}
spec:
  servers:
    - host: time.cloudflare.com
```

Check the config against the image, preview the delivery with `--diff`, and deliver it. Delivering
config needs the secrets file, which `--secrets` names; a client file does not suffice:

```console
$ git add cluster/time.yaml
$ chalkctl validate
node1: valid for the image node-kvm (node-kvm on kvm, root hash <root hash>), config <new config version>
$ chalkctl apply node1 --secrets=quickstart.json --diff
node1: config 1 added, 0 removed, 0 changed
+ TimeSync "default"
$ chalkctl apply node1 --secrets=quickstart.json
node1: config 1 added, 0 removed, 0 changed
node1 runs config <new config version>
```

chalkctl checks the config against the image's schemas, and the node checks it again with the
image's rules and renderers before it changes anything. The node then renders chrony's sources and
reloads chrony; a delivery that restarts a unit prints one line per restart. The last line names
the config version the node runs, which `chalkctl status` now shows as the cluster files'.

## Check that it worked

`chalkctl status` shows that the node takes its time from `time.cloudflare.com`:

```console
$ chalkctl status node1
...
time: synchronised to 162.159.200.1, offset +0.000000 s
```

## Remove the lab

[`chalklab destroy`](../reference/cli/chalklab_destroy.md) stops the virtual machine and removes
the lab's state, including its disk and its keys:

```console
$ chalklab destroy
removed the lab in /home/alice/.local/state/chalklab/quickstart
```

The exported variables still name the removed lab's files, so clear them before chalkctl reads
other cluster files:

```sh
unset CHALKOSCONFIG CHALKOSFILE
```

## What next

- [Your first extension](../build/first-extension.md) adds a config kind of your own to the image,
  and [Upgrade a lab to a new image](../build/upgrade-the-lab.md) rolls a new build out to the
  lab's nodes.
- [Orchestrate a flavor](../build/orchestrate-a-flavor.md) gives an image a flavor of its own, with
  hooks that chalkctl and the controller call around upgrades and config changes.
- [Requirements](requirements.md) and [Decisions before you install](decisions.md) prepare an
  install on real machines.
- [What is chalkos](what-is-chalkos.md) explains the model behind each step.

Kubernetes and router distributions built with chalkos live in
[chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) and
[chalkos-router](https://github.com/chalkos-dev/chalkos-router), each with labs of its own.

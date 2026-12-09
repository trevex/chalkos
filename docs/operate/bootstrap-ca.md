---
title: "Bootstrap CA"
description: "Decide who may install a machine: create a Bootstrap CA, build the images with it, issue each cluster a bootstrap client and install with it, or use the cluster CA instead"
---

# Bootstrap CA

This page is for an operator and an image author who decide who may install a machine. A machine
that waits for its install runs chalkd in maintenance mode, and chalkd there accepts only clients
with a certificate from the images' Bootstrap CA. At the end, the images carry a Bootstrap CA, the
cluster holds a bootstrap client of it, and `chalkctl install` presents that client.

The Bootstrap CA plays no part once a node is installed. The install gives the node its cluster
CA, and an installed node trusts that CA alone, whichever image it runs. The Bootstrap CA gates
maintenance mode only: the install, `chalkctl disks`, and the diagnostics, reboots and Secure Boot
enrolment of a machine that waits for its install.

In short:

```sh
chalkbuild bootstrap-ca new --name "site bootstrap 2027" --out bootstrap --recipient age1qyqs…
chalkbuild bootstrap-ca client --ca bootstrap/bootstrap-ca.pem --ca-key bootstrap/bootstrap-ca.key.age \
  --name site-installer --out site-installer.pem
chalkctl install node1 --secrets=site.age --address=<address> --fingerprint=<fingerprint>
```

## Before you begin

You need chalkbuild, which the chalkos flake's development shell carries, and an age key or an SSH
key to encrypt the CA's key to. The image author needs the cluster's flake, as
[Your first image flake](../build/first-image.md) shows.

## Choose a Bootstrap CA

An image carries one of three things in `bootstrapCA`:

| Choice | Who may install | When the cluster CA rotates |
| --- | --- | --- |
| A Bootstrap CA of its own, from `chalkbuild bootstrap-ca new` | holders of a bootstrap client of it | nothing changes; the images stay installable |
| The cluster CA's certificate | chalkctl with the cluster's secrets file | the images and the installer need a rebuild before the next install |
| `null`, no Bootstrap CA | anyone on the machine's network | nothing changes |

A Bootstrap CA of its own suits a site whose images serve several clusters or are released from
CI, as [Release your own images](../build/release-your-images.md) does. The cluster CA suits a
single cluster that rebuilds its images often anyway. No Bootstrap CA suits a lab on a private
network, as the [quick start](../get-started/quick-start.md) runs.

--8<-- "docs/includes/no-bootstrap-ca.md"

## Create a Bootstrap CA

[`chalkbuild bootstrap-ca new`](../reference/cli/chalkbuild_bootstrap-ca_new.md) writes the CA's
certificate, `bootstrap-ca.pem`, and its key, `bootstrap-ca.key.age`, encrypted with age to each
`--recipient`:

```console
$ chalkbuild bootstrap-ca new --name "site bootstrap 2027" --out bootstrap --recipient age1qyqs…
wrote bootstrap/bootstrap-ca.pem (site bootstrap 2027, fingerprint ab12cd34…, expires 2037-12-08)
wrote bootstrap/bootstrap-ca.key.age, encrypted to age1qyqs…
$ git add bootstrap
```

The CA is valid for ten years and issues client certificates alone. Keep the key as you keep the
Secure Boot db key: whoever holds it can install any machine that waits on these images.
`bootstrap-ca.key.age` is encrypted, so it may be committed, or kept offline with the image author.

## Build the images with it

The image author names the certificate in the arguments of `mkImages`:

```nix
images = chalkos.lib.mkImages {
  bootstrapCA = ./bootstrap/bootstrap-ca.pem;
  images = [
    { name = "node-metal"; platform = "metal"; modules = [ ./node.nix ]; }
  ];
};
```

Every image and the installer carry it as `/etc/chalkos/bootstrap-ca.pem`, and each image
directory's `metadata.json` names it. The build refuses a file that holds a private key. A file of
several certificates lets the images accept clients of each, which is how a site replaces its
Bootstrap CA: build images with the old and the new certificate until no machine waits on an old
image.

A machine in maintenance mode prints the first eight digits of the CA's fingerprint on its
console, so you can check that it runs an image of this CA.

## Issue each cluster a bootstrap client

A bootstrap client is a certificate of the Bootstrap CA with its key.
[`chalkbuild bootstrap-ca client`](../reference/cli/chalkbuild_bootstrap-ca_client.md) issues one
per cluster, or per team that installs the images:

```console
$ chalkbuild bootstrap-ca client --ca bootstrap/bootstrap-ca.pem --ca-key bootstrap/bootstrap-ca.key.age \
    --name site-installer --out site-installer.pem
wrote site-installer.pem: bootstrap client site-installer of site bootstrap 2027, expires 2027-12-08
```

The client is valid for a year unless `--ttl` says otherwise. The file holds a private key, so keep
it out of git, as the cluster's `.gitignore` does in
[Set up your workstation](workstation.md#lay-out-the-repository).

A node in maintenance mode holds no revocation list, so a leaked client installs machines until it
expires. Give clients a short `--ttl` where you can, such as `--ttl 24h` for a day of installs, and
replace the Bootstrap CA after a leak.

## Name the client in the Cluster

The Cluster's [`spec.bootstrapClients`](../reference/kinds.md#cluster) lists the clients chalkctl
presents:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: site}
spec:
  images:
    node-metal: {source: {directory: images/node-metal}}
  files: [cluster/*.yaml]
  secrets: {file: {path: site.age}}
  bootstrapClients:
    - file: {path: site-installer.pem}
```

A path is relative to the cluster file. An entry with `secretRef` names a `kubernetes.io/tls`
Secret instead, which the [chalkos controller](https://controller.chalkos.dev/) reads and chalkctl
skips.

## Install with the client

`chalkctl install` offers the clients of `spec.bootstrapClients`, then those of
`--bootstrap-client`, and last its admin certificate from the secrets file. The machine's TLS
handshake names the CAs it accepts, so chalkctl presents the first certificate that one of them
issued, and says which:

```console
$ chalkctl install node1 --secrets=site.age --address=<address> --fingerprint=<fingerprint>
chalkctl: node1 accepts installers of the Bootstrap CA site bootstrap 2027: presenting the bootstrap client site-installer (site-installer.pem)
...
node1 is installed and reboots
```

`--bootstrap-client <file>` adds a client for one command:

```sh
chalkctl install node1 --secrets=site.age --bootstrap-client=lab-installer.pem \
  --address=<address> --fingerprint=<fingerprint>
```

Every command that reaches a machine in maintenance mode takes the clients: `chalkctl install`,
`chalkctl disks`, and with `--fingerprint` or `--insecure` also `chalkctl logs`,
`chalkctl node diag`, `chalkctl node reboot` and `chalkctl secureboot enroll`. A machine that
accepts none of them refuses the connection, and chalkctl says to add a client of the machine's
Bootstrap CA to `spec.bootstrapClients` or to pass one with `--bootstrap-client`. An expired client
draws a warning that names `chalkbuild bootstrap-ca client`.

## Use the cluster CA instead

The cluster CA can serve as the Bootstrap CA, which needs no second key. chalkctl installs with an
admin certificate it issues from the secrets file, which the cluster CA signs, so the images accept
it. Extract the certificate from the public half of the secrets file:

```sh
jq -r '.ca[0]' site.pub.json > bootstrap-ca.pem
git add bootstrap-ca.pem
```

```nix
bootstrapCA = ./bootstrap-ca.pem;
```

`chalkctl install` then says `presenting chalkctl's admin certificate of the secrets file`. The
Cluster needs no `bootstrapClients`.

The images hold the cluster CA of the day they were built. After a
[cluster CA rotation](rotations.md#rotate-the-cluster-ca) they refuse the new admin certificate,
so the image author builds every image and the installer again with the new certificate before the
next install. Images that serve several clusters take the CA of each:

```sh
jq -r '.ca[0]' site.pub.json storage.pub.json > bootstrap-ca.pem
```

## Renew a bootstrap client

A bootstrap client expires after a year, and the Bootstrap CA after ten. Issue a new client before
the old one expires, with the same command, into a new file, and point `spec.bootstrapClients` at
it. Installed nodes need nothing: the Bootstrap CA plays no part once a node is installed.

To replace the Bootstrap CA, create a new one in another directory, build the images with both
certificates in one file, issue clients of the new CA, and drop the old certificate once no
machine waits on an older image.

## Check that it worked

The machine's console in maintenance mode names the Bootstrap CA it accepts. `chalkctl install`
names the client it presents on its first line, as above. A machine whose image carries no
Bootstrap CA accepts the admin certificate too, without that line.

## What next

- [Install a node](install.md) installs the first machine.
- [Security model](../how-it-works/node/security.md#a-node-in-maintenance-mode-is-trusted-by-its-fingerprint) explains what a machine in
  maintenance mode lets a client do.
- [`chalkbuild bootstrap-ca`](../reference/cli/chalkbuild_bootstrap-ca.md) lists every flag.

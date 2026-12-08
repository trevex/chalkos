---
title: "Decisions before you install"
description: "The choices that shape a chalkos cluster before its first install, each with its consequence and the page that carries it out"
---

# Decisions before you install

A few choices are hard to change once nodes run. Make them before the first install of a cluster
on your own machines. The [quick start](quick-start.md) makes all of them for you, so you can skip
this page for a lab.

| Decision | Default choice | Changing it later |
| --- | --- | --- |
| The Bootstrap CA in the images and the installer | A Bootstrap CA of its own, from `chalkbuild bootstrap-ca new` | An upgrade moves the nodes to images with another Bootstrap CA or none. |
| Secure Boot or not | Secure Boot | Turning it on for an installed node changes PCR 7, so the node's next boot asks for its recovery key. |
| Secrets file encrypted with age or plaintext | age | A rotation can write a plaintext file encrypted to a new `.age` file. |
| Metal or VM | The machines you have | A node's platform changes only with a reinstall. |

A release of chalkos publishes no node images, so every fleet builds its own with `mkImages`, as
[Your first image flake](../build/first-image.md) describes, and hands them to the nodes from a
directory or from a registry of its own, as [Release your own
images](../guides/release-your-images.md) describes. A flavor, such as a database's or one from
another repository, comes with the image's modules and brings choices of its own.
[chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) and
[chalkos-router](https://github.com/chalkos-dev/chalkos-router), the Kubernetes and router
distributions built with chalkos, document theirs.

## The Bootstrap CA in the images

The Bootstrap CA decides who may install a machine: an image and an installer built with
`bootstrapCA` accept in maintenance mode only clients with a certificate from it. It plays no part
once a node is installed, because an installed node holds its cluster's OS CA, whichever image it
runs, so the choice matters only for machines that wait for their install. The installer a
release publishes carries no Bootstrap CA.

Use a Bootstrap CA of its own, which
[`chalkbuild bootstrap-ca new`](../reference/cli/chalkbuild_bootstrap-ca_new.md) creates with its
key encrypted with age. It survives every rotation of the cluster CA, so the images need no rebuild
then. The image builder issues each cluster a bootstrap client with `chalkbuild bootstrap-ca
client`, the Cluster names it in `spec.bootstrapClients`, and chalkctl presents it to a machine of
these images, as [Tie the images to one cluster](../build/images-and-platforms.md#tie-the-images-to-one-cluster)
shows.

The cluster's own CA is the simpler choice, with no second key: `bootstrapCA = ./bootstrap-ca.pem;`
in `mkImages`, with the cluster CA's certificate from the public half,
`jq -r '.ca[0]' site.pub.json > bootstrap-ca.pem`. chalkctl installs with an admin certificate it
issues from the secrets file, so an image whose Bootstrap CA is the cluster CA accepts it. The
images then refuse the new admin certificate after a rotation of the cluster CA, so the images and
the installer need a rebuild before the next install. The [quick start](quick-start.md) takes this
path. An installer built on the SDK presents its bootstrap clients through
`sdk.Trust.ClientCertificates`.

--8<-- "docs/includes/no-bootstrap-ca.md"

Generate the secrets before the first build, as
[Manage secrets](../operate/secrets.md) describes, and build the images and the installer with
`bootstrapCA`.

## Secure Boot or not

With Secure Boot enforced, the firmware starts only images signed with your db key. An operator
can then roll out only what the key holder signed. Without it, anyone with an operator certificate
can install an image of their own and run it as root, with STATE and VAR unlocked, because their
keys are sealed to PCR 7 alone.

Secure Boot costs a key directory to keep offline, a signing step after each build, and an
enrolment of your keys in each machine's firmware.
[Secure Boot limits a node to images the key holder signed](../how-it-works/node/security.md#secure-boot-limits-a-node-to-images-the-key-holder-signed)
explains the mechanism, and [Sign images for Secure Boot](../build/sign-images.md) creates the
keys and signs the images.

## age or plaintext secrets

The secrets file holds every key of the cluster. Encrypted with age to each administrator's key
and an offline backup key, it can live in the repository. A plaintext file must be kept out of
version control and protected by other means; `chalkctl gen secrets --plaintext` warns about it.
[Generate the cluster's secrets with age](../operate/secrets.md#generate-a-clusters-secrets-with-age)
writes an encrypted one.

## Metal or VM

An image is built for one platform. `metal` suits physical machines and shows the console on the
serial port and the screen. `kvm` suits virtual machines under KVM, with virtio drivers and a QEMU
guest agent. A node refuses an image of another platform than the one it runs.
[Install a node](../operate/install.md) installs a physical machine, and
[Install a node in a VM](../operate/install-vm.md) a virtual one.

## What next

[Requirements](requirements.md) lists what the nodes, the workstation and the network need. Then
[Set up your workstation](../operate/workstation.md).

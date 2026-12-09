---
title: "How chalkos works"
description: "How chalkos works and why it works that way"
---

# How chalkos works

These pages are for operators, image authors and contributors who want the mechanism behind a
task. They explain how a node is built, configured, booted, secured and upgraded, and where each
protection stops. For the whole model on one page first, read
[What is chalkos](../get-started/what-is-chalkos.md).

## Read in this order

1. [How a node works](node/overview.md) follows a node from build to upgrade.
2. [The image](node/image.md) describes what a node boots.
3. [Config and cluster files](node/config.md) describes how a node takes its YAML.
4. [Chain of trust](node/trust.md) follows trust from the firmware to the API.
5. [Security model](node/security.md) lists what each protection stops and where it ends.

## The node OS

These pages describe the operating system of a node: the base that every image carries. A flavor
adds one role on top of the base. An image's own module sets `chalkos.flavor` to the flavor's name
and declares the flavor's hooks and its orchestration descriptor, and an image carries one flavor at
most. [Orchestrate a flavor](../build/orchestrate-a-flavor.md) builds one. Kubernetes and router
distributions built with chalkos live in
[chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) and
[chalkos-router](https://github.com/chalkos-dev/chalkos-router), which document their own flavors.

<!-- docgen cards: node/overview.md node/architecture.md node/image.md node/boot-and-rollback.md node/config.md node/config-pipeline.md node/storage.md node/networking.md node/trust.md node/security.md node/certificates.md node/upgrades.md -->
<div class="grid cards" markdown>

-   __[How a node works](node/overview.md)__

    ---

    The machines that build, drive and run a chalkos node, and the stages of a node's life

-   __[Architecture](node/architecture.md)__

    ---

    The parts of chalkos, where each one runs, and how chalkd picks its mode

-   __[The image](node/image.md)__

    ---

    What an image holds: the erofs store on dm-verity, the signed UKI and the A/B slots

-   __[Boot, health and rollback](node/boot-and-rollback.md)__

    ---

    How a node boots, decides whether a boot is healthy, and falls back from an image that is not

-   __[Config and cluster files](node/config.md)__

    ---

    How YAML config documents describe each node, how cluster files give them out and how a node applies them

-   __[The config pipeline](node/config-pipeline.md)__

    ---

    How a delivery passes a node's documents through rules, outputs and effects, at boot and after an upgrade

-   __[Storage and encryption](node/storage.md)__

    ---

    STATE, VAR and volumes, how they are encrypted and unlocked, and how they change after install

-   __[Networking](node/networking.md)__

    ---

    How a node configures its interfaces with systemd-networkd, filters traffic with nftables and keeps its clock

-   __[Chain of trust](node/trust.md)__

    ---

    How trust passes from the firmware to the node API, where each key lives, and what no one can verify yet

-   __[Security model](node/security.md)__

    ---

    What Secure Boot, the TPM, the cluster CA and client roles protect, and what they do not

-   __[Certificates](node/certificates.md)__

    ---

    The cluster CA, the node issuer and the certificates of the node API, how they are renewed and rotated, and why the clock matters

-   __[Upgrades](node/upgrades.md)__

    ---

    How a new image reaches a node, how the node writes and checks it, and how it boots it on trial

</div>
<!-- end docgen cards -->

---
title: "Get started"
description: "What chalkos is, a first node built and installed on one machine, and what real machines need"
---

# Get started

These pages are for readers new to chalkos. They explain the model of a cluster, build an image
and install it on a virtual machine on one machine, and list what real machines need. [Release your own
images](../build/release-your-images.md) goes on to publishing images of your own.

## Read in this order

1. [What is chalkos](what-is-chalkos.md) explains the model of a cluster.
2. [Quick start](quick-start.md) builds an image and installs it on a virtual machine.
3. [Requirements](requirements.md) lists what real machines need.
4. [Decisions before you install](decisions.md) lists the choices to make first.

## Understand chalkos

This page explains the model of a cluster before any command.

<!-- docgen cards: what-is-chalkos.md -->
<div class="grid cards" markdown>

-   __[What is chalkos](what-is-chalkos.md)__

    ---

    What chalkos builds, what sets it apart, and the model of a cluster from images and config to an upgrade

</div>
<!-- end docgen cards -->

## Quick start

The quick start builds an image without a flavor and installs it on a virtual machine on one
machine.

<!-- docgen cards: quick-start.md -->
<div class="grid cards" markdown>

-   __[Quick start](quick-start.md)__

    ---

    Build a flavorless chalkos image with mkImages, install it on a QEMU virtual machine with chalklab and chalkctl, and change its config

</div>
<!-- end docgen cards -->

## Before you install

These pages prepare an install on real machines.

<!-- docgen cards: requirements.md decisions.md releases.md security.md -->
<div class="grid cards" markdown>

-   __[Requirements](requirements.md)__

    ---

    What chalkos needs from machines, firmware, disks and networks, and from the workstation, build host and lab host

-   __[Decisions before you install](decisions.md)__

    ---

    The choices that shape a chalkos cluster before its first install, each with its consequence and the page that carries it out

-   __[Releases](releases.md)__

    ---

    What a chalkos release publishes, and how to download and verify chalkctl, chalkbuild, the installer and their SBOMs

-   __[Security policy](security.md)__

    ---

    Which chalkos releases receive security fixes, how to report a vulnerability, and how the project scans its code and images

</div>
<!-- end docgen cards -->

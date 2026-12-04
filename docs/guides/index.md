---
title: "Guides"
description: "Longer walks through a whole setup: a cluster on real machines, one without internet access, a release pipeline for your own images, clusters from Cluster API, an extension and an IPv6 home lab"
---

# Guides

These pages follow one project from start to end, across the roles of the other sections, and
link to the how-to pages for the details of each step.
[Decisions before you install](../get-started/decisions.md) lists the choices that each guide makes
for you, with what each one costs.

## Read in this order

1. [Build a cluster on real machines](cluster-on-machines.md) installs three machines.
2. [Build an air-gapped cluster](air-gapped.md) builds on it.
3. [Release your own images](release-your-images.md) publishes a cluster's own images.

## All guides

[Run clusters with Cluster API](cluster-api.md) stands on its own: it runs chalkos clusters from
Cluster API on KubeVirt VMs. The guides on the BGP extension and the home lab build on the homelab
example, an advanced setup of a router and three Kubernetes nodes on an IPv6 fabric with BGP.

<!-- docgen cards: cluster-on-machines.md air-gapped.md release-your-images.md cluster-api.md bgp-extension.md home-lab.md -->
<div class="grid cards" markdown>

-   __[Build a cluster on real machines](cluster-on-machines.md)__

    ---

    Install three machines from the cluster-metal template as a Kubernetes cluster of three control planes behind a VIP

-   __[Build an air-gapped cluster](air-gapped.md)__

    ---

    Run a chalkos cluster without internet access: what to bring in, in which order, and how to upgrade it later

-   __[Release your own images](release-your-images.md)__

    ---

    Build, sign and push a cluster's own images from GitHub Actions on every tag, pin their digests in the fleet documents and follow chalkos releases

-   __[Run clusters with Cluster API](cluster-api.md)__

    ---

    Create, scale, upgrade and rotate chalkos Kubernetes clusters from Cluster API, with KubeVirt VMs on a kind cluster

-   __[Write a BGP extension](bgp-extension.md)__

    ---

    Build a BIRD BGP extension from an empty module, test each part, and debug it on a node

-   __[Build a home lab](home-lab.md)__

    ---

    Run a router and up to three Kubernetes nodes on an IPv6 fabric as libvirt VMs, then on real machines

</div>
<!-- end docgen cards -->

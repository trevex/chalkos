---
title: "Guides"
description: "Longer walks through a whole setup, such as a release pipeline for your own images"
---

# Guides

These pages follow one project from start to end, across the roles of the other sections, and
link to the how-to pages for the details of each step.
[Decisions before you install](../get-started/decisions.md) lists the choices that each guide makes
for you, with what each one costs.

The guides for Kubernetes clusters and routers are on the flavors' sites,
[k8s.chalkos.dev](https://k8s.chalkos.dev/) and [router.chalkos.dev](https://router.chalkos.dev/).

## All guides

<!-- docgen cards: release-your-images.md -->
<div class="grid cards" markdown>

-   __[Release your own images](release-your-images.md)__

    ---

    Build, sign and push a cluster's own images from GitHub Actions on every tag, pin their digests in the cluster files and follow chalkos releases

</div>
<!-- end docgen cards -->

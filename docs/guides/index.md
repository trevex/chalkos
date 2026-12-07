---
title: "Guides"
description: "Longer walks through a whole setup, such as a release pipeline for your own images"
---

# Guides

These pages follow one project from start to end, across the roles of the other sections, and
link to the how-to pages for the details of each step.
[Decisions before you install](../get-started/decisions.md) lists the choices that each guide makes
for you, with what each one costs.

The guides that built Kubernetes clusters, ran clusters from Cluster API and built a home lab with a
router moved with the Kubernetes and router flavors to
[chalkos-k8s](https://github.com/chalkos-dev/chalkos-k8s) and
[chalkos-router](https://github.com/chalkos-dev/chalkos-router), which stay on chalkos v0.15 until
they are rebuilt on chalkos's coming format release.

## All guides

<!-- docgen cards: release-your-images.md -->
<div class="grid cards" markdown>

-   __[Release your own images](release-your-images.md)__

    ---

    Build, sign and push a cluster's own images from GitHub Actions on every tag, pin their digests in the fleet documents and follow chalkos releases

</div>
<!-- end docgen cards -->

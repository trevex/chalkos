---
title: "chalkctl secrets"
description: "Keep the secrets file in step with what the images declare"
---

# chalkctl secrets

Keeps the secrets file in step with the fleet documents and with the materials their images
declare in their secrets.json.

Its commands need the secrets file.

## Examples

```sh
chalkctl secrets sync
chalkctl secrets prune --cluster lab
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl secrets prune](chalkctl_secrets_prune.md): Remove the materials no image of their cluster declares any more
- [chalkctl secrets sync](chalkctl_secrets_sync.md): Add the fleet's clusters and the materials their images declare to the secrets file

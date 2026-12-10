---
title: "chalkctl run"
description: "Run an operation of a flavor of the cluster's images"
---

# chalkctl run

```sh
chalkctl run <flavor> <operation>
```

Runs an operation of a flavor: a command its images' descriptor names, as chalkctl &lt;flavor>
&lt;operation> does, in a form that never takes a flavor for one of chalkctl's own commands. The
flavors are those of the cluster files' images, else that of the node --address NODE=ADDR names.
chalkctl keeps each descriptor it reads under $XDG_CACHE_HOME/chalkos/descriptors, so the help
names the flavors of images in a registry without reading it. Each operation's help says what it
does, its flags and the credentials it needs.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Run the operation rebalance of the acmedb flavor, which chalkctl acmedb rebalance runs too.
chalkctl run acmedb rebalance --max-moves 10
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

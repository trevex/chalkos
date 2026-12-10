---
title: "chalkctl context current"
description: "Print the name of the context in effect, for shell prompts"
---

# chalkctl context current

```sh
chalkctl context current
```

Prints the name of the context in effect, or ./chalkos.yaml when that file in the current
directory overrides the current context, or nothing when there is none. It exits 0 in each case
and reads one small file, so a shell prompt may call it every time.

The command needs no secrets file or client file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# ~/.bashrc or ~/.zshrc
chalkos_ps1() { local c; c=$(chalkctl context current 2>/dev/null) && [ -n "$c" ] && printf '[%s] ' "$c"; }
PS1='$(chalkos_ps1)'"$PS1"
```

## See also

- [chalkctl context](chalkctl_context.md): Select the cluster files, cluster and credentials commands use

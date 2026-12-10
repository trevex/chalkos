---
title: "chalkctl context"
description: "Select the cluster files, cluster and credentials commands use"
---

# chalkctl context

Manages contexts: named entries of $XDG_CONFIG_HOME/chalkos/config.yaml (default
~/.config/chalkos/config.yaml), each naming the cluster files, the cluster, and the client file or
secrets file a command uses. A context names no nodes or addresses: the cluster files hold them.

The context in effect is the one --context names, else the one $CHALKOSCONTEXT names, else the
current one, which chalkctl context use sets. chalkos.yaml in the current directory beats the
current context when it is other cluster files than the context's; --context and $CHALKOSCONTEXT
beat both. A command fills the flags it was not given from the context in effect: --file, then
-c/--cluster unless --file is given, then the credentials.

The file holds names and paths, never key material, and is written with mode 0600. Client files
copied into a context are kept in clients/ beside it, with mode 0600.

Its commands need no secrets file or client file.

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Keep a cluster's secrets file in a context, and switch to it.
chalkctl context set site --file ~/site --cluster site --secrets ~/site/site.age
chalkctl context use site

# Use a client file an admin handed over.
chalkctl context set lab --file ~/homelab --client ~/Downloads/bob.json
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters
- [chalkctl context current](chalkctl_context_current.md): Print the name of the context in effect, for shell prompts
- [chalkctl context delete](chalkctl_context_delete.md): Delete contexts and the client files chalkctl keeps for them
- [chalkctl context list](chalkctl_context_list.md): List the contexts and mark the one in effect
- [chalkctl context set](chalkctl_context_set.md): Create a context, or change the fields its flags name
- [chalkctl context show](chalkctl_context_show.md): Show a context and its client's certificate
- [chalkctl context use](chalkctl_context_use.md): Make a context the current one

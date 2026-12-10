---
title: "chalkctl"
description: "Install and operate chalkos clusters"
---

# chalkctl

chalkctl installs and operates the nodes of chalkos clusters. It reads the clusters from cluster
files, which name each cluster, its nodes, their addresses, images and config files: the file or
folder --file names, else the context's, else chalkos.yaml in the current directory. A command runs
on one cluster: the one -c/--cluster names, else the context's unless --file is given, else the
cluster files' only cluster. A node of another cluster is refused. It talks to chalkd on each node
over mutual TLS, and never builds or signs images.

A context names cluster files, a cluster, and a client file or secrets file for it, in
$XDG_CONFIG_HOME/chalkos/config.yaml; chalkctl context manages them. The context in effect is the
one --context names, else the one $CHALKOSCONTEXT names, else the current one, unless chalkos.yaml
in the current directory is other cluster files than the current context's: then that file
applies, and the current context does not.

Commands authenticate with the cluster's secrets file, which holds every CA key and which --secrets
or the Cluster's spec.secrets.file.path names, or with a client file of the admin, operator or reader
role, which chalkctl client new writes. Each command's help says which it takes. A command that
accepts both takes --client or --secrets, not both, else the client file of the context in effect,
else its secrets file, when the context's cluster is the command's; else the credentials of the one
context of the command's cluster files and cluster; else the Cluster's secrets file. A command that
needs the secrets file takes the context's secrets file before the Cluster's.

A command's flags go after its name, anywhere among its arguments, and -- ends them: every
argument after it is read as a positional argument.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Generate the cluster's secrets and install a node.
chalkctl gen secrets --cluster lab --recipient age1...
chalkctl install node1 --secrets lab.age \
  --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08

# Run the next commands on the cluster prod of cluster files of several clusters.
chalkctl context set prod --file chalkos.yaml --cluster prod --secrets prod.age
chalkctl context use prod
chalkctl status
```

## See also

- [chalkctl apply](chalkctl_apply.md): Deliver nodes' config from the cluster files: short for config apply
- [chalkctl client](chalkctl_client.md): Manage client files
- [chalkctl cluster](chalkctl_cluster.md): Move a cluster between chalkctl and the chalkos controller
- [chalkctl completion](chalkctl_completion.md): Write a shell completion script
- [chalkctl config](chalkctl_config.md): Deliver a node's config and act on its trial or pending config
- [chalkctl context](chalkctl_context.md): Select the cluster files, cluster and credentials commands use
- [chalkctl disks](chalkctl_disks.md): List a node's disks
- [chalkctl gen](chalkctl_gen.md): Generate files of a cluster
- [chalkctl install](chalkctl_install.md): Install a node that waits in maintenance mode
- [chalkctl logs](chalkctl_logs.md): Show a node's journal
- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics
- [chalkctl recovery-key](chalkctl_recovery-key.md): Print a node's recovery key
- [chalkctl rotate](chalkctl_rotate.md): Rotate a cluster's CA, its node issuer, or a material or group of materials of it
- [chalkctl run](chalkctl_run.md): Run an operation of a flavor of the cluster's images
- [chalkctl runs](chalkctl_runs.md): Show a cluster's run record and the outputs chalkctl tracks
- [chalkctl secrets](chalkctl_secrets.md): Keep the secrets file in step with what the images declare
- [chalkctl secureboot](chalkctl_secureboot.md): Create Secure Boot keys and enrol them in a node's firmware
- [chalkctl status](chalkctl_status.md): Show an installed node's status, or a line for each node of the cluster
- [chalkctl storage](chalkctl_storage.md): Manage a node's volumes
- [chalkctl upgrade](chalkctl_upgrade.md): Install new images on the cluster's nodes, or boot their previous ones again
- [chalkctl validate](chalkctl_validate.md): Check nodes' config against the schemas of their images
- [chalkctl version](chalkctl_version.md): Print the version and the git revision of the build

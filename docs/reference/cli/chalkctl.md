---
title: "chalkctl"
description: "Install and operate chalkos clusters"
---

# chalkctl

chalkctl installs and operates the nodes of chalkos clusters. It reads the clusters from fleet
documents, which name each cluster, its nodes, their addresses, images and config files: the file
or directory --fleet names, else the one $CHALKOSFLEET names, else chalkos.yaml in the
current directory. A command operates the cluster --cluster names, else the cluster of the nodes
it names, else each cluster in turn. It talks to chalkd on each node over mutual TLS, and never
builds or signs images.

Commands authenticate with the cluster's secrets file, which holds every CA key and which --secrets
or the Fleet's spec.secrets.file.path names, or with a client file of the admin, operator or reader
role, which chalkctl client new writes. Each command's help says which it takes. A command that
accepts both takes --config or --secrets, not both, else the client file $CHALKOSCONFIG names, else
~/.config/chalkos/config.

A command's flags go after its name, anywhere among its arguments, and -- ends them: every
argument after it is read as a positional argument.

## Examples

```sh
# Generate the cluster's secrets, install and bootstrap a control plane, write a kubeconfig.
chalkctl gen secrets --recipient age1...
chalkctl install cp1 --secrets secrets.age \
  --fingerprint 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
chalkctl bootstrap cp1 --secrets secrets.age
chalkctl kubeconfig --secrets secrets.age
```

## See also

- [chalkctl apply](chalkctl_apply.md): Deliver nodes' config from the fleet documents: short for config apply
- [chalkctl bootstrap](chalkctl_bootstrap.md): Initialise the cluster on a control plane
- [chalkctl client](chalkctl_client.md): Manage client files
- [chalkctl completion](chalkctl_completion.md): Write a shell completion script
- [chalkctl config](chalkctl_config.md): Deliver a node's config and act on its trial or pending config
- [chalkctl disks](chalkctl_disks.md): List a node's disks
- [chalkctl etcd](chalkctl_etcd.md): Manage the cluster's etcd members
- [chalkctl gen](chalkctl_gen.md): Generate files of a cluster
- [chalkctl image](chalkctl_image.md): Pull chalkos images from a registry
- [chalkctl install](chalkctl_install.md): Install a node that waits in maintenance mode
- [chalkctl kubeconfig](chalkctl_kubeconfig.md): Write an admin kubeconfig
- [chalkctl logs](chalkctl_logs.md): Show a node's journal
- [chalkctl node](chalkctl_node.md): Manage one node: access, image, reboot and diagnostics
- [chalkctl recovery-key](chalkctl_recovery-key.md): Print a node's recovery key
- [chalkctl registry](chalkctl_registry.md): Manage the images of the cluster registry
- [chalkctl rotate](chalkctl_rotate.md): Rotate the OS CA, a cluster's node CA, or a material or group of materials of a cluster
- [chalkctl run](chalkctl_run.md): Run an operation of a flavor of the fleet's images
- [chalkctl runs](chalkctl_runs.md): Show the record of a cluster's last run
- [chalkctl secrets](chalkctl_secrets.md): Keep the secrets file in step with what the images declare
- [chalkctl secureboot](chalkctl_secureboot.md): Create Secure Boot keys and enrol them in a node's firmware
- [chalkctl status](chalkctl_status.md): Show an installed node's status, or a line for each node of the cluster
- [chalkctl storage](chalkctl_storage.md): Manage a node's volumes
- [chalkctl upgrade](chalkctl_upgrade.md): Install new images on the cluster's nodes, or boot their previous ones again
- [chalkctl validate](chalkctl_validate.md): Check nodes' config against the schemas of their images
- [chalkctl version](chalkctl_version.md): Print the version and the git revision of the build

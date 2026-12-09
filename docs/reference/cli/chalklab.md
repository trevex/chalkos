---
title: "chalklab"
description: "Run a chalkos cluster's nodes as QEMU virtual machines on this machine"
---

# chalklab

chalklab runs the nodes of chalkos clusters as QEMU virtual machines on this machine, each with
Secure Boot and a TPM. A lab file (chalklab.yaml) names the cluster files and the nodes the lab
runs, of one cluster or of several, each with the MAC address of its NIC on a private network between the VMs. Each node's
chalkd, and each further port the lab file names, is forwarded to a port on 127.0.0.1. A
supervisor process keeps the VMs running in the background.

A lab's state (its disks, keys, the images it pulled, console logs, client files and the
cluster files that reach the nodes at their forwarded ports) lives in
$XDG_STATE_HOME/chalklab/&lt;name>, by default ~/.local/state/chalklab/&lt;name>, after the lab file's
metadata.name; two labs on one machine need two names, and --name chooses among them.

chalklab needs /dev/kvm, which most distributions grant to the kvm group. It never builds images.
Only create reads the clusters' secrets files, which their Cluster documents name; the other
commands work on the lab's state alone.

## Examples

```sh
# In a directory with a lab file and the cluster files it names.
chalklab create
chalklab status
chalklab destroy
```

## See also

- [chalklab completion](chalklab_completion.md): Write a shell completion script
- [chalklab console](chalklab_console.md): Follow a node's serial console
- [chalklab create](chalklab_create.md): Create a lab of the cluster's nodes and install them
- [chalklab destroy](chalklab_destroy.md): Stop the lab and remove its state
- [chalklab sign](chalklab_sign.md): Sign an image with the lab's Secure Boot keys, for upgrades
- [chalklab start](chalklab_start.md): Start a stopped lab, or the VMs of a running lab that stopped
- [chalklab status](chalklab_status.md): Show the lab's VMs, ports and files

---
title: "Operate nodes"
description: "Install, upgrade, recover and troubleshoot chalkos nodes"
---

# Operate nodes

These pages are for operators who install and run chalkos nodes with chalkctl, YAML files and signed
images. They apply to every node, whatever flavor its image carries. Their examples come from a site
of three bare-metal servers whose image has no flavor. The Kubernetes and router flavors have
sites of their own, [k8s.chalkos.dev](https://k8s.chalkos.dev/) and
[router.chalkos.dev](https://router.chalkos.dev/). The [command cheat
sheet](../reference/cheat-sheet.md) lists the command and the credential for each common task.

## Read in this order

1. [Set up your workstation](workstation.md) gets chalkctl and the cluster's secrets.
2. [Cluster files](cluster-files.md) names the cluster's images, pools and machines.
3. [Write a node's config](node-config.md) gives each node its documents.
4. [Install a node](install.md) installs the first machine.
5. [Change a node's config](change-config.md) delivers a change to a running node.
6. [Upgrade nodes](upgrade.md) rolls a new image through the nodes.
7. [Status, logs and the console](status-and-logs.md) reads what a node does.

## Set up

These pages go from a new workstation to the first installed node.

<!-- docgen cards: workstation.md cluster-files.md contexts.md node-config.md install.md install-vm.md container.md secure-boot.md -->
<div class="grid cards" markdown>

-   __[Set up your workstation](workstation.md)__

    ---

    Get chalkctl, lay out the repository, generate the cluster's secrets and pick each command's credentials

-   __[Cluster files](cluster-files.md)__

    ---

    Name a cluster's images, pools and machines in the cluster files, split them into a folder, keep several clusters in one repository, and pick them with -f, -c and contexts

-   __[Contexts](contexts.md)__

    ---

    Keep the cluster files, cluster and client file of each cluster in a named context, switch between clusters with chalkctl context use, and show the context in your prompt

-   __[Write a node's config](node-config.md)__

    ---

    Write a node's documents: its system disk, interfaces, hostname, time servers and volumes, and validate them

-   __[Install a node](install.md)__

    ---

    Boot a physical machine from the installer and install a node of the cluster files on it with chalkctl install

-   __[Install a node in a VM](install-vm.md)__

    ---

    Run a node of the cluster files as a VM under QEMU, libvirt or Proxmox, from the kvm image, and install it in place

-   __[Run a node in a container](container.md)__

    ---

    Run a node of the cluster files as an OCI container in Docker or containerlab, for tests and labs, from its state written by chalkctl node state

-   __[Enrol Secure Boot keys](secure-boot.md)__

    ---

    Enrol the cluster's Secure Boot keys in a machine's firmware with chalkctl secureboot enroll, or through its setup screen or BMC

</div>
<!-- end docgen cards -->

## Day 2

These pages cover nodes that run: config changes, new and removed nodes, upgrades, storage,
registries and the tasks that recur.

<!-- docgen cards: change-config.md add-remove-nodes.md upgrade.md storage-volumes.md registries.md recurring-tasks.md -->
<div class="grid cards" markdown>

-   __[Change a node's config](change-config.md)__

    ---

    Deliver changed YAML to a running node with chalkctl config apply, preview it with --diff and --dry-run, try it with --try and act on a refusal

-   __[Add and remove nodes](add-remove-nodes.md)__

    ---

    Add a node to the cluster files and install it, reinstall a node, or remove it and retire its name

-   __[Upgrade nodes](upgrade.md)__

    ---

    Roll a new image through the nodes with chalkctl upgrade, and act on a node that rolls back

-   __[Add storage volumes](storage-volumes.md)__

    ---

    Size VAR and add encrypted or raw volumes on the system disk or on other disks

-   __[Registries and mirrors](registries.md)__

    ---

    Give nodes the credentials of a private registry, and pull images through a mirror

-   __[Recurring tasks](recurring-tasks.md)__

    ---

    What expires when, how to check it, what to back up, and how to move a cluster to a newer chalkos

</div>
<!-- end docgen cards -->

## Keys and trust

These pages cover the cluster's keys and who may reach its nodes: the secrets file, client files,
the images' Bootstrap CA, rotations of the CAs and materials, and revocation of one name.

<!-- docgen cards: secrets.md client-files.md bootstrap-ca.md rotations.md revocation.md -->
<div class="grid cards" markdown>

-   __[Manage secrets](secrets.md)__

    ---

    Generate a cluster's secrets file, keep it in step with the images' declared materials, and source service credentials from local files, age, or SOPS

-   __[Client files](client-files.md)__

    ---

    Issue a client file per person with chalkctl client new, choose its role, pick which client file chalkctl uses, and take access away

-   __[Bootstrap CA](bootstrap-ca.md)__

    ---

    Decide who may install a machine: create a Bootstrap CA, build the images with it, issue each cluster a bootstrap client and install with it, or use the cluster CA instead

-   __[Rotations](rotations.md)__

    ---

    Replace the cluster CA, the node issuer or a flavor's material on running nodes with chalkctl rotate: the four phases, the finish guards, stale outputs, --resume and --finish-now

-   __[Revocation](revocation.md)__

    ---

    Cut off one node or one client file by its name with chalkctl node revoke, retire a name for good, drop or prune cutoffs, and choose between revocation and a rotation

</div>
<!-- end docgen cards -->

## Runs and operations

These pages cover what chalkctl records while it changes a cluster, and the operations a flavor
adds to chalkctl.

<!-- docgen cards: runs.md operations.md -->
<div class="grid cards" markdown>

-   __[Runs and the run lock](runs.md)__

    ---

    Find the record of an upgrade, node reboot or config apply, continue a run that stopped with --resume, and read what fencing tokens tell

-   __[Flavor operations](operations.md)__

    ---

    Run a flavor's operations with chalkctl run or the flavor's own command, write their outputs to files, and keep the outputs that derive from the cluster's materials fresh

</div>
<!-- end docgen cards -->

## Diagnose and recover

These pages read what a node does and bring back a node that fails.

<!-- docgen cards: status-and-logs.md console.md recover-node.md troubleshooting.md -->
<div class="grid cards" markdown>

-   __[Status, logs and the console](status-and-logs.md)__

    ---

    Read what chalkctl status reports, follow a unit's journal, run the image's diagnostics, watch the console and reach a node's tools

-   __[The console on the machine's screen](console.md)__

    ---

    Read a node at its screen: its identity and health, its status, network, storage and logs, and the actions for a node chalkctl cannot reach

-   __[Recover a node](recover-node.md)__

    ---

    Bring back a node that does not unlock, boot or renew, or whose secrets file is lost

-   __[Troubleshooting](troubleshooting.md)__

    ---

    Find the cause of a node's symptom and the page that fixes it

</div>
<!-- end docgen cards -->

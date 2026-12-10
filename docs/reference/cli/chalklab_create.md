---
title: "chalklab create"
description: "Create a lab of the cluster's nodes and install them"
---

# chalklab create

```sh
chalklab create [flags]
```

Creates the lab of a lab file and brings the cluster up. chalklab reads the lab file
(chalklab.yaml, or --lab) and the cluster files it names; each node the lab file names runs the
kvm image its pool names, from an image directory or from a registry. An image from a
registry is pulled by the digest its tag resolves to when create starts, once per image, into
images/sha256-&lt;hex> in the lab's state directory; the lab's cluster files name the image by
that digest. chalklab resolves and pulls the image on this machine as chalkbuild pull does, and
never through the Mirror and Registry documents of the node's config, which tell the nodes how
to pull: with the credentials of the Docker config, over plain HTTP to a registry at a loopback
or private address such as localhost:5000, presenting the certificate of the client file
--client-file names when the registry asks for one, and verified by the system's roots and that
client file's cluster CA, or by the CA certificates of --ca alone.
chalkctl install, which chalklab runs, and the nodes read the image through those documents,
so a registry that serves plain HTTP still needs a Registry document of its host with
insecure: true for them. chalklab creates the
lab's Secure Boot keys and enrolls them in the VMs' firmware, copies each node's image and signs
the copy with them, gives each node a disk backed by it and the empty disks the lab file adds,
and starts the supervisor, which runs a TPM and a VM per node. Each VM's NIC on the lab network gets the MAC address the lab file gives it,
which the node's Network document must match; chalklab does not read the Network documents.
A node's memory, CPUs and disks default to 2048 MiB, 2 CPUs and one disk of 16G.

Each cluster of the lab's nodes must name its secrets file in its Cluster's spec.secrets.file,
relative to the cluster file, and the file must exist: chalklab passes it to every chalkctl
command on that cluster, with --cluster, so a lab of several clusters installs each node with
its own cluster's secrets.

chalklab first writes an admin client file per cluster. Each node boots its image in maintenance
mode; chalklab reads chalkd's certificate fingerprint from the console and installs the node in
place with chalkctl install --fingerprint. chalkctl reads the lab's cluster files, chalkos.yaml in
the lab's state directory: the lab file's cluster files with the lab's nodes at their forwarded
ports, and of their pools and clusters those that hold the lab's nodes.

A lab of one cluster keeps its client file in chalkctl.json, and a lab of several clusters one per
cluster, chalkctl-&lt;cluster>.json. chalklab registers a chalkctl context per cluster, which reads
the lab's cluster files and holds the cluster's client file: &lt;lab> for a lab of one cluster, and
&lt;lab>-&lt;cluster> for a lab of several. It makes the first cluster's context current, so chalkctl
reaches the lab without flags, except in a directory with a chalkos.yaml, which beats the current
context. create refuses to start when a context of that name exists for other cluster files.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--ca`{ #flag-ca } | string | — | PEM file of the CA certificates that verify the registry, in place of the system's roots and the client file's cluster CA. |
| `--client-file`{ #flag-client-file } | string | — | Client file, as chalkctl client new writes it, whose certificate is presented to a registry that asks for one and whose cluster CA verifies the registry beside the system's roots. |
| `--guest-forward`{ #flag-guest-forward } | list of string | — | GUEST=HOST: make a host address (a local registry, for example) reachable at a guest address of the VMs' user-mode network; may be repeated. |
| `--lab`{ #flag-lab } | string | chalklab.yaml in the current directory | Lab file naming the cluster files and the nodes the lab runs. |

## Examples

```sh
# The lab file chalklab.yaml names the cluster files; each Cluster names its secrets file:
#   spec:
#     secrets: {file: {path: lab.json}}
chalklab create

# A lab two of the clusters lab and net: its contexts are two-lab, which is current, and two-net.
chalklab create --lab two-clusters.yaml
chalkctl status
chalkctl status --context two-net

# Make a registry on the host's port 5000 reachable at 10.0.2.100:5000 in the VMs.
chalklab create --guest-forward 10.0.2.100:5000=127.0.0.1:5000

# Pull the images from a cluster's registry, which asks for a client certificate.
chalklab create --client-file admin.json
```

## See also

- [chalklab](chalklab.md): Run a chalkos cluster's nodes as QEMU virtual machines on this machine

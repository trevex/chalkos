---
title: "chalkctl validate"
description: "Check nodes' config against the schemas of their images"
---

# chalkctl validate

```sh
chalkctl validate [<node>...] [flags]
```

Checks the config of the nodes named, or of every node of the cluster, as each node would
check it on its image: the set the cluster files give the node, every document against the schemas
of the node's image in the cluster files, and the set's translation. The image's change rules that
read no facts and compare with no running value run too, and so do the validators a flavor's
chalkctl plugin links. A valid node is also refused when its config disagrees with another node of
the cluster on a field that either node's image marks as held alike by every node of a cluster; a
node whose config is invalid is compared with none. A node is compared with another node whose image
cannot be read only on the fields its own image marks, with a warning. See
[chalkctl and chalkd both check the config](../../how-it-works/node/config.md#chalkctl-and-chalkd-both-check-the-config).

The command prints a line for each node whose config is valid, with the digest of an image in a
registry, names each node whose config is not, and warns of a node whose SystemDisk leaves STATE,
which holds its keys and secrets, unencrypted, and of each image reference that names a tag but no
digest, which nodes pull by whatever the tag points to when they pull. A flavor's chalkctl plugin
may warn of what the nodes' config together leaves open. It reaches no node.

validate reads an image in a registry through the Mirror and Registry documents of the node's
config, as the node pulls it. For a host whose Registry sets ca: cluster or clientCertificate:
cluster, it reads with the cluster CA and certificate of the client file of the context in effect, or of
the one context of the cluster files and cluster, when there is one. It authenticates with the workstation's credentials, the
Docker config and that client file, and not with the passwords of the Registry documents' Secrets,
so a validate that reads an image does not show that a node's Registry password works. It reads
each image reference once per command: nodes that name the same reference through different
mirrors share the first read.

validate reads the file:// sources of Secret documents and decrypts no sops:// or age:// source,
so it asks for no key. It checks each key of such a source with a placeholder value, which no
rule or validator sees, as they see a Secret's values as hashes alone. It warns of each such key
and prints no config version, which hashes the values: whether the source decrypts and holds the
value shows when a command that delivers the config reads it.

A config validate passes can still be refused on delivery: validate runs no rule that reads the
node's facts or its running config, none of the image's other validators, and none of its
renderers or their checks. chalkctl config apply --dry-run has the node run all of them, and
changes nothing.

-o json prints the result as an object: nodes holds each node's node, valid, error when it is not,
the image it was checked against as image, imageReference, imageName, platform and rootHash, its
configVersion and its warnings; warnings holds the flavors' warnings and those of the nodes compared
with a node whose image cannot be read. It exits as the lines do.

The command needs no secrets file or client file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--output`{ #flag-output }, `-o` | format | `text` | Format to print: text, or json for programs. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Check every node of chalkos.yaml.
chalkctl validate

# Check two nodes of other cluster files.
chalkctl validate cp1 w1 --file lab/chalkos.yaml
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

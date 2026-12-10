---
title: "chalkctl cluster import"
description: "Hand a cluster to the chalkos controller"
---

# chalkctl cluster import

```sh
chalkctl cluster import [flags]
```

Creates the objects of a cluster in the namespace --to names, from the cluster files: the Cluster,
paused, its MachinePools and the Machines of their own, its MachineConfigs, a Secret of the values
of each MachineConfig's Secret documents, and the Secret &lt;cluster>-secrets with the secrets file at
its store version. Each config file that files names becomes a MachineConfig named
&lt;cluster>-&lt;path>, after the level's own configs; each MachineConfig of the cluster files that the
cluster names keeps its name. The values Secret of a MachineConfig is &lt;machineconfig>-values. --to
is kubernetes://&lt;context>/&lt;namespace> of the kubeconfig that $KUBECONFIG names, else
~/.kube/config; kubernetes:///&lt;namespace> uses its current context.

Import then waits until the controller has read every node and found each running the image and
config the objects give it, and unpauses the Cluster. On drift, or when a node is not read within
--timeout, it releases and deletes what it created and leaves the nodes as they were.

Import changes no file. It records the handover in the cluster's run record,
runs/&lt;cluster>.json. From then on chalkctl refuses every command that runs the cluster from these
files unless it is given --take-over, and warns on commands that only read it.

--out &lt;dir>, in place of --to, writes the objects as YAML and creates nothing: &lt;dir>/&lt;cluster>.yaml
holds the Cluster, paused, its pools, Machines and MachineConfigs, and &lt;dir>/&lt;cluster>-secrets.yaml,
readable by its owner alone, the Secrets, the secrets store with the cluster's CA keys among them,
in plaintext. It records no handover and waits for no controller.

Import refuses an image of a directory: push it with chalkbuild oci and chalkbuild push, and name
its oci reference in the files first. It also refuses an unfinished run, and a namespace that
already holds an object of a name it would create, a MachineConfig that a cluster imported earlier
shares among them.

The command needs the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | $XDG_CONFIG_HOME/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--out`{ #flag-out } | string | — | Directory to write the objects to as YAML, creating nothing, instead of --to. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--timeout`{ #flag-timeout } | duration | `10m0s` | How long to wait for the controller to read every node. |
| `--to`{ #flag-to } | string | — | The namespace the controller runs the cluster in: kubernetes://&lt;context>/&lt;namespace>, or kubernetes:///&lt;namespace> for the kubeconfig's current context. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Hand the cluster edge to the controller in namespace chalkos of context admin@lab.
chalkctl cluster import -c edge --to kubernetes://admin@lab/chalkos

# The kubeconfig's current context, with a longer wait.
chalkctl cluster import -c lab --to kubernetes:///chalkos --timeout 20m

# Write the objects to the directory edge-objects instead, for review or a GitOps repository.
chalkctl cluster import -c edge --out edge-objects
```

## See also

- [chalkctl cluster](chalkctl_cluster.md): Move a cluster between chalkctl and the chalkos controller

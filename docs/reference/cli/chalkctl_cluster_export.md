---
title: "chalkctl cluster export"
description: "Bring a cluster back from the chalkos controller as cluster files"
---

# chalkctl cluster export

```sh
chalkctl cluster export [flags]
```

Brings a cluster the chalkos controller runs back to chalkctl. Export pauses the Cluster in the
namespace --from names, waits until no run of it is active, and releases it: the controller stops
reading its nodes and drops its finalizers, so deleting the objects removes no node. --from takes
the same forms as --to of cluster import.

Export then writes a new directory, --out, which may also be an empty one:

  chalkos.yaml          the guard %CHALKOS 1; the Cluster, its MachinePools and the Machines of
                        their own, each image pinned to the digest the controller resolved; and
                        every MachineConfig the cluster names, with its documents. The Endpoint
                        objects become the MachineConfig <cluster>-endpoints, first in the
                        Cluster's configs
  values.age            the values of the Secret documents, which name them as age:// sources
  &lt;cluster>.age         the secrets file, at the store version of the Secret that holds it
  runs/&lt;cluster>.json   a run record with the handover and the fence of the controller's last
                        run, or the newer fence a node holds, as after a command with --take-over

--plaintext writes values.json and &lt;cluster>.json unencrypted instead, and the Secret documents
name file:// sources. Before it renames the directory to --out, export checks that the files give
every node the config version its Machine says the controller wants.

The objects stay in the namespace, released, and export prints the kubectl command that deletes
them. To give the cluster back to the controller instead, remove the annotation
fleet.chalkos.dev/release from the Cluster and unpause it.

Export refuses a cluster with an unfinished run, which the controller can give up with the
annotation fleet.chalkos.dev/abandon-run; an Operation of the cluster that runs or waits to run;
and, for now, a cluster with Machines a Provision made.

The command needs no secrets file or client file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster | The Cluster to export. |
| `--from`{ #flag-from } | string | required | The namespace the controller runs the cluster in: kubernetes://&lt;context>/&lt;namespace>, or kubernetes:///&lt;namespace> for the kubeconfig's current context. |
| `--out`{ #flag-out } | string | required | New or empty directory to write the cluster files to. |
| `--plaintext`{ #flag-plaintext } | boolean | `false` | Write the secrets file and the values file unencrypted, for files protected by other means. |
| `--recipient`{ #flag-recipient } | list of string | — | Age recipient to encrypt the secrets file and the values file to: an age public key, an SSH public key, or an age plugin recipient; may be repeated. |
| `--timeout`{ #flag-timeout } | duration | `5m0s` | How long to wait for the cluster's run to end and for the controller to release it. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
# Bring the cluster edge back as files encrypted to your age key.
chalkctl cluster export -c edge --from kubernetes://admin@lab/chalkos --out edge-files --recipient age1q...

# Unencrypted, for files kept safe by other means.
chalkctl cluster export -c edge --from kubernetes:///chalkos --out edge-files --plaintext
```

## See also

- [chalkctl cluster](chalkctl_cluster.md): Move a cluster between chalkctl and the chalkos controller

---
title: "chalkctl status"
description: "Show an installed node's status, or a line for each node of the cluster"
---

# chalkctl status

```sh
chalkctl status [<node>] [flags]
```

Shows an installed node's status. Its first line sums it up: healthy, or the problems the lines
below show, such as a boot not found healthy yet, a volume missing or a unit that failed. Then
come the config stored for the running image and whether it is the cluster files', a live activation,
a trial, a staged or pending config, the platform, the image the node booted and whether that boot
was found healthy, an upgrade staged, active or failed, the previous config and image a rollback
restores, whether the store is the cluster files' image, the module policy, the volumes, the outputs,
each flavor's section, the certificates, the CAs the node trusts, its clock and the failed units.
See [Status, logs and the console](../../operate/status-and-logs.md).

Without a node, the command reads every node of the cluster at once, each within 15 seconds, and
prints a line of each: its image, whether its boot was found healthy, how its config compares with
the cluster files' or until when it is on trial, and how many problems it shows. A node that does not
answer is unreachable and stops none of the others.

-o json prints the same for programs: each node's name, whether it is healthy, its problems, how it
compares with the cluster files, and its answers to the node API's Info and Status and the
flavor's status in protojson. See
[Gate a pipeline on chalkctl status](../../operate/status-and-logs.md#gate-a-pipeline-on-chalkctl-status).

status decrypts no sops:// or age:// source of a Secret document, so it asks for no key. When the
config the cluster files give the node takes values from such sources, status does not know its
version: it says so in place of comparing it, and chalkctl config apply --diff &lt;node> compares it.

--endpoints reads no node's status. It takes the Endpoint documents of the cluster's first node,
which every node holds alike, and checks each port of each of their addresses: a TCP connection,
then a TLS handshake within 5 seconds each. It dials the addresses, never an Endpoint's host, so
the check needs no DNS; the handshake names the host as its server name. The handshake verifies no certificate: the check is one of reachability,
not of identity, and a server that asks for a client certificate counts as speaking TLS. The
command fails when any check fails.

The command needs a reader client file or the secrets file.

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--address`{ #flag-address } | list of [NODE=]ADDR | each node's address in the cluster files | Address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated. |
| `--client`{ #flag-client } | string | the context's credentials, unless --secrets is given | Client file to authenticate with instead of the secrets file. |
| `--cluster`{ #flag-cluster }, `-c` | string | the context's cluster unless --file is given, else the only one | Cluster to operate, of those the cluster files name. |
| `--endpoints`{ #flag-endpoints } | boolean | `false` | Check TCP and TLS on every port of every address of the cluster's Endpoints instead. |
| `--file`{ #flag-file }, `-f` | string | the context's file, else chalkos.yaml in the current directory, when it exists | Cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files. |
| `--identity`{ #flag-identity } | list of string | ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa | File holding an age identity to decrypt the secrets with; may be repeated. |
| `--output`{ #flag-output }, `-o` | format | `text` | Format to print: text, or json for programs. |
| `--runs-dir`{ #flag-runs-dir } | string | $CHALKOSRUNSDIR, else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs | Directory of the cluster's run lock and run record. |
| `--secrets`{ #flag-secrets } | string | the context's secrets, else the spec.secrets.file.path of the command's Cluster | Secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input. |
| `--take-over`{ #flag-take-over } | boolean | `false` | Run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told. |

## Inherited flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `--context`{ #flag-context } | string | $CHALKOSCONTEXT, else ./chalkos.yaml when it exists and is not the current context's, else the current context | Context to run the command with, of those chalkctl context list shows. |

## Examples

```sh
chalkctl status cp1

# A line of each node of the cluster.
chalkctl status

# Fail unless every node is healthy.
chalkctl status -o json | jq -e '.nodes | all(.healthy)'

# Check that every port of every endpoint of the cluster lab answers.
chalkctl status -c lab --endpoints

# With the cluster files and the client file a lab writes.
chalkctl context set lab --file ~/.local/state/chalklab/lab/chalkos.yaml \
  --client ~/.local/state/chalklab/lab/chalkctl.json
chalkctl status cp1
```

## See also

- [chalkctl](chalkctl.md): Install and operate chalkos clusters

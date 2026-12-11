---
title: "Command cheat sheet"
description: "The chalkctl and chalklab command for each common task, and the credential each one needs"
---

# Command cheat sheet

This page is for operators who know the task and want the command. Each row names the task, the
command and what the command needs. The [command line reference](cli/index.md) has every flag.

The Needs column names one of these:

| Needs | Meaning |
| --- | --- |
| nothing | The command reaches no node and reads no secrets. |
| secrets file | The cluster's secrets file, passed with `--secrets`. A client file does not work. |
| reader, operator, admin | A client file of that role or a higher one, or the secrets file. |

The context in effect is the one `--context` names, then `$CHALKOSCONTEXT`'s, then the current
one, unless `chalkos.yaml` in the current directory is other cluster files than its. chalkctl finds
the cluster files in `--file`, then the context's, then `chalkos.yaml` in the current directory.
It picks the cluster `-c` or `--cluster` names, then the context's unless `--file` is given, then
the cluster files' only cluster. A target that names its cluster, such as `edge/ca` in
`chalkctl rotate edge/ca`, overrides the context's. It finds a client file in `--client`, then in
the context of the command's cluster.

```sh
chalkctl status -c db                       # one command on the cluster db
chalkctl context set db --file ~/site/clusters --cluster db --secrets ~/site/db.age
chalkctl context use db                     # db is the current context
chalkctl status --context infra             # one command through the context infra
```

[Roles and credentials](access.md) lists the role of each API method. The commands below leave out
`--file`, `-c` and `--secrets`; add them where your setup needs them. `<node>` is a node's name in
the cluster files.

## Inspect a node

| Task | Command | Needs |
| --- | --- | --- |
| Show the image, config, outputs, certificates and flavor a node runs | `chalkctl status <node>` | reader |
| Print a node's journal of the current boot | `chalkctl logs <node>` | reader |
| Follow one unit's journal | `chalkctl logs <node> --unit=<unit> --follow` | reader |
| List a node's disks and partitions | `chalkctl disks <node>` | reader |
| List the diagnostics a node's image offers | `chalkctl node diag <node>` | reader |
| Run a diagnostic | `chalkctl node diag <node> <diagnostic> <parameter>=<value>` | the role the diagnostic lists |

## Configure a node

| Task | Command | Needs |
| --- | --- | --- |
| Check every node's config against its image | `chalkctl validate` | nothing |
| Print what a delivery would change | `chalkctl config apply <node> --diff` | secrets file |
| Have the node check a config without applying it | `chalkctl config apply <node> --dry-run` | secrets file |
| Deliver a node's config | `chalkctl config apply <node>` or `chalkctl apply <node>` | secrets file |
| Apply a config that rolls back unless it is confirmed | `chalkctl config apply <node> --try 5m` | secrets file |
| Confirm a config on trial | `chalkctl config confirm <node>` | secrets file |
| Return to the config before | `chalkctl config rollback <node>` | secrets file |
| Hold a config for the staged image or the next upgrade | `chalkctl config apply <node> --staged` | secrets file |
| Drop a config held for the next upgrade | `chalkctl config discard <node>` | secrets file |
| Recreate a volume, deleting its data | `chalkctl storage reset <node> <volume>` | admin |

## Install a node

| Task | Command | Needs |
| --- | --- | --- |
| Generate a cluster's secrets, encrypted with age | `chalkctl gen secrets -c <cluster> --recipient=<age-recipient>` | nothing |
| List the disks of a machine in maintenance mode | `chalkctl disks --address=<address> --fingerprint=<fingerprint>` | reader, when the image carries a Bootstrap CA |
| Create Secure Boot keys | `chalkctl secureboot new <dir>` | nothing |
| Enrol Secure Boot keys in a node in Setup Mode | `chalkctl secureboot enroll --keys=<dir> --address=<address> --fingerprint=<fingerprint>` | admin, when the image carries a Bootstrap CA |
| Install a node in maintenance mode | `chalkctl install <node> --fingerprint=<fingerprint>` | secrets file |
| Print the key that unlocks a node without its TPM | `chalkctl recovery-key <node>` | secrets file |

## Upgrade nodes

| Task | Command | Needs |
| --- | --- | --- |
| Upgrade the nodes that run an image of the image's name | `chalkctl upgrade --image=<dir>` | operator; admin to deliver config with it |
| Upgrade every node to its image in the cluster files | `chalkctl upgrade` | operator; admin to deliver config with it |
| Recover selected nodes while their cluster is unavailable | `chalkctl upgrade <node> --recover` | operator; admin to deliver config with it |
| Print what each node's config changes with the new image | `chalkctl upgrade --diff` | admin |
| Pull an image from a registry into an image directory | `chalkbuild pull <reference> <dir>` | nothing |
| Pull an image's OCI layout, keeping its digest, to push it elsewhere | `chalkbuild pull --layout <reference> <dir>` | nothing |
| Copy container images by digest into a directory or to registries | `chalkbuild copy --to <dir or host> <reference>...` | nothing; an admin client file to push to a cluster registry |
| Install an image and leave it staged | `chalkctl upgrade <node> --until stage` | operator |
| Make a staged image boot next | `chalkctl node activate <node>` | operator |
| Reboot a node, held by its flavor around the reboot | `chalkctl node reboot <node>` | operator |
| Boot the image from before the last upgrade | `chalkctl upgrade <node> --rollback` | operator |

## Manage access and certificates

| Task | Command | Needs |
| --- | --- | --- |
| Issue a client of a role into a context | `chalkctl client new --name=<name> --role=reader` | secrets file |
| Reissue a context's client | `chalkctl client new --context <context>` | secrets file |
| Issue a client file to hand to someone | `chalkctl client new --name=<name> --role=reader --out <file>` | secrets file |
| Import a client file someone handed you | `chalkctl context set <context> --file <cluster files> --client <file>` | nothing |
| Switch the current context | `chalkctl context use <context>` | nothing |
| Write a client's certificate directory for skopeo or containerd | `chalkctl client new --name=<name> --role=admin --certs-dir <dir>` | secrets file |
| Print a context's cluster CAs | `chalkctl context show <context> --ca` | nothing |
| Issue a node a new node certificate | `chalkctl node renew <node>` | secrets file |
| Rotate a cluster's CA, its node issuer, or a material or group of it | `chalkctl rotate <cluster>/ca`, `chalkctl rotate <cluster>/<target>` | secrets file |
| Finish a rotation that waits at its guards, or continue one that stopped | `chalkctl rotate <cluster>/<target> --resume` | secrets file |
| Finish a rotation past its overridable guards, as after a leak | `chalkctl rotate <cluster>/<target> --finish-now` | secrets file |
| Refuse a node's or client's certificates issued until now, on every node it reaches; the others get it with their next delivery | `chalkctl node revoke <name>` | secrets file |
| Retire a node's name for good | `chalkctl node revoke <name> --retire` | secrets file |
| Drop a name's cutoff | `chalkctl node unrevoke <name>` | secrets file |
| Drop the cutoffs whose certificates have all expired | `chalkctl node prune-revoked` | secrets file |

## Run a flavor's operations

| Task | Command | Needs |
| --- | --- | --- |
| Run an operation of the images' flavor | `chalkctl run <flavor> <operation>` or `chalkctl <flavor> <operation>` | what the operation's help names |
| Run one hook of a node's flavor | `chalkctl node hook <node> <hook> --arg <name>=<value>` | the role the hook declares |
| Show the record of a cluster's last run | `chalkctl runs describe` | nothing |
| List the outputs of operations that a rotation makes stale | `chalkctl runs outputs` | secrets file |
| Stop tracking an output's file | `chalkctl runs forget <file>` | nothing |

## Run a lab

`chalklab create` reads the lab file `chalklab.yaml` in the current directory. The other commands work on
the lab's state alone.

| Task | Command | Needs |
| --- | --- | --- |
| Start the VMs, install the nodes and write a client file per cluster | `chalklab create` | the secrets files the Clusters name |
| Show the VMs, their forwarded ports and the lab's files | `chalklab status` | nothing |
| Print and follow a node's serial console | `chalklab console <node>` | nothing |
| Sign a copy of an image with the lab's db key | `chalklab sign <dir> --out=<signed-dir>` | nothing |
| Start a lab again after the host rebooted | `chalklab start` | nothing |
| Stop the VMs and remove the lab's state | `chalklab destroy` | nothing |

Sources: the help of each command in `pkg/chalkctl/help.go` and `pkg/chalklab/help.go`, the
roles of `pkg/chalkd/server.go`, and `pkg/chalkctl/credentials.go`.

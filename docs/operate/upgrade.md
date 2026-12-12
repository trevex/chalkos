---
title: "Upgrade nodes"
description: "Roll a new image through the nodes with chalkctl upgrade, and act on a node that rolls back"
---

# Upgrade nodes

This page is for an operator who installs a new image on running nodes. At the end every node runs
the new image, and its boot was found healthy. A node whose new image never becomes healthy boots
its previous image again. Any change to what the image holds goes this way: a new chalkos release,
a new release of the software the image carries, or a change to the image's modules. The page
upgrades three bare-metal servers, `node1` to `node3`, which run the image `node-metal` in the
cluster `site`. A node of the container platform takes no upgrade: run the new image's container,
as [Run a node in a container](container.md) shows.

In short:

```sh
rm -rf images/node-metal-signed
chalkbuild sign --key keys/db.key --cert keys/db.crt images/node-metal images/node-metal-signed
chalkctl validate
chalkctl upgrade node3 --secrets=site.age
chalkctl upgrade --secrets=site.age
chalkctl status node3
```

A new chalkos release reaches the nodes through the image author: they update the `chalkos` input
in the flake's `flake.lock` and build the images again. Take chalkctl from the same release, as
[Set up your workstation](workstation.md#get-chalkctl) describes.

## Before you begin

You need the workstation that [Set up your workstation](workstation.md) describes. The upgrade
needs one of these credentials:

- the secrets file `site.age`, or an admin client file, to deliver each node's config with the
  image;
- an operator client file, which upgrades too but delivers no config. Each node then carries its
  own config over.

With a client file, chalkctl still checks that the new images declare no material the secrets file
lacks, as [Secrets](secrets.md) describes. Only the secrets file lists the cluster's materials, so
chalkctl decrypts it for this check alone when an image declares materials: the `secrets` of the
context whose client it uses, else the file the Cluster's `spec.secrets.file.path` names. When it
knows no secrets file, or cannot read the one it knows, it skips the check and says so in one
warning:

```console
chalkctl: warning: cluster site: no secrets file is known, so the check that the images declare no material the secrets file lacks is skipped; name one in the context or the Cluster's spec.secrets.file, or pass --secrets
```

The examples pass `--secrets` to the upgrade and run `chalkctl status`, `chalkctl node activate` and
`chalkctl node reboot` with your client file.

You also need the new image, in a registry or in an image directory, as [Name the new image in the
cluster files](#name-the-new-image-in-the-cluster-files) describes. For your own images on nodes that
enforce Secure Boot, you need the db key and certificate, `db.key` and `db.crt`, and chalkbuild, as
[Install a node](install.md#before-you-begin) describes.

No node of the run may run a config on trial. An upgrade and `upgrade --rollback` stop before
they change any node while one does. Confirm the config with
`chalkctl config confirm <node>` or roll it back with
`chalkctl config rollback <node>` first, as
[Try a config change](change-config.md#try-a-config-change) describes.

Each node stages the new image in its inactive slot, makes it boot next with a number of tries,
and reboots into it. A boot that passes the health check is blessed, and a node whose tries run
out boots its previous image again. [Upgrades](../how-it-works/node/upgrades.md) and
[Boot, health and rollback](../how-it-works/node/boot-and-rollback.md) explain the mechanism.

## Name the new image in the cluster files

Without `--image`, `chalkctl upgrade` gives each node its image in the cluster files, in one of
two forms:

- A reference in a registry, `source.oci`, such as your own image pushed as
  [Publish images to a registry](../build/publish-images.md) describes. Replace the digest with
  the new image's, from `chalkbuild push`:

    ```yaml title="chalkos.yaml"
        node-metal: {source: {oci: "registry.example.com/site/node-metal:<tag>@sha256:<digest>"}}
    ```

    Each node pulls the image itself, so it needs a route to the registry, and a private
    registry's credentials in a `Registry` document, as [Registries and mirrors](registries.md)
    describes. Sign the image before you push it, as the next section describes.

- An image directory, `source.directory`, such as the build `images/node-metal` or its signed
  copy. chalkctl sends the image to each node. A site whose nodes reach no registry pulls a new
  image of a registry into a directory on the workstation with
  [`chalkbuild pull`](../reference/cli/chalkbuild_pull.md):

    ```sh
    chalkbuild pull registry.example.com/site/node-metal:<tag>@sha256:<digest> images/node-metal-new
    ```

    The directory must not exist yet, so give each new image a directory of its own and point
    the image's `directory` source at it.

## Sign the new image and validate it

Builds for nodes that enforce Secure Boot need signing. Cluster files for such machines name the
signed copy of the build, such as `images/node-metal-signed`, in place of `images/node-metal`. Sign each new build again into its
copy. The output directory must not
exist, so remove the copy of the previous build first:

```console
$ rm -rf images/node-metal-signed
$ chalkbuild sign --key keys/db.key --cert keys/db.crt images/node-metal images/node-metal-signed
signed images/node-metal-signed/chalkos.raw
```

Then check each node's config against the new image, without a node. For an image in a registry,
chalkctl reads the image's header and contract from the registry:

```sh
chalkctl validate
```

`chalkctl upgrade` runs the same check before it changes any node, and stops on a config the new
image does not accept. Config that only the new image accepts, such as a document of a kind an
extension of the new image declares, goes into the node's files before the upgrade. Preview what
it changes with `--diff`, which prints each node's changes as
[`config apply --diff`](change-config.md#preview-the-change) does and changes nothing:

```sh
chalkctl validate node3
chalkctl upgrade node3 --diff --secrets=site.age
```

The run also stops before it sends anything when a node runs another platform than its image in the
cluster files. Changing a node's platform is a reinstall. A node whose image in the cluster
files has another name than the image it runs gets that image, and chalkctl prints the change.

A lab catches a broken image before it reaches the cluster. It runs a kvm image with each metal
image's modules, so it tests the modules, the config and the services they run, but not the
drivers and firmware of the cluster's machines. Upgrade a lab that runs the same software first, with copies
that `chalklab sign` signed, as
[Sign images for a lab](../build/sign-images.md#sign-images-for-a-lab) shows.

## Upgrade one node, then all

Run the command in the cluster files' directory, or name the cluster files with `--file` or a
[context](contexts.md). Cluster files of several clusters need the cluster too, from `-c` or the
context. Start with one node, `chalkctl upgrade node3`, and check it. Then run the command
without a node for the rest. A run that names no node takes every node of the cluster files, so
chalkctl prints the nodes it upgrades and asks before the first change; without a terminal, as in a
script, it refuses unless `--yes` is given. `--diff` and `--until stage` change no running node and
do not ask. This run upgrades the three servers, `node1` to `node3`:

```console
$ chalkctl upgrade --secrets=site.age
upgrading node-metal on metal to <new>: node1, node2, node3
chalkctl: upgrade with no node named changes every node of site, 3 nodes.
Go ahead? [y/N] y
node1: installing <new>
node1: config unchanged
node1: installed <new>, staged as .staged-chalkos_2.efi
node1: activated <new>, which boots next as chalkos_2+3.efi
node1: rebooting into <new>
node1: it did not reboot yet
node1: unreachable: <error>
node1: its boot is not healthy yet: units failed: <unit>
node1: runs <new>, found healthy
node2: installing <new>
...
node3: runs <new>, found healthy
upgraded 3 nodes to <new>
```

`<new>` stands for the new image's name. chalkctl names an image by the first
12 hex characters of its root hash. When the build names a tag or a git revision, they follow in
parentheses, the revision cut to 12 characters, as in `<root hash> (<tag>, <revision>)`.
`<error>` stands for the error of a look that did not reach the node, and `<unit>` for a unit that
failed.
`.staged-chalkos_2.efi` is the staged UKI on a node that was installed with `chalkos_1.efi`, and
`chalkos_2+3.efi` the boot entry its activation gives it: generation 2, with three tries.

The first line names the image, its platform and the nodes that get it. `...` stands
for the lines of node2 and node3, which repeat node1's. Each node shows its steps:

1. `installing` starts sending the image.
2. The config line says what the node's config changes with the image. `config unchanged` means
   the cluster files give the node the config it runs.
3. `installed ..., staged as ...` names the staged UKI. The image checked the config with its own
   checker, renderers included, before the node staged it.
4. `activated ..., which boots next as ...` names the new boot entry.
5. `rebooting into` reboots the node. While chalkctl waits for its new boot, it prints a line each
   time the state of the wait changes: `it did not reboot yet`, `unreachable` with the error of
   the last look, or why the boot is not found healthy yet, such as a failed unit. A node that
   stays in one state prints one line, so a slow boot and a stuck one read apart.
6. `runs ..., found healthy` means the boot was blessed.

On a terminal, an image sent from a directory also prints its progress about every tenth of its
size, such as `node1: sent 40%, 120.0 MiB of 297.3 MiB`. Sizes are in MiB or GiB. Output to a
file or a pipe, as in CI, gets no progress lines.

The last line counts the nodes upgraded.

Without a flavor, the nodes go in batches of `--max-unavailable`, 1 by default. Raise it when the
workloads have spare capacity, because each batch takes its nodes away for one reboot. An image
with a flavor takes its nodes in the waves that the `order` of the flavor's orchestration
descriptor declares.
[`chalkctl upgrade`](../reference/cli/chalkctl_upgrade.md) lists every flag.

`--image` installs an image directory, or a raw image with `repart-output.json` next to it, in
place of the cluster files'. It goes to the nodes that run an image of its name, or to the nodes
the command names, and skips nodes on another platform. A renamed image matches no node that runs
the image before it, so its first upgrade names the nodes. chalkctl sends the image
as the directory holds it and checks no signature, so sign it first:

```sh
chalkctl upgrade --image=images/node-metal-signed --secrets=site.age
```

When the cluster files name the image in a registry, by `source.oci`, the node pulls the image
itself. [Publish images to a registry](../build/publish-images.md) covers the upgrade from a
registry, and [Registries and mirrors](registries.md) the credentials and mirrors. When the nodes
cannot reach the registry, [`chalkbuild pull`](../reference/cli/chalkbuild_pull.md) writes
the image into an image directory, which the cluster files' `source.directory` or `--image` names.

A flavor's descriptor holds each node around its reboot: its `beforeReboot` gates and actions run
once the image is staged, and the image is activated only after them, so a refused gate leaves the
image staged and the node boots its current image. Its `ready` gates and `afterReboot` actions
run once the node booted the new image and complete the reboot.
[Orchestrate a flavor](../build/orchestrate-a-flavor.md) describes the phases.

A flavor may refuse a run that takes its cluster's availability away, such as a database that loses its quorum while one of its two voters reboots.
The refusal names each reason:

```console
$ chalkctl upgrade --secrets=site.age
chalkctl: acmedb loses its quorum while db-1 reboots; pass --allow-disruption to go ahead
```

`--allow-disruption` goes ahead: chalkctl prints each reason before the run and records it in the
run's trail. A descriptor may also declare flags, which `--set <flavor>.<flag>=<value>` sets for
the run, such as `--set acmedb.skipVacuum=true`. chalkctl refuses a flag the flavor's descriptor
does not declare and names the ones it does. `--resume` takes both from the run's record.

An upgrade that stopped continues when you run the same command again. chalkctl skips the nodes that
run the new image, and does not send an image again to a node that holds it with the cluster
files' config. [Running the command again
continues](../how-it-works/node/upgrades.md#running-the-command-again-continues) lists what it does
with each node. A run that failed names its run record on its last line, and `chalkctl upgrade
--resume` continues that run with the images and config it recorded. It continues only while the
nodes' images and config still match what the run recorded, and refuses otherwise; [Runs, fencing
and resuming](runs.md) covers the record, `--resume` and Ctrl-C.

## Upgrade step by step

`--until` stops each node after a step. A later command runs the next step, for one node at a time:

```console
$ chalkctl upgrade node3 --until stage --secrets=site.age
upgrading node-metal on metal to <new>: node3
node3: installing <new>
node3: config unchanged
node3: installed <new>, staged as .staged-chalkos_2.efi
staged <new> on 1 node; chalkctl node activate makes it boot next
$ chalkctl node activate node3
node3: activated <new>, which boots next as chalkos_2+3.efi
node3: chalkctl node reboot node3 boots it
$ chalkctl node reboot node3
node3: rebooting into <new>
node3: runs <new>, found healthy
```

- `--until stage` stages the image on each node and stops. The node keeps booting its current
  image, also across a reboot or a restart of chalkd.
- `chalkctl node activate <node>` makes the image staged on the node boot next. After
  `chalkctl upgrade --image <dir> --until stage`, pass the same `--image <dir>` to it.
- `--until activate` stages and activates the image on each node, and stops before its flavor
  holds it or it reboots. Each node boots the image at its next reboot.
- `chalkctl node reboot <node>` has the node's flavor hold it, reboots it into the image it boots
  next, waits until its boot is found healthy and has the flavor release it, as the upgrade does
  for each node.

Between the steps, `chalkctl config apply <node>` delivers config to the running image and to the
staged one, as [Deliver config to a staged image](change-config.md#deliver-config-to-a-staged-image)
describes.

## Check that it worked

`chalkctl status` names the image a node booted, the entry it booted from, and whether that boot
was found healthy:

```console
$ chalkctl status node3
...
image <new>, booted from chalkos_2.efi
...
```

A blessed entry has lost its counter, so its name has no `+`. A boot that is still being checked
ends in `not found healthy yet`. A node that got its image with `--until stage` shows
`upgrade to <new> staged; node activate makes it boot next`, and one that got it with
`--until activate` or `chalkctl node activate` shows `upgrade to <new> active; it boots next`.

## Go back to the previous image

After an upgrade, a node's inactive slot still holds the image it ran before, with that image's
boot entry and config, until the next upgrade writes over the slot. `chalkctl status` names it:

```text
previous image <old> (upgrade --rollback boots it)
```

`chalkctl upgrade --rollback` boots that image again in place of installing one:

```console
$ chalkctl upgrade node1 node2 node3 --rollback
rolling back 3 nodes to <old>: node1, node2, node3
node1: rolling back to <old>
node1: <old> boots next as chalkos_3+3.efi
node1: rebooting into <old>
node1: runs <old>, found healthy
...
node3: rolling back to <old>
node3: <old> boots next as chalkos_3+3.efi
node3: rebooting into <old>
node3: runs <old>, found healthy
rolled back 3 nodes to <old>
```

The node writes no image. It renames the previous image's UKI to the next generation, here
`chalkos_3+3.efi`. chalkctl runs it in the order and batches of an upgrade, and it takes node names,
`--until activate`, `--max-unavailable` and `--timeout`. The image boots with the config it last
ran, so an operator client file suffices. `--image`, `--diff` and `--retry-failed` do not combine
with `--rollback`. Every node of the run must roll back to the same image, and a second rollback
changes nothing. `chalkctl upgrade` to the cluster files' image undoes a rollback. [A rollback
boots the image before
again](../how-it-works/node/upgrades.md#a-rollback-boots-the-image-before-again) explains how the
run picks its image and when a node keeps none.

Once an upgrade has written over the slot, the way back is an upgrade to the older image directory.
chalkctl and chalkd do not know older from newer and do not warn. Use the image built from the same
commit and `flake.lock`, and keep its directory until the new image has proven itself. Whether the
older image can read what the newer one wrote is for you to check in either case, such as a
database's files after an upgrade of the database.

## If it fails

### A node rolled back during the upgrade

A node whose new image is not found healthy within its tries boots its previous image. The run stops
at that node:

```text
chalkctl: node3: upgrade to <new> failed: rolled back to <old>; its boots logged:
  <journal lines>
```

`<old>` is the image the node runs again. `<journal lines>` are the last 30 lines that chalkd and the
health check logged during the failed boot, such as
`the node did not become healthy within 5m0s: ...`. On a node its flavor holds, `; it stays held by
its flavor` follows `<old>`, or `; it stays` with the words of the descriptor's `holdNote`.
`chalkctl status node3` shows the same lines for as long as the failed image stays on the disk.

The node runs its previous image, and that boot is healthy. To go on:

1. Find the cause in the journal lines. They name what the health check found missing, such as a
   failed unit. [Troubleshooting](troubleshooting.md) helps from there.
2. When the image caused it, the image author fixes the modules and builds the image again. The
   fix changes the store, so the new build has a new root hash. Run `chalkctl upgrade` again with
   it.
3. When the cause lay outside the image, such as a switch port that was down, install the same
   image once more with `--retry-failed`.

Without `--retry-failed`, chalkctl refuses to install an image again on a node that fell back from
it, with the same error, so that an image known to fail does not boot a second time by accident.
A node its flavor holds stays held until a run boots an image on it that is found healthy.

A volume that the failed image's config added stays on the node, and the previous image mounts it
too. The next `chalkctl config apply` for the previous image must name the volume. Without it, the
node refuses the config with
`an earlier config of this image or another added it, with an upgrade or chalkctl config apply
--staged, and it stays on the node; name it in this config too`. Only a reinstall removes the
volume.

[An upgrade rolled back or stopped](troubleshooting.md#an-upgrade-rolled-back-or-stopped) lists
the other messages that stop an upgrade or a rollback, and their fixes.

## Recover a node whose cluster is unavailable

When chalkd is reachable but the flavor's cluster cannot serve an ordinary upgrade, such as when
its hooks fail or its cluster lost its quorum, run `chalkctl upgrade --recover` to install the
repair image over the node API. Name every target explicitly:

```sh
chalkctl upgrade node1 --recover --secrets=site.age
```

The run reaches only the selected nodes, in batches of `--max-unavailable` without coordinator
ordering. It skips cluster version checks, the guard against config changes that normally need an
ordered rollout, and the flavor's role queries, gates and actions around the reboot. Workloads can
be interrupted and the flavor's cluster can lose its quorum. The node's image and config checks,
Secure Boot checks and protection of its fallback image still apply. chalkctl still waits for the
new boot to pass the node's health checks and stops if it falls back. A node its flavor held
before recovery stays held. If the node refuses to overwrite the fallback of an unblessed boot,
`chalkctl upgrade node1 --rollback --recover --secrets=site.age` recovers by booting the
previous image first.

`--recover` is a client option; the installed chalkd needs no new API. Use it with `--until stage`
or `--until activate` to stop before rebooting. Repeat `upgrade node1 --recover` to continue
from the staged or activated image.

## What next

- [Change a node's config](change-config.md) delivers YAML changes without a new image.
- [Orchestrate a flavor](../build/orchestrate-a-flavor.md) declares how a flavor's nodes are held,
  ordered and checked during an upgrade.
- [`chalkctl upgrade`](../reference/cli/chalkctl_upgrade.md) lists every flag.

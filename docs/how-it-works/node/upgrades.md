---
title: "Upgrades"
description: "How a new image reaches a node, how the node writes and checks it, and how it boots it on trial"
---

# Upgrades

An upgrade installs a new image on a node. `chalkctl upgrade` prints each node's progress, here
for one node of a run, shortened:

```text
n1: installing 3fa9c1e2b7d0 (v1.5.0, a1b2c3d4e5f6)
n1: installed 3fa9c1e2b7d0 (v1.5.0, a1b2c3d4e5f6), staged as .staged-chalkos_2.efi
n1: activated 3fa9c1e2b7d0 (v1.5.0, a1b2c3d4e5f6), which boots next as chalkos_2+3.efi
n1: rebooting into 3fa9c1e2b7d0 (v1.5.0, a1b2c3d4e5f6)
n1: runs 3fa9c1e2b7d0 (v1.5.0, a1b2c3d4e5f6), found healthy
```

chalkd writes the image into the node's inactive slot and stages it there once the image's own
checker accepted the node's config. Activating the image gives its UKI a boot entry's name with a
fixed number of tries. The node then boots the new image, and an image that does not become
healthy is replaced by the one before. This page follows one node's upgrade.

For recovery while chalkd answers but the cluster does not, `chalkctl upgrade <node>
--recover` skips cluster version checks and flavor coordination. It still validates the image and
config and waits for a healthy new boot. The node's checks below, including protection of its
fallback image, are unchanged. [Recover a node whose cluster is unavailable](../../operate/upgrade.md#recover-a-node-whose-cluster-is-unavailable)
shows the command and the checks it skips.

## An upgrade replaces the whole image

An upgrade replaces the whole image with another, which its store's root hash identifies. Any
change to an image's modules gives it a new root hash, so a new build needs nothing raised before
it is installed. A node has no packages to update. A new release of any software on it is a new
image, installed like any other.

The node receives three parts of the image, in this order:

- the store's data, the compressed erofs file system that the root hash covers;
- the store's dm-verity hash tree;
- the UKI, signed for Secure Boot.

[Every build leaves room for the next image](image.md#every-build-leaves-room-for-the-next-image)
gives the size of each part.

An upgrade never sends a boot loader, and the node refuses one, so systemd-boot stays as it was
installed. The parts are the ones an install sends, read from the same image, so a node installed
from an image and one upgraded to it run the same bytes.

The node keeps no upgrade state of its own. The slots' partition UUIDs and labels and the UKIs on
the ESP say what is installed. So any step can stop at any point, and running the same command
again continues.

## chalkctl takes each node's image from the cluster files

Without `--image`, each node gets the image the cluster files name for it. chalkctl asks every
node what it runs, refuses a node that runs another platform than that image, and opens each image
directory once for the nodes that share it. The image in the directory must be the build whose root
hash its `metadata.json` names, which `chalkctl status` compares the nodes with. A directory whose
image does not match stays unusable until the image is rebuilt or the directory is linked again. The
root hash stays on the operator's machine, so a new build changes no node's config, and an upgrade
needs no `chalkctl config apply` after it.

With `--image`, chalkctl takes a prebuilt image: a raw image with `repart-output.json` beside it, or
an image directory. It installs the image on the nodes that run an image of its name, or on the
nodes the command names, whatever they run. Nodes on another platform than the image's are skipped
and named. chalkctl prints each node that gets an image of another name than the one it runs. The
check of the node's config against the image's schemas decides whether such an image suits it. In
both cases chalkctl sends the image as the directory holds it, a copy that `chalkbuild sign` signed,
so the signing key stays on the machine that ran chalkbuild. Without cluster files, `--address
NODE=ADDR` names the nodes, and `--image` is needed.

An image the cluster files name in a registry, by `source.oci`, is pulled by each node. chalkctl
resolves the reference to a digest once and reads the manifest, the header and the contract. It
sends each node the reference by that digest, with the header's sizes and SHA-256 sums of the
store, hash tree and UKI. chalkd pulls those layers, through the node's
[`Mirror`](../../reference/kinds.md#mirror) of the registry if it has one, and checks them against
what chalkctl sent. It authenticates to each host with the
[`Registry`](../../reference/kinds.md#registry) of that host, from the config the upgrade delivers
or else the config it runs. It pulls over HTTPS unless that `Registry` sets `insecure`.
[Publish images to a registry](../../build/publish-images.md#upgrade-from-the-registry) covers the
steps.

## chalkctl checks the image before it sends anything

Before it sends anything, chalkctl checks each image against the nodes:

- the UKI boots the store the image holds: its `usrhash=` equals the store's root hash;
- the UKI's os-release sets `IMAGE_VERSION` empty, so systemd-boot orders the node's entries by
  generation, and names the image and its platform;
- the config the cluster files give each node that gets the image suits the `schemas/` and
  `facts/` in the image's directory, as an install checks the config it delivers.

chalkctl checks every node's config before it changes the first node, and a config the image does
not accept stops the run with `the config of <node>: ...`. It needs the cluster files for
that, whatever it authenticates with. Without one, the node's own check is all there is. For an
image in a registry, chalkctl checks the config against the artifact's contract and reads no UKI,
so the node alone checks the UKI's `usrhash=` and os-release.

chalkctl checks no signature. Each node checks the UKI against its firmware's db and dbx before it
writes anything, as [The image](image.md#the-uki-is-checked-against-db-and-dbx-before-anything-runs-it)
describes.

## Operator upgrades carry no config

An upgrade with an admin client file or the secrets file carries config. chalkctl sends each node
its config with the image: the set the cluster files give the node, which it checked against the
image. The image checks the set again, with its own chalkd, and the node keeps it in the new
image's [config slot](config.md#a-node-keeps-one-config-slot-per-image), beside the slot of the
image it runs. The new image boots with its own config, and a fallback boots the previous image
with the config it ran. Config that only the new image accepts, such as a document of a kind its
extension declares, therefore goes with the upgrade.

The [Upgrade](../../reference/api.md#method-upgrade) method needs the operator role, and the admin
role when it carries config or a fallback secret, as `config apply` does. With an operator client
file, chalkctl sends no config. With cluster files it prints one line for the run, in place of a
line per node:

```text
config not delivered: the operator role cannot deliver config; each node gives the image its pending config, else carries its own over
```

Without cluster files, chalkctl sends no config either. In both cases the node gives the new image
its pending config, when it holds one, or else carries the documents of the running image's slot
over, checked against the new image the same way.

Before it asks for any password or drains a node, chalkctl asks the first node it upgrades for its
config. A node that refuses to show its config to the credentials would refuse config with the
upgrade too. The run then delivers no config to any node and prints `<node> refuses to show its
config to these credentials; config not delivered, each node gives the image its pending config,
else carries its own over`. Without cluster files, as with `--image` and `--address
<node>=<address>` outside the cluster files' directory, it prints for each node `<node>: no
cluster files to compare the config with; the node gives the image its pending config, else
carries its own over`.

The pending config is the set that `chalkctl config apply --staged` stores in
`/state/config/pending` on a node without a staged image. Every later `config apply` to the running
image replaces it with the config the running image applied, so the next upgrade boots the config
delivered last. chalkd only parses it there; the image an upgrade installs checks it as it checks
any config. chalkd removes the pending config once the upgrade staged that image, and activated it
unless the upgrade stops at staging, whether the image got it or the upgrade carried config of its
own. An upgrade that fails before, in the image's check or while chalkd stages the image, keeps it.
An activation that fails, in an upgrade that activates the image as well, leaves the image staged
while the node keeps the pending config. Sending that image again without config then rewrites its
slot with the pending config. After the line of the install, the run prints `<node>: the image took
the pending config <version>, which it checked first` or `<node>: the cluster files' config
replaced the pending config <version>`. An upgrade that stages the known-good image a rollback left
keeps the pending config, because that image keeps the config it last ran. So does an upgrade to the
image the node runs already. The run then prints `<node>: keeps the pending config <version> for a
later upgrade`. Should the removal itself fail, chalkd logs it, the upgrade still succeeds, and
status keeps showing the pending config until `config discard` removes it. An upgrade that pulls its
image takes the Registry and Mirror documents from the same config: the upgrade's, else the pending
config, else the running one. A pending config holds no fallback secret, so an upgrade refuses one
that adds an encrypted volume, and the error says to upgrade with the config from cluster files.

The config meets the new image's [change rules](../../build/guard-changes.md) as `config apply`'s
config meets the running image's. The rules compare it with the running slot's config and the
storage STATE records. A storage change that takes a reset or a reinstall is refused, and so is a
change of a setting the rules fix. A new volume is created before the image
boots, while the running image runs. chalkctl sends the fallback secret such a volume is enrolled
with: the recovery key from the secrets file, or a password from `--password-file`. Without
`--password-file`, chalkctl asks for each node's password on the terminal before it drains the
first node. The new image's checker fills in its own defaults on both sides of the comparison, so a
default that changed between the images is no change to a rule that keeps a field's value.
[Config and cluster files](config.md#change-rules-decide-which-changes-a-node-accepts) lists what
each change takes.

Before it sends a node the image, chalkctl prints a line of what the config changes against the
running image's, the slot the new one replaces, such as `n1: config 1 added, 0 removed, 1 changed`.
Without cluster files, the line says there is nothing to compare with. `chalkctl upgrade --diff`
prints the whole comparison for every node and changes nothing.

## The node checks the image against itself before it writes

Before it changes anything, chalkd needs normal mode and checks the image's header against the
running image's os-release and the disk:

- The image ID and platform equal the running image's, and the architecture is the machine's.
- The root hash is not the running one. If it is, the node answers that it runs the image already
  and changes nothing.
- The entry the node booted, and any other the upgrade keeps, is named `chalkos_<generation>.efi`
  with a generation from 1 on and no leading zeros. No name on the ESP gives a generation too large
  for one to follow it in 64 bits. chalkd never writes other names. It refuses to upgrade past one
  placed by hand or corrupted until the node is reinstalled or the entry renamed.
- The root hash is not that of the entry that boots next: the highest generation with tries left
  that the node did not boot. If it is, and the inactive slot holds its store, the image checks the
  config the upgrade carries, as step 4 below does. chalkd keeps the config for the image in
  place of the config it had, and answers that the image is staged already, without writing the
  image again. When the check refuses, it retires the slot and removes the entry and
  the image's config slot, so the running image boots next.
- The running boot was found healthy, when the upgrade would remove the image the node falls back
  to.
- The store and hash tree fit the inactive slot.

Any other root hash is installed as the next generation: a newer image, an older one, or one whose
earlier entry used up its tries, which the retirement then removes.

The UKI is checked when it arrives, before anything can boot it. Its SHA-256 must match the
header. Its os-release must name the same image ID and platform as the header and set
`IMAGE_VERSION` empty. Its `usrhash=` must equal the header's root hash, and its boot tries must be
a positive number. With Secure Boot enforced, chalkd checks its signature as
[The UKI is checked against db and dbx before anything runs it](image.md#the-uki-is-checked-against-db-and-dbx-before-anything-runs-it)
describes.

## chalkd stages the image in five steps and activates it in a sixth

chalkd stages an image in five steps and activates it in a sixth. At every point between them the
disk boots the running image, or, after the last step, the new one with all its tries.

```mermaid
flowchart TD
    start(["Upgrade starts"]) -->|"disk boots: running"| retire["1. Retire the inactive slot"]
    retire -->|"disk boots: running"| write["2. Write and verify the store"]
    write -->|"disk boots: running"| uki["3. Receive the UKI"]
    uki -->|"disk boots: running"| config["4. Check and keep the config"]
    config -->|"disk boots: running"| stage["5. Stage"]
    stage -->|"disk boots: running"| activate["6. Activate"]
    activate -->|"disk boots: new, all tries"| reboot(["Reboot"])
```

The Upgrade call runs all six steps, or the first five when its header asks to stop once the image
is staged, as `chalkctl upgrade` does. The ActivateImage call runs the sixth, which `chalkctl
upgrade` and `chalkctl node activate` call.

1. Retire the inactive slot. chalkd removes every UKI of the image on the ESP except those that
   boot the running store. This includes a UKI that a stopped upgrade left under its temporary
   name, the UKI of an image staged before, and a file whose name gives a generation of the image
   but that is no UKI. A UKI whose
   os-release names no `IMAGE_ID`, such as another system's, stays. A UKI the ESP fails to read
   stops the upgrade. Then chalkd gives the slot's partitions random UUIDs and the label `_empty`,
   so nothing can boot them.
2. Write and verify. chalkd writes the store and hash tree into the slot, checks their SHA-256
   sums and verifies the store read back from the disk against the root hash. A slot that already
   holds this store is not written again.
3. Receive the UKI. chalkd writes it to the ESP as `/EFI/Linux/.chalkos-<root-hash>.efi`, a name
   systemd-boot ignores, and checks it.
4. Check and keep the config. chalkd opens the written store read-only through dm-verity with the
   image's root hash and runs the image's own `chalkd check`, from the system the UKI boots, in a
   sandbox whose `/nix/store` is the image's store. The image checks the config the upgrade
   carries, or without one the node's pending config, or without that the running slot's
   documents, as it checks a delivery once it runs: the set rules, each document's schema, the
   image's change rules against the running
   slot's documents as they were delivered, with the image's own defaults filled in, the storage
   STATE records and the facts the image declares, and every output's renderer and check. The
   checker never sees a Secret's value. chalkd then makes the storage changes the image's rules
   accept, such as a new volume, and writes the image's config slot
   `/state/config/<root-hash>`, with the image's defaults and the delivered Secret values. An
   image without `chalkd check`, built before it existed, is refused. When the check refuses,
   chalkd answers with the reason, removes the UKI and leaves the slot retired. The running image
   stays the next boot, and the next upgrade reuses or overwrites the slot. A pending config
   stays when the image refuses it, and the error names it. A node whose running slot holds no
   documents and that gets none refuses the upgrade.
5. Stage. chalkd gives the slot the partition UUIDs derived from the root hash and the labels
   `store_<hash16>` and `store-verity_<hash16>`, from the root hash's first 16 hex characters. It
   renames the UKI to `.staged-chalkos_<generation>.efi`, of the generation one above the highest
   any name on the ESP gave before step 1, whatever its UKI holds. systemd-boot ignores the name,
   as it does the temporary one, and nothing boots the slot: only a UKI systemd-boot boots looks
   for a store by the slot's UUIDs. An upgrade's sweep of temporary UKIs leaves the staged one,
   so the image stays staged across a restart of chalkd and a reboot, which boots the running
   image. chalkd then records the image's revision and tag in `/state/chalkd/images.json`. It
   forgets the images that no UKI on the ESP boots any more, the staged one counting as a UKI that
   boots its image, with their config slots. A refused upgrade forgets the images it retired the
   same way. Last, chalkd removes the pending config that the image took or that the upgrade's
   config replaced.
6. Activate. chalkd checks the staged UKI again as step 3 checked it, Secure Boot included,
   because db and dbx may have changed since. It does not check the config again: the image's
   checker passed it in step 4. Then it renames the UKI to `chalkos_<generation>+<tries>.efi`, of
   the staged generation, or one above the highest any name on the ESP gives when that is higher.
   The rename is the only change, so an activation that fails leaves the image staged. ActivateImage
   refuses when no image is staged, when the staged image has another root hash than the one the
   request names, and when STATE keeps no config slot of the image.

The running slot and its UKI are never written. When the client stops sending, chalkd stops
between steps, never in the middle of a partition table change.

## The node boots the new image on trial

Once the image is staged, chalkctl has the node's flavor hold it, activates the image, reboots the
node and waits until it runs the new image's root hash in a new boot, as the boot ID in its status
tells, and its boot was found healthy: the entry is blessed, and the node's status, which runs the
health check's checks when chalkctl asks, finds the boot itself healthy. The status check also
covers the boot of an entry blessed before, which systemd-boot does not count.
`chalkctl node reboot` runs the same step. Once the boot has settled, after systemd finished
starting it and the image's health timeout passed, chalkctl stops when the boot stays unhealthy for
a minute. A check that fails once, such as a health hook that answered late, does not stop
it, and a healthy look starts the minute over. systemd-boot counts the new entry's tries, and the
health check blesses the entry once the boot is good. A boot is good when chalkd serves, the
flavor's plugin or the common checks of the config and the boot's units pass, and then each node
health hook of the image's descriptor answers `OK`, in this order.
[Boot, health and rollback](boot-and-rollback.md) explains the counted tries, the health check,
the blessed boot and the fallback.

chalkctl upgrades the nodes that act for the others, the coordinators a flavor names, one at a
time, and then the other nodes in batches of `--max-unavailable`, 1 by default. A node whose
flavor names no coordinators counts among the other nodes. Within each of the two groups the nodes go in the order
of their names. A batch that fails stops the run once the batch's other nodes finish. With
`--until stage`, it stages the image on every node and stops, and `chalkctl node activate` later
makes it boot next. With `--until activate`, it stages and activates the image on every node
without holding or rebooting it, and each node boots the new image at its next reboot. A node that
has the image staged or active already gets the image again only when the config kept for it is
not the cluster files'. The node then replaces that config without writing the image again.
Staging another image replaces a staged one. An image the run leaves staged or active boots with
the config the upgrade gave it, unless a later `config apply` changes it.

## A rolled-back node stops the run

A run stops at the first node that fails and leaves the rest as they are. The most important case
is a rollback: a node that fell back from the new image. The error names the node and the image it
runs again, and the journal lines its failed boot recorded follow it:

```text
chalkctl: n2: upgrade to 3fa9c1e2b7d0 (v1.5.0, a1b2c3d4e5f6) failed: rolled back to 81bd02c4a9e1 (v1.4.0, 0f1e2d3c4b5a); it stays held by its flavor; its boots logged:
```

A run also stops when a node does not come back healthy within `--timeout`, 30 minutes by
default. On a node its flavor holds, the error then ends with
`it stays held by its flavor; run the command again to wait for it and release it`. A flavor that
names its hold replaces `held by its flavor` with its own word, such as `cordoned`.

## Running the command again continues

Running the same command again continues where the last run stopped:

- A node that runs the new image with a blessed boot is skipped.
- A node that booted the new image and is still being counted is waited for.
- A node that has the image staged or active already is activated, where it is staged, and
  rebooted without the image being sent again.
- chalkctl releases only the nodes it held itself.

An image whose transfer was interrupted leaves the inactive slot empty, and the node keeps booting
its current image. The next run writes the slot in full.

A rerun plans afresh from the cluster files. `--resume` continues the recorded run with the
images, config versions and options it recorded, and refuses to run when the cluster files now
gives a node something else; [Runs, fencing and resuming](../../operate/runs.md) describes the
record and `--resume`.

A node that fell back from the image stops every later run too, so a known-bad image never boots
again by itself. `--retry-failed` installs it once more on such nodes, as the next generation, for
a failure that lay outside the image. Each node is upgraded once per run, so a second fallback
stops the run again. Usually the fix is a new build, which has a new root hash and is installed
like any other image.

## Runs and ensure steps

`chalkctl upgrade`, `chalkctl node reboot` and the deliveries of `chalkctl config apply` run on
the orchestration engine in `pkg/sdk/engine`. chalkctl chooses the nodes and their images, decides
whether the run delivers config and asks for passwords and the confirmation. The engine plans the
run and takes each node through its steps. A `chalkctl node reboot` with `--fingerprint` or
`--insecure`, for a node in maintenance mode, is the exception: it sends `Reboot` to the node
directly and leaves no run record.

The plan reads the nodes the run changes before anything is sent: their images, their status and
their roles in their flavors' clusters. It also finds the cluster's coordinators, the nodes that act
for the others, such as a database's voters: those the cluster files declare and, without
cluster files, those that report the role when asked. `chalkctl node reboot n2 --no-drain` reads
only `n2`. Coordinators form a wave of their own each. The other nodes follow in waves of
`--max-unavailable`. Before the first wave, the engine takes a fencing token over every node of the
cluster. It then saves the run's record in the run directory, `runs/` beside the secrets file by
default, as `<cluster>.json`, with its trail beside it.

Each node goes through the ensure steps below. A step reads the node before it acts and does
nothing when the node already reports the result, so a rerun continues from what the nodes
report.

| Step | Done when the node reports | Otherwise |
|---|---|---|
| `ensure-staged` | the image's root hash staged, with the run's config version | `Upgrade` with `stage_only` |
| `hold` | (recorded) | the flavor's `beforeReboot` gates, then actions, such as a quorum check and moving a leader away |
| `ensure-activated` | the staged image boots next, or runs | `ActivateImage`, or `RollbackImage` for a rollback |
| `ensure-rebooted` | another boot ID | `Reboot` |
| `ensure-booted` | the image runs, blessed and healthy | wait; a fall-back ends the run |
| `ready` | the flavor's `ready` gates pass | wait |
| `release` | (recorded) | the flavor's `afterReboot` actions, such as letting the node take work again |

`--until stage` stops after `ensure-staged` and `--until activate` after `ensure-activated`.
`chalkctl node reboot` starts at `hold`, and with `--no-drain` it skips `hold` and `release`. The
engine records each step before it sends the node anything, so the record names the step a run
stopped in.

`ensure-rebooted` and `ensure-booted` tell the new boot from the one before by its boot ID. chalkd
always reports one. A node that reports none cannot show that a reboot into the image it already
runs, as `chalkctl node reboot` does, happened at all, so the engine waits until `--timeout` and
fails the run.

`chalkctl config apply` delivers config to the running image, so its nodes do not reboot. The
engine takes each node through the live steps below, one node at a time, in the order the command
names them:

| Step | Done when the node reports | Otherwise |
|---|---|---|
| `hold-delivery` | (recorded) | the flavor's `beforeDelivery` gates, then actions, such as a quorum check |
| `ensure-delivered` | the config version with its activation finished, or a trial of it | `ApplyConfig`, on trial for an ordered coordinator |
| `delivered` | the flavor's `delivered` gates pass | wait until the trial's deadline, then roll back |
| `ensure-confirmed` | no trial, the config version runs | `ConfirmConfig` over a new connection |

A flavor's constraint, such as a database's rule that its nodes run at most one minor version
apart, bounds how far apart the versions its
cluster's nodes run may be. When the config changes what a constraint bounds, the plan has the
constraint check what the cluster's nodes run, and the delivery is ordered: the coordinators go
first, one at a time, each held by `hold-delivery` and on trial until its `delivered` gates pass,
then the other nodes. A delivery that changes nothing a constraint bounds skips `hold-delivery`
and goes to the nodes in the order given. `--until deliver` stops after `ensure-delivered` on the
first node that got the config and leaves its trial open. `chalkctl config confirm` runs
`delivered` and `ensure-confirmed` for such a trial.

A node can run the config version while its activation of it failed or was interrupted, as when
chalkd restarted part way through. `ensure-delivered` does not count such a node as done: it
delivers the config again, for good, since a trial needs a config that changes the node. The
activation it resumes can restart services as a new config does, so an ordered delivery holds a
coordinator by `hold-delivery` first, as for any other delivery. `hold-delivery` is recorded once
one of the flavor's `beforeDelivery` actions runs; gates alone hold nothing.

The record holds the run's inputs, its waves and each node's state and step, and is saved before
every step sends anything. A resume reads it back: it takes a new fencing token, keeps the run's
ID and the nodes its hooks chose, and settles what the run sent before the waves continue, so it
sends nothing twice. An open trial the run delivered is confirmed once the `delivered` gates pass,
also one whose delivery's answer the record lacks, and a trial the node rolled back by itself is
delivered again. A node whose boot ID moved on from the one the record's `ensure-rebooted` step
expected, or whose reboot the record says was sent, is waited for and released without a second
hold or reboot. A run that stops at a Ctrl-C stops between waves, once
each node of its wave reached `release` or the end of its trial.

## Runs from a descriptor

A flavor whose images carry an orchestration descriptor, as [Orchestrate a
flavor](../../build/orchestrate-a-flavor.md) writes one, is run from it. A flavor without one keeps
the Go policy of its SDK flavor, when its chalkctl is built with one, and a flavor with neither has
no roles: its nodes change in batches of `--max-unavailable`, with no holds and no gates. One run
can hold flavors of both kinds; each node follows its own flavor's rules.

The plan decides which descriptor each flavor follows:

| Run | Follows | Refused when |
|---|---|---|
| upgrade | the descriptor of the images the nodes get | the images of one flavor carry different descriptors |
| rollback | the descriptor of the image the nodes boot again | |
| reboot, delivery | the descriptor the flavor's nodes run | the nodes of the flavor's cluster run different descriptors |

The refusal of a reboot or delivery names each descriptor's digest and nodes, and asks to finish
the upgrade first:

```text
chalkctl: the nodes of the acmedb flavor run different orchestration descriptors:
  sha256:41c0a9e2b7d4… (db-1, db-2), sha256:7d2e60f1c8a3… (db-3); finish the upgrade first:
  chalkctl upgrade
```

With a descriptor, the plan reads every node of the cluster: its status, its config, its image's
facts and the answer of the descriptor's facts hook, which the node's roles come from. The engine
reads them again before each wave, so a step sees the cluster as it is.

The descriptor's `order` makes the waves. Each entry takes the nodes that no entry before it took
and whose `select` holds, `maxParallel` at a time, or `--max-unavailable` at a time without it. An
entry whose `when` holds for none of its nodes is skipped, and its nodes fall to the last waves,
which take every node no entry took. A delivery of a flavor whose `order` has no entries goes one
node at a time, in the order the nodes are named, as a delivery to nodes without a descriptor does.

In a delivery, every node passes its `beforeDelivery` phase before it gets the config and its
`delivered` gates after. A node on trial retries the `delivered` gates until the trial's deadline
and is confirmed once they pass. A node of an entry with `maxParallel: 1` always gets its config
on trial, as a coordinator of an ordered delivery does. A node that gets its config for good runs
the gates until the phase's `timeout`, and a failure stops the run before the next wave. A node
that runs the config already runs the `delivered` gates too, so a rerun after a failed gate checks
the node before it goes on. The gates read the node's current config and facts before each
attempt. `chalkctl config confirm` runs the `delivered` gates of the descriptor the node runs. An
upgrade's node that runs the target image already, with other config, gets the run's config the
same way, through its `beforeDelivery` phase and `delivered` gates, without a reboot, unless the
upgrade stops at `--until stage`, which changes no running node. A delivery `--until deliver`
gives its nodes the config one at a time, so it leaves one trial open.

Each step of a phase calls `HookService.Run` on the target, on one node `on.anyOf` selects, or on
every node `on.each` selects, `maxParallel` at a time. An `on.each` action starts no more nodes
once one denied it. An `on.each` gate does not pass while a node of the cluster could not be read:
the run reads the node again on each attempt, and at the phase's `timeout` its `onTimeout` decides. The node an `on.anyOf` step asks is pinned in the record, and a
resume asks it again; the step moves to the next node only when the call does not reach the node.
A write hook asks its pinned node also when the selector no longer matches it, as after the
leader changed, and moves to another node only when its call never left chalkctl, as when the
connection could not be made. Once a call may have reached the node, the record says so, and the
step asks that node alone, also after a resume and while the node is not reached, and the node
replays the result it kept. Arguments that do not evaluate fail the step without asking
another node.
A hook's answer decides what the run does:

| Answer | From a gate | From an action |
|---|---|---|
| `OK` | the gate passes | the next step runs |
| `RETRY` | asked again after its delay | asked again after its delay, until `--timeout` |
| `DENIED` | asked again until the phase's `timeout`, then the node fails | the run fails with the hook's reason |
| `DENIED` with a reason in the step's `done` | counts as `OK` | counts as `OK` |
| a failed hook, `HOOK_FAILED` | the run stops at the step | the run stops at the step |

Each step has its own name in the run: the node it is about, the hold the node is in, the phase
and the step's place there, as `upgrade/db-1/beforeReboot/actions[1]/drain`. chalkd keeps a write
hook's result by run and step, so a resume after a crash gets the result of a step that ran
rather than running it again. A node released and then held again in the same run, as when a
stopped run is resumed, has steps of its second hold, `upgrade/db-1/h2/beforeReboot/…`, which run
anew. The record counts a hold when it starts, unless the node is still held by a hold the resume
continues; a resumed hold or release keeps its steps and gets the results of those that ran. Two
steps of one hook in a phase have a result and a pinned node each.

`--resume` calls a failed step again. Once an action of a phase ran, the phase's gates run again,
so a gate checks the state the action left. A phase whose `onTimeout` is `pause` pauses the run at
a gate's timeout, as [Cluster health and pauses](#cluster-health-and-pauses) describes, and runs
the phase again once the cluster's health settled. The `ready` gates of a rebooted node are
retried until the phase's `timeout`, else until `--timeout`. A `ready` phase whose `onTimeout` is
`pause` pauses the run there, at the node's ready gate: the node stays held on its new image and is
not rolled back, and the gates are asked again once the cluster's health settled. Pauses longer
than `--max-pause` stop the run Paused, and `--resume` waits for the node's ready gates again. A
run that fails at a ready gate names it, as `waiting for db-1's ready gate: …`. Each distinct answer goes into the
trail once, as
`db-1: beforeReboot gate quorum on db-2: DENIED acmedb/LAGGING "behind by 4 MiB"`.

A node counts as held from its hold's first action on. When the hold fails after that action
started, such as a leader transfer that started and then timed out, the run runs the phase's
completion actions before it fails, so the node does not stay held. When a node answers that
it runs the run's image already and runs other config than the run gives it, the engine delivers
that config before the node is done.

Before the run starts, preflight refuses a run that reboots a node of the container platform,
with the reason `chalkos.dev/UNSUPPORTED_ON_PLATFORM`, before any hook holds it. It then checks
what the descriptors ask, and refuses the run with the rule's message:

- each `--set` names a flag of the flavor's descriptor, of its type, and a flavor a node of the run
  carries;
- each `consistency` rule holds over the cluster's desired documents;
- each `constraints` rule holds over the cluster as the run leaves it: a run's node with its
  desired image once the run reboots it into it, and its desired config and `change.documents`
  once an upgrade boots it with it or gives it to a node that runs the image already, or a
  delivery gives it; a reboot and a rollback give no config. The other nodes keep what they run,
  and their `changes` are of their running state;
- no disruptive gate the run passes holds its condition, unless the run has `--allow-disruption`;
  a delivery checks the `beforeDelivery` gates of every node it gives the config, and an upgrade
  those of a node that runs its image already.
  Then preflight prints each reason, and the gate passes without its hook, with the reason in the
  trail;
- the cluster's health is OK, unless the run has `--allow-degraded=<reason>`, which the record
  keeps.

The plan reads the descriptors of the nodes the run changes: a reboot or a delivery whose nodes
run no descriptor follows their flavor's Go policy, if any, and does not look for a descriptor on
the other nodes. A node's config documents are read only for a descriptor whose expressions read
them, or give a hook or compare a value that carries a config whole, as a node, a list of nodes,
a change or a config, which takes the admin role; a config's version comes from
the node's status. The operator role reboots nodes of a flavor whose descriptor reads no documents,
unless the cluster is known without cluster files and the descriptor reads the desired ones,
which are then the running ones.
Introducing a descriptor through an upgrade needs the running images to serve its facts hook,
which the plan calls on the nodes before they run the new images.

`--recover` skips the rest of preflight, the facts hook, roles and every step, as it skips a Go
policy's; it still refuses to reboot a container node.

### Cluster health and pauses

A flavor whose descriptor names `health.cluster` has its cluster's health looked at by the engine:
in preflight, then every `interval` while the run runs. A run starts on a healthy cluster:

| When | What the engine does |
|---|---|
| preflight | health must be OK, else the run is refused; `--allow-degraded=<reason>` starts it anyway |
| before the first wave, and after each | waits until a look after that point finds health OK for `settle`; a delivery settles before the first node it changes, and after a wave only when the wave changed a node, so a delivery to nodes that run the config already does not settle |
| throughout | an unexpected degradation pauses the run at its next safe point |
| paused | waits until health has been OK for `settle`, then resumes by itself |

The safe points are before the first wave, after each wave and before a node's hold. A run never
pauses between a hold and its release, or with a trial it could still confirm: a node's steps run
to its release or the end of its trial first. Completion steps run while the cluster is degraded:
`afterReboot` actions marked `completion`, a trial's confirmation and its rollback.

```text
$ chalkctl upgrade
cluster: health OK
cluster: settle 2m: OK
db-1: beforeReboot action leader-transfer on db-1: OK ""
db-1: rebooting into acme-2
db-1: runs acme-2, found healthy
cluster: health DENIED acmedb/LAGGING "db-3: 40 MiB behind"
run: paused: ClusterDegraded at a safe point (after db-1); resumes 2m after the cluster is healthy
cluster: health OK
cluster: settle 2m: OK
run: resumed
db-2: installing acme-2, which it pulls from registry.example/acme-2
```

A paused run stays in the foreground and resumes by itself. Once a pause lasted `--max-pause`
(30 minutes unless set), the run stops at its safe point, records `Paused`, and chalkctl exits 1
with the command that continues it:

```text
chalkctl: paused lab-20261204-43 after db-1: DENIED acmedb/LAGGING "db-3: 40 MiB behind"; resume with: chalkctl upgrade --resume --secrets lab.age
```

A phase's `expectDegraded` keeps the degradation the node's own reboot causes from pausing the
run, for at most its `for`, as [Orchestrate a flavor](../../reference/orchestration.md#cluster-health)
describes.

A run stopped after it activated a node's image and before it rebooted the node undoes the
activation before it releases the node: `DeactivateImage` has the node boot the image it runs
next again, and the image stays staged. A node the run could not undo it on stays held, with the
error that says so.

### Stages from a plan hook

A flavor whose descriptor names a `plan` hook splits an upgrade or a delivery into stages, so the
flavor decides which nodes go first and what must hold before the next ones follow. After the run
takes its fence, the engine calls the hook once, on one node:

| Run | Node | Image the hook runs from |
|---|---|---|
| upgrade | the first coordinator, by name, whose running image carries the descriptor the run follows, compared by digest | its running image |
| upgrade, when no coordinator runs it | the first coordinator, by name, that the run upgrades, else the run's first node, once the engine staged the target image there | the staged image |
| delivery | the first coordinator of the flavor, by name, else its first node | its running image |

The target image thus plans the way to itself. A cluster in the middle of an upgrade, whose nodes
run different older images, plans with the target's descriptor all the same. The engine reads each
node's facts through the facts hook of the target's name, on whatever image the node runs. A node
whose image lacks that hook fails the plan. A fact that the target's descriptor reads and an older
image doesn't give fails the expression that reads it with `no such key`.

The hook gets every node of the flavor with its running and desired config and image facts and its
facts hook's answer, and the run's flags, as `--set` gave them, and answers with stages, as [Orchestrate a
flavor](../../reference/orchestration.md#plan-hooks) describes. Each stage takes the run's
nodes that its `select` holds for, in waves of its `order`; a node may be in several stages, as a
config stage and then an image stage. A last stage, `rest`, takes the nodes that no stage gives
what the run gives them, in the waves a run without a plan has. `chalkctl upgrade`
lists the nodes it upgrades before the run takes its fence; the stages come after, and the engine
says each one as it starts, so the order they give can differ from that list.

```text
$ chalkctl upgrade
plan: acmedb/plan on cp3 (running image), descriptor sha256:41c0b2e9d1a7…
stage 1  coordinators  reboot  cp1 → cp2 → cp3
cp1: installing acme-2, which it pulls from registry.example/acme-2
…
stage 2  workers  reboot  w1 → w2
…
upgraded 5 nodes to acme-2
```

A stage starts once the cluster settled after the wave before it. The engine reads the cluster
again, then looks at the stage in this order:

1. When its `done` holds, the stage is skipped, `skipped: done`. When the stage gives its nodes
   what the run gives them, those no later stage gives it move to the rest stage. A node there
   that runs what the run gives it, found healthy and released, needs nothing.
2. When a `constraints` rule does not hold over the cluster as the stage leaves it, the run fails:
   `stage config: constraint small: the Database grows past 4`. Each node of the stage counts
   with the image and config the stage gives it, merge patches applied to the documents it runs,
   and the other nodes as they run.
3. When its `requires` does not hold, the run fails before the stage's first node:
   `stage workers requires cluster.nodes.all(n, !n.status.acmedb.leader), which does not hold`.
   The engine checks it once and doesn't retry it.

A stage that gives the desired image upgrades its nodes with the run's config. A stage on the
running image delivers its config alone, without a reboot, as `chalkctl config apply` does:
through the `beforeDelivery` and `delivered` phases, a coordinator on trial and confirmed before
the next node. That config is the desired one, or the stage's merge patches applied to the
documents the node runs, which `chalkctl` reads with the admin role. The record names each node's
delivery class in its stage, `reboot` or `live`; a node that runs the stage's image already is
`live`. A stage whose nodes all run what it gives runs all the same: a node still held, or whose
boot was not found healthy yet, is waited for and released.

```text
$ chalkctl upgrade
plan: acmedb/plan on cp1 (running image), descriptor sha256:41c0b2e9d1a7…
stage 1  wal-format  live  cp1 → w1 w2
cp1: delivering config 9e1f… on trial until 2026-12-05T14:20:00Z
…
stage 2  replicas  reboot  w1 → w2
…
```

A `DENIED` answer refuses the run before any node changes:

```text
chalkctl: plan refused by acmedb/plan on cp1 (acmedb/DOWNGRADE_UNSUPPORTED): acmedb 2.4 → 2.3 is a downgrade, which the WAL format does not allow; nothing was changed
```

When the plan ran from an image the engine staged, that node keeps the image staged, and the
refusal doesn't say that nothing was changed. The staged image replaced the image the node kept in
its inactive slot, so `chalkctl upgrade --rollback` no longer boots that image on the node.

The record keeps each stage with what the hook answered of it, its state, why it was skipped, and
how often the run planned (`plans`). `chalkctl runs describe` lists the stages before the nodes:

```text
planned 1 time
stage 1 coordinators (reboot): succeeded
stage 2 workers (reboot): failed
```

`--resume` calls the plan hook again, and the resumed run's stages must lead the new answer. It
goes on with the first stage the run did not finish, so a stage of intermediate config does not
deliver it again over the nodes' newer config. A plan that changed refuses the resume before the record changes, so each node keeps where
the run left it:

```text
chalkctl: the plan changed since run lab-20261205-4: coordinators, workers → workers; run the command again without --resume
```

## A disruption hands a held node to its infrastructure

A disruption is a run that holds one node, lets its infrastructure interrupt it in place, and
releases it once it is back. It covers maintenance that chalkd does not run itself, such as a
hypervisor host's drain or a firmware update. A front end such as the chalkos controller starts
it; chalkctl starts none, and `chalkctl runs describe` lists the kind as `disrupt`.

A disruption has the steps of a reboot, with the reboot left to someone else:

| Step | Done when the node reports | Otherwise |
|---|---|---|
| `hold` | (recorded) | the flavor's `beforeReboot` gates, then actions |
| `hand-over` | (recorded, state `HandedOver`) | the request's `HandOver` |
| `ensure-returned` | the image it ran under the hold, blessed and healthy, in any boot | wait, until `Timeout` |
| `ready` | the flavor's `ready` gates pass | wait |
| `release` | (recorded) | the flavor's `afterReboot` actions |

The flavor sees a reboot: its descriptor needs nothing new, and its gates hold the node as they
would for `chalkctl node reboot`. The image is the one the node ran under the hold, so no
constraint runs. The hold is mandatory: a disruption refuses `NoHold` and `Recover`, which would
skip it.

The engine calls `Request.HandOver` once the node is held. `HandOver` lets the infrastructure act
and returns once the interruption is over. The wait that follows accepts the boot the node kept,
as after a live migration, as well as a new boot, as after a firmware update:

```go
rec, err := e.Plan(ctx, engine.Request{
	Kind:  engine.KindDisrupt,
	Nodes: []string{"node-1"},
	All:   all,
	HandOver: func(ctx context.Context, node string) error {
		// Tell the infrastructure it may take the node, and return once it is done.
		return waitForMaintenance(ctx, node)
	},
})
```

`HandOver` returns `engine.ErrNotHandedOver` when it handed the node to nobody, as when the request
was withdrawn before approval. The engine then releases the node at once, without the wait for its
boot, and the run succeeds with the reason `not handed over`, which the record keeps from the
release on, so a resume reports it too. Any other error of `HandOver` fails
the run and keeps the node held, because the infrastructure may have interrupted it.

The engine records `hand-over` before it calls `HandOver`, as it records `ensure-rebooted` before
`Reboot`. A stop or a failure before `HandOver` is called releases the node, and a hand-over
already recorded goes back to `hold` in the record, so a resume holds the node again before it
hands it over. A stop once `HandOver` was called keeps the node held until it is
found ready, so the infrastructure can finish and a node whose boot is not known healthy takes no
work. A resume of a node recorded as handed over calls `HandOver` again and does not hold the
node a second time. `HandOver` must then wait for the same interruption, or return at once when
it is over, so the run goes on to `ensure-returned`.

The fixture flavor's disruption of `node-1`, whose infrastructure reboots it, as the image tests
simulate it:

```text
wave 1: node-1
node-1: beforeReboot gate echo on node-2: OK ""
node-1: handed over
node-1: runs 010101010101, found healthy
node-1: afterReboot action settle on node-1: OK "settled"
run Succeeded
```

## A rollback boots the image before again

After an upgrade, the inactive slot holds the image the node ran before, and its UKI and config
slot stay too. An upgrade removes an image's UKIs before it writes over that image's slot, so a
UKI on the ESP of an image the node does not run means the slot still holds its store.
`chalkctl upgrade --rollback` uses that to boot the image again without sending it.

chalkd's RollbackImage refuses an image whose config slot STATE no longer keeps, since the image
would boot without config. It checks that the inactive slot still holds the store and checks the
UKI as an upgrade checks a new one, Secure Boot included, because db and dbx may have changed since
the UKI was installed. Then it renames the UKI to the next generation. Nothing is written to the
slot. While the running image's boot was found healthy the new name carries the UKI's tries, so
the boot is counted and falls back to the running image. Before that it carries none, as
[Boot, health and rollback](boot-and-rollback.md#a-blessed-image-is-rolled-back-only-on-request)
explains. An upgrade's staged or active image has written over the inactive slot, so a rollback
is refused while the slot holds one. A node also keeps no previous image after an install, and
after an upgrade or rollback it fell back from.

A counted rollback that fails its tries falls back to the image the node ran, and the run stops
with `<node>: rollback to <old> failed: it fell back to <new>`. A node whose running image was not
found healthy yet gets the image before without boot counting. That image was found healthy
before, so it is the node's known-good image again, and the node never falls back from it.
chalkctl says so on the `boots next` line, releases the node once its flavor reports it ready, and
ends the node's steps with `<node>: runs <old> (its boots are not counted)`. Until the running boot
is found healthy, the node keeps the config that image last ran, and refuses `config apply
--staged` and an upgrade to that image with other config.

The run around it is an upgrade's: the same order, batches, flavor hooks, reboot and wait for a
healthy boot. chalkctl picks one target image for the run at plan time, from the selected nodes'
status. chalkd records on STATE the image the last rollback went to, `/state/chalkd/rollback`,
and status reports that record while the node runs or stages the image. A node's vote is that
record, else its previous image. Nodes that already run the target are skipped, so a run started
again continues instead of booting the rolled-back nodes forward, and a second rollback after a
finished one changes nothing. Nodes whose votes differ are refused before anything changes. Votes
differ on a cluster whose pools run different images, and for a node that
went through other upgrades, such as one installed after the others' last upgrade: its previous
image is the one it was installed with. A rollback run with `--until activate` boots at the next
reboot.

An upgrade removes the record. `chalkctl upgrade` to the cluster files' image therefore undoes a
rollback once the node runs the image before: the newer image is still in the inactive slot and
is reused without being written again. An upgrade to the image the node runs leaves a staged
rollback staged.

## A downgrade is an upgrade to another root hash

chalkd has no notion of older or newer. A downgrade is an upgrade to another root hash, installed
as the next generation, so systemd-boot boots it first like any upgrade. When its tries are used
up, the node falls back to the image it ran. When the inactive slot still holds the older image,
as after one upgrade, its store is not written again. Neither chalkctl nor chalkd warns of a
downgrade. Whether the older image still suits the node's data, such as a database's,
is for the operator to know.

## Secure Boot decides which images a node trusts

chalkd checks an image's platform, the node's config and the store the UKI boots. Secure Boot
decides whose images a node runs, as
[Secure Boot limits a node to images the key holder signed](security.md#secure-boot-limits-a-node-to-images-the-key-holder-signed)
explains, together with what an operator can install without it.

An image a node pulls from a registry passes the same checks as a streamed one, against the
digests and root hash chalkctl read. The registry needs no more trust than a directory
an image is streamed from.

After a rotation of the cluster CA, images whose Bootstrap CA is the cluster CA are rebuilt with
the new one and rolled out with `chalkctl upgrade`, which brings the trust of maintenance mode up to
date for nodes that are installed again later. Images with a Bootstrap CA of their own need
nothing.

## Limits

- Every node receives the whole compressed store with its hash tree and UKI. There are no delta
  updates, and nodes do not share a download.
- An image reaches a node only when chalkctl starts an install or an upgrade: streamed from a
  directory, or pulled from a registry.
- An upgrade never updates systemd-boot.
- The health check does not cover workloads. An image that breaks only workloads is blessed, and
  the run continues.

## Related pages

- [Boot, health and rollback](boot-and-rollback.md) for boot counting and the health check.
- [The image](image.md) for what an image holds and how its root hash identifies it.
- [Upgrade nodes](../../operate/upgrade.md) for the task, step by step.
- [`chalkctl upgrade`](../../reference/cli/chalkctl_upgrade.md) and the
  [Upgrade](../../reference/api.md#method-upgrade) method for the details.

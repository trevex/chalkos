---
title: "Troubleshooting"
description: "Find the cause of a node's symptom and the page that fixes it"
---

# Troubleshooting

This page is for an operator who sees a node misbehave and does not know why yet. Each section
starts from a symptom, names the likely cause and links the page with the fix. Most symptoms show
in `chalkctl status` first. [Status, logs and the console](status-and-logs.md) explains each of its
lines.

## Before you begin

You need a reader client file or the secrets file, for `chalkctl status` and `chalkctl logs`. For
a symptom that shows before chalkd serves, you need the node's console: its BMC, a screen, or
`chalklab console` in a lab.

Run `chalkctl status` on the node first:

```sh
chalkctl status node1
```

Then find the symptom below.

## The console asks for a passphrase

The node stops early in the boot and asks for the passphrase of `state`.
[The console asks for a passphrase at boot](recover-node.md#the-console-asks-for-a-passphrase-at-boot)
gives the causes, the recovery key that unlocks the node and how to make the prompt go away.

## The node is in maintenance mode after the install

The console shows a fingerprint again, and `chalkctl status` cannot verify the node. The machine
booted the installer medium again, or the install did not finish.
[The node is in maintenance mode](recover-node.md#the-node-is-in-maintenance-mode) has both
fixes.

## The node stops in the initrd, or a NIC or disk is missing

The console shows the node stopping in the initrd because it finds no system disk. Or a network
card is missing from `chalkctl node diag node1 links`, or a disk from `lsblk` in a shell on the node.
`lsblk` and `dmesg` are on images built with `chalkos.debug.tools`, as
[Reach the node's debug tools](status-and-logs.md#reach-the-nodes-debug-tools) describes. The image lacks the device's driver, or the firmware the driver loads, and `dmesg`
names a firmware file that failed to load. A disk controller's driver must also be in the initrd.
The image author adds it, as [Add software, drivers and kernel modules](../build/add-software.md)
describes.

## The node cannot reach an address

An image pull, a time server or a peer times out, and the journal names an address. The node's
diagnostics narrow it down without a shell on the node. Check the route, then the address, then
the port, then the name:

```sh
chalkctl node diag node1 route-get address=2001:db8::5000
chalkctl node diag node1 ping address=2001:db8::5000
chalkctl node diag node1 tcp-connect address=2001:db8::5000 port=443
chalkctl node diag node1 dns-query name=registry.example.org type=AAAA
```

`route-get` names the interface and gateway the kernel picks for the address. It fails with
`RTNETLINK answers: Network is unreachable` when no route covers the address. A missing route or
a wrong interface comes from the node's network documents, which
[Write a node's config](node-config.md) covers. A route that is right while `ping` and
`tcp-connect` fail points at the network past the node, or at a firewall. `nft-ruleset` shows the
node's own. `ping`, `dns-query`, `tcp-connect` and `nft-ruleset` need an operator client file.
[Run the image's diagnostics with chalkctl node diag](status-and-logs.md#run-the-images-diagnostics-with-chalkctl-node-diag)
lists every diagnostic.

## A volume is missing or not mounted

The volume table of `chalkctl status` shows `missing` or `not mounted`, and a line
`disk <name>: <problem>` names the disk. A pinned disk is gone, carries other data, or sits behind
a controller without a driver. [Add storage volumes](storage-volumes.md#if-something-goes-wrong)
covers each case.

## The node refuses a storage change

`chalkctl config apply` fails with `the config takes chalkctl storage reset: ...` or
`the config takes a reinstall of node1: ...`, and the node keeps its previous config. The change
shrinks, reformats, re-encrypts, moves or removes a volume.
[If it fails](change-config.md#if-it-fails) on the config page lists what to do.

## A config rollback or trial is refused

`chalkctl config rollback`, `config confirm` or `config apply --try` stops before the node changes
anything.

- `Volume scratch: the config removes it; only a reinstall of node1 removes a volume` from
  `config rollback`: the previous config lacks a volume that the last delivery added. Keep the
  current config, or reinstall the node.
- `node1 keeps no previous config of the image it runs; it keeps one once config apply replaced the
  config the image was installed or upgraded with`: an install or an upgrade wrote the config, so
  there is nothing to roll back to yet.
- `the config changes the node's storage, volume <name>: <reason>, which a rollback cannot undo;
  deliver it without a trial`: deliver the config without `--try`.
- `node1 has no open trial to confirm; it runs config <version>`: no trial is open on the node,
  so there is nothing to confirm.

## A config on trial rolled back

`chalkctl config apply --try` or `chalkctl config confirm` exits non-zero, and the node runs the
config from before the trial again.

- `node1: config <version> was not confirmed within its trial: ...`, with
  `node1 rolled back to config <previous-version> at the trial's deadline`: the node did not
  confirm the config in time. The error ends with the last reason, such as
  `the node is not healthy: units failed: demo.service`. Fix the cause and try again.
  `the answer to its delivery did not come` means the config cut chalkctl off.
- `node1 runs config <previous-version> again: config <version> was rolled back`: the image's
  flavor did not find the node serving by the deadline. When the flavor cannot serve for another
  reason, deliver a config meant to fix the node without `--try`: the node then applies the config
  for good, and chalkctl waits for no flavor and no health check.
- `chalkctl: warning: node1: units failed already: late.service; the trial rolls back at its deadline unless they recover, the image ignores them or --ignore-unit leaves them out`:
  a unit failed before the trial, and any failed unit keeps the node from confirming. Leave it
  out of the trial's check with `--ignore-unit`, one unit per flag:
  `chalkctl config apply node1 --secrets=site.age --try 5m --ignore-unit late.service`.

[chalkctl confirms a trial over a new connection](../how-it-works/node/config.md#chalkctl-confirms-a-trial-over-a-new-connection)
explains what the confirmation waits for.

## A staged image kept its earlier config

`chalkctl config apply` fails or warns after the running image took the config, and the
`staged config` line of `chalkctl status` is not the cluster files'.

- `the image <hash> staged in the inactive slot: ... no fallback secret was sent; ...`: the staged
  image's storage needs the fallback secret and the running image's does not. Deliver the config to
  the staged image with `chalkctl config apply --staged node1 --secrets=site.age`.
- `the node runs config <version> (<what it did>), but writing the config slot of the image <hash> staged in the inactive slot failed, so it keeps config <version>: ...`:
  the running image took the config, and the staged image kept its earlier one. Run the command
  again to write it.
- `config <version> is confirmed, but the image <hash>, staged in the inactive slot when the trial began, is the running image now, ...`:
  the node booted into the staged image during the trial, so the running image's config slot never
  got the confirmed config. Run `chalkctl config apply node1 --secrets=site.age` to write it.
- `config <version> is confirmed, but the confirmation that ended its trial stopped before it wrote the config slot of the image <hash> ...`:
  chalkd or the node stopped while it confirmed the trial, and the staged image kept its earlier
  config. Run `chalkctl config apply node1 --secrets=site.age` to write it.

## An upgrade refuses the pending config

`chalkctl upgrade` stops before it stages the image, and the node keeps its pending config.

- `the pending config <version> does not suit the image: ...`: the image the upgrade installs
  refused the config the node held pending. Change the files and run
  `chalkctl config apply --staged node1 --secrets=site.age` again, or remove the pending config with
  `chalkctl config discard node1`.
-  `the pending config <version> does not suit the image: ...; a pending config is kept without the
  fallback secret, ...`: the pending config adds an encrypted volume, which needs the fallback
  secret. Upgrade with the config from the cluster files and the secrets file.

## An upgrade rolled back or stopped

`chalkctl upgrade` stops at a node whose new image did not become healthy. The status shows
`upgrade to <new> failed: rolled back to <old>` and the failed boot's journal lines.
[A node rolled back during the upgrade](upgrade.md#a-node-rolled-back-during-the-upgrade) says
how to go on. The run also stops with one of these messages:

- `the boot of chalkos_2+2-1.efi has not been found healthy yet; upgrade once it is, ...`: the node
  runs an image whose health check still runs. Installing another would remove the image it falls
  back to. Wait for the check, at most the health timeout per try.
- `Secure Boot would refuse the UKI: ...`: the image is unsigned, or signed with a key the
  firmware's db does not hold. Sign the build with `chalkbuild sign` and the db key.
-  `node3 runs an image built for kvm, but its image node-metal is built for metal; changing a node's
  platform is a reinstall`: the cluster files name a build of another platform for the node. Fix
  the cluster files, or reinstall the node.
- `the config of <node>: ...`: the new image does not accept the node's config, such as a document
  of a kind the image no longer declares. Change the node's files.
- `upgrade needs the operator role; the reader role may not upgrade nodes`: the client file has the
  reader role. Use an operator or admin client file.
- `config not delivered: the operator role cannot deliver config; each node gives the image its pending config, else carries its own over`:
  the run used an operator client file. Delivering config with the image needs the secrets file or
  an admin client file, and so does `--diff`.
-  `activate: no image is staged in the inactive slot` or `activate: the image staged in the
  inactive slot is <a>, not <b>`: `chalkctl node activate` found no image staged, or another one
  than the cluster files or `--image` names for the node. Stage the image with `chalkctl upgrade
  <node> --until stage` first, with the same `--image` when you activate one.
- `node3: its boot of <image> settled and is not healthy: ...`: the node runs the image, but its
  boot failed the node's health checks for a minute in a row, after systemd finished starting it
  and the image's health timeout passed. The checks are that chalkd serves and then the node
  health hooks of the image's flavor. A node whose flavor does not decide, or that has no flavor,
  fails on a failed unit or an identity that was not applied. The message names the check that failed. A
  boot of a blessed entry is not counted, so the node does not fall back. `chalkctl status node3`
  lists failed units, and `chalkctl logs node3` shows the boot's journal. A boot that is still
  starting at `--timeout` ends with
  `node3: waiting for <image> to be found healthy: its boot is not healthy yet: ...` instead. When
  the node's status gave no boot ID before the reboot, chalkctl cannot tell the new boot from the
  old one and waits until `--timeout`, ending with `its boot settled and is not healthy: ...`. On
  a node its flavor holds, each of these ends with
  `it stays held by its flavor; run the command again to wait for it and release it`: the same
  command run again releases the node once its boot is healthy.
- `node3: activate: ...; <image> boots next all the same, so it stays held by its flavor: ...`:
  the node's activation failed after it made the image boot next. Released, the node would boot
  the image at its next reboot without its flavor's gates, so its flavor holds it.
  `chalkctl node reboot node3` boots the image and releases the node.
- `no node keeps a previous image to roll back to: ...`: `--rollback` found no node with an image
  to boot again. A node keeps none after an install, after an upgrade or rollback it fell back
  from, and while an image staged or activated with `--until` holds its inactive slot. Make a
  staged image boot with `chalkctl node activate` and `chalkctl node reboot`.
- `the nodes roll back to different images: node1 to <a>; node4 to <b>; roll them back separately by naming their nodes`:
  the nodes ran different images before, such as two pools on images of their own. Roll each group
  back in a run that names its nodes.
- `node2 does not run <old>, which the other nodes roll back to, and keeps no previous image: ...; leave
  it out by naming the other nodes`: the node was installed with the image the others run now and never
  upgraded. Name the other nodes to leave it out.

A flavor's orchestration descriptor stops the run too, at a gate that refuses a node's reboot,
such as one that guards a quorum, and names the gate's reason.
[Upgrade nodes](upgrade.md#upgrade-one-node-then-all) describes `--allow-disruption`.

## Another command holds the run lock

A command that changes nodes stops at once with
`another command holds runs/site.lock: chalkctl upgrade (pid 41377); wait for it to end`. chalkctl
takes a lock per cluster for every command that changes nodes, so two commands on one cluster from
one machine do not interleave. The message names the command that holds the lock and its process.
Wait for that command to end. The operating system releases the lock when the process exits, also
after a crash, so a lock file left behind holds nothing.

The lock file sits in the run directory: `--runs-dir`, else `$CHALKOSRUNSDIR`, else `runs/` beside
the secrets file, else `$XDG_STATE_HOME/chalkos/runs`. Where chalkctl may not write `runs/` beside
the secrets file, as on a read-only file system, it uses `$XDG_STATE_HOME/chalkos/runs` instead,
and the message names the lock file wherever it is. Commands that use different run directories do
not see each other's locks. The lock is an `flock`, which on NFS may not lock across machines.

Run every command for one cluster with the same run directory: pass `--runs-dir`, or set
`$CHALKOSRUNSDIR` once for the cluster. Without either, the run directory depends on where the
secrets come from. A secrets file read from a path uses `runs/` beside it, while one read from
standard input or a provider URI uses `$XDG_STATE_HOME/chalkos/runs`, so two such commands do not
see each other's locks. The nodes' fences still refuse a command whose token another one
overtook, though only at its next change, after it may have changed some nodes.

`chalkctl install` takes no lock, so a cluster's nodes install side by side: it seeds the new node
with the newest token its run directories record. With `--ignore-revoked`, which moves a revoked
name's cutoff and pushes it to the other nodes, it takes the lock and a token like any other
command. A dry run,
`config apply --dry-run`, and `config apply --staged --diff` change nothing, take no lock and send no
token, and nodes do not fence them.

## A run stopped at a node

An upgrade, node reboot or config delivery that fails ends with a line naming its run record:

```text
chalkctl: run site-20261203-43 failed at node2: ensure-booted; chalkctl upgrade --resume --secrets site.age continues it, chalkctl runs describe --cluster site --secrets site.age shows its trail
```

`node2` is the node the run stopped at and `ensure-booted` the step it was in, as
[Runs and ensure steps](../how-it-works/node/upgrades.md#runs-and-ensure-steps) lists them. The
error lines before it say why. `chalkctl runs describe` prints where every node of the run stands
and the run's trail. Once the cause is fixed, the command the line names continues the run with
the inputs it recorded. It carries the flags that find the record and no others: an upgrade resumes
without its node arguments and `--image`, which the record keeps. A run that used a flag its
record does not keep, such as `--ignore-readiness`, names its own command instead. To plan afresh
from what the nodes report, run the original command again without `--resume`.
[Runs, fencing and resuming](runs.md#should-a-stopped-run-be-run-again-or-resumed) compares the
two. A run stopped with Ctrl-C names the command that resumes it, as
`stopped site-20261203-43 after node1; resume with: chalkctl upgrade --resume --secrets site.age`.

## A rotation waits at its finish

`chalkctl rotate` that ends with `the finish waits for <n> guards` and exits with status 0 has run
every phase but the finish. Each line below it is a guard that holds:

```text
rotation db/replication: the finish waits for 2 guards:
  finishAfter: the old value is in use until 2026-12-09T11:16:13Z, 1h0m0s after the switch
  outputs: 1 output derived from replicationCA was issued by the old value, which the finish stops trusting; refresh it:
    chalkctl run acmedb client-cert --cluster db --user backup --cert /home/op/db/backup.pem --overwrite --secrets db.age
chalkctl rotate db/replication --resume finishes the rotation once they pass; --finish-now finishes it now.
```

Wait for a time guard or a `RETRY`, act on a `DENIED`, fix what an `UNANSWERED` names, and run the
commands under `outputs:`. Then `chalkctl rotate <target> --resume` finishes.
[What does the finish wait for?](rotations.md#what-does-the-finish-wait-for) says what each line
means. A file the `outputs` guard names that is gone or no longer needed leaves it with
`chalkctl runs forget <file>`. `--finish-now` passes every guard that allows it, and whatever a
guard waited for breaks at the finish; a guard that keeps data readable holds anyway, with
`<name> cannot be overridden`.

## chalkctl exits with status 75

Another run took over the cluster. A node accepted a newer fencing token than the command's, from
another machine or a later command, and refused the command's next change:

```text
chalkctl: node1: failed_precondition: fence site/41 is older than site/100, which node1 accepted at 2026-12-03T08:58:12Z
chalkctl: another run took over this cluster (fence site/100); this run sent nothing else.
  chalkctl runs describe --cluster site shows what it did
```

A fencing token is the cluster's name and a generation, such as `site/41`. Every command that changes
nodes takes a generation above every token its nodes hold, and a node refuses changes with an older
token, so a command another one overtook stops at its next call. The command changed nothing after
the refusal. An upgrade, node reboot or config apply records a run, which ends `Fenced`, and names
`chalkctl runs describe`, which shows what it did before; a one-off command, such as
`config confirm`, ends without the `runs describe` line.
Find out which command or machine runs the cluster now before you run the command again.
[Runs, fencing and resuming](runs.md#what-are-fencing-tokens) walks through a takeover.

Two commands that read the same tokens take the same generation. A node holds a generation for the
command that sent it first, named by an executor such as `chalkctl/alice@x1#3f9a` with a suffix of
its own for each chalkctl process, and refuses the same generation from the other command:

```text
chalkctl: node1: failed_precondition: fence site/41 is held by chalkctl/alice@x1#3f9a, which node1 accepted at 2026-12-03T08:58:12Z; take a newer one
chalkctl: another run took over this cluster (fence site/41); this run sent nothing else.
  chalkctl runs describe --cluster site shows what it did
```

Before it changes anything, a command also names each node that holds a token its own run directory
does not know, such as
`node1 accepted fence site/40 from chalkctl/alice@x1#3f9a at 08:58:11; this run takes site/41`. That
line means another machine, or a run directory other than this one, ran a command on the cluster
since. A node whose token chalkctl could not read although it answered, as with credentials that
may not read it, is named too.

A node whose token names another cluster than the command's stops the command before any node is
raised, as its address may reach another cluster's node, or the node moved to another cluster
without a reinstall:

```text
chalkctl: node1 holds fence staging/40 of another cluster than site; a node that moves to another cluster is reinstalled first, or its fence is cleared with the console's "Clear the fence" action
```

Check the node's address in the cluster files. A node that moved to this cluster is reinstalled,
or its fence is cleared on its console.

## The config line says not the cluster files'

`not the cluster files'; chalkctl config apply node1 delivers it` means the node's files changed
since the last delivery. Preview and deliver the change, as [Change a node's
config](change-config.md) describes.

`not the cluster files'; chalkctl upgrade node1 delivers it with the image <image>` means the
node also runs another image than the cluster files'. `config apply` would check the files against
the image the node runs, which may refuse them. Upgrade the node, as
[Upgrade nodes](upgrade.md) describes; the upgrade delivers the config with the image.

`... delivers it if the image <image> in the inactive slot, which is not the cluster files',
accepts it too` means an image the cluster files no longer names is staged or active on the node.
A delivery writes that image's config slot too, and that image checks the config first. When it
refuses, deliver the config once an upgrade to a new image replaced it.

## Status warns about a certificate

The certificates section has a third column, such as `less than a third of its lifetime remains`
or `renewal failing: ...`.
[Read the certificates section](status-and-logs.md#read-the-certificates-section)
says what each warning asks for. An expired node certificate makes every command against the node
fail. [The node certificate expired](recover-node.md#the-node-certificate-expired) brings it back.

## The clock is not synchronised

The status says `time: not synchronised; certificates are checked against this clock`. chrony
reached none of its servers. With the default servers, NTS needs the node to reach them on TCP
port 4460 and UDP port 123. A network that blocks both needs internal servers in the node's
`TimeSync` document, as
[Name the time servers](node-config.md#name-the-time-servers) shows.

## A unit failed

The status ends with `failed unit <unit>`. Read the unit's journal:

```sh
chalkctl logs node1 --unit=<unit>
```

`<unit>` is the unit the status names.
[Follow a unit's journal with chalkctl logs](status-and-logs.md#follow-a-units-journal-with-chalkctl-logs)
lists the units of chalkos.

## Image pulls fail

An install or upgrade from a registry fails, with an error that names the source the pull ended at.
`after the mirror <endpoint>: <error>` follows for each endpoint chalkd passed over. Compare the
`Registry`'s `host` with the host as the image reference names it, port included. An `http://`
endpoint needs a `Registry` of its host with `insecure: true`, and so does a registry that serves
plain HTTP, also at `localhost` or a private address. chalkctl, chalklab and the chalkos controller
read the image under the same rule, so `chalkctl validate` fails too until the `Registry` is there.
[Registries and mirrors](registries.md) covers credentials and mirrors.

## A symptom of Kubernetes or a router

The Kubernetes and router distributions,
[chalkos-k8s](https://k8s.chalkos.dev/) and
[chalkos-router](https://router.chalkos.dev/), document their own symptoms.

## What to put in a bug report

A report someone can act on holds:

- the chalkos version, from `flake.lock`, and the image line of `chalkctl status`, which names the
  image's root hash and the revision it was built from;
- the full output of `chalkctl status` for the nodes involved;
- the logs of the units involved, from `chalkctl logs <node> --unit=<unit>`;
- for a boot problem, the console output, from the BMC or `chalklab console <node> --follow=false`;
- the config documents and image modules that concern the problem, without `Secret` documents;
- the commands you ran and their full output.

Leave out the secrets file, client files and recovery keys. Each grants access to the cluster.

## What next

- [Status, logs and the console](status-and-logs.md) explains what a node reports.
- [Recover a node](recover-node.md) fixes nodes that do not unlock, boot or renew.
- [Boot, health and rollback](../how-it-works/node/boot-and-rollback.md) explains what the health
  check looks at.

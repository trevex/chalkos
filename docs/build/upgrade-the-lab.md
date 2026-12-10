---
title: "Upgrade a lab to a new image"
description: "Change the image a chalklab lab runs, sign the build with the lab's key and roll it through the lab's nodes"
---

# Upgrade a lab to a new image

This tutorial changes the image of a lab that chalklab runs, builds it, signs it with the lab's
Secure Boot key and upgrades the lab's nodes to it, one node at a time. At the end the nodes run
the new image and still hold the one they ran before in their other slot. Most of the time goes
into the build.

## Before you begin

You need the lab of the [quick start](../get-started/quick-start.md), created and running: its
directory `quickstart`, whose flake builds the image `node-kvm` for the `kvm` platform, whose cluster
files name the image by its directory, `images/node-kvm`, and give it to the node `node1`, and
whose lab file runs that node. If you removed the lab at the end of the quick start, create it
again with `chalklab create`. Run every command of this page in the lab's
directory, in the shell `nix develop` opens, with `$CHALKOSCONTEXT` set to the lab's context as the
quick start sets it. The `chalkos.yaml` of the lab's directory beats the current context, so a new
shell needs `export CHALKOSCONTEXT=quickstart` again.

A lab of your own works the same way with its own names. A lab of several nodes on one image
upgrades them one at a time.

## Change the image

Any change to an image's modules makes a new image, which its store's root hash tells apart from
the one before; there is no version to raise. Edit `flake.nix` so the image `node-kvm` carries a
unit that writes a line to the journal at boot:

```diff
             name = "node-kvm";
             platform = "kvm";
+            modules = [
+              (
+                { pkgs, ... }:
+                {
+                  systemd.services.hello = {
+                    wantedBy = [ "multi-user.target" ];
+                    serviceConfig = {
+                      Type = "oneshot";
+                      ExecStart = "${pkgs.coreutils}/bin/echo hello from the new image";
+                    };
+                  };
+                }
+              )
+            ];
```

The unit runs `echo` directly, without a shell, as
[Keep an image shell-free](shell-free.md) describes.

## Build the image

Commit the change and build the image into `images/node-kvm`. The flake passes its commit to
`mkImages` as `revision`, so chalkctl can say which commit each node runs:

```sh
git commit -am "Add the hello unit"
nix build .#node-kvm -o images/node-kvm
```

The build replaces the link `images/node-kvm`, so the cluster files name the new build without an
edit. The lab's own cluster files, which the context `quickstart` names, name the same directory by
its absolute path.

## Sign the image

The lab's firmware boots only images signed with the lab's Secure Boot key, and the build is
unsigned. [`chalklab sign`](../reference/cli/chalklab_sign.md) copies the image directory and
signs the copy with the lab's db key. The copy's directory must not exist yet, so remove the copy
from an earlier upgrade first:

```console
$ rm -rf images/node-kvm-signed
$ chalklab sign images/node-kvm --out images/node-kvm-signed
signed images/node-kvm-signed/chalkos.raw with the db key of the lab quickstart
```

Signing changes the UKI and leaves the store alone, so the signed copy has the root hash of the
build.

## Roll the image through the nodes

A node changes its software only by booting a new image. An upgrade writes the new image into the
node's inactive slot and reboots into it; if the new image does not become healthy, the node falls
back to the image it ran before.

[`chalkctl upgrade`](../reference/cli/chalkctl_upgrade.md) with `--image` gives the signed copy to
the nodes that run an image of its name, `node-kvm`, and rolls it through them one node at a time,
here `node1` alone:

```console
$ chalkctl upgrade --image images/node-kvm-signed
upgrading node-kvm on kvm to 7986f78938ed (186d48b7ef31): node1
node1: installing 7986f78938ed (186d48b7ef31)
node1: config unchanged
node1: installed 7986f78938ed (186d48b7ef31), staged as .staged-chalkos_2.efi
node1: activated 7986f78938ed (186d48b7ef31), which boots next as chalkos_2+3.efi
node1: rebooting into 7986f78938ed (186d48b7ef31)
node1: runs 7986f78938ed (186d48b7ef31), found healthy
upgraded 1 node to 7986f78938ed (186d48b7ef31)
```

`7986f78938ed` begins the new image's root hash, and `186d48b7ef31` the commit it was built from.

An upgrade sends each node its config from the cluster files together with the image. The
`config unchanged` line compares that config with the one the node runs; the change touched only
the image, so nothing changes.

Each node goes through the same steps. chalkctl sends the image to chalkd, which writes it into
the inactive slot and stages its boot entry. chalkd activates the entry with three tries,
`chalkos_2+3.efi`, one generation above the entry the node booted, so systemd-boot boots it first.
The node reboots into the new image with boot counting. Once its health check passes, the boot is
blessed, which removes the counter, and chalkctl moves on to the next node, if any.

A node whose new image is not found healthy within its three tries boots the image before again,
and chalkctl stops there and shows what the failed boot logged. Its last line names the run's
record, as
`run quickstart-20261203-4 failed at node1: ensure-booted; chalkctl upgrade --resume continues it, chalkctl runs describe --cluster quickstart shows its trail`.
After a fallback, neither the same command nor `chalkctl upgrade --resume` gets past node1: each
stops at the image node1 fell back from, and `--resume` refuses `--retry-failed` and `--image`. If
the cause was outside the image, such as a node that came up too slowly, run the upgrade again with
`--retry-failed`, which installs the image once more. If the image is at fault, run the upgrade
again with a corrected `--image`. After a failure without a fallback, `chalkctl upgrade --resume`
continues the run with the image it recorded.
[Runs, fencing and resuming](../operate/runs.md) explains both.

## Check that it worked

`chalkctl status` shows that node1 booted the new image from the blessed entry, which has lost its
`+3`, and keeps the image before in its other slot:

```console
$ chalkctl status node1
node1: healthy
config b8b41769a31866ce5c70011cfa1826b0668f39e9b2eac69d7fc0f847bae277fd (the cluster files')
platform kvm (the cluster files')
image 7986f78938ed (186d48b7ef31), booted from chalkos_2.efi
previous image c628af2ea405 (upgrade --rollback boots it)
VOLUME  DISK    MOUNT POINT  STATE
var     system  /var         mounted
OUTPUT    HASH          STATE
chrony    3b1ba1116223  rendered
networkd  195ac3c4ec51  rendered
certificates:
  node        expires 2027-11-20
  cluster CA  expires 2036-11-17
trust:
  cluster CA  fe3339dfcf022d78
time: synchronised to 162.159.200.1, offset +0.000000 s
```

The cluster files name the new build, whose root hash the signed copy shares, so `chalkctl
status` reports no difference between what the node runs and what the cluster files name.

The new unit ran at boot. [`chalkctl logs`](../reference/cli/chalkctl_logs.md) prints its entries
from the node's journal:

```console
$ chalkctl logs node1 --unit hello.service
Dec 03 10:14:52 node1 systemd[1]: Starting hello.service...
Dec 03 10:14:52 node1 echo[812]: hello from the new image
Dec 03 10:14:52 node1 systemd[1]: hello.service: Deactivated successfully.
Dec 03 10:14:52 node1 systemd[1]: Finished hello.service.
```

To go back, `chalkctl upgrade --rollback node1` boots the image in the other slot.

## What next

- [Your first image flake](first-image.md) explains the flake that built the image.
- [Write your first extension](first-extension.md) adds a config kind of your own to the lab's
  image.
- [Upgrade nodes](../operate/upgrade.md) covers upgrades of real clusters, and what to do when a
  node rolls back.
- [`chalklab destroy`](../reference/cli/chalklab_destroy.md) removes the lab when you are done.

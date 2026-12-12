---
title: "Run a node in a container"
description: "Run a node of the cluster files as an OCI container in Docker or containerlab, for tests and labs, from its state written by chalkctl node state"
---

# Run a node in a container

This page is for an operator who runs nodes as OCI containers in Docker or containerlab, to test
config, outputs and effects without a VM or a spare machine. A container node runs its image's
own systemd and chalkd on its host's kernel, and chalkctl operates it as it operates any node.
Container nodes are for tests and labs only. They share the host's kernel, so they have none of
a node's Secure Boot, TPM, dm-verity or disk encryption, and are not for production.

At the end a container `n1` runs the image `lab-container` with its config, and chalkctl reaches
it at `127.0.0.1:50443`. The examples use the cluster `lab`.

In short:

```sh
nix build .#images.lab-container
./result/oci | docker load
chalkctl node state n1 --out state/n1
docker run -d --name n1 --hostname n1 --cgroupns=private --tty --read-only \
  --cap-add SYS_ADMIN --cap-add NET_ADMIN \
  --tmpfs /run:nosuid,nodev,noexec --tmpfs /tmp:nosuid,nodev,noexec \
  -v "$PWD/state/n1:/state" -v n1-var:/var \
  -p 127.0.0.1:50443:50000 chalkos/lab-container:0e3f96ab5f28
chalkctl status n1
```

## What works and what chalkd refuses

A container node takes config like any node: `chalkctl config apply`, trials and rollback,
effects, hooks, operations, status, logs, diagnostics and certificate renewal all work. What needs
a disk, firmware, a kernel of the node's own or a reboot, chalkd refuses with the gRPC code
`FAILED_PRECONDITION` and the reason `chalkos.dev/UNSUPPORTED_ON_PLATFORM`:

| Operation | What to do instead |
| --- | --- |
| `chalkctl install` | Write the node's state with `chalkctl node state`. |
| `chalkctl upgrade`, image activation | Write a new state for the new image and run the new image's container. |
| Image rollback | Run the previous image's container. |
| `chalkctl node reboot` | Restart the container. |
| Secure Boot enrolment and drivers | Nothing: a container boots no firmware. |
| Volume reset | Remove the container's `/var` volume. |
| `chalkctl disks` | Nothing: the container's disks are its host's. |
| Link documents | Match the container's links by name in `Network` documents. |

`chalkctl upgrade` stops before it reaches the node, because the image directory of a container
image holds no raw disk image.

`chalkctl status` of a container node differs in three ways. The module policy line reads
`module policy: not applicable`, because the node loads no kernel modules. The time line reads
`time: the host's clock`, because chrony serves time without setting the clock. There is no
volume table, because the container's storage is its volumes. None of the three counts as a
problem.

## Before you begin

You need the workstation, the cluster files and the secrets file that
[Install a node](install.md#before-you-begin) lists, and a Linux host with Docker on cgroup v2.

On hosts with AppArmor, such as Ubuntu and Debian, Docker's default profile refuses the mounts
the container makes at its start. Add `--security-opt apparmor=unconfined` to the `docker run`
line on those hosts. Rootless runtimes, such as rootless Docker and Podman, may refuse the
read-write remount of `/proc/sys/net`, and then the container stops at its start.

The node runs an image built for the `container` platform. The image author adds the platform to
the image's entry in the flake's `mkImages`, as
[Images and platforms](../build/images-and-platforms.md) describes:

```nix
images = chalkos.lib.mkImages {
  images = [ { name = "lab-container"; platform = "container"; modules = [ ./lab.nix ]; } ];
};
```

The examples run `lab.nix`, a module with a `Motd` kind, an output rendered from it and a unit
that logs it. chalkd restarts the unit when the output changes:

```nix title="lab.nix"
{ chalkosLib, config, lib, pkgs, ... }:
let
  file = "${config.chalkos.outputs.motd.dir}/motd";
in
{
  chalkos.kinds.Motd = {
    group = "motd.example.org";
    version = "v1alpha1";
    spec.message = lib.mkOption {
      type = lib.types.nonEmptyStr;
      description = "What the unit logs.";
    };
  };
  chalkos.outputs.motd = {
    inputs = [ "Motd" ];
    render = chalkosLib.render.template ./motd.tmpl;
  };
  chalkos.effects.chalktest-motd = chalkosLib.restartOn { outputs = [ "motd" ]; } [
    "chalktest-motd.service"
  ];
  systemd.services.chalktest-motd = {
    description = "Log the node's Motd";
    wantedBy = [ "multi-user.target" ];
    after = [ "chalkos-config.service" ];
    unitConfig.ConditionPathExists = file;
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      ExecStart = "${pkgs.coreutils}/bin/cat ${file}";
    };
  };
}
```

```text title="motd.tmpl"
{{- range .documents.Motd -}}
{{ .spec.message }}
{{ end -}}
```

The build gives two things:

```sh
nix build .#images.lab-container
```

- `result/image` is the image directory that chalkctl reads, with the image's metadata and
  schemas. It holds no disk image.
- `result/oci` is a program that writes the runnable OCI image to its standard output, for
  `docker load`.

The OCI image holds no shell. Its entry point is `chalkd container-init`, which prepares the
container and then runs the image's systemd.

## Write the node's config

Name the image and the node in the cluster files as for any node:

```yaml title="chalkos.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec:
  images:
    lab-container: {source: {directory: images/lab-container}}
  secrets: {file: {path: lab.json}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: containers}
spec:
  clusterRef: {name: lab}
  imageName: lab-container
  machines:
    n1: {address: "127.0.0.1:50443", files: [nodes/n1.yaml]}
```

`images/lab-container` is the build's `result/image`, or a link to it. The address is where the
container publishes chalkd's port on the host.

Every node's config holds a `SystemDisk`, a container node's too. A container has no disk of its
own, so its `SystemDisk` names `/dev/null` and encrypts nothing. The container ignores it, and no
config delivery touches a disk. The example image's `Motd` kind follows:

```yaml title="nodes/n1.yaml"
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec:
  disk: {path: /dev/null}
  encryption: {mode: none, fallback: none}
---
apiVersion: motd.example.org/v1alpha1
kind: Motd
metadata: {name: motd}
spec:
  message: hello from a container
```

Check the config against the image:

```console
$ chalkctl validate
n1: valid for the image lab-container (lab-container on container, root hash 0e3f96ab5f28), config 28b95ef2d2b58a8d44e577823ca9990d542b86c152537a5e5b7c0b693cf3b57a
warning: node n1: its SystemDisk's encryption.mode is none, so STATE, which holds the node's keys and secrets, is not encrypted
```

The warning holds for every container node: its STATE is a directory on the host. A container
runs no udev, so `validate` refuses `Link` documents:

```console
$ chalkctl validate
chalkctl: the config of 1 node is invalid:
node n1: Link/10-lan: Link documents are unsupported on the container platform, which runs no udev to apply them; match the container's links by name in Network documents
```

## Write the node's state

A container node is never installed. It starts installed, from a directory that holds what an
install leaves on a node's STATE. [`chalkctl node state`](../reference/cli/chalkctl_node_state.md)
writes that directory without reaching the node:

```console
$ chalkctl node state n1 --out state/n1
n1: wrote an installed state for image lab-container (container, root hash 0e3f96ab5f28), config 28b95ef2d2b58a8d44e577823ca9990d542b86c152537a5e5b7c0b693cf3b57a to state/n1
```

The directory holds the node's key and a certificate from the secrets file's node issuer, the
cluster's CAs and trust, the fence of the cluster's last command, the storage section of the
`SystemDisk`, the node's config in the config slot of its image, and the installed marker. The
node's materials follow with its first config apply, as after an install. Like an install, the
command reads the cluster's run record and seeds the fence from it, and `--runs-dir` and
`--take-over` work as for other commands. At the container's first start, container-init adds the node's machine ID to the
directory and mounts it at `/etc/machine-id`, so the journal keeps one directory across starts.

`node state` refuses a `SystemDisk` that encrypts or has a fallback:

```console
$ chalkctl node state n1 --out state/n2
chalkctl: node n1's SystemDisk sets encryption tpm2 with fallback recovery-key: a container node has no disk, so its SystemDisk sets encryption mode none and fallback none
```

The directory must not exist or must be empty. Writing a node's state again gives the node a new
identity, with a new key and certificate. To start over, remove the old directory and the
container, then write a new state.

chalkctl writes the files with your user as owner and chalkd's modes. On a rootful Docker host,
chalkd in the container runs as the host's root, so the files it adds to the directory belong to
root. Remove them with root's rights. On a rootless host, the container's root is your user.

## Start the container

Load the OCI image into Docker. The tag is the first 12 characters of the image's root hash:

```console
$ ./result/oci | docker load
Loaded image: chalkos/lab-container:0e3f96ab5f28
```

Run the container with the state directory at `/state` and a volume at `/var`:

```console
$ docker run -d --name n1 --hostname n1 --cgroupns=private --tty --read-only \
    --cap-add SYS_ADMIN --cap-add NET_ADMIN \
    --tmpfs /run:nosuid,nodev,noexec --tmpfs /tmp:nosuid,nodev,noexec \
    -v "$PWD/state/n1:/state" -v n1-var:/var \
    -p 127.0.0.1:50443:50000 chalkos/lab-container:0e3f96ab5f28
963cc1f2a06b7dfb0b158e6c1c1d4273f57386d4a3ff13cd5303c44174364d7d
```

The options set up the container as a node needs it:

| Option | Why |
| --- | --- |
| `--cgroupns=private` | systemd manages the container's own cgroup tree. container-init refuses to start without it. |
| `--tty` | systemd writes its boot messages to the terminal, which `docker logs n1` shows. |
| `--read-only` | The image's root stays as built, as a node's dm-verity root does. |
| `--cap-add SYS_ADMIN` | container-init and systemd mount file systems. |
| `--cap-add NET_ADMIN` | nftables loads the firewall and systemd-networkd configures the links. |
| `--tmpfs /run` and `/tmp` | systemd needs both writable; `noexec` keeps programs to the image's store. |
| `-v "$PWD/state/n1:/state"` | The node's STATE: identity, trust and config slots. |
| `-v n1-var:/var` | The node's VAR, which keeps the journal and the workloads' data across restarts. |
| `-p 127.0.0.1:50443:50000` | Publishes chalkd's port at the address the cluster files name. |
| `--hostname n1` | The node's name as its host name, which its logs show. |

container-init refuses a container without a cgroup namespace of its own:

```console
$ docker run --rm --cgroupns=host ...
chalkd: /proc/self/cgroup reads "0::/system.slice/docker-2691aa3802fa512cc4ba17376fc4e025ffd475ab14c3d4fa387c5afc48f9b67f.scope", not 0::/: the container needs a cgroup namespace of its own on cgroup v2; run it with --cgroupns=private
```

It also refuses a `/state` that `chalkctl node state` did not write:

```console
$ docker run --rm ... -v "$PWD/empty:/state" ...
chalkd: /state holds no installed node: a container node starts installed, from the directory chalkctl node state writes, mounted at /state
```

## Check that it worked

```console
$ chalkctl status n1
n1: healthy
config 28b95ef2d2b58a8d44e577823ca9990d542b86c152537a5e5b7c0b693cf3b57a (the cluster files')
activated config unrecorded
platform container (the cluster files')
image 0e3f96ab5f28
module policy: not applicable (the node runs on its container host's kernel)
OUTPUT    HASH          STATE
chrony    0af9b0bd41ca  rendered
motd      4e6ccaccbeef  rendered
networkd  e3b0c44298fc  rendered
certificates:
  node        expires 2027-12-12
  cluster CA  expires 2036-12-09
trust:
  cluster CA   1073d1a54b395680
  node issuer  7b501f78bcf94f86 (issues)
time: the host's clock
```

`n1: healthy` means that every unit started and the node runs its config. `docker logs n1` shows
systemd's boot messages when it does not.

## Change its config

Edit the node's files and apply them, as on any node. Here the `Motd` message changes to
`hello again from a container`:

```console
$ chalkctl apply n1
n1: config 0 added, 0 removed, 1 changed
restarted chalktest-motd.service
n1 runs config 7cf76b34c545094c5fa18fd48064930ef22cd734d268adbf50a877fc06928be2
$ chalkctl logs n1 --unit chalktest-motd.service
2026-12-12T11:32:26+00:00 n1 systemd[1]: Starting Log the node's Motd...
2026-12-12T11:32:26+00:00 n1 cat[115]: hello from a container
2026-12-12T11:32:26+00:00 n1 systemd[1]: Finished Log the node's Motd.
2026-12-12T11:32:52+00:00 n1 systemd[1]: chalktest-motd.service: Deactivated successfully.
2026-12-12T11:32:52+00:00 n1 systemd[1]: Stopped Log the node's Motd.
2026-12-12T11:32:52+00:00 n1 systemd[1]: Stopping Log the node's Motd...
2026-12-12T11:32:52+00:00 n1 systemd[1]: Starting Log the node's Motd...
2026-12-12T11:32:52+00:00 n1 cat[317]: hello again from a container
2026-12-12T11:32:52+00:00 n1 systemd[1]: Finished Log the node's Motd.
```

A rollback restores the previous config:

```console
$ chalkctl config rollback n1
n1: config 0 added, 0 removed, 1 changed
restarted chalktest-motd.service
n1 runs config 28b95ef2d2b58a8d44e577823ca9990d542b86c152537a5e5b7c0b693cf3b57a again; config 7cf76b34c545094c5fa18fd48064930ef22cd734d268adbf50a877fc06928be2 is its previous one now
```

[Change a node's config](change-config.md) describes trials, rollbacks and effects.

## Restart instead of reboot

A container has no reboot of its own. Before a run starts, chalkctl and the controller read the
node's platform and refuse any run that would reboot a container node, with the reason
`chalkos.dev/UNSUPPORTED_ON_PLATFORM`:

```console
$ chalkctl node reboot n1
chalkctl: n1 runs on the container platform, which cannot reboot: restart its container instead
```

The refusal comes before the node's `beforeReboot` hooks, so no flavor drains or holds the node,
and no run is recorded. chalkd refuses a `Reboot` call of its own as well.

Restart the container instead. The restart is the node's reboot: the node gets a new boot ID,
and its journal starts again, so `chalkctl logs` shows the current start alone. The config and
the trial records on `/state` stay:

```console
$ docker restart n1
n1
$ chalkctl status n1
n1: 1 problem: config not the cluster files'
config 28b95ef2d2b58a8d44e577823ca9990d542b86c152537a5e5b7c0b693cf3b57a (not the cluster files'; chalkctl config apply n1 delivers it)
activated config 28b95ef2d2b58a8d44e577823ca9990d542b86c152537a5e5b7c0b693cf3b57a (earlier boot)
previous config 7cf76b34c545094c5fa18fd48064930ef22cd734d268adbf50a877fc06928be2 (config rollback restores it)
platform container (the cluster files')
image 0e3f96ab5f28
module policy: not applicable (the node runs on its container host's kernel)
OUTPUT    HASH          STATE
chrony    0af9b0bd41ca  rendered
motd      4e6ccaccbeef  rendered
networkd  e3b0c44298fc  rendered
certificates:
  node        expires 2027-12-12
  cluster CA  expires 2036-12-09
trust:
  cluster CA   1073d1a54b395680
  node issuer  7b501f78bcf94f86 (issues)
time: the host's clock
```

The problem line reports the rollback: the node runs the earlier config while the cluster files
hold the edited one.

A node that powers off, for example through an operation, stops its container. Run the container
with `--restart on-failure` rather than `--restart always`, so a node that powered off stays down.

## Run it in containerlab

containerlab starts the same container from a node of the `linux` kind. Set `privileged: false`
explicitly, because containerlab runs `linux` nodes privileged by default:

```yaml title="lab.clab.yaml"
topology:
  nodes:
    n1:
      kind: linux
      image: chalkos/lab-container:0e3f96ab5f28
      privileged: false
      cap-add: [SYS_ADMIN, NET_ADMIN]
      binds: [state/n1:/state, var/n1:/var]
      ports: ["127.0.0.1:50443:50000"]
```

The `var/n1` bind is the node's VAR, as the volume `n1-var` is in Docker: container-init stops
the container when `/var` is no mount. containerlab refuses a bind whose directory does not
exist, so create `var/n1` before you deploy the lab, as root with `sudo mkdir -p var/n1`.
systemd-tmpfiles refuses to create directories below a directory that root does not own, such as
those under `/var/lib`, so a bind directory owned by your user leaves them missing.

containerlab adds the links between its nodes after the container starts. A restarted
containerlab node loses its links other than `eth0`; redeploy the lab to get them back.

## Configure its networks

The node leaves `eth0` unmanaged, so the address and route Docker gives it stay. `Network` documents
match the other links by name, also links that containerlab or `docker network connect` adds after
the start, as [Configure the interfaces](node-config.md#configure-the-interfaces) shows.

Docker turns IPv6 off in a container on an IPv4-only network. systemd-networkd then waits for an
IPv6 link-local address that never comes, and the link stays `configuring`. Create the Docker
network with IPv6, or set `network: {linkLocalAddressing: ipv4}` in the link's `Network`.

## Run it privileged

Run container nodes unprivileged. A privileged container sees its host's devices and kernel
settings, and a node that changed them would change its host.

container-init limits what a privileged container node reaches. It makes `/proc/sys` read-only
but for `net`, which belongs to the container's network namespace, so no unit sets a kernel-wide
sysctl such as the core pattern. It makes the SysRq trigger, `/proc/irq`, `/proc/bus` and
`/proc/fs` read-only, as Docker leaves them in an unprivileged container. It removes the host's
terminals and hardware watchdogs from `/dev`, so no getty runs on the host's console and systemd
arms no watchdog. The host's block devices stay visible, which is one reason chalkd refuses the
storage operations on every container node.

## What next

- [Change a node's config](change-config.md)
- [Status, logs and the console](status-and-logs.md)

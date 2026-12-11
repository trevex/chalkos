---
title: "Security model"
description: "What Secure Boot, the TPM, the cluster CA and client roles protect, and what they do not"
---

# Security model

A reader client file can read a node's status and logs, and nothing else. When its holder tries
to reboot the node, chalkd refuses the call and names the role it needs:

```text
/chalkos.node.v1.NodeService/Reboot needs the operator role
```

chalkos protects three things: the code a node boots, the secrets a node keeps on its disks, and
the API through which a node is installed and operated. Secure Boot and dm-verity cover the code,
the TPM covers the disks, and mutual TLS with the cluster's own certificate authority covers the
API. [Chain of trust](trust.md) follows the three from the firmware to the API in one picture, and
compares bare metal with virtual machines.

## A node trusts three anchors

A node's trust rests on these anchors:

| Anchor | Where it lives | What it vouches for |
| --- | --- | --- |
| The db signing certificate | The firmware's db | systemd-boot and the UKI, and through the UKI the whole store |
| The cluster CA | The secrets file of its cluster; its certificate is on every installed node of the cluster, and in every image built with it as `bootstrapCA` | Every node certificate and client certificate of the node API |
| The TPM | The machine | That the node booted under the same Secure Boot state it was installed under |

The db key and the cluster CA's key never reach a node. A flavor may let some nodes hold their
cluster's node issuer, an intermediate of the cluster CA that may issue only node certificates.
[Certificates](certificates.md) describes what each CA issues.

## Secure Boot limits a node to images the key holder signed

Secure Boot makes the firmware refuse a boot binary that no certificate in db signed. chalkos signs
two binaries per image, systemd-boot and the UKI. The UKI's signature reaches every file of the
store through the root hash on its kernel command line, as
[dm-verity ties every block of the store to the UKI](image.md#dm-verity-ties-every-block-of-the-store-to-the-uki)
explains. Changing one byte of the store requires a new root hash, a new UKI and the db
key. chalkd checks each UKI against db and dbx before it writes it, as
[The UKI is checked against db and dbx before anything runs it](image.md#the-uki-is-checked-against-db-and-dbx-before-anything-runs-it)
describes, so a node never reboots into an image its firmware would refuse.

Images are built unsigned by Nix and signed afterwards with
[`chalkbuild sign`](../../reference/cli/chalkbuild_sign.md), on the machine that holds the db key.
Keeping the key out of the build keeps it out of `/nix/store`, which any user of the build machine
can read, and out of every binary cache the store is pushed to. Nodes never hold the db key and
never sign anything.

Secure Boot also decides what the operator role can install. A node checks that an image is built
for its platform and that its UKI boots the store it carries, but it cannot tell an image the
cluster's owners built from one somebody else built. Without Secure Boot, anyone with an operator
certificate can install an image of their own and run it as root, with STATE and VAR unlocked,
because their keys are sealed to PCR 7 alone. With Secure Boot enforced, an operator can roll out
only what the key holder signed. An operator's upgrade carries no config, as
[Operator upgrades carry no config](upgrades.md#operator-upgrades-carry-no-config) explains, so an
operator cannot change a node's networks, volumes or secrets through an upgrade either.

## The TPM ties the disks to the Secure Boot state

STATE, VAR and encrypted volumes are LUKS2 volumes whose key the TPM seals to PCR 7, which measures
the Secure Boot state. The TPM releases the key only under the state the node was installed under,
so a disk taken out of the machine, or booted with other Secure Boot keys, stays locked. The console
then asks for the volume's fallback: the node's recovery key by default, or a password.
[The TPM seals the disk keys to PCR 7](storage.md#the-tpm-seals-the-disk-keys-to-pcr-7) explains
the choice of PCR 7, and
[A changed PCR 7 sends the unlock to the console](storage.md#a-changed-pcr-7-sends-the-unlock-to-the-console)
lists what changes it.

## chalkd checks the role of every request

chalkd serves the [node API](../../reference/api.md) on TCP port 50000 with TLS 1.3. On an installed
node, in normal mode, it serves its node certificate and accepts only clients whose certificate
chains to a cluster CA the node trusts. It verifies the client's chain again for every request, against
the cluster CAs it trusts at that moment. A client whose certificate expired, or whose cluster CA a rotation
removed, loses access on its next call, even on a connection it keeps open.

The diagram shows one call from chalkctl with a client file.

```mermaid
sequenceDiagram
    participant C as chalkctl
    participant D as chalkd
    C->>D: TLS handshake with the client certificate
    D-->>C: node certificate
    Note over C,D: each side verifies the other's chain to the cluster CA
    C->>D: request, such as Reboot
    D->>D: verify the chain against the cluster CAs trusted now
    D->>D: take the role from the chain
    D->>D: check the mode and the role the method needs
    alt the role allows the method
        D-->>C: reply
    else the role is too low
        D-->>C: refused, naming the role it needs
    end
```

A client's role comes from its certificate. A certificate the cluster CA issued directly grants the role
its Organization names: reader, operator or admin. Each allows what the one before it allows, and
more. A certificate whose chain passes through the node issuer has the role `node`, whatever its
Organization says, because the node issuer is the only intermediate the cluster CA issues. `node` allows
the hooks a flavor gives that role, such as one that renews a node certificate on a node that
holds the node issuer, and nothing else. A node that holds the node issuer therefore cannot issue itself
an admin certificate.
[Roles and credentials](../../reference/access.md) lists the role each method needs.

Two methods need the admin role for what they reveal or carry. Config names a node's networks,
volumes and secrets, and a flavor's kinds can carry what its services act on across the cluster.
So an Upgrade that carries config or a fallback secret needs the admin role, as
ApplyConfig does: config an operator may not deliver to the running image it may not deliver with
the next one either. GetConfig returns a node's whole config with its secret values hashed, and
needs the admin role too: whoever holds the hash of a weak Secret value can test guesses of it.

A reader sees config values elsewhere. Status reports why the node's config failed, and the
journal, which the Logs method serves to readers, holds the refusals chalkd logs and what a
renderer, a check or a command fact that failed wrote to standard error. Each of them may quote
the config. No Secret value reaches either: renderers, checks, validators, rules and command facts
read every Secret value hashed. Of a command fact that reads the fallback secret, chalkd logs how
many bytes it wrote to standard error and nothing of what it wrote.

chalkd serves the same API a second time to the console on the machine's screen, through the
socket `/run/chalkd/console.sock` without TLS. The socket and its directory belong to root, and
only root may open them. A call on the socket carries no certificate and no role. Each method
says instead whether the console may call it, and chalkd refuses the others, as in
`the console may not call /chalkos.node.v1.NodeService/Install`.
[The console acts for whoever sits at the machine](#the-console-acts-for-whoever-sits-at-the-machine)
explains what that gives.

## Clients authenticate with the secrets file or a client file

chalkctl authenticates with one of two credentials.

The secrets file holds every CA key of the cluster. A command that reads it issues itself an admin
certificate from the cluster CA, valid for one hour and never written to disk, so using the secrets file
leaves no admin certificate behind. Each cluster has a secrets file of its own, such as `site.age`,
encrypted with age to the recipients given to
[`chalkctl gen secrets`](../../reference/cli/chalkctl_gen_secrets.md): age keys, SSH keys or age
plugin recipients such as hardware tokens. With `--plaintext` it is `site.json`, for a file protected by other means.
chalkctl reads it from the path that `--secrets`, the [context](../../operate/contexts.md) or the
Cluster's `spec.secrets.file.path` names. `--secrets -` reads it from standard input,
encrypted or not, for example from a password manager, so a plaintext copy never touches the disk.
`chalkctl gen secrets --out - --public-out site.pub.json` writes a new one to standard output for
such a manager, and its public half to `site.pub.json`:

```sh
chalkctl gen secrets --cluster=site --recipient=<age-public-key>
```

A client file holds one certificate of one role, its key and the cluster CA certificates. It lets
someone operate the cluster without the secrets file, limited to the role.
[`chalkctl client new`](../../reference/cli/chalkctl_client_new.md) issues it, valid for 30 days for
an admin, 90 days for an operator and a year for a reader unless `--ttl` says otherwise. It writes
the file with mode 0600 into a [context](../../operate/contexts.md), or with `--out` to a file to
hand over:

```sh
chalkctl client new --name=grafana --role=reader --ttl=720h --out=grafana.json
```

A client file names its cluster and holds that cluster's CA. chalkctl refuses it for a command on
another cluster, and a node of another cluster serves a certificate that the file's cluster CA
does not verify, and refuses the file's certificate. The TLS
handshake fails and chalkctl says `the node does not accept this client file, <path>; is it another
cluster's?`. A client file issued before a cluster CA rotation fails the same way later in the
rotation.

Installing nodes, `config apply` and rotations need the secrets file, because
they issue certificates or deliver keys. Other commands take either credential, in the order
[Where chalkctl finds its credentials](../../reference/access.md#where-chalkctl-finds-its-credentials)
lists.

## A node's access ends with its certificate

A node's certificate stays valid until it expires, its CA is rotated out, or the revocation lists
refuse it. `chalkctl node revoke` sets a cutoff for the node's name, and every node of the cluster
then refuses the certificates of that name issued before it. `chalkctl node revoke --retire`
refuses every certificate of the name and keeps it from being issued again.
[Revocation lists refuse certificates by name](trust.md#revocation-lists-refuse-certificates-by-name)
explains the lists. `chalkctl rotate <cluster>/ca` refuses every certificate of the old cluster CA.

A node whose flavor lets it hold the node issuer keeps its key on its disk. Such a node after it left
the cluster, or a stolen copy of its disk, can still issue node certificates of new names until a
rotation of the cluster's `node-issuer`, or of its `ca`, retires that node issuer.

## A node in maintenance mode is trusted by its fingerprint

A node that is not installed runs chalkd in maintenance mode. It has no node certificate yet, so it
serves a self-signed one and prints the certificate's SHA-256 fingerprint and the node's addresses
on its serial console:

```text
chalkd: maintenance mode, accepting installers of the Bootstrap CA chalkos cluster CA site 2026-12 (3f2a9c1e); certificate fingerprint <fingerprint>
chalkd: addresses <addresses>; certificate fingerprint <fingerprint>
```

The header of the console on the machine's screen keeps both on screen.

chalkctl verifies the node in one of two ways:

```sh
chalkctl install <node> --secrets=site.age --fingerprint=<fingerprint>
chalkctl install <node> --secrets=site.age --insecure
```

With `--fingerprint`, chalkctl compares the certificate with the fingerprint read off the console
before it sends anything. With `--insecure`, it accepts whatever certificate the node presents and
prints its fingerprint, which the operator compares with the console afterwards: trust on first
use. chalkctl then opens a second connection pinned to that fingerprint and sends the secrets over
it. Only the machine whose fingerprint was printed receives the config, the node certificate and
its materials. Every command that reaches a node in maintenance mode accepts `--insecure`.

The node in turn decides whom it accepts. The images and the installer of an mkImages call with
[`bootstrapCA`](../../reference/mkimages.md#bootstrapca) carry that Bootstrap CA and accept in
maintenance mode only clients with a certificate from it. The first line on the console names the
Bootstrap CA and the start of its fingerprint, and `Info` reports it as the node's maintenance gate,
with each CA's subject and fingerprint. A Bootstrap CA of the images' own, from `chalkbuild
bootstrap-ca new`, lets only the holders of its bootstrap clients install the machine, and stays
the same through rotations of the cluster CA. The cluster CA can be the Bootstrap CA too, whose
certificate `jq -r '.ca[0]' site.pub.json > bootstrap-ca.pem` extracts from the public half, so
only the holder of the secrets file or an admin client file can install the machine; the images
then need a rebuild after each rotation of that CA. A bootstrap client works until it expires,
after a year by default: a node in maintenance mode holds no revocation list, so a leaked client
is answered by a new Bootstrap CA. An image built without one says
`accepting any client` on the console, checks no client certificate and treats every client as an
admin until it is installed. On a network other people can reach, only an image with a Bootstrap CA
keeps them from installing the node.

The Bootstrap CA plays no part once the node is installed: the install delivers the cluster CA, which
chalkd trusts from then on. It vouches for nothing about the image either. Secure Boot does, as
[Secure Boot limits a node to images the key holder signed](#secure-boot-limits-a-node-to-images-the-key-holder-signed)
describes: `chalkbuild sign` signs the UKI and boot loader, the UKI names the store's root hash,
and the firmware boots nothing else. Published OCI images are signed with cosign as well, but
neither chalkctl nor chalkd verifies those signatures yet, as
[issue #371](https://github.com/chalkos-dev/chalkos/issues/371) tracks.

An installer built on the SDK presents a client certificate of another Bootstrap CA through
`sdk.Trust.ClientCertificates`: chalkd's TLS handshake names the CAs it accepts, and the SDK
presents the first certificate one of them issued, else the last, the cluster's admin
certificate. A node that accepts none of them fails with `sdk.ErrBootstrapRefused`, which names
the CAs the node asked for.

## Nobody logs in to a node

Nodes have no SSH server, no passwords and no interactive accounts. The root file system is a tmpfs
assembled at boot, `/etc` is a read-only overlay built from the image, and the store is read-only
and checked by dm-verity, so a node changes only through chalkd. Logs come through
[`chalkctl logs`](../../reference/cli/chalkctl_logs.md).

The image's diagnostics show the node's addresses, routes and firewall through
[`chalkctl node diag`](../../reference/cli/chalkctl_node_diag.md). The image fixes each command,
and a client passes only values that chalkd checks against each parameter's type; no shell reads
them. chalkd runs each command as a transient systemd unit under a user of its own, without new
privileges and with only the capabilities the diagnostic names, in the node's network or in the
network namespace the diagnostic names. The unit sees a read-only file system without STATE,
`/var/lib`, or the config and credentials chalkd and the image's flavor keep below
`/run/chalkos`. Each diagnostic names the least role that runs it, so a reader sees the node's
addresses but cannot ping from it. Only a diagnostic of the admin role may take a capability that
reaches past the sandbox, such as `CAP_DAC_READ_SEARCH`, which reads every file.

A node runs eight Logs streams and four diagnostics of its network's clients at a time, half of
them for one client certificate, and two Logs streams and a diagnostic of the console besides. A
reader's client file, handed to monitoring, cannot take every slot, and the console keeps its own.

The `kvm` platform's images run the QEMU guest agent, which a hypervisor reaches through a
virtio-serial channel. It answers only `guest-sync-delimited`, `guest-sync`, `guest-ping`,
`guest-info`, `guest-get-osinfo`, `guest-get-host-name`, `guest-get-time`, `guest-get-timezone`,
`guest-network-get-interfaces` and `guest-shutdown`. It never runs commands, or reads or writes
files, for the host, so the hypervisor's admin gets no shell on the node through it. It runs
without capabilities: systemd, which it asks to power the node off, does the rest.

## Programs run from the store alone

The store is the only file system a host process runs programs from. Every writable file system
is mounted `nosuid,nodev,noexec`: the root tmpfs with `/tmp`, `/run`, `/dev/shm`, STATE, VAR,
Volumes and the ESP. A file written to any of them does not run as a program, take set-user-ID
effect or open as a device. `/dev` is `noexec` too. The kernel also refuses to open a FIFO or
regular file in a sticky world-writable directory, such as `/tmp`, that another user owns
(`fs.protected_fifos` and `fs.protected_regular` set to 2).

A flavor names the few directories that must allow execution as exec paths, in
[`chalkos.storage.execPaths`](../../reference/image-options.md#chalkosstorageexecpaths), such as
the root of a container runtime that a flavor runs, where container images live. The base declares
none. A Volume allows execution only when its `spec.exec` is true.
[Mount options](../../reference/image-layout.md#mount-options) lists every mount.

chalkos's units also get a mount namespace in which only the store allows execution, through
systemd's `NoExecPaths=/` and `ExecPaths=/nix/store`. These are the oneshots that load the
config, apply Links and decide a boot's health; the console and chalkd's serial log; the NixOS
firewall and chrony; the QEMU guest agent, which also runs systemd's power commands from a `/sbin`
of its own; and the transient units in which chalkd runs renderers, checks, validators, command
facts, diagnostics, hook programs and an image's checker. Even an exec path or a Volume with `spec.exec` does not let
them run a program from outside the store.

A unit whose mounts the host must see gets no mount namespace of its own, so chalkd, which mounts
volumes and the ESP, is bound by the mount options alone. A unit of chalkos's modules that
is neither on that list nor runs from the store alone fails chalkos's own checks.

## Units keep the capabilities they need

Most of chalkos's units run with a capability bounding set of what they need, in a sandbox that
also makes the system read-only and hides devices, home directories and kernel settings. The
sandbox starts from no capabilities and Unix sockets alone, and a unit names what it adds. The
NixOS firewall keeps `CAP_NET_ADMIN`.

Some units keep every capability, each for a reason that chalkos's checks record: chalkd, the
oneshots that apply the config at boot, decide a boot's health, apply Links and pass DHCP's time
servers to chrony; and systemd's own units. A
unit of chalkos's modules that has no bounding set and is not on that list fails chalkos's own
checks.

## Kernel modules load from the image alone

The kernel loads a module only from the image's store, which dm-verity checks, or from the
initrd, which Secure Boot checked as part of the UKI. It refuses every other module, including
one passed to `init_module` as a buffer, and logs each refusal as an audit record. The rule is an
IPE policy that allows the store by its verity root hash. Each image carries its own policy, and
`chalkbuild sign` signs it with the db key when it signs the UKI. In the initrd,
`chalkos-module-policy.service` loads the policy through securityfs and activates it before the
booted system starts. The kernel checks the signature against the certificates in the firmware's
db.

A workload that needs a module gets it from the image, loaded at boot or on demand by the kernel.
A flavor that runs containers keeps `CAP_SYS_MODULE` and `CAP_MAC_ADMIN` out of its container
runtime's capability bounding set, so no container can load a module or switch the policy off.

chalkd reads securityfs, the initrd's record of the load and the boot's audit records, and
reports the policy's state in every mode, on the installer and in maintenance mode too.
`chalkctl status` and the console's header show it as one of these lines:

| Line | Meaning |
| --- | --- |
| `module policy: enforced (version <version>)` | The image's policy is active and enforced, and was during the whole boot. |
| `module policy: not enforced (no Secure Boot): …` | Secure Boot is off and the kernel did not take the policy, so any module loads. |
| `module policy: failed: …` | Secure Boot is on, but the policy did not load, for example because db lacks the key that signed it. |
| `module policy: tampered: …` | The policy loaded, but IPE was switched to permissive or another policy was activated during the boot. |
| `module policy: off (the image leaves it out)` | The image was built with [`chalkos.kernel.modulePolicy.enable`](../../reference/image-options.md#chalkoskernelmodulepolicyenable) set to false. |

A tampered policy stays reported until the node reboots, and the node's journal names the
process that changed it.

## The console acts for whoever sits at the machine

The machine's screen shows the [console](../../operate/console.md) in place of a login prompt.
It offers no shell and needs no credential: whoever reaches the screen and keyboard,
in person, through a BMC or through a hypervisor's display, uses it. Access to the console is
privileged access, as access to a BMC is.

Through chalkd's console socket, the console reads what a reader reads: the node's information,
status, disks and journal, and the status of the image's flavor. chalkd also lets it run the
diagnostics of readers, those of operators while its actions are on, and none of admins. The
console runs the ones its tabs show, which need the operator role through chalkctl.

Its actions reboot and shut down the node, roll back its image and its config, and clear its
fence. Through chalkctl, the first three need the operator role and the config rollback the admin
role. Physical access gives a reset and a power-off through the machine's buttons already. The
rollbacks also return the node to the image or the config it ran before, which the node still
holds. Clearing the fence lets calls without a fencing token change the node again; only the
console may clear it, and the console's calls are never fenced. The console
calls no method that installs a node, delivers or reads config, upgrades or issues certificates.

An image built with
[`chalkos.console.actions.enable`](../../reference/image-options.md#chalkosconsoleactionsenable)
set to false offers no actions. chalkd then refuses them on the console's socket with
`the image turns the console's actions off`, refuses the diagnostics of operators, and the
console keeps its reads. An image built with
[`chalkos.console.enable`](../../reference/image-options.md#chalkosconsoleenable) set to false
runs no console, and chalkd serves no console socket.

## What each attacker position reaches

The table lists what an attacker reaches from each position, what stops them going further, and
the section that explains it.

| Position | Reaches | Stopped by | More |
| --- | --- | --- | --- |
| The network, installed node | The node API's TLS handshake on port 50000 and the ports the image opens. No method without a client certificate of the cluster CA. | Mutual TLS against the cluster CAs the node trusts. | [chalkd checks the role of every request](#chalkd-checks-the-role-of-every-request) |
| The network, maintenance mode, image with `bootstrapCA` | The TLS handshake and the node's certificate fingerprint. No method without a client certificate of the Bootstrap CA. | The image's Bootstrap CA, which every maintenance-mode call must chain to. | [A node in maintenance mode is trusted by its fingerprint](#a-node-in-maintenance-mode-is-trusted-by-its-fingerprint) |
| The network, maintenance mode, image without `bootstrapCA` | Every method as an admin: installs the node with a config of their own, runs every diagnostic and enrols their Secure Boot keys in firmware in Setup Mode. | Nothing until the node is installed. | [Limits](#limits) |
| A reader client file | Status, information, disks, the journal and the reader diagnostics of every node. The journal may quote config values, never Secret values. | The role in its certificate; its lifetime, a year by default; a rotation of the cluster's `ca`. | [Roles and credentials](../../reference/access.md) |
| An operator client file | A reader's access, and reboots, shutdowns, image rollbacks, operator diagnostics and upgrades without config. With Secure Boot, only to images signed with the db key. | The role; Secure Boot; 90 days by default; a rotation of the cluster's `ca`. | [Secure Boot limits a node to images the key holder signed](#secure-boot-limits-a-node-to-images-the-key-holder-signed) |
| An admin client file | Every method of every node: reads and delivers config, resets volumes and rotates. No CA key, so it issues no certificate of the cluster. It still installs a node in maintenance mode, with a CA of its own that the node then trusts. | 30 days by default; a rotation of the cluster's `ca`. | [Clients authenticate with the secrets file or a client file](#clients-authenticate-with-the-secrets-file-or-a-client-file), [A node in maintenance mode is trusted by its fingerprint](#a-node-in-maintenance-mode-is-trusted-by-its-fingerprint) |
| A node certificate | The hooks of the role `node` on the nodes of its own cluster, which a flavor gives. No other method. | The role `node`; the node issuers of its cluster; `chalkctl node revoke`; a rotation of the cluster's `node-issuer` or `ca`. | [A node's access ends with its certificate](#a-nodes-access-ends-with-its-certificate) |
| Root on a node | The node key, the disk keys through the TPM, the node's registry credentials and whatever the image's services hold. No CA key, unless the node holds its cluster's node issuer: then node certificates of that cluster. | `chalkctl node revoke`; a rotation of the cluster's `node-issuer` or `ca`. | [The node key can be copied](trust.md#the-node-key-can-be-copied) |
| A stolen disk | Nothing: the disk is sealed to its machine's TPM. | The TPM and PCR 7. | [Chain of trust](trust.md#whoever-controls-the-tpm-controls-the-disk-keys) |
| A stolen machine | Its disks unlock under the same PCR 7: for any image signed with the db key and, when db holds Microsoft's UEFI CA, for binaries it signed. | dbx entries for the old images; enrolling with `--option-roms` in place of `--microsoft`, into a db that holds no Microsoft CA: enrolment appends to db, so certificates the firmware kept stay, and `chalkctl secureboot enroll` lists them as db before. | [Limits](#limits) |
| The console or the BMC | What a reader reads, reader and operator diagnostics, reboot, shutdown and rollbacks of the image and the config; the firmware setup. No install, config or shell. | `chalkos.console.actions.enable`; physical security of the machine and the BMC's network. | [The console acts for whoever sits at the machine](#the-console-acts-for-whoever-sits-at-the-machine) |
| The holder of the db key | Images and module policies every node accepts, which unseal the disks on a machine the holder can boot. Installing them takes an operator client file, or the machine. | Revoking the key through dbx, which changes PCR 7. | [The signing keys never reach a node](trust.md#the-signing-keys-never-reach-a-node) |

## Limits

--8<-- "docs/includes/no-bootstrap-ca.md"

- chalkos enrols Secure Boot keys only in firmware in Setup Mode, with `chalkctl secureboot
  enroll` before the install; chalkctl signs the updates, so no node holds a key. Other firmware
  gets the operator's db certificate in its setup or through a BMC, as the
  [signing guide](../../build/sign-images.md) shows, and chalklab enrols its own keys in its virtual
  machines. chalkos changes no Secure Boot variable on an installed node. Installing does not check
  that Secure Boot is on.
- A platform key that someone enrolled through an installer without a Bootstrap CA, with `--skip-checks` if
  their keys do not start the installer, leaves the firmware trusting only what they sign.
  Clearing the keys in the firmware setup undoes it.
- The revocation lists refuse certificates by name, on chalkd alone. A leaked client file is
  refused once its name is revoked, as [Certificates](certificates.md#a-revocation-list-refuses-certificates-by-name)
  explains. A flavor's own credentials, which chalkd does not check, stay valid until the flavor
  refuses them.
- The console asks nobody for a credential. Anyone at the machine's keyboard, or with its BMC,
  reads what the console shows and uses its actions, unless the image turns the actions off.
- The TPM unseals without a PIN for every boot under the same Secure Boot state, so a machine
  decrypts its own disks whenever it boots. chalkos does not defend against an attacker with the
  machine in hand who attacks it while it runs, for example through its memory.
- PCR 7 does not change after the initrd, so root on a running node can unseal the disk keys
  again, as [Chain of trust](trust.md#a-running-node-can-unseal-its-disk-keys-again) explains.
- PCR 7 records which db entries verified the boot binaries, not which binaries ran. An older
  image signed with the db key, with a known flaw, unseals the keys too, until its signature or
  the key is revoked through dbx. chalkos has no command that seals the keys again to the new
  PCR 7, so a dbx update sends every unlock to the console.
- With `chalkctl secureboot enroll --microsoft`, every boot loader or UEFI application that
  Microsoft's UEFI CA signed can unseal the disks. A normal boot of a machine whose cards carry
  option ROMs already records that CA in PCR 7. An attacker who holds the machine writes the ESP,
  which is not encrypted, and has chalkos's signed systemd-boot start such a binary, for example a
  shim of another distribution. PCR 7 still matches, and the TPM releases the keys of STATE and
  VAR to code that is not chalkos. Enrol the option ROMs' digests with `--option-roms` where the
  cards allow it, as
  [Allow the cards' option ROMs](../../operate/secure-boot.md#allow-the-cards-option-roms)
  describes.
- A refusal of an upgrade's config gives the reason in the reply and in the node's journal, and the
  reason can quote values of the config. That holds for an operator's upgrade too, whose node
  checks the config it carries over.
- A node's clock decides whether certificates are valid. A node whose clock is far off refuses
  valid certificates and accepts expired ones until chrony sets it, as
  [The clock decides whether a certificate is valid](certificates.md#the-clock-decides-whether-a-certificate-is-valid)
  explains.
- noexec stops a file from running as a program, but an interpreter can still read the file as a
  script. Hosts carry no shell.
- The mount options bind the node's processes, not containers. A container runtime mounts host
  paths into a container with flags of its own, so a container that may mount host paths may run
  programs from them.
- An exec path declared with `suid` allows set-user-ID files, as container images need them.
- chalkd has no mount namespace of its own, as the host must see the mounts it makes, so
  `NoExecPaths` does not apply to it. It is bound by the mount options alone. systemd's own units, and those of NixOS modules an
  extension adds, keep the sandboxes they come with.
- A unit that runs as root without capabilities can still ask systemd, over its socket, to start
  any unit. A unit that runs so is one that calls systemctl for what it does.
- Any process with `CAP_MAC_ADMIN` in the host's user namespace can switch IPE to permissive with
  one write to `/sys/kernel/security/ipe/enforce`, and can activate any policy signed with a key
  in db whose version is not lower. chalkos detects both and reports the policy as tampered, but
  cannot prevent them. A privileged container that also mounts the host's `/run` can ask systemd
  to run any program as host root.
- The kernel trusts every certificate in db to sign a module policy. On firmware that still holds
  Microsoft's certificates, a policy that Microsoft signed would load too. Enrol chalkos's keys
  without Microsoft's, as `chalkctl secureboot enroll` does.
- A node without Secure Boot loads any module. A node whose firmware ignores db, as it does when
  the EFI variable `MokIgnoreDB` exists, cannot load the policy, which `chalkctl status` reports as
  failed.

## Related pages

- [Chain of trust](trust.md): the stages from the firmware to the API, where each key lives, and
  what a node cannot prove yet.
- [Certificates](certificates.md): the CAs and certificates of the node API, renewal, rotation and
  revocation.
- [Roles and credentials](../../reference/access.md): the role of each method and where chalkctl
  finds its credentials.
- [Storage and encryption](storage.md): the encrypted volumes and their keyslots.
- [The image](image.md): the store, dm-verity and the UKI.
- [Sign images for Secure Boot](../../build/sign-images.md).
- [Manage access and certificates](../../operate/client-files.md).
- [The console on the machine's screen](../../operate/console.md).
- [Node API](../../reference/api.md), [`chalkctl client new`](../../reference/cli/chalkctl_client_new.md)
  and [`chalkctl gen secrets`](../../reference/cli/chalkctl_gen_secrets.md).

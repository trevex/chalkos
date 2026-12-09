---
title: "Chain of trust"
description: "How trust passes from the firmware to the node API, where each key lives, and what no one can verify yet"
---

# Chain of trust

Two lines of `chalkctl status` report the two ends of a node's chain of trust:

```text
module policy: enforced (version 0.5.0)
...
trust:
  cluster CA   aaaaaaaaaaaaaaaa (issues)
  node issuer  cccccccccccccccc, dddddddddddddddd (issues)
```

The first line says that Secure Boot verified the boot and that the kernel loads modules only from
the image the key holder signed. The second names the certificate authorities whose clients the
node accepts on its API. Between the two ends, each stage checks the next one before the next one
runs, and the TPM releases the disk keys only under the Secure Boot state the node was installed
under. This page also covers where each key lives, what the chain proves on bare metal and in a
virtual machine, and what it does not prove yet. [Security model](security.md) covers each
mechanism in more detail.

## Each stage verifies the next before it runs

The firmware's db holds the certificate of the key that signs the images. Everything that runs on
a node derives its trust from that certificate, through the stages in the diagram. The dotted
arrows show what the TPM measures and the key it releases.

```mermaid
flowchart TD
    db["Firmware db"] -->|verifies| sdboot["systemd-boot"]
    db -->|verifies| uki["UKI: kernel, initrd, usrhash="]
    sdboot -->|starts| uki
    uki -->|"root hash checks every block"| store["Store"]
    db -->|verifies signature of| ipe["IPE module policy"]
    ipe -->|"allows modules of"| store
    db -.->|measured into| pcr7["PCR 7"]
    pcr7 -.->|releases key of| state["STATE"]
    state -->|holds| nodekey["Node key, node.pem"]
    nodekey -->|serves| api["Node API, mutual TLS"]
    osca["cluster CA"] -->|verifies clients of| api
```

The table lists each stage, what checks it and what happens when the check fails:

| Stage | Checked by | Against | When the check fails |
| --- | --- | --- | --- |
| systemd-boot | The firmware, at every boot | db and dbx | The firmware refuses to start it. |
| UKI | The firmware, at every boot; chalkd and the installer before they write it | db and dbx | The firmware refuses to start it; chalkd and the installer refuse the upgrade or the install. |
| Store | dm-verity, on every read | The root hash in the UKI's `usrhash=` | The block fails to read. A store of another image has other partition UUIDs, so the UKI does not boot it. |
| Kernel modules | IPE, on every load | The store's root hash and the initrd, in a policy signed with the db key | The kernel refuses the module and logs an audit record. |
| STATE, VAR and encrypted volumes | The TPM, in the initrd | PCR 7 at install | The console asks for the fallback, the recovery key or a password. With fallback `none`, a volume can only be recreated empty, and a node whose STATE or VAR does not unlock has to be reinstalled. |
| A client of the node API | chalkd, on every request | The cluster CAs the node trusts at that moment, then the revocation lists | The handshake or the call fails. |
| A node peer of the node API | chalkd, on every request | The node issuers of the node's cluster, then the revocation lists | The call fails as unauthenticated, and chalkd logs the peer and its issuer. |

[dm-verity ties every block of the store to the UKI](image.md#dm-verity-ties-every-block-of-the-store-to-the-uki),
[The UKI is checked against db and dbx before anything runs it](image.md#the-uki-is-checked-against-db-and-dbx-before-anything-runs-it)
and [Kernel modules load from the image alone](security.md#kernel-modules-load-from-the-image-alone)
describe the checks of the code, and
[chalkd checks the role of every request](security.md#chalkd-checks-the-role-of-every-request) the
check of the API.

## The TPM measures the boot and releases keys to PCR 7

A PCR (platform configuration register) is a register in the TPM that software can extend but never
set: the TPM hashes the old value with a new measurement and stores the result. A PCR's value
summarises every measurement since the machine was reset, in order. The TPM seals a key to one or
more PCR values and releases it only while the registers hold those values.

The firmware and systemd-stub, the EFI stub inside the UKI, measure several stages of a chalkos
boot. chalkos uses two of the registers:

| PCR | Measures | Measured by | chalkos uses it |
| --- | --- | --- | --- |
| 2 | The drivers the firmware loaded from expansion cards, their option ROMs | The firmware | `chalkctl secureboot enroll` reads the event log of PCR 2 so the new db allows those option ROMs, as [Allow the cards' option ROMs](../../operate/secure-boot.md#allow-the-cards-option-roms) shows. |
| 4 | The boot loader and the UKI, as binaries | The firmware | No. |
| 7 | Whether Secure Boot is on, PK, KEK, db and dbx, and the db certificate that verified the boot binaries | The firmware | The keys of STATE, VAR and encrypted volumes are sealed to it. |
| 11 | The UKI's sections: the kernel, the initrd, the kernel command line with `usrhash=` and os-release | systemd-stub | No. |

chalkos seals the disk keys to PCR 7 alone because an upgrade changes PCR 4 and PCR 11 with every
image. A new image signed with the same db key leaves PCR 7 as it was, so the node unlocks its
disks after an upgrade without anyone typing a key.
[The TPM seals the disk keys to PCR 7](storage.md#the-tpm-seals-the-disk-keys-to-pcr-7) explains
the choice, and
[A changed PCR 7 sends the unlock to the console](storage.md#a-changed-pcr-7-sends-the-unlock-to-the-console)
lists what changes the register.

## The trust bundle names the node's cluster

What a node trusts arrives as one trust bundle: the cluster CAs, the cluster the node belongs to,
that cluster's node issuers, the trust generation and the two revocation lists. The node issuers are the
one that issues first and, while it rotates, the one accepted besides it. `chalkctl install`
delivers the bundle with the node's certificate, every config delivery carries it, and
`chalkctl node revoke` and a rotation push a new one. chalkd keeps the cluster CAs in
`/state/chalkd/ca.crt`, which the image's services may read, and the rest in
`/state/chalkd/trust.json`:

```json
{
  "cluster": "lab",
  "nodeIssuer": "-----BEGIN CERTIFICATE-----\n...",
  "generation": 8,
  "revocations": {"version": 2, "list": "eyJ2ZXJzaW9uIjoyLC...", "signature": "MEUCIQ..."},
  "retired": {"version": 1, "list": "eyJ2ZXJzaW9uIjoxLC...", "signature": "MEQCIF..."}
}
```

During a rotation of the cluster CA, from its accept phase to its finish, the bundle also carries
`crossSigned`: the new cluster CA's certificate signed by the old one. chalkd keeps it in
`trust.json` and serves it after its own certificate's chain, so a client that trusts the old
cluster CA alone still verifies a node whose certificate chains to the new one. chalkd refuses a
cross certificate that is not of one of the bundle's cluster CAs, signed by another of them.

chalkd refuses a bundle that names another cluster than the node's, since a node moves to another
cluster by a reinstall, and one none of whose node issuers issued the node's own certificate. It
refuses materials of another cluster and a node issuer among them that the bundle does not hold, and a
node certificate from a node issuer of another cluster. A peer with the role `node` passes only with a
certificate from one of the bundle's node issuers, so a node of one cluster cannot act as a node of
another.
[A node accepts node peers of its own cluster alone](certificates.md#a-node-accepts-node-peers-of-its-own-cluster-alone)
shows the refusal.

## Revocation lists refuse certificates by name

The secrets file holds two lists, and every node holds a copy of each:

- The revocations: a cutoff per name, `issuedBefore`, with an optional reason. A node or client
  certificate of that name issued before the cutoff is refused. One issued later passes, so a
  machine reinstalled under its name gets a new certificate and is let in. Issue times are whole
  seconds, so the cutoff is the second after the revoke's: a certificate issued within the revoke's
  second is refused too, and the name gets its next certificate a second later at the earliest.
  The cutoff comes from the clock of the machine that runs `chalkctl node revoke`, and a
  certificate's issue time from its issuer's clock, so a certificate issued less than their clock
  skew before the revoke can pass it.
- The retired names: names that are never issued a certificate again. A certificate of a retired
  name is refused whenever it was issued.

```json
{"version": 2, "entries": [
  {"name": "w1", "issuedBefore": "2026-12-04T09:14:00Z", "reason": "disk replaced; reinstalling"}
]}
```

```json
{"version": 1, "names": ["w7"]}
```

Each list is kept as its JSON bytes, a version and a signature of the cluster CA's key over those bytes.
A node takes a list only when the signature verifies under a cluster CA it trusts, so neither a
node that holds a node issuer nor anyone in the network path can forge or shorten one. It keeps the higher version
of each list it has seen, so an older copy changes nothing. The cluster CA's rotation signs both lists
anew at its switch, without a new version. A node refuses a trust bundle whose cluster CAs do not
verify a list it keeps over the bundle's, so the lists it holds always verify after a restart.

A certificate's issuance time is not stored anywhere. Every chalkos issuer backdates `NotBefore`
by exactly one hour, for clocks that run behind, so the issuance time is `NotBefore` plus one hour.
[`chalkctl node certificate`](../../reference/cli/chalkctl_node_certificate.md) prints it:

```console
$ chalkctl node certificate cp2
subject     CN=cp2,O=node
issuer      CN=chalkos node issuer lab 2026-12
notBefore   2026-12-02T08:15:03Z   (backdated 1h for clock skew)
issuedAt    2026-12-02T09:15:03Z   (notBefore + 1h)
notAfter    2027-12-02T09:15:03Z   renewal from 2027-08-02T17:15:03Z
```

### chalkd checks the lists on every request and closes refused connections

chalkd verifies the client certificate of every request, so a new call on an open connection is
checked against the lists the node holds at that moment, as a new connection is. A refused call
fails as unauthenticated, and chalkd logs the peer:

```text
chalkd[812]: rejected peer w1 (issuer chalkos node issuer lab 2026-12): issued 2026-11-20T10:02:44Z, before the cutoff 2026-12-04T09:14:00Z (revocations v2)
```

A call admitted before the list arrived, such as a stream of `Logs` or an install, would outlive
that check. So when a newer list arrives, chalkd closes every open connection whose certificate
the list now refuses, and logs it:

```text
chalkd[812]: closed 2 connections authenticated as w1: issued 2026-11-20T10:02:44Z, before the cutoff 2026-12-04T09:14:00Z (revocations v2)
```

Issuers check the lists too. chalkctl, and chalkd on a node that holds its cluster's node issuer and
signs renewals, refuse a retired name, and a name whose cutoff lies in the future, which a new
certificate would not pass. `chalkctl install` refuses a retired name.

### chalkctl node revoke pushes the lists to every node

[`chalkctl node revoke`](../../reference/cli/chalkctl_node_revoke.md),
[`chalkctl node unrevoke`](../../reference/cli/chalkctl_node_unrevoke.md) and
[`chalkctl node prune-revoked`](../../reference/cli/chalkctl_node_prune-revoked.md) change the
lists in the cluster's secrets file. Each takes the cluster's run lock, signs the changed list,
raises the trust generation and pushes the new trust bundle to every node of the cluster that
answers, with the node API's `UpdateTrust`:

```console
$ chalkctl node revoke w1 --reason "disk replaced; reinstalling"
revocations v2: certificates of w1 issued before 2026-12-04T09:14:00Z are revoked
trust generation 7 → 8
pushed to 3 of 4 nodes (w5: unreachable; it gets the lists with its next delivery)
chalkd closed 2 connections authenticated as w1 (on cp1, cp2)
```

A node that does not answer gets the lists with the next delivery that reaches it. A command that
runs over the cluster, such as `chalkctl config apply`, `chalkctl upgrade` or `chalkctl node
reboot`, and every revoke, unrevoke and prune, first gives each node that reports an older trust
generation than the secrets file the file's lists, and names it:

```text
w5 gets trust generation 8, which it lacked
```

A node that refuses them fails the command. While the secrets file records a rotation, the
rotation's own steps move each node's trust instead.

`chalkctl node prune-revoked` drops a cutoff once every certificate it refuses has expired: a node
certificate's year after the cutoff, or longer when `chalkctl client new` issued a client
certificate for longer. The secrets file records the longest `--ttl` it issued as
`longestClientLifetime`.
[Revoke a node's old certificates](../../operate/add-remove-nodes.md#revoke-a-nodes-old-certificates) shows the commands.

## The trust generation refuses a stale secrets file

The secrets file carries `trustGeneration`, a counter that moves on with every change of what
nodes trust or refuse: each phase of a cluster CA or node issuer rotation, and every change of the
lists. Every delivery and push hands the nodes the generation, and a node keeps
the highest one it has seen.

Before a command changes anything, chalkctl reads the generation every node of the run holds and
compares it with the secrets file's:

| The secrets file's generation | chalkctl |
| --- | --- |
| equal to the highest a node holds | proceeds |
| higher | proceeds; the deliveries carry the newer bundle |
| lower | refuses: the secrets file is stale |

A lower generation means another copy of the secrets file went on with a rotation or a revocation.
Delivering from the older copy would hand the nodes CAs or lists they replaced, so chalkctl refuses
before anything is delivered:

```console
$ chalkctl config apply --cluster lab
chalkctl: the secrets file is stale: trust generation 6 is older than 8, which cp1 and cp2 hold. A rotation or revocation finished with a newer copy of lab.age; use that copy. Nothing was delivered
```

## The signing keys never reach a node

The keys that sign images and the cluster CA's key never reach a node. A node holds its own key and,
where its image's flavor shares it, the key of its cluster's node issuer.

| Key | Where it lives | Protected by |
| --- | --- | --- |
| db key, which signs systemd-boot, the UKI and the module policy | The machine that runs `chalkbuild sign` | Its owner; chalkos never sees it outside `chalkbuild sign`. |
| Cluster CA key and the node issuer key | The cluster's secrets file, such as `lab.age` | age encryption to the recipients given to `chalkctl gen secrets`. |
| The cluster's node issuer key, where a flavor shares it with nodes | STATE of each node that holds it | The LUKS encryption of STATE. |
| Node key | `/state/chalkd/node.pem` on STATE, and the memory of chalkd | The LUKS encryption of STATE, and root's ownership of the file. |
| Client key | The client file on an operator's machine, mode 0600 | The operator's machine. |
| Disk keys of STATE, VAR and encrypted volumes | The LUKS2 header, sealed by the TPM | The TPM and PCR 7. |
| Recovery key | Nowhere; chalkctl derives it from the secrets file and the node's name | The secrets file. |

A node's identity on the API is its node key, a file on an encrypted disk. The TPM
protects that file at rest. Once STATE is unlocked, the key is ordinary memory and an ordinary
file, which root on the node can read.

## Whoever controls the TPM controls the disk keys

The TPM is the anchor of the disk keys, so the disk encryption protects against an attacker only
when that attacker controls neither the TPM nor the running node. On bare metal, the TPM is a
discrete chip or a firmware TPM in the machine's processor, and its keys do not leave it. In a
virtual machine, the hypervisor emulates the TPM, so the encryption protects only against
attackers outside the hypervisor.

A virtual machine's TPM is a vTPM, such as swtpm, which the hypervisor runs and whose state it
keeps in a file beside the VM's UEFI variables. The hypervisor's admin owns both files, the VM's
memory and its disks, as the diagram shows. A copy of the disk image alone does not unlock, because
the copy lacks the vTPM's state. A copy of the disk image, the vTPM's state and the UEFI variables
together is the same machine, and it unlocks.

```mermaid
flowchart LR
    subgraph host["Hypervisor host"]
        swtpm["vTPM state"]
        vars["UEFI variables"]
        disk["Disk image"]
        subgraph guest["chalkos node"]
            mem["Memory: node key, disk keys"]
        end
    end
    swtpm -->|unseals| mem
    vars -->|sets PCR 7| swtpm
    disk -->|read by| guest
```

The table compares what stops each attacker:

| Attacker | Bare metal with a hardware TPM | Virtual machine with a vTPM of the hypervisor |
| --- | --- | --- |
| Takes a disk, or copies the disk image | Stays locked: the disk is sealed to another machine's TPM. | Stays locked without the vTPM's state. |
| Boots the machine with other Secure Boot keys or with Secure Boot off | Stays locked: PCR 7 differs. | Stays locked: PCR 7 differs. |
| Copies the disk, the TPM's state and the UEFI variables | Not possible: the TPM's keys never leave the chip. | Unlocks: the copy is the same machine. |
| Runs as root on the running node | Reads the node key and can unseal the disk keys again. | Reads the node key and can unseal the disk keys again. |
| Reads the running machine's memory | Not defended. | Reads every key, as the hypervisor's admin can at any time. |

On a hypervisor that another party runs, the disk encryption protects the disks from
everyone except that party. [Install a node in a VM](../../operate/install-vm.md) shows how to keep the
vTPM's state and the UEFI variables for the node's life, so a node keeps unlocking itself.

## Limits

The chain keeps a node from booting anything the key holder did not sign, but nobody outside the
node can check what it booted yet. The
[roadmap](../../contribute/roadmap.md#measured-boot-and-attestation) lists the planned work for
each limit.

### A running node can unseal its disk keys again

PCR 7 holds the same value after the initrd as during it, because nothing measures into it once the
firmware has started the UKI. A process that runs as root on the host and opens the TPM device can
ask the TPM to unseal the keys of STATE and VAR, as the initrd did. systemd can extend a register
when the initrd hands over to the system and seal the keys to that boot phase as well. chalkos
does not use that yet.

### PCR 7 accepts every image signed with the db key

PCR 7 records which db certificate verified the boot binaries, and not which binaries. An older
image with a known flaw, signed with the same key, unseals the keys too, until dbx revokes its
UKI or the key. A policy signed with the image's PCR 11 values would bind the keys to images the
key holder signed, including their stores through `usrhash=`. With Microsoft's certificates in db, binaries
Microsoft's UEFI CA signed unseal the keys as well, as the
[security model's limits](security.md#limits) explain.

### The node key can be copied

The node key is a file. Root on the node, or anyone who unlocks STATE, can copy it and act as
the node on the API. On a node that renews its own certificate, from the node issuer it holds or
through another node, the copy can also renew it before it expires, so expiry alone does not end
it. `chalkctl node revoke` refuses every certificate of the
name issued before its cutoff, the copy's included, on every node whose chalkd holds the new list.
A key that the TPM generates and keeps cannot leave the TPM, and only that TPM could sign the TLS
handshakes.

### No one outside the node can verify what it booted

chalkos has no remote attestation. chalkd serves no TPM quote, which is a PCR value signed by a
key of the TPM, and no event log. chalkctl verifies the node's certificate and not the image the
node booted. An operator learns which image a node runs from chalkd's report, so the report is
as trustworthy as the node that sends it.

Some of what an attestation needs exists already. Two builds from the same inputs have the same
store and so the same root hash, as
[The root hash identifies an image](image.md#the-root-hash-identifies-an-image) explains. The UKI
carries the root hash on its command line, which systemd-stub measures into PCR 11. A verifier
could therefore compute the PCR 11 value of every image from its build.

### Confidential virtual machines are not supported

In a virtual machine, the TPM, the memory and the disks belong to the hypervisor, as
[Whoever controls the TPM controls the disk keys](#whoever-controls-the-tpm-controls-the-disk-keys)
describes. AMD SEV-SNP and Intel TDX encrypt a VM's memory against its host, and a vTPM inside
the guest's encrypted memory, such as one that COCONUT-SVSM runs, would take the TPM away from
the host. chalkos is neither built nor tested for such VMs, and nothing checks their attestation
reports.

## Related pages

- [Security model](security.md): Secure Boot, the TPM, the API's roles and their limits in detail.
- [Storage and encryption](storage.md): the encrypted volumes, their keyslots and the fallback.
- [The image](image.md): the store, dm-verity and the UKI.
- [Certificates](certificates.md): the CAs of the node API, renewal and rotation.
- [Enrol Secure Boot keys](../../operate/secure-boot.md) and [Sign images for Secure Boot](../../build/sign-images.md).
- [Roadmap and known limits](../../contribute/roadmap.md#measured-boot-and-attestation).

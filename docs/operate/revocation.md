---
title: "Revocation"
description: "Cut off one node or one client file by its name with chalkctl node revoke, retire a name for good, drop or prune cutoffs, and choose between revocation and a rotation"
---

# Revocation

This page is for an operator who cuts off one node or one client file without replacing a CA.
`chalkctl node revoke` sets a cutoff for a name: every node of the cluster refuses the certificates
of that name issued before the cutoff. `--retire` refuses every certificate of the name, for good.
Both take effect on every node that answers at once, and on the others with their next delivery.
Every command on this page needs the secrets file, which records the revocation lists.

In short:

```sh
chalkctl node revoke node4 --reason "disk replaced; reinstalling" --secrets=site.age
chalkctl node revoke grafana --reason "laptop lost" --secrets=site.age
chalkctl node revoke node4 --retire --secrets=site.age
chalkctl node unrevoke node4 --secrets=site.age
chalkctl node prune-revoked --secrets=site.age
```

## Before you begin

You need the workstation that [Set up your workstation](workstation.md) describes, with the secrets
file `site.age` of the cluster `site` and the cluster files. [Trust and revocation
lists](../how-it-works/node/trust.md) explains how the nodes keep and check the lists.

## Choose between revocation and a rotation

`chalkctl node revoke` cuts off one name, a node's or a client file's, at once, on every node of
the cluster. The cluster keeps running as it is, and no CA changes. A rotation replaces a CA and
with it every certificate it issued, so it cuts off everyone who holds an old one. Choose by what
was lost:

| What was lost | What cuts it off |
| --- | --- |
| A node that is reinstalled under its name | `chalkctl node revoke`; when the old machine may be compromised, reinstall it under a new name and retire the old one instead |
| A node that leaves for good | `chalkctl node revoke --retire` |
| A node whose disk held the node issuer | `chalkctl node revoke --retire`, then `chalkctl rotate <cluster>/ca` and `chalkctl rotate <cluster>/node-issuer` |
| A client file | `chalkctl node revoke` with the file's name, or `chalkctl rotate <cluster>/ca` |

A node that holds the node issuer's key can issue certificates of new names, so it needs the
rotations. `chalkctl rotate <cluster>/node-issuer` cuts off, as a node peer, every node whose
certificate the old node issuer issued.

A cutoff lets a node reinstalled under the name back in, since the install issues a certificate
after the cutoff. A retired name is never issued again, and a new machine needs a new name.
The sections below show both commands.

## Revoke a node's old certificates

`chalkctl node revoke` sets a cutoff for a name: every node and client certificate of the name
issued before the cutoff is refused by every node of the cluster. A certificate issued later passes,
so a node reinstalled under the name is let in. Revoke a node this way before its disk leaves your
hands, when its machine may be compromised, or when a copy of its key may exist:

```console
$ chalkctl node revoke node4 --reason "disk replaced; reinstalling" --secrets=site.age
revocations v2: certificates of node4 issued before 2026-12-04T09:14:00Z are revoked
trust generation 7 → 8
pushed to 4 of 4 nodes
```

The command needs the secrets file, and writes the new list into it. It takes the run lock of every
cluster in the cluster files, so it waits while another command of any cluster runs. It then
pushes the new lists to every node that answers. A node that does not answer gets them with the
next delivery that reaches it, and the command names it:

```text
pushed to 3 of 4 nodes (node4: unreachable; it gets the lists with its next delivery)
```

From then on:

- chalkd on every node refuses the old certificates of `node4`, as a client and as a node peer, and
  closes the connections they opened.
- No flavor that renews node certificates renews `node4`'s, because the old certificate it would
  authenticate with is refused.
- `chalkctl config apply`, `chalkctl node renew` and the other commands that reach a node refuse
  `node4` while it presents a certificate from before the cutoff:

    ```text
    chalkctl: node4 is revoked: its certificate was issued 2026-11-20T10:02:44Z, before the cutoff 2026-12-04T09:14:00Z; pass --ignore-revoked to reach it
    ```

    `chalkctl node renew --ignore-revoked` and `chalkctl install --ignore-revoked` give the node a
    new certificate all the same, and move the cutoff past it, so the node stays revoked.
    `chalkctl rotate` skips the node and names it.

An image's flavor can add a warning after the push, about credentials of its own that a cutoff
does not reach. A node that holds the node issuer's key, as a flavor may give one, can issue new
certificates: a cutoff refuses its old certificates, but whoever holds a copy of its disk can
issue new ones. Such a node needs rotations of its cluster's `ca` and `node-issuer`, as
[Rotate the cluster CA](rotations.md#rotate-the-cluster-ca) describes.

## Revoke a client file

A client file's name is the `--name` it was issued with, as [Client files](client-files.md)
issues them. Revoke it the same way:

```console
$ chalkctl node revoke grafana --reason "laptop lost" --secrets=site.age
revocations v3: certificates of grafana issued before 2026-12-04T10:02:00Z are revoked
trust generation 9 → 10
pushed to 4 of 4 nodes
```

A file issued later under the same name works. A node that was unreachable refuses the old file
once it gets the list with its next delivery. The cutoff comes from your workstation's clock, so a
file issued just before the revoke by a machine whose clock runs ahead can pass it. When the old
file must stop working for certain, retire the name with `--retire` or rotate the cluster CA, as
[Rotate the cluster CA](rotations.md#rotate-the-cluster-ca) describes.

## Reinstall a revoked node under its name

A revoked name installs as usual. The install issues a certificate after the cutoff, so the
reinstalled node is let in, and its old certificates stay refused:

```sh
chalkctl install node4 --secrets=site.age --address=<address> --fingerprint=<fingerprint> --wipe-disk
```

[Reinstall a node on its machine](add-remove-nodes.md#reinstall-a-node-on-its-machine) gives the steps.

## Drop a cutoff

`chalkctl node unrevoke` drops a name's cutoff, for example after revoking the wrong node. The old
certificates then work again until they expire:

```console
$ chalkctl node unrevoke node4 --secrets=site.age
revocations v3: node4 has no cutoff any more
trust generation 8 → 9
pushed to 4 of 4 nodes
```

## Prune expired cutoffs

A cutoff keeps nothing out once every certificate it refuses has expired: a year after the cutoff,
a node certificate's lifetime, or longer when `chalkctl client new` issued a client certificate
for longer. The secrets file records the longest `--ttl` it issued as `longestClientLifetime`.
[`chalkctl node prune-revoked`](../reference/cli/chalkctl_node_prune-revoked.md) drops those
cutoffs:

```console
$ chalkctl node prune-revoked --secrets=site.age
revocations v4: pruned node4, whose certificates have all expired
trust generation 9 → 10
pushed to 4 of 4 nodes
```

It prints `pruned nothing: every cutoff may still refuse a valid certificate` when no cutoff is
old enough.

## Retire a name

`chalkctl node revoke --retire` puts a name on the retired list. No certificate is ever issued for
a retired name again, and every certificate of the name is refused, whenever it was issued. Retire
a name when its machine leaves the cluster for good:

```console
$ chalkctl node revoke node4 --retire --secrets=site.age
retired: node4 (cluster site). The name can never be issued again.
trust generation 8 → 9
pushed to 4 of 4 nodes
chalkctl: remove node4 from MachinePool servers (chalkos.yaml); a retired name can't be listed
```

The cluster whose cluster files list the name runs the revoke phase of its flavor for it, when
the flavor keeps credentials of its own, so its own software refuses the name too. When the flavor's part fails, for example because none of its nodes
answers, the command warns, and the secrets file records the revocation as pending:

```text
chalkctl: warning: cluster <cluster> (<flavor>): revoke: ...; the revocation is pending, and the cluster's next command runs it again
```

Every later run of the cluster from the secrets file, `chalkctl rotate` and
`chalkctl node prune-revoked` run the pending revocations first; a command with a client file
does not. To retry at once, run `chalkctl node prune-revoked` and check that it warns of no
pending revocation. It drops no cutoff while one is pending.

A retired name is never dropped, so it cannot be given to a new node. Give the new machine a new
name. `chalkctl node unrevoke` refuses a retired name:

```console
$ chalkctl node unrevoke node4 --secrets=site.age
chalkctl: node4 is retired, and retired names can't be restored; a replacement node needs a new name
```

`chalkctl install` refuses a retired name before it reaches the machine, and every command of a
cluster whose cluster files still list a retired name refuses to deliver to it:

```text
chalkctl: node4 is retired, but MachinePool servers (chalkos.yaml) declares it; remove it from the cluster files
```

## Check that it worked

Each revoke, unrevoke and prune prints the new version of the lists, the trust generation, and how
many nodes it reached. A node it did not reach gets the lists with its next delivery, such as
`chalkctl config apply` of that node. A command that reaches a revoked node with its old
certificate refuses it and names the cutoff:

```text
chalkctl: node4 is revoked: its certificate was issued 2026-11-20T10:02:44Z, before the cutoff 2026-12-04T09:14:00Z; pass --ignore-revoked to reach it
```

## What next

- [Rotations](rotations.md) replaces a CA, which cuts off every certificate it issued.
- [Add and remove nodes](add-remove-nodes.md) removes a node with `chalkctl node remove`, which
  retires its name.
- [`chalkctl node revoke`](../reference/cli/chalkctl_node_revoke.md) lists every flag.

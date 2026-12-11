---
title: "Materials and stale outputs"
description: "Declare the CAs, keys and random values a flavor's clusters need as managed materials, hand them to units as credentials, and mark the operation outputs that a rotation makes stale"
---

# Materials and stale outputs

This page is for a flavor author whose service needs a CA, a key or a random value that differs
between clusters, such as the CA a database's replicas authenticate each other with. Such a value
is a managed material: the flavor declares it, chalkctl generates it once per cluster and keeps it
in the cluster's secrets file, and each node receives the materials its role needs. The operator
never writes its value. At the end the image declares its materials, a granted unit reads them as
systemd credentials, and the operations that issue files from them say so, so that a rotation
refreshes those files.

A value that the operator chooses, such as a registry's token, is a referenced secret instead,
which [Pass secrets to a service](pass-secrets.md) covers.

The examples follow the database flavor `acmedb` of [Orchestrate a flavor](orchestrate-a-flavor.md).

## Before you begin

You need a flavor's module, as [Write a hook](write-a-hook.md) and
[Orchestrate a flavor](orchestrate-a-flavor.md) build it, and a unit that runs the flavor's
service.

## Declare managed materials

A flavor declares the materials of its clusters in `chalkos.secrets`, which the image builds into
`/etc/chalkos/secrets.json`. `chalkctl secrets sync` generates each declared material once per
cluster and keeps it in the secrets file, and `config apply`, `upgrade` and `install` stop while
the file lacks one, as [Keep the secrets file in step with the
images](../operate/secrets.md#keep-the-secrets-file-in-step-with-the-images) shows. The
declarations of a database flavor, acmedb, whose replicas authenticate each other with
certificates of their own CA and share a cluster token:

```nix
{ chalkosLib, ... }:
let
  inherit (chalkosLib) cel;
in
{
  chalkos.secrets = {
    materials.replicationCA = {
      type = "x509-ca";
      subject.commonName = "acmedb replication";
      lifetime = "5y";
    };
    materials.clusterToken = {
      type = "random";
      bytes = 32;
    };
    leaves.replication = {
      from = "replicationCA";
      subject.commonName = cel "node.name";
      dnsNames = cel "[node.name]";
      usages = [ "server" "client" ];
      lifetime = "90d";
      renewBefore = "30d";
    };
    shares = [
      {
        to = cel "role.voter";
        trust = [ "replicationCA" ];
        key = [ "clusterToken" ];
        leaves = [ "replication" ];
      }
    ];
    grantTo."acmedb.service" = [ "replicationCA" "clusterToken" "replication" ];
  };
}
```

The four options say what the cluster holds and what each node is to receive:

- `materials` are generated once per cluster, each of one of four types: `x509-ca` (a CA with
  `subject`, `algorithm` `ecdsa-p256` and `lifetime`), `signing-key` (`algorithm` `ecdsa-p256`,
  `ed25519` or `rsa-3072`), `named-symmetric-key` (`bytes` and a `nameTemplate` holding
  `{time}`) and `random` (`bytes`). A name starts with a lower-case letter and holds letters and
  digits; `nodeIssuer` is the cluster's node issuer, core material a flavor may share with `key` alone.
- `leaves` are certificates issued for each node that receives them, from an `x509-ca` material.
  Their subject and names are CEL expressions over `node.name` and `role`, written with
  `chalkosLib.cel`. Leaves are never stored in the secrets file.
- `shares` say what the nodes `to` selects receive: materials with their keys (`key`), their
  certificates or public keys alone (`trust`), and leaves.
- `grantTo` names the materials and leaves each unit, by its full name such as `acmedb.service`,
  reads as systemd credentials.

chalkctl cuts each node's materials from the secrets file by the shares whose `to` selects the
node, issues its leaves at that moment, and delivers them at install and with
`chalkctl config apply`, as
[How materials reach a node](#how-materials-reach-a-node) describes. A
material that two shares give a node, one with `key` and one with `trust`, reaches it with its
key. chalkd checks the names and types against the image's `secrets.json` and refuses a material
the image does not declare.

The image's build refuses declarations that do not hold together, such as a share of a material
no image declares:

```text
error: chalkos.secrets.shares[0]: nope is declared neither as a material nor as a leaf
```

A material keeps its type for its life: declare a material of another type under a new name.
When you change a material's generation parameters, such as its subject, the secrets file keeps
the value it holds and `chalkctl secrets sync` reports the material as `rotate to adopt`. A
rotation of the material adopts them: `chalkctl rotate db-a/replicationCA` generates its new
value from the declaration as it is now.

## Cross-sign a CA for its rotations

A CA's rotation replaces the certificates its holders serve at the switch. A client that trusts the
old CA alone, as a file issued before the rotation or a process started before it, then stops
verifying them until it is refreshed or restarted. `crossSign` closes that gap for an `x509-ca`:
from the begin to the finish, the rotation records the new CA cross-signed by the old one, a
certificate with the new CA's subject and key signed by the old CA, and delivers it to the
material's holders as `cross.pem`. A service that serves it after its own chain verifies for
clients of either CA:

```nix
chalkos.secrets.materials.replicationCA = {
  type = "x509-ca";
  subject.commonName = "acmedb replication";
  group = "replication";
  crossSign = true;
};
```

A chain through the cross certificate has one more CA in it, so a CA of a material with
`crossSign` is made with a path length of one, where other material CAs have zero. A CA made
before `crossSign` was set has a path length of zero and cannot sign a usable cross certificate:
its first rotation goes without one, warns, and makes a new CA that the next rotation cross-signs:

```text
chalkctl: warning: materials.replicationCA asks to be cross-signed, and its current CA cannot sign one (made before crossSign was set): clients that trust it alone lose servers of the new CA from the switch until they are refreshed; the next rotation cross-signs
```

## A granted unit reads its materials as credentials

chalkd keeps the node's materials on STATE below `/state/materials`, one directory per material,
with files readable by root alone. The files depend on the material's type and on whether the node
holds its key:

| Type | Files |
| --- | --- |
| `x509-ca` | `cert.pem`; `key.pem` when shared with `key`; `accepted.pem`; `cross.pem` |
| `signing-key` | `key.pem`, or `pub.pem` when shared with `trust`; `accepted.pem` |
| `named-symmetric-key` | `key`, `name`, `accepted.json` |
| `random` | `value`, `accepted.json` |
| leaf | `cert.pem`, `key.pem` |

The `accepted` files hold the old values the node still accepts while a rotation replaces the
material, and exist only while there are any. `cross.pem` holds the new CA cross-signed by the old
one, while a rotation of a material with `crossSign` records it. `/state/materials/materials.json` names the
cluster and each material's digest, which `Status` reports, so chalkctl can tell whether the node
holds the current materials.

For each unit of `grantTo`, the image sets `LoadCredential=material:/run/chalkos/materials/<unit>`
and `SetCredential=material:none`. chalkd copies the files of the unit's materials there, as
`<material>.<file>`, when it loads the node's config at boot and with each delivery of materials.
systemd then loads each file as the credential `material_<material>.<file>`. For the acmedb
declarations above, `acmedb.service` gets these credentials:

- `material_replicationCA.cert.pem`, the CA's certificate without its key, as the share gives it
  with `trust`;
- `material_clusterToken.value`, the token;
- `material_replication.cert.pem` and `material_replication.key.pem`, the node's leaf;
- during a rotation, `material_replicationCA.accepted.pem` and
  `material_clusterToken.accepted.json` as well, and `material_replicationCA.cross.pem` when
  `replicationCA` sets `crossSign`.

The unit reads them at `$CREDENTIALS_DIRECTORY/<name>`, or as `%d/<name>` in a unit setting. This
unit passes the token and the leaf to the database by path, with no shell in between. It trusts
`material_replicationCA.cert.pem` alone, so a rotation of `replicationCA` would split the replicas
at its switch: those that got the new CA refuse the leaves of those that did not yet. A service that
rotates its CA has to trust `accepted.pem` too while it exists, as the commented line shows, and
read both again when it restarts.
`pkgs.acmedb` stands for the database's package:

```nix
{ pkgs, ... }:
{
  systemd.services.acmedb = {
    wantedBy = [ "multi-user.target" ];
    serviceConfig.ExecStart = toString [
      "${pkgs.acmedb}/bin/acmedb"
      "--cluster-token-file=%d/material_clusterToken.value"
      "--tls-ca=%d/material_replicationCA.cert.pem"
      # During a rotation: "--tls-extra-ca=%d/material_replicationCA.accepted.pem"
      "--tls-cert=%d/material_replication.cert.pem"
      "--tls-key=%d/material_replication.key.pem"
    ];
  };
}
```

A node whose role receives none of a unit's materials still gets the unit's directory, empty. The
image's build fails when a granted unit runs nothing: neither its unit file nor a drop-in has
`ExecStart=`. The message names the unit:

```text
chalkos.secrets.grantTo grants materials to acmedb.service, which runs nothing: neither its unit file nor a drop-in has ExecStart=
```

A unit reads its credentials when it starts. A delivery that changes the files of a granted unit
therefore restarts it with `systemctl try-restart` once the delivery's effects ran, unless they
restarted it already; a unit that is stopped stays stopped.

A restart can fail, and chalkd then only warns. `Status` lists a granted unit as pending while it
runs but started before its files last changed, or while it failed. A unit whose files differ from
those the materials the node holds give it, as after a delivery interrupted between writing the
materials and copying them to the unit, is pending too, and so is one whose copy chalkd began but
did not finish, until a delivery, a config or a boot copies them. Any other stopped unit is not
pending. chalkd compares the start of a unit with the time the copy of its files finished, on the
monotonic clock, so a unit that started during the copy is pending and a step of the wall clock
changes nothing. Each delivery of materials restarts the pending units again, also one that changes none
of their files. A pending unit that failed gets `systemctl restart`, as it ran before; the others
get `try-restart`. `chalkctl config apply` delivers materials to a node that reports pending
units, also when it holds them, so applying again repeats a restart that failed. A trial and
`--ignore-readiness` deliver config alone. `chalkctl status` shows the pending units on the
node's `materials` line.

## How materials reach a node

chalkctl cuts each node's materials from the secrets file by the declarations of the image the
cluster files give the node, issues its leaves anew, and delivers them with the node's config.
`chalkctl install` gives a node none: its first `chalkctl config apply` gives it its first set, and
each later delivery sends them again when the node holds none, holds another value of a material,
as after a rotation, or lacks a leaf its role receives. `--materials` sends them in any case, such
as after a leaf expired:

```sh
chalkctl config apply db-1 --materials --secrets=db.json
```

A node keeps the materials of one cluster, and refuses materials cut from an older secrets file
than the ones it holds. [Deliver a node's materials](../operate/change-config.md#deliver-a-nodes-materials)
covers the operator's side and its error messages.

## A service talks to other nodes as the node

A flavor's service that talks to the same service on other nodes of its cluster can do so with the
node's own certificate, as chalkd does. `grantTo` takes `node` beside the materials: the unit gets
`material_node.cert.pem`, the node's certificate chain, and `material_node.key.pem`, its key.

```nix
chalkos.secrets.grantTo."acmedb-agent.service" = [ "node" "clusterToken" ];
```

chalkd keeps what the node trusts in `/run/chalkos/node`, readable by every unit:
`cluster-ca.pem`, the cluster CAs; `trust.json`, the cluster, its node issuers and the signed
revocation and retired lists; and `node.pem`, the node's certificate chain. It rewrites them
whenever a delivery, `UpdateTrust` or a rotation changes the trust, and whenever the certificate
changes. The Go package `pkg/nodetrust` builds TLS configurations from both that accept a peer
only as a node of the cluster that the lists do not refuse, and that read the trust again at each
handshake:

```go
cfg := nodetrust.ServerConfig(nodetrust.Dir, os.Getenv("CREDENTIALS_DIRECTORY"))
ln, err := tls.Listen("tcp", ":7443", cfg)
```

A renewal gives the node a new key, so chalkd renews the unit's copies and restarts the units
granted `node`, as for a delivery of materials. A change of trust restarts nothing.

## Rotate a material

`chalkctl rotate <cluster>/<material>` replaces a material on the running nodes, in four phases.
Without an entry in the flavor's descriptor, it rotates generically. In each phase chalkctl
delivers every node that holds the material its materials, one node at a time: accept adds the new
value to the `accepted` files, switch makes it current with the old one accepted, refresh delivers
again and finish drops the old value. The rotation waits only at its finish, for outputs that
`chalkctl run` issued from the old value. A node confirms a phase only once no unit granted its
materials is pending, so a unit that still runs with the old value holds the rotation back. Give
materials that rotate together a `group`, and rotate the group by its name.

[Rotations in a flavor](flavor-rotations.md) says what else each phase does through the flavor's
hooks, and what the finish waits for. [Rotations](../operate/rotations.md) is the operator's side.

## Outputs that derive from materials

An operation's `derivesFrom` names the managed materials its outputs are made from: an `x509-ca`
it issues from or whose certificates it renders, a `signing-key` whose public key it renders. A
rotation of one of them makes the outputs stale, so the caller that keeps them runs the operation
again: chalkctl from its outputs record, the chalkos controller from the `Operation` that ran it.
`chalkosLib.operation` fills `derivesFrom` with the `from` of every `issue` step when it is left
out, so the kubeconfig above derives from `ca` without saying so. A list given replaces the
computed one, and may name more materials than the steps read, as one a hook step renders a file
from:

```nix
chalkos.orchestration.operations.kubeconfig = chalkosLib.operation {
  help = "Write an admin kubeconfig";
  # The client certificate is issued from ca and the file trusts ca's certificates, so a
  # rotation of ca makes the kubeconfig stale.
  derivesFrom = [ "ca" ];
  args = { /* as above */ };
  steps = [ /* as above */ ];
};
```

The descriptor carries the list beside the steps:

```json
"kubeconfig": {
  "help": "Write an admin kubeconfig",
  "args": { … },
  "derivesFrom": ["ca"],
  "steps": [ … ]
}
```

Each run records the versions of these materials it read: the SHA-256 fingerprint of the value that
issues, and those of the values trusted for it. An output is stale when the versions its last
successful run recorded differ from the secrets'. The versions change twice in a rotation: when
every node applied the accept phase, from which the new value issues and `trust` holds both, and at
the finish, which drops the old value from `trust`. Only the first makes a rotation's finish wait,
because an output issued by the old value stops working there. The second is cleanup: the output
works, and trusts a value the cluster no longer uses.

The image's build refuses an operation whose `derivesFrom` cannot be kept:

| Check | Message |
| --- | --- |
| each name is an `x509-ca` or `signing-key` material the image declares | `operations.kubeconfig.derivesFrom[0]: "kubeCA" is no x509-ca or signing-key material of the image` |
| every `issue` step's `from` is listed | `operations.kubeconfig.steps[0].issue.from: "ca" is not in derivesFrom` |
| every `materials.<name>` a step's CEL reads is listed | `operations.kubeconfig.steps[1].render.values.ca: reads materials.ca, which derivesFrom does not list` |
| no step calls a write hook | `operations.rotate-ingress.derivesFrom: the operation calls ingress-reload, a hook that writes; an operation with derivesFrom is run again on its own and must only read` |

The third check applies to every operation, with or without `derivesFrom`, so an operation that
reads a material always says so. The fourth keeps a refresh safe: a caller runs the operation again
whenever a rotation makes its outputs stale, outside any run of the cluster, so it may only read.
An operation that installs what it issues on the nodes belongs in a rotation's hooks instead.

## Who refreshes a stale output

An output is stale once the versions its last successful run recorded differ from the secrets
file's. Two callers keep outputs and refresh them:

- chalkctl records each file `chalkctl run` wrote in the cluster's outputs record. A rotation's
  finish waits at its Outputs guard until each stale file is refreshed, expired or forgotten, and
  prints the `chalkctl run ... --overwrite` command that refreshes it, as
  [Flavor operations](../operate/operations.md#track-the-outputs) describes.
- The [chalkos controller](https://controller.chalkos.dev/) runs an operation as an `Operation`
  object, records what its last run read, and runs it again when a rotation makes it stale.

Both run the operation again on its own, outside any run of the cluster, which is why an operation
with `derivesFrom` may only read.

## Check that it worked

`chalkctl secrets sync` lists each material it generated for the cluster. After `config apply`,
`chalkctl status` shows the node's `materials` line, with the cluster, the store version and any
granted unit that is still pending:

```console
$ chalkctl status db-1
...
materials: cluster db, store version 319
...
```

`chalkctl runs outputs` shows whether each tracked output is current, expired or stale.

## What next

- [Rotations in a flavor](flavor-rotations.md) declares a rotation's hooks and finish guards.
- [Pass secrets to a service](pass-secrets.md) hands a referenced `Secret` to a unit.
- [Keep the secrets file in step with the images](../operate/secrets.md#keep-the-secrets-file-in-step-with-the-images)
  generates the declared materials.

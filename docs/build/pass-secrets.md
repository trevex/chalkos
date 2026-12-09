---
title: "Pass secrets to a service"
description: "Reference a Secret from a field of your kind, or declare managed materials, so a granted unit gets the value as a systemd credential"
---

# Pass secrets to a service

This page is for an image author whose service needs a password, a token or a key that differs
between clusters. At the end a field of your kind references a `Secret`, a granted unit receives
the value as a systemd credential, and a rendered config file holds the credential's name alone.
The examples follow a web server, `myapp.service`, that sends a token to each of its backends.

A service's secret reaches the node in one of two ways:

- A referenced secret is a value the operator writes into a `Secret` document, such as a
  registry's token. The operator chooses it, and it travels with the node's config. Most of this
  page is about referenced secrets.
- A managed material is a CA, a key or a random value that chalkctl generates for each cluster and
  keeps in the cluster's secrets file, such as the CA a database's replicas authenticate each other
  with. A flavor declares it in `chalkos.secrets`, as
  [Declare managed materials](#declare-managed-materials) shows; the operator never writes its
  value. chalkctl delivers each node the materials its role receives, and a granted unit reads
  them as credentials, as
  [A granted unit reads its materials as credentials](#a-granted-unit-reads-its-materials-as-credentials)
  shows.

## Before you begin

You need a kind of your own, as [Declare a config kind](declare-a-kind.md) declares one, and a unit
that reads it, as [Read config in a service](read-config.md) grants one. The page renders the
service's config with an output from [Render config files](render-config.md) and restarts it with
an effect from [React to changes](react-to-changes.md).

## A Secret document holds the value

The operator writes the value into a `Secret` document:

```yaml title="myapp/secrets.yaml"
apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: myapp}
spec:
  data: {token: example-token}
```

`spec.data` maps keys to string values. A node's set may hold any number of `Secret` documents,
each with a name of its own. Keep the `Secret` in a file of its own, so that the file with the
documents that reference it can go into a public repository.

A `Secret` document is not the cluster's secrets file. The secrets file, such as `site.age`,
holds the cluster's CAs and keys. `chalkctl gen secrets` writes it once, and chalkctl decrypts it to
authenticate to nodes. `Secret` documents hold your services' values and sit in the node's
config files like any other document. chalkctl reads them as plain YAML, so keep the file out of
version control, or decrypt it into place with a tool such as sops before the command and remove
it after.

## A secretRef field names the value

A field of type `chalkosLib.types.secretRef` holds a reference to a key of a `Secret`, never the
value. The `Backend` kind declares `token` that way, with `nullOr` so a backend without a token
leaves it out:

```nix
{ chalkosLib, lib, ... }:
{
  chalkos.kinds.Backend = {
    group = "myapp.example.org";
    version = "v1alpha1";
    multiple = true;
    spec = {
      address = lib.mkOption {
        type = chalkosLib.types.address;
        description = "Address of the backend.";
      };
      token = lib.mkOption {
        type = lib.types.nullOr chalkosLib.types.secretRef;
        default = null;
        description = "Token myapp sends to the backend.";
      };
    };
  };
}
```

A `Backend` document references the key by the `Secret`'s name and the key. Its `spec` reads:

```yaml
spec:
  address: 192.0.2.20
  token: {secretRef: {name: myapp, key: token}}
```

chalkctl and chalkd refuse a set whose reference names a `Secret` or a key the set lacks. Without
the `Secret` document, `chalkctl validate` refuses each node with this message:

```text
Backend/app: spec.token: Secret "myapp" does not exist
```

A misspelled key gives `Backend/app: spec.token: Secret "myapp" has no key "tokn"`. The
`Secret`'s name and the key become a file name on the node. They hold printable ASCII without `/`
or `:`, and at most 247 bytes together, or chalkd refuses the set.

## The granted unit gets the value as a credential

A unit granted a kind receives the values that the kind's `secretRef` fields name.
`myapp.service` is granted `Backend`:

```nix
systemd.services.myapp.chalkos.kinds = [ "Backend" ];
```

For each granted unit, chalkd writes the values to
`/run/chalkos/credentials/<unit>/<secret>.<key>`, readable by root alone. The grant sets the
unit's `LoadCredential=secret:/run/chalkos/credentials/<unit>`. systemd then loads each file as
the credential `secret_<secret>.<key>`, here `secret_myapp.token`. The unit reads it at
`$CREDENTIALS_DIRECTORY/secret_myapp.token` in a script, or as `%d/secret_myapp.token` in a unit
setting. Every granted unit gets its directory, empty when its kinds reference no secret, once
chalkd loads the node's config. A node without config, as in maintenance mode, has no
directory, and neither has one whose `chalkos-config.service` failed. systemd refuses to start a
unit whose credential path is missing unless `SetCredential=` gives a credential of the same name,
so the grant sets `SetCredential=secret:none`, which stands in for the directory. A unit that
needs its credentials checks for the directory with `ConditionPathIsDirectory=`.

The image's build fails when a granted unit runs nothing: neither its unit file nor a drop-in has
`ExecStart=`, as for a typo in the unit's name.

A unit receives only the values that its own kinds' documents reference. A `Secret` that no
granted kind references reaches no unit. A grant of the `Secret` kind itself fails the image's
evaluation.

## The rendered config names the credential

The renderer of an output sees a `secretRef` field as the reference alone. Its sandbox hides
`/run/chalkos/credentials` and STATE, so it cannot read a value even by path. The rendered file
names the credential, and the service reads the value when it starts.

A service that reads a secret from a file needs nothing more. The template of `myapp-conf` writes
the credential's path into the config:

```text title="myapp.conf.tmpl"
{{- range .documents.Backend -}}
[backend.{{ .metadata.name }}]
address = {{ .spec.address }}
{{- with .spec.token }}
token_file = /run/credentials/myapp.service/secret_{{ .secretRef.name }}.{{ .secretRef.key }}
{{- end }}
{{ end -}}
```

```nix
chalkos.outputs.myapp-conf = {
  inputs = [ "Backend" ];
  render = chalkosLib.render.template ./myapp.conf.tmpl;
};
```

For the `Backend` above, named `app`, it renders:

```text title="myapp.conf"
[backend.app]
address = 192.0.2.20
token_file = /run/credentials/myapp.service/secret_myapp.token
```

`/run/credentials/<unit>` is the directory systemd passes as `$CREDENTIALS_DIRECTORY` to a system
service. The renderer knows no unit name, so the template spells it out. A service that expands
environment variables in its config, or a wrapper script, can use `$CREDENTIALS_DIRECTORY`
instead. chalkos's test image does that: its template writes the credential's name alone, and the
unit reads `$CREDENTIALS_DIRECTORY/<name>`.

A service that takes no secret from a file needs a program that turns the credentials into what
it reads, before it starts and on each reload, such as a program that writes them as password
constants of the service's config.

The whole path of the value, from the operator's file to the service:

```mermaid
flowchart LR
    yaml["Secret and Backend in YAML"] -->|chalkctl config apply| chalkd["chalkd"]
    chalkd -->|root only| state["STATE: config slot, secrets/"]
    chalkd -->|root only| creds["/run/chalkos/credentials/myapp"]
    creds -->|LoadCredential| cd["$CREDENTIALS_DIRECTORY/secret_myapp.token"]
    chalkd -->|Backend with secretRef alone| render["Renderer sandbox"]
    render --> conf["myapp.conf names the credential's path"]
    cd --> myapp["myapp"]
    conf --> myapp
```

The diagram shows the value moving from the YAML through chalkd into root-only files, and from
there through systemd's credential to the service. The renderer receives the `Backend` without
the value, so the rendered `myapp.conf` holds only the credential's path.

## Where the value lives and what shows it

chalkd keeps each `Secret` in the image's config slot on STATE, `/state/config/<root-hash>`, as
`secrets/<name>.json`, readable by root alone. It never writes a `Secret` below
`/run/chalkos/config`, so chalkcfg never prints one. Every other view shows a hash of the value:

- GetConfig, which chalkctl calls before it delivers, returns each value of a `Secret` as its
  SHA-256.
- `chalkctl config apply --diff` compares the cluster files' values by the same hashes and shows a
  changed value as `changed`.
- `chalkctl status` and `chalkctl validate` hash the config with each `Secret` value replaced by
  its own SHA-256.
- Change rules see a `Secret`'s values as hashes too.

## A rotated value fires the effects

A new value in a `Secret` reaches the services on the next `chalkctl config apply`. The rendered
`myapp.conf` does not change, because it names the credential. An effect whose `outputs` trigger
names `myapp-conf` fires all the same, because it counts a changed value of a `Secret` that the
output's input documents reference. A `kinds` trigger counts it the same way.

chalkd writes the new credential files before it takes the effects. A restart loads them again.
A reload does not, unless the unit sets `RefreshOnReload=credentials`. A unit that reloads on a
new value sets it.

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
[Deliver a node's materials](../operate/change-config.md#deliver-a-nodes-materials) describes. A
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

A material no flavor rotates itself, as a third party's, rotates in the same four phases. In each
phase chalkctl delivers every node that holds the material its materials, one node at a time, and
the rotation waits only at its finish, for outputs that `chalkctl run` issued from the old value.
Accept adds the new value to the `accepted` files, switch makes it
current with the old one accepted, refresh delivers again and finish drops the old value. A node
confirms a phase only once no unit granted its materials is pending, so a unit that still runs with
the old value holds the rotation back. Give materials that rotate together a `group`, and rotate
the group by its name.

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
runs but started before its files last changed, or while it failed; a stopped unit is never
pending. Each delivery of materials restarts the pending units again, also one that changes none
of their files. A pending unit that failed gets `systemctl restart`, as it ran before; the others
get `try-restart`. `chalkctl config apply` delivers materials to a node that reports pending
units, also when it holds them, so applying again repeats a restart that failed. A trial and
`--ignore-readiness` deliver config alone. `chalkctl status` shows the pending units on the
node's `materials` line.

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

## Check that it worked

`chalkctl validate` refuses a reference without its `Secret`, so run it before every delivery.
After `config apply`, the unit's journal shows its restart or reload, and any error it hit while
it read the credential:

```sh
chalkctl logs server1 --unit=myapp.service
```

## What next

- [Validate config with a program](validate-config.md) refuses a config with a program of
  the image.
- [Guard changes with rules and facts](guard-changes.md) refuses a change a node cannot make, and
  sees a `Secret`'s values as hashes.
- [Read config in a service](read-config.md) for the other documents a grant gives a unit.
- [Config and cluster files](../how-it-works/node/config.md) for where the operator keeps the
  files.

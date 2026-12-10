---
title: "Flavor operations"
description: "Run a flavor's operations with chalkctl run or the flavor's own command, write their outputs to files, and keep the outputs that derive from the cluster's materials fresh"
---

# Flavor operations

This page is for an operator who runs the operations a flavor adds to chalkctl, such as writing a
kubeconfig, issuing a client certificate or listing a database's members. A flavor's images
describe its operations, and chalkctl reads them from the images the cluster files name, so a
flavor adds commands without a chalkctl release. At the end you can list a flavor's operations,
run one, write its outputs to files, and refresh the outputs that a rotation makes stale.

In short:

```sh
chalkctl --help                       # lists the flavors of the cluster files' images
chalkctl run acmedb --help            # lists the operations of acmedb
chalkctl run acmedb client-cert --user backup --cert backup.pem --secrets=db.age
chalkctl runs outputs --secrets=db.age
```

The examples follow the cluster `db`, whose image carries the database flavor `acmedb` of
[Orchestrate a flavor](../build/orchestrate-a-flavor.md), and the test images' flavor `chalktest`.
The Kubernetes and router flavors list their own operations on
[k8s.chalkos.dev](https://k8s.chalkos.dev/reference/operations/) and
[router.chalkos.dev](https://router.chalkos.dev/reference/operations/).

## Before you begin

You need cluster files whose images carry the flavor, as [Cluster files](cluster-files.md)
describes, and the credential the operation needs: a client file of the highest role its hooks
need, or the secrets file for an operation that issues a certificate from the cluster's materials.
The operation's help names it.

## Run an operation

`chalkctl run <flavor> <operation>` runs an operation. The flavor's own command, such as
`chalkctl chalktest greet` or its alias `chalkctl ct greet`, runs the same one:

```console
$ chalkctl run chalktest greet --text hi
hook    echo on n1                                          OK
echoed "hi"
```

`chalkctl run` is the form for scripts, since a later chalkctl command of the flavor's name would
take the short form over. Each argument of the operation is a flag, such as `--text`, and every
operation also takes chalkctl's node flags, `--timeout` and `--overwrite`. `--timeout`, 10 minutes
by default, bounds the whole operation.

The trail lines go to standard error and the outputs to standard output. A trail line names a hook
step by `hook` and the node it ran on, and an engine step by `issue` or `render`. An operation that
calls a write hook takes the cluster's fence first, as an upgrade does.

## Write the outputs to files

An operation's steps give outputs of four types: `text`, `table`, `json` and `credential`. Each
output has a flag of its name that writes it to a file, `-` for standard output:

```console
$ chalkctl run acmedb kubeconfig --user alice --kubeconfig alice.kubeconfig --secrets=db.age
issue   credential from db/ca, CN=alice, 8h                 OK  sha256:0c4e5a71d2f3… (credential, redacted)
render  kubeconfig                                          OK
wrote alice.kubeconfig (mode 0600)
```

A credential goes to a file alone, unless you name `-`, and never reaches the trail: the trail
holds the SHA-256 of an issued certificate. chalkctl writes a credential with mode 0600 and other
outputs with 0644, unless the flavor gives another mode. Without `--overwrite`, chalkctl creates the
file anew and leaves an existing one as it is.

## How chalkctl finds a flavor's commands

chalkctl resolves `chalkctl <word> <operation>` in this order:

1. A chalkctl command of the name wins. A descriptor whose `commands.names` holds one of
   `apply`, `client`, `cluster`, `completion`, `config`, `disks`, `gen`, `help`, `image`, `install`,
   `logs`, `node`, `recovery-key`, `rotate`, `run`, `runs`, `secrets`, `secureboot`, `status`,
   `storage`, `upgrade`, `validate` or `version` fails the image's build.
2. A name of a flavor of the cluster files' images, of the cluster `-c` or the context in effect
   names when several clusters carry the flavor. A name two flavors claim is dropped for both,
   with a warning; their other names still work. `chalkctl run <flavor>` takes a flavor's name also when
   it is a chalkctl command's.
3. Without such a flavor, and with `--address NODE=ADDR`, the descriptor of the image that node
   runs. An operation of it that issues from the cluster's CA is refused: a node never decides
   what chalkctl issues.
4. Otherwise `unknown command`, which names the flavors chalkctl found, after a warning for each
   cluster file or image chalkctl could not read.

chalkctl keeps every descriptor it reads under `$XDG_CACHE_HOME/chalkos/descriptors`, by digest.
The help and completion list the flavors under "Flavors (from the cluster's images)" from an image
directory, or from the cache for an image in a registry or a directory that is gone, so they read
no registry and dial no node. A command line that names a flavor or `run` reads an image a tag
names from its registry first, since the tag may have moved, and falls back to the cache when the
registry fails. An image a digest pins is read once, also when it carries no descriptor. The root command takes no `--file`: its help finds the cluster files through
the [context](contexts.md) in effect or `chalkos.yaml` in the current directory.

The build checks an operation as it checks the rest of the descriptor: its hooks and their
arguments, that an `issue` step names an `x509-ca` material of the image's `secrets.json`, the
names of arguments and outputs, the output types, `derivesFrom`, and every expression's type,
including that `steps.<name>` names an earlier step.

## Track the outputs

chalkctl tracks the files that `chalkctl run` writes for a flavor operation whose outputs derive
from the cluster's materials, such as a client certificate or a kubeconfig issued from a CA. A
rotation of such a material makes the files stale, and `chalkctl rotate` waits at its finish until
they are refreshed, as [What does the finish wait for?](rotations.md#what-does-the-finish-wait-for)
shows. A flavor declares which materials an operation's outputs derive from with `derivesFrom`, as
[Materials and stale outputs](../build/materials.md#outputs-that-derive-from-materials)
describes.

Each run of such an operation that writes a file ends with the line that records it:

```text
$ chalkctl run acmedb client-cert --user backup --cert /home/op/db/backup.pem --secrets=db.age
issue   leaf from db/replicationCA, CN=backup, 720h          OK  sha256:860092c560b2… (credential, redacted)
wrote /home/op/db/backup.pem (mode 0600)
recorded in /home/op/db/runs/db.outputs.json: derives from replicationCA, issued by sha256:3e73a893b600
```

The record keeps one entry per operation and set of files: the operation, its arguments, the
files by absolute path, the versions of the materials it read, when it ran, and when the first
certificate it issued expires. A material version is the SHA-256 fingerprint of the value that
issues, as `sha256:` and 12 hex digits, and those of every value trusted for it. They are public
values alone. A new run that writes the same files replaces the entry:

```json
{
  "cluster": "db",
  "outputs": [
    {
      "operation": "acmedb/client-cert",
      "args": { "user": "backup" },
      "files": { "cert": "/home/op/db/backup.pem" },
      "materials": [
        { "name": "replicationCA", "issuer": "sha256:3e73a893b600", "trust": ["sha256:3e73a893b600"] }
      ],
      "ran": "2026-12-09T10:16:11Z",
      "expires": "2027-01-08T10:16:11Z"
    }
  ]
}
```

These runs are not recorded:

- a run that failed, so the entry of the last good run stays, and with it the versions that make
  the file stale;
- an output written to standard output with `-`, since no file is left to refresh, which chalkctl
  says: `the cert went to standard output; chalkctl tracks outputs written to files alone`;
- a run of an operation without `derivesFrom`.

`chalkctl runs outputs` lists the record. `STATE` compares each entry with the secrets file:
`current`, `expired`, or `stale` with the value each changed material issues from now. It needs the
secrets file, because the versions follow the rotation that file records:

```text
$ chalkctl runs outputs --cluster db --secrets=db.age
OUTPUT                  OPERATION           MATERIALS      RAN                   EXPIRES               STATE
/home/op/db/backup.pem  acmedb/client-cert  replicationCA  2026-12-09T10:16:11Z  2027-01-08T10:16:11Z  stale: replicationCA issues from sha256:bee4a1546767 now
```

An entry goes stale twice in a rotation: when every node accepts the new value, which then issues,
and at the finish, which drops the old value from what the entry trusts. Only the first holds the
finish. `-o json` prints the record as stored.

An entry whose files are all gone is dropped the next time chalkctl reads the record, with the line
`forgot acmedb/client-cert /home/op/db/old.pem: the file is gone`. `chalkctl runs forget` drops the
entries that wrote the files named, so no rotation waits for them:

```text
$ chalkctl runs forget --cluster db /home/op/db/backup.pem
forgot acmedb/client-cert /home/op/db/backup.pem
```

chalkctl writes the record under the cluster's run lock, which `chalkctl run` takes for the write
alone. The record is per run directory. With the run directory `runs/` beside a shared secrets
file, everyone who runs chalkctl against that file shares the record, and a rotation waits for
everyone's files. An operator with a run directory of their own tracks only their own files, and a
copy of a file moved away from its recorded path is not tracked.

## Refresh the outputs a rotation makes stale

A rotation of a material makes the files issued from its old value stale, and its finish waits
until they are refreshed. `chalkctl rotate` prints the command that refreshes each one, which is
the same `chalkctl run` with `--overwrite`:

```sh
chalkctl run acmedb client-cert --cluster db --user backup --cert /home/op/db/backup.pem --overwrite --secrets db.age
chalkctl rotate db/replication --resume --secrets=db.age
```

[Refresh the outputs a rotation makes stale](rotations.md#refresh-the-outputs-a-rotation-makes-stale)
walks through a rotation that waits for one. The [chalkos controller](https://controller.chalkos.dev/)
runs an operation as an `Operation` object and refreshes its outputs by itself.

## What next

- [Runs and the run lock](runs.md) describes the run lock that operations take for their writes.
- [Orchestrate a flavor](../build/orchestrate-a-flavor.md) declares a flavor's operations.
- [`chalkctl run`](../reference/cli/chalkctl_run.md) and
  [`chalkctl runs outputs`](../reference/cli/chalkctl_runs_outputs.md) list every flag.

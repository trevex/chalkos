---
title: "Manage secrets"
description: "Generate the fleet's secrets file, keep it in step with the images' declared materials, rotate it, and source service credentials from local files, age, or SOPS"
---

# Manage secrets

The secrets file holds the CAs, private keys, and recovery material that chalkctl uses to
administer the fleet. A `Secret` document supplies credentials to node services, such as a
registry's access token. Keep the secrets file in a dedicated file and use `Secret` documents for
service credentials.

## What the secrets file holds

The secrets file is a JSON document of version 4 with two levels. Core material sits at the top:
the OS CA, the secret every node's recovery key derives from, the age recipients the file is
encrypted to, the trust generation and the two revocation lists. Under `clusters`, each cluster of
the fleet documents has a part of its own: its flavor, its node CA, and the managed materials its
images declare, such as the replication CA and cluster token of a database flavor. The examples on
this page follow a fleet of two clusters: `db`, whose image carries the database flavor `acmedb` of
[Declare managed materials](../build/pass-secrets.md#declare-managed-materials), and `site`, whose
image carries no flavor.

```json
{
  "version": 4,
  "storeVersion": 7,
  "osCA": {"certificate": "-----BEGIN CERTIFICATE-----…", "key": "…"},
  "recoverySecret": "…",
  "recipients": ["age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux"],
  "trustGeneration": 8,
  "revocations": {"version": 2, "list": "eyJ2ZXJzaW9uIjoyLC…", "signature": "MEUCIQ…"},
  "retired": {"version": 1, "list": "eyJ2ZXJzaW9uIjoxLC…", "signature": "MEQCIF…"},
  "longestClientLifetime": "17520h0m0s",
  "clusters": {
    "db": {
      "flavor": "acmedb",
      "nodeCA": {"type": "x509-ca", "current": {"certificate": "…", "key": "…"}},
      "materials": {
        "replicationCA": {"type": "x509-ca", "current": {"certificate": "…", "key": "…"}, "declaration": "sha256:…"},
        "clusterToken": {"type": "random", "current": {"value": "…"}, "declaration": "sha256:…"}
      }
    },
    "site": {
      "nodeCA": {"type": "x509-ca", "current": {"certificate": "…", "key": "…"}}
    }
  }
}
```

- `storeVersion` moves on with every write of the file, so the materials a node receives can say
  which version of the file they were cut from.
- A material has a `type` of `x509-ca`, `signing-key`, `named-symmetric-key` or `random`, its
  `current` value, the old values still `accepted` during a rotation, and the digest of the
  `declaration` it was generated from. `orphaned` marks a material no image of its cluster
  declares any more.
- Every cluster holds a node CA of its own, signed by the OS CA, whose subject names the cluster,
  such as `chalkos node CA site 2026-12`. It issues the certificates of that cluster's nodes alone.
- `trustGeneration` moves on with every change of what nodes trust or refuse: each phase of an OS
  CA or node CA rotation, a new cluster's node CA, and every change of the lists. Nodes keep the
  highest generation they were given, and chalkctl refuses a file whose generation is lower than
  theirs, as a stale copy:

    ```console
    $ chalkctl config apply --cluster site --secrets old-secrets.age
    chalkctl: the secrets file is stale: trust generation 6 is older than 8, which node1 and node2 hold. A rotation or revocation finished with a newer copy of old-secrets.age; use that copy. Nothing was delivered
    ```

- `revocations` and `retired` are the revocation list, a cutoff per name, and the retired names.
  Each holds its JSON as `list`, in base64, with its `version` and the OS CA's `signature` over
  those bytes, which every node checks.
  [Revocation lists refuse certificates by name](../how-it-works/node/trust.md#revocation-lists-refuse-certificates-by-name)
  shows what the lists hold. `chalkctl node revoke`, `unrevoke` and `prune-revoked` change them;
  an edit by hand breaks the signature, and chalkctl refuses the file.
- `longestClientLifetime` is the longest `--ttl` that `chalkctl client new` issued a client
  certificate for. `chalkctl node prune-revoked` keeps a cutoff until that long, or a node
  certificate's year when that is longer, has passed since it, so a cutoff stays while a
  certificate it refuses is still valid. `chalkctl client new` raises it and never lowers it.
- `pendingRevocations` lists, per cluster, the retired names whose flavor part failed, as when no
  node of the cluster answered. The cluster's next command runs them again first.

Whoever holds the file can install a node into any cluster of the fleet, issue themselves any
client certificate and decrypt every node's disks with physical access to them.

chalkctl reads version 4 alone. A file of an earlier version is refused, and nothing converts
it; set the fleet up again with `chalkctl gen secrets`:

```console
$ chalkctl config apply --secrets secrets.age
chalkctl: secrets.age is version 3; this chalkctl reads version 4
```

## Generate the fleet's secrets with age

Generate the secrets file once, in the repository's root, next to the fleet documents in
`chalkos.yaml`, encrypted to each administrator's key and to a backup key that you keep offline.
With fleet documents, `gen secrets` gives the cluster `--cluster` names, or the documents' only
cluster, its node CA and generates the materials the images of the cluster's pools declare, for
each image already built:

```console
$ chalkctl gen secrets --cluster db --recipient "$(cat ~/.ssh/id_ed25519.pub)" \
    --recipient age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux
db  nodeCA  x509-ca  generated
db: the image acmedb-metal is not built yet; run chalkctl secrets sync --cluster db once it is
encrypted secrets.age to ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKMcR1DCFPGSdWXphQ3We8UmkMp2KdufUzVxxC6Hvo9k alice@workstation, age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux
wrote secrets.age and secrets.pub.json
```

Without fleet documents, the file holds the core material alone, and `chalkctl secrets sync` adds
the cluster later:

```console
$ chalkctl gen secrets --plaintext
the secrets file holds no cluster yet; chalkctl secrets sync adds the cluster of your fleet documents
wrote secrets.json and secrets.pub.json
```

The images take their Bootstrap CA, the OS CA, from `secrets.pub.json` when they are built: the
image author sets `bootstrapCA = chalkos.lib.osCAOf ./secrets.pub.json;` in `mkImages`, as
[Build the images with the cluster's OS CA as their Bootstrap CA](workstation.md#build-the-images-with-the-clusters-os-ca-as-their-bootstrap-ca)
describes. Without it, the images accept any client in maintenance mode. `chalkctl` reads an
image's declarations from its build. So a new fleet starts in three steps: `chalkctl gen secrets`, build
the images, then `chalkctl secrets sync`.

A recipient is an age public key, an SSH public key or an age plugin recipient. A hardware key
works through a plugin such as age-plugin-yubikey, whose binary must be on the `PATH` of whoever
runs chalkctl.

The command writes two files:

- `secrets.age` is the secrets file, encrypted to the recipients.
- `secrets.pub.json` is its public half, with certificates and no keys: the OS CA, each
  cluster's node CA and the certificates of its `x509-ca` materials.

`gen secrets` refuses to overwrite either file, because new secrets would lock you out of every
installed node:

```console
$ chalkctl gen secrets --recipient age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux
chalkctl: secrets.age exists; the secrets are generated once per cluster
```

To decrypt the file, chalkctl tries the identities `--identity` names. Without `--identity`, it
tries `~/.config/chalkos/age.key`, `~/.ssh/id_ed25519` and `~/.ssh/id_rsa`, skipping those that
do not exist or that age cannot use. It asks on the terminal for an SSH key's passphrase.

Use `--plaintext` in place of `--recipient` to generate `secrets.json` for a location protected
by other means. Keep it out of version control. Committing `secrets.age` puts its encrypted
contents under the same history as the cluster. Protect the recipients' keys and keep an
offline backup.

!!! danger "A lost secrets file cannot be generated again"

    New secrets do not match the installed nodes. Without the file you cannot install or
    reinstall a node, deliver config, issue client files or derive a recovery key. Back it up to
    a second place, as
    [Back up what you cannot rebuild](recurring-tasks.md#back-up-what-you-cannot-rebuild) lists.
    [Recover a node](recover-node.md#the-secrets-file-is-lost) lists what still works without it.

## Keep the secrets file in step with the images

An image declares the managed materials of its flavor in `/etc/chalkos/secrets.json`, which its
image directory and the contract of its OCI artifact carry too. [Pass secrets to a
service](../build/pass-secrets.md#declare-managed-materials) shows how a flavor declares them.
`chalkctl secrets sync` reads the declarations of the cluster's images and brings the secrets
file in step: it adds the cluster when the file lacks it, with its node CA, and generates every
declared material the file lacks.

```console
$ chalkctl secrets sync --cluster db
db  clusterToken   random, 32 bytes                generated
db  replicationCA  x509-ca, CN acmedb replication  generated
secrets.age: store version 318 → 319
```

A sync that finds nothing to do leaves the file alone and says `secrets.age: nothing to change`.
Every image of a cluster carries the cluster's flavor and declares the same materials; a sync
refuses an image of another flavor, a flavored image without `secrets.json`, and a cluster whose
pools' images declare different materials, naming each image's digest.

An image never replaces a value. The table shows what a sync does when the declarations change:

| The images' declarations | What `secrets sync` does |
| --- | --- |
| declare a material the file lacks | generates it |
| no longer declare a material | keeps it and marks it `orphaned` |
| declare an orphaned material again | clears the mark and keeps the value |
| change a material's generation parameters, such as a CA's subject | keeps the value and reports `rotate to adopt` |
| change a material's type | refuses; declare the material under a new name |

`chalkctl secrets prune` removes the orphaned materials. It reads only the images the fleet
documents name, not the images the nodes run. Before you prune, make sure that no node still
runs an image that declares the material: a pruned value is gone, and a later sync generates a
new one. Prune keeps a material the fleet's images declare again, and it refuses a cluster whose
image is not built or that has no MachinePool:

```console
$ chalkctl secrets prune --cluster db
db  oldToken  random  removed
secrets.age: store version 319 → 320
```

`config apply`, `upgrade` and `install` check the declarations of the images they deliver before
they change any node. An image that declares a material the file lacks stops the command:

```console
$ chalkctl config apply --cluster db
chalkctl: cluster db: the image acmedb-metal@9f86d081884c declares materials the secrets file lacks:
  clusterToken (random). Generate them with chalkctl secrets sync --cluster db; nothing was delivered
```

An image that declares a material the file holds as another type stops the command too. A sync
cannot fix it: declare the material under a new name.

A material whose declared generation parameters changed since it was generated gets a warning,
and the command goes on with the value the file holds:

```console
$ chalkctl config apply --cluster db
chalkctl: warning: cluster db: material replicationCA: generation parameters changed; rotate to adopt them
```

## Generate the fleet's secrets with SOPS

Configure a SOPS creation rule that encrypts every value in `secrets.enc.json` and make
SOPS and its key provider available on the workstation. For a new cluster, stream the
generated JSON bundle directly to SOPS. Run this from the cluster repository with Bash.

```sh
(
  set -o pipefail -o noclobber
  chalkctl gen secrets --plaintext --out - --public-out secrets.pub.json |
    sops encrypt --filename-override secrets.enc.json --input-type json \
      --output-type json /dev/stdin > secrets.enc.json
)
```

Keep `secrets.pub.json` alongside the cluster configuration for the image build. The private
bundle goes into `secrets.enc.json`, and the plaintext travels through the pipe.
See the [SOPS documentation](https://github.com/getsops/sops).

## Read the secrets file

Pass `--secrets` the whole secrets file. Without `--secrets`, chalkctl reads the file the
`spec.secrets.file.path` of the command's Cluster names. The decrypted file has the generated bundle's
fields at the top level. Keep service secrets in their own files.

| `--secrets` argument | How chalkctl reads it |
| --- | --- |
| `secrets.age` | Decrypts the local file with age. |
| `secrets.enc.json` or `secrets.enc.yaml` | Decrypts the local file with SOPS. The filename contains `.enc.` followed by an extension. |
| `secrets.json` | Reads the local file as plaintext, or decrypts it with age when it holds an age file. |
| `-` | Reads a native JSON or age bundle from standard input. |
| `sops://./cluster.enc.yaml` | Uses the named provider and reads the full file. |

An explicit provider takes precedence over the filename. For a bare path matching both
encrypted filename patterns, `.age` takes precedence. URI fragments are for service values in
`Secret` documents. In a bare path, `#` is a literal filename character.

## Rotate the cluster secrets file in place

`chalkctl rotate` takes a target and saves the new values and the phase reached in the secrets
file. When a rotation pauses or is interrupted, `--resume` and `--finish` read that state from the
same file. A dedicated file keeps service credentials outside these writes. The `.prev` file holds
the bundle from before the rotation. It is one backup for the whole file: while rotations of
several clusters overlap, it stays the bundle from before the first of them began, and restoring it
undoes all of them and every other change since. Keep `.prev` and `.lock` out of version control.

A target is one of these:

| Target | What it rotates |
|---|---|
| `os-ca` | the OS CA, on the nodes of the cluster `--cluster` names; it signs the cluster's node CA anew with its key |
| `<cluster>/node-ca` | the node CA of one cluster |
| `<cluster>/<material>` | a material the cluster's images declare, such as `db/clusterToken` |
| `<cluster>/<group>` | the materials of a group together, such as `db/replication` when the flavor gives its materials the `group` `replication` |

On a fleet of one cluster, or with `--cluster`, the name alone names the target, as in
`chalkctl rotate replicationCA`. A material that belongs to a group rotates with its group. A leaf is issued
per node and never rotated by name: rotate the material that issues it.

```sh
chalkctl rotate db/replicationCA --secrets=secrets.enc.json
chalkctl rotate site/node-ca --secrets=secrets.enc.json
```

Follow the command's instructions at each pause. For SOPS, use version 3.11 or newer: chalkctl
updates the file in place, using its existing SOPS keys and encryption settings. Native JSON and
age bundles also support `--out`, which a rotation from standard input needs.
[Rotate the OS CA](access.md#rotate-the-os-ca) walks through the OS CA's rotation.

### What the file records

A rotation of a cluster's target is recorded under the cluster, as `clusters.<cluster>.rotation`,
with the materials it changes. The OS CA's rotation is the file's top-level `rotation`. Until the
switch, each material that rotates holds its new value in `next`; nodes accept the new value besides
the current one. The switch makes it current and keeps the old value in `accepted`, and the finish
drops it. The node CA keeps its old certificate in `accepted` until the rotation ends.

The new value is generated from the material's declaration as the cluster's images declare it now.
A rotation therefore adopts a changed subject, lifetime or algorithm, which `chalkctl secrets sync`
reports as `rotate to adopt`, and the material takes the new declaration's digest.

### Rotations a flavor declares

A flavor's descriptor may say what a rotation of one of its materials or groups does besides
delivering the new values: which nodes take each phase one at a time, which hooks run on them,
where the rotation pauses and what the finish waits for.
[Orchestrate a flavor](../build/orchestrate-a-flavor.md#rotations) describes the entry. A target
without one rotates generically, as above, without a pause.

A pause prints what the flavor's `notes` hook found, then the command that continues:

```text
$ chalkctl rotate db/replication
…
db/replication: every node applied the refresh phase
recreate the Secret s1, which holds a token of the old key
Remove the old value with chalkctl rotate db/replication --finish.
```

A finish that the flavor holds back says why and when it may run. `--finish --now` goes past a
wait of `finishAfter`, such as the lifetime of tokens signed with the old key; a wait of the
flavor's `finishGate` passes only once its hook answers `OK`:

```text
$ chalkctl rotate db/replication --finish
chalkctl: the old value is in use until 2026-12-06T10:42:00Z, 1h1m0s after the switch; finish then, or pass --now to finish now
```

chalkctl reads the descriptor from the images of the cluster's nodes, so rotate a declared target
once every node runs one image.

### Rotations of several clusters

Each cluster runs one rotation at a time, and rotations of different clusters run at once. A
rotation holds its cluster's run lock, `runs/<cluster>.lock`, for its whole run, and locks the
secrets file only for each write. Each write puts the rotation's part of the file, its cluster's
entry, into the file as it is at that moment, so another cluster's rotation, or
`chalkctl secrets sync --cluster` of another cluster, writes between its saves. If the cluster's
part changed since the rotation read it, the save is refused, and `--resume` continues from the
file as it is.

`chalkctl rotate os-ca` runs on one cluster, as every command does, and refuses a secrets file
that holds other clusters too: their nodes would keep trusting the old OS CA alone. It takes the
cluster's run lock, and waits for it while another command holds it, saying so:

```text
waiting for the run of db (chalkctl rotate db/clusterToken (pid 41377))
```

With `--out`, or with the secrets from standard input, it holds the secrets file's lock for the
whole command, so it does not wait: it fails naming the holder, and you run it again once that
command ended.

`chalkctl node revoke`, `node unrevoke`, `node remove` and `node prune-revoked` change the trust
generation and the revocation lists, which belong to the core part of the file. They too run on
one cluster and refuse a secrets file that holds other clusters. They take the cluster's run lock
the same way and wait for it while another command holds it, so no rotation runs while they change
the lists. They then lock the secrets file for each write alone. A secrets file from standard input
can't be written back, so they refuse it. A node CA rotation moves the trust generation as well:
its save raises the file's generation to its own when the file's is lower.

An OS CA rotation does not begin while a cluster's node CA rotates, nor the converse, since both
change node CAs. While a `chalkctl rotate os-ca` command runs it holds the cluster's run lock, so
no other rotation command runs beside it. Between its commands, while its rotation pauses, the
rotations of other targets run as usual.

### Rotations due

With the secrets file, `chalkctl status` lists the rotations that run and those due. A rotation is
due from the renewal window of the CA it replaces, two thirds into its lifetime:

```text
rotation running: db/clusterToken, phase refresh (applied)
rotation due: db/replicationCA expires 2027-03-01 (renewal window since 2026-12-01); run chalkctl rotate db/replicationCA
```

A Cluster's `rotationPolicy` says whether a fleet controller is to rotate its targets by itself.
Without one it does, as with `{auto: true}`; `{auto: false}` leaves the rotations to an operator.
`status` says which applies. chalkos does
not ship that controller yet, and chalkctl never rotates by itself, so run the rotations `status`
names until it does.

## Keep the services' secrets in Secret documents

A `Secret` document is a config document, unrelated to the secrets file. It holds values that
the node's services read, such as the access token of a private registry, and it reaches the node
with the rest of the node's config. A file such as `cluster/registry.yaml` gives every node of the
cluster `site` one, which a `Registry` names in a `secretRef`, as
[Registries and mirrors](registries.md#give-the-nodes-the-registrys-credentials) shows:

```yaml title="cluster/registry.yaml"
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: ghcr}
spec:
  host: ghcr.io
  username: example-bot
  password: {secretRef: {name: registry, key: token}}
---
apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: registry}
spec:
  data: {token: example-token}
```

Use `spec.data` for literal values or `spec.sources` to read values from other files.
Each key in `spec.sources` requires a [provider URI](#secret-source-uris). For example,
this `Secret` takes its token from the `registry.token` field of a SOPS file.

```text title="cluster/registry.yaml"
apiVersion: chalkos.dev/v1alpha1
kind: Secret
metadata: {name: registry}
spec:
  sources:
    token: "sops://../registry.enc.yaml#/registry/token"
```

The path is relative to `cluster/registry.yaml`, so this reads `registry.enc.yaml` in the
repository's root. Name the `Secret` document in the fleet documents and keep the provider file
outside its config file globs, which `cluster/*.yaml` would match. Other documents still use
`secretRef: {name: registry, key: token}`. A document can mix literal and sourced keys. Defining the
same key in both maps is an error.

The commands that deliver or compare the config, such as `config apply` with or without `--diff`
and `--dry-run`, `upgrade` and `install`, resolve the sources. They read and decrypt each source
file once per command and put the values in `spec.data` before checking and delivering the
config. `chalkctl validate` and `chalkctl status` decrypt no `sops://` or `age://` source, so they
ask for no key: `validate` checks a placeholder in place of each such value and prints no config
version, and `status` does not compare the node's config with the fleet documents'.
[Change a node's config](change-config.md#change-the-files-and-validate-them) and
[Read the config line](status-and-logs.md#read-the-config-line) show their output. Run
`chalkctl config apply` after changing a provider value.
Use fleet documents you trust, since their sources can read files available to the user running
chalkctl. On the node, chalkd keeps the delivered `Secret` documents readable by root alone and
hands each value to units granted the kind that references it.

## Secret source URIs

Both `Secret.spec.sources` and `--secrets` use explicit provider URIs. A URI fragment selects a service value in `Secret.spec.sources`.

| Provider | Example | Reads |
| --- | --- | --- |
| `file://` | `file://./password.txt` | A plaintext local file. |
| `sops://` | `sops://./registry.enc.yaml#/registry/token` | A local file decrypted by the `sops` executable on `PATH`, using its configured keys. |
| `age://` | `age://./vault.yaml.age#/registry/token` | A local file decrypted by chalkctl using `--identity` or the default age and SSH identities. |

The part after `://` is a local path. Use `file:///etc/chalkos/password.txt` for an absolute
path. Relative paths start at the declaring YAML file for `spec.sources` and in the working
directory for `--secrets`. Escape a literal `#` in a URI path as `%23`. Quote URIs in shell
commands.

The optional fragment is a JSON Pointer into a single YAML or JSON document. For example,
`#/registry/token` selects the token field under `registry`, `#/peers/0` selects the first item
in `peers`, and `~1` and `~0` escape a slash and a tilde in a key. A source without a
fragment returns the whole file after decryption. A service key selects a string or reads
the full UTF-8 text, including any trailing newline.

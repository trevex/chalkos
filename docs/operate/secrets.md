---
title: "Manage secrets"
description: "Generate a cluster's secrets file, keep it in step with the images' declared materials, and source service credentials from local files, age, or SOPS"
---

# Manage secrets

The secrets file holds the CAs, private keys, and recovery material that chalkctl uses to
administer one cluster. Each cluster has its own. A `Secret` document supplies credentials to node services, such as a
registry's access token. Keep the secrets file in a dedicated file and use `Secret` documents for
service credentials.

## What the secrets file holds

The secrets file is a JSON document of version 5 that belongs to one cluster, which `cluster`
names. It holds the cluster CA, the node issuer under it (`nodeIssuer`), the secret every node's
recovery key derives from, the age recipients the file is encrypted to, the trust generation, the
two revocation lists, the cluster's flavor and the managed materials its images declare, such as
the replication CA and cluster token of a database flavor. The examples on this page follow two
clusters with a secrets file each: `db`, whose image carries the database flavor `acmedb` of
[Declare managed materials](../build/materials.md#declare-managed-materials), and `site`, whose
image carries no flavor. This is `db.age`, decrypted:

```json
{
  "version": 5,
  "cluster": "db",
  "flavor": "acmedb",
  "storeVersion": 7,
  "recipients": ["age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux"],
  "ca": {"type": "x509-ca", "current": {"certificate": "-----BEGIN CERTIFICATE-----…", "key": "…"}},
  "nodeIssuer": {"type": "x509-ca", "current": {"certificate": "…", "key": "…"}},
  "recoverySecret": "…",
  "trustGeneration": 8,
  "revocations": {"version": 2, "list": "eyJ2ZXJzaW9uIjoyLC…", "signature": "MEUCIQ…"},
  "retired": {"version": 1, "list": "eyJ2ZXJzaW9uIjoxLC…", "signature": "MEQCIF…"},
  "longestClientLifetime": "17520h0m0s",
  "materials": {
    "replicationCA": {"type": "x509-ca", "current": {"certificate": "…", "key": "…"}, "declaration": "sha256:…"},
    "clusterToken": {"type": "random", "current": {"value": "…"}, "declaration": "sha256:…"}
  }
}
```

- `storeVersion` moves on with every write of the file, so the materials a node receives can say
  which version of the file they were cut from.
- A material has a `type` of `x509-ca`, `signing-key`, `named-symmetric-key` or `random`, its
  `current` value, the old values still `accepted` during a rotation, and the digest of the
  `declaration` it was generated from. `orphaned` marks a material no image of its cluster
  declares any more.
- The cluster CA's subject names the cluster, such as `chalkos cluster CA site 2026-12`. It issues
  the client certificates and the node issuer, and signs the lists.
- The node issuer, signed by the cluster CA, has a subject such as `chalkos node issuer site 2026-12`. It
  issues the certificates of the cluster's nodes.
- `trustGeneration` moves on with every change of what nodes trust or refuse: each phase of a
  cluster CA or node issuer rotation and every change of the lists. Nodes keep the
  highest generation they were given, and chalkctl refuses a file whose generation is lower than
  theirs, as a stale copy:

    ```console
    $ chalkctl config apply --cluster site --secrets old-site.age
    chalkctl: the secrets file is stale: trust generation 6 is older than 8, which node1 and node2 hold. A rotation or revocation finished with a newer copy of old-site.age; use that copy. Nothing was delivered
    ```

- `revocations` and `retired` are the revocation list, a cutoff per name, and the retired names.
  Each holds its JSON as `list`, in base64, with its `version` and the cluster CA's `signature` over
  those bytes, which every node checks.
  [Revocation lists refuse certificates by name](../how-it-works/node/trust.md#revocation-lists-refuse-certificates-by-name)
  shows what the lists hold. `chalkctl node revoke`, `unrevoke` and `prune-revoked` change them;
  an edit by hand breaks the signature, and chalkctl refuses the file.
- `longestClientLifetime` is the longest `--ttl` that `chalkctl client new` issued a client
  certificate for. `chalkctl node prune-revoked` keeps a cutoff until that long, or a node
  certificate's year when that is longer, has passed since it, so a cutoff stays while a
  certificate it refuses is still valid. `chalkctl client new` raises it and never lowers it.
- `pendingRevocations` lists the retired names whose flavor part failed, as when no node of the
  cluster answered. The cluster's next command runs them again first.

Whoever holds the file can install a node into the cluster, issue themselves any client
certificate and decrypt every node's disks of the cluster with physical access to them.

A command refuses the secrets file of another cluster than the one it runs on:

```console
$ chalkctl config apply --cluster lab --secrets other.age
chalkctl: the secrets file is cluster other's, not lab's
```

chalkctl reads version 5 alone. A file of an earlier version is refused, and nothing converts
it; set the cluster up again with `chalkctl gen secrets`:

```console
$ chalkctl config apply --secrets site.age
chalkctl: site.age is version 4; chalkos reads version 5 only, so generate new secrets with chalkctl gen secrets --cluster <name>
```

## Generate a cluster's secrets with age

Generate the secrets file once per cluster, in the repository's root, next to the cluster files
in `chalkos.yaml`, encrypted to each administrator's key and to a backup key that you keep
offline. `-c` or `--cluster` names the cluster, else the [context](contexts.md) in effect does, and the files
`<cluster>.age` and `<cluster>.pub.json` after it. When the cluster files hold the Cluster, `gen secrets` takes the flavor from it and
generates the materials the images of the cluster's pools declare, for each image already built:

```console
$ chalkctl gen secrets --cluster db --recipient "$(cat ~/.ssh/id_ed25519.pub)" \
    --recipient age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux
db: the image acmedb-metal is not built yet; run chalkctl secrets sync --cluster db once it is
encrypted db.age to ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKMcR1DCFPGSdWXphQ3We8UmkMp2KdufUzVxxC6Hvo9k alice@workstation, age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux
wrote db.age: cluster db, cluster CA chalkos cluster CA db 2026-12 (sha256:77ef09a1…)
wrote db.pub.json
```

When the cluster files do not hold the Cluster, the file holds the cluster's CAs and recovery
secret alone, and `chalkctl secrets sync` adds the materials later. `--flavor` gives the flavor
then:

```console
$ chalkctl gen secrets --cluster site --plaintext
the cluster files hold no Cluster site; chalkctl secrets sync adds the materials its images declare
wrote site.json: cluster site, cluster CA chalkos cluster CA site 2026-12 (sha256:3b0c55e2…)
wrote site.pub.json
```

The images limit who installs them with a Bootstrap CA, as [Bootstrap CA](bootstrap-ca.md)
describes. `chalkctl` reads an
image's declarations from its build. So a new cluster starts in three steps:
`chalkctl gen secrets`, build the images, then `chalkctl secrets sync`.

A recipient is an age public key, an SSH public key or an age plugin recipient. A hardware key
works through a plugin such as age-plugin-yubikey, whose binary must be on the `PATH` of whoever
runs chalkctl.

The command writes two files:

- `db.age` is the secrets file, encrypted to the recipients.
- `db.pub.json` is its public half, with certificates and no keys: the cluster CA under `ca` and
  the node issuer under `nodeIssuer`, current first.

```json
{"version": 5, "cluster": "db", "ca": ["-----BEGIN CERTIFICATE-----…"], "nodeIssuer": ["-----BEGIN CERTIFICATE-----…"]}
```

`gen secrets` refuses to overwrite either file, because new secrets would lock you out of every
installed node:

```console
$ chalkctl gen secrets --cluster db --recipient age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux
chalkctl: db.age exists; the secrets are generated once per cluster
```

To decrypt the file, chalkctl tries the identities `--identity` names. Without `--identity`, it
finds age identities the same way as
[SOPS](https://getsops.io/docs/usage/identities/age/), and uses every one it finds:

- the identities in `SOPS_AGE_KEY`, and those that the command in `SOPS_AGE_KEY_CMD` prints;
- the file `SOPS_AGE_KEY_FILE` names, and `sops/age/keys.txt` in the user config directory:
  `$XDG_CONFIG_HOME/sops/age/keys.txt` when `XDG_CONFIG_HOME` is set, else
  `~/.config/sops/age/keys.txt` on Linux and `~/Library/Application Support/sops/age/keys.txt`
  on macOS;
- the SSH key `SOPS_AGE_SSH_PRIVATE_KEY_FILE` names, the one that the command in
  `SOPS_AGE_SSH_PRIVATE_KEY_CMD` prints, and `~/.ssh/id_ed25519` and `~/.ssh/id_rsa`.

As SOPS does, chalkctl warns about each source that fails or holds no identity and goes on
without it: a missing file, a command that fails, a file age cannot use, or an empty one. It
fails only when no identity remains, and then lists the errors of every source. It skips a
default file that does not exist without a warning.

For an encrypted SSH key in `SOPS_AGE_SSH_PRIVATE_KEY_FILE`, `~/.ssh/id_ed25519` or
`~/.ssh/id_rsa`, chalkctl asks on the terminal for the passphrase. The command in
`SOPS_AGE_SSH_PRIVATE_KEY_CMD` must print an unencrypted key, because chalkctl cannot ask for a
passphrase there. Unlike SOPS, chalkctl does not set `SOPS_AGE_RECIPIENT` for the commands.

chalkctl no longer reads `~/.config/chalkos/age.key`. Move that key to the `keys.txt` path above,
or point `SOPS_AGE_KEY_FILE` at it.

```console
$ mkdir -p ~/.config/sops/age
$ age-keygen -o ~/.config/sops/age/keys.txt
Public key: age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux
```

Use `--plaintext` in place of `--recipient` to generate `<cluster>.json` for a location protected
by other means. Keep it out of version control. Committing `<cluster>.age` puts its encrypted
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
service](../build/materials.md#declare-managed-materials) shows how a flavor declares them.
`chalkctl secrets sync` reads the declarations of the cluster's images and brings the secrets
file in step: it generates every declared material the file lacks.

```console
$ chalkctl secrets sync -c db
db  clusterToken   random, 32 bytes                generated
db  replicationCA  x509-ca, CN acmedb replication  generated
db.age: store version 318 → 319
```

A sync that finds nothing to do leaves the file alone and says `db.age: nothing to change`.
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

`chalkctl secrets prune` removes the orphaned materials. It reads only the images the cluster
files name, not the images the nodes run. Before you prune, make sure that no node still
runs an image that declares the material: a pruned value is gone, and a later sync generates a
new one. Prune keeps a material the cluster's images declare again, and it refuses a cluster whose
image is not built or that has no MachinePool:

```console
$ chalkctl secrets prune -c db
db  oldToken  random  removed
db.age: store version 319 → 320
```

`config apply`, `upgrade` and `install` check the declarations of the images they deliver before
they change any node. An `upgrade` with a client file reads the secrets file of its context or of
the Cluster for this check, and warns that it skipped the check when it knows none. An image that
declares a material the file lacks stops the command:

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

## Generate a cluster's secrets with SOPS

Configure a SOPS creation rule that encrypts every value in `db.enc.json` and make
SOPS and its key provider available on the workstation. For a new cluster, stream the
generated JSON bundle directly to SOPS. Run this from the cluster repository with Bash.

```sh
(
  set -o pipefail -o noclobber
  chalkctl gen secrets --cluster db --plaintext --out - --public-out db.pub.json |
    sops encrypt --filename-override db.enc.json --input-type json \
      --output-type json /dev/stdin > db.enc.json
)
```

Keep `db.pub.json` alongside the cluster configuration for the image build. The private
bundle goes into `db.enc.json`, and the plaintext travels through the pipe.
See the [SOPS documentation](https://github.com/getsops/sops).

## Read the secrets file

Pass `--secrets` the whole secrets file. Without `--secrets`, chalkctl reads the file the
`spec.secrets.file.path` of the command's Cluster names. The decrypted file has the generated bundle's
fields at the top level. Keep service secrets in their own files.

| `--secrets` argument | How chalkctl reads it |
| --- | --- |
| `db.age` | Decrypts the local file with age. |
| `db.enc.json` or `db.enc.yaml` | Decrypts the local file with SOPS. The filename contains `.enc.` followed by an extension. |
| `db.json` | Reads the local file as plaintext, or decrypts it with age when it holds an age file. |
| `-` | Reads a native JSON or age bundle from standard input. |
| `sops://./cluster.enc.yaml` | Uses the named provider and reads the full file. |

An explicit provider takes precedence over the filename. For a bare path matching both
encrypted filename patterns, `.age` takes precedence. URI fragments are for service values in
`Secret` documents. In a bare path, `#` is a literal filename character.

## Rotate what the secrets file holds

`chalkctl rotate` replaces the cluster CA, the node issuer or a material across the running nodes,
and writes the new values and the phase it reached into the secrets file. A dedicated secrets file
keeps service credentials outside these writes. [Rotations](rotations.md) walks through each
target, the finish guards and the stale outputs a rotation refreshes.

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
repository's root. Name the `Secret` document in the cluster files and keep the provider file
outside its config file globs, which `cluster/*.yaml` would match. Other documents still use
`secretRef: {name: registry, key: token}`. A document can mix literal and sourced keys. Defining the
same key in both maps is an error.

A `Secret` document can also sit in a MachineConfig of the cluster files. Its relative sources then
start at the cluster file that declares the MachineConfig, so `age://values.age#/registry/token` in
`chalkos.yaml` reads `values.age` beside it. [MachineConfigs](../reference/cluster-files.md#machineconfigs)
shows one.

The commands that deliver or compare the config, such as `config apply` with or without `--diff`
and `--dry-run`, `upgrade` and `install`, resolve the sources. They read and decrypt each source
file once per command and put the values in `spec.data` before checking and delivering the
config. `chalkctl validate` and `chalkctl status` decrypt no `sops://` or `age://` source, so they
ask for no key: `validate` checks a placeholder in place of each such value and prints no config
version, and `status` does not compare the node's config with the cluster files'.
[Change a node's config](change-config.md#change-the-files-and-validate-them) and
[Read the config line](status-and-logs.md#read-the-config-line) show their output. Run
`chalkctl config apply` after changing a provider value.
Use cluster files you trust, since their sources can read files available to the user running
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
path. Relative paths start at the declaring YAML file for `spec.sources`, the cluster file that
declares the MachineConfig for a `Secret` document of a MachineConfig, and in the working directory
for `--secrets`. Escape a literal `#` in a URI path as `%23`. Quote URIs in shell
commands.

The optional fragment is a JSON Pointer into a single YAML or JSON document. For example,
`#/registry/token` selects the token field under `registry`, `#/peers/0` selects the first item
in `peers`, and `~1` and `~0` escape a slash and a tilde in a key. A source without a
fragment returns the whole file after decryption. A service key selects a string or reads
the full UTF-8 text, including any trailing newline.

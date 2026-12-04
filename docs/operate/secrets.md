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
the OS CA, the secret every node's recovery key derives from, and the age recipients the file is
encrypted to. Under `clusters`, each cluster of the fleet documents has a part of its own: its
flavor, its node CA, and the managed materials its images declare, such as a Kubernetes cluster's
CAs, service-account key and encryption key.

```json
{
  "version": 4,
  "storeVersion": 7,
  "osCA": {"certificate": "-----BEGIN CERTIFICATE-----…", "key": "…"},
  "recoverySecret": "…",
  "recipients": ["age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux"],
  "clusters": {
    "lab": {
      "flavor": "kubernetes",
      "nodeCA": {"type": "x509-ca", "current": {"certificate": "…", "key": "…"}},
      "materials": {
        "ca": {"type": "x509-ca", "current": {"certificate": "…", "key": "…"}, "declaration": "sha256:…"},
        "serviceAccountKey": {"type": "signing-key", "current": {"key": "…"}, "declaration": "sha256:…"},
        "encryptionKey": {"type": "named-symmetric-key", "current": {"name": "chalkos-20261204t093000z", "key": "…"}, "declaration": "sha256:…"}
      }
    },
    "edge": {
      "flavor": "router",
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
  such as `chalkos node CA lab 2026-12`. It issues the certificates of that cluster's nodes alone.
- `pendingRevocations` lists, per cluster, the revocations a command run with `--ignore-revoked`
  did not refresh.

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
With fleet documents, `gen secrets` gives each cluster its node CA and generates the materials
the images of the cluster's pools declare, for each image already built:

```console
$ chalkctl gen secrets --recipient "$(cat ~/.ssh/id_ed25519.pub)" \
    --recipient age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux
edge  nodeCA             x509-ca                         generated
lab   nodeCA             x509-ca                         generated
lab   ca                 x509-ca, CN kubernetes          generated
lab   encryptionKey      named-symmetric-key, 32 bytes   generated
lab   etcdCA             x509-ca, CN etcd-ca             generated
lab   frontProxyCA       x509-ca, CN front-proxy-ca      generated
lab   kubeletServingCA   x509-ca, CN kubelet-serving-ca  generated
lab   serviceAccountKey  signing-key, ecdsa-p256         generated
edge: the image router-metal is not built yet; run chalkctl secrets sync --cluster edge once it is
encrypted secrets.age to ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKMcR1DCFPGSdWXphQ3We8UmkMp2KdufUzVxxC6Hvo9k alice@workstation, age1nmrqj76cqyf4ft8xtczufd3mtdk0xf2j7tevgwnzjp3zq9tffu3slx5eux
wrote secrets.age and secrets.pub.json
```

Without fleet documents, the file holds the core material alone, and `chalkctl secrets sync` adds
the clusters later:

```console
$ chalkctl gen secrets --plaintext
the secrets file holds no cluster yet; chalkctl secrets sync adds the clusters of your fleet documents
wrote secrets.json and secrets.pub.json
```

The images need the OS CA from `secrets.pub.json` to be built, and `chalkctl` reads an image's
declarations from its build. So a new fleet starts in three steps: `chalkctl gen secrets`, build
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
`chalkctl secrets sync` reads the declarations of each cluster's images and brings the secrets
file in step: it adds the clusters the file lacks, with their node CA, and generates every
declared material the file lacks.

```console
$ chalkctl secrets sync --cluster db-a
db-a  clusterToken  random, 32 bytes  generated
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
image is not built or that has no StaticMachinePool:

```console
$ chalkctl secrets prune --cluster lab
lab  oldToken  random  removed
secrets.age: store version 319 → 320
```

`config apply`, `upgrade` and `install` check the declarations of the images they deliver before
they change any node. An image that declares a material the file lacks stops the command:

```console
$ chalkctl config apply --cluster db-a
chalkctl: cluster db-a: the image acmedb-metal@9f86d081884c declares materials the secrets file lacks:
  clusterToken (random). Generate them with chalkctl secrets sync --cluster db-a; nothing was delivered
```

An image that declares a material the file holds as another type stops the command too. A sync
cannot fix it: declare the material under a new name.

A material whose declared generation parameters changed since it was generated gets a warning,
and the command goes on with the value the file holds:

```console
$ chalkctl config apply --cluster lab
chalkctl: warning: cluster lab: material ca: generation parameters changed; rotate to adopt them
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

Pass `--secrets` the whole secrets file. Without `--secrets`, chalkctl reads the file the Fleet's
`spec.secrets.file.path` names. The decrypted file has the generated bundle's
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

`chalkctl rotate` saves the CA or key material and the current phase in the cluster bundle.
When a rotation pauses or is interrupted, `--resume` and `--finish` read that state from
the same file. A dedicated file gives the rotation one place to lock and replace atomically
and keeps service credentials outside that write. The `.prev` file holds the bundle from
before the rotation. Keep `.prev` and `.lock` out of version control.

```sh
chalkctl rotate kubernetes-ca --secrets=secrets.enc.json
```

Follow the command's instructions at each pause. For SOPS, use version 3.11 or newer: chalkctl
updates the file in place, using its existing SOPS keys and encryption settings.
Native JSON and age bundles also support the existing `--out` workflow, which is required
when using stdin for a rotation. With stdin, chalkctl locks no file and cannot detect a second
rotation of the same cluster, so run one at a time. See the
[Kubernetes CA rotation guide](../kubernetes/rotate-kubernetes-cas.md) and
[OS CA rotation guide](access.md#rotate-the-os-ca).

Each cluster's node CA rotates on its own. `chalkctl rotate lab/node-ca` rotates the node CA of the
cluster `lab` and records the cluster in the file's `rotation.cluster`; on a fleet of one cluster,
`chalkctl rotate node-ca` names it. Until the rotation ends, the cluster's `nodeCA` keeps the old
node CA's certificate in `accepted`. `chalkctl rotate os-ca` signs every cluster's node CA anew
with the new OS CA in its switch, keeping each node CA's key.

```sh
chalkctl rotate lab/node-ca --secrets=secrets.enc.json
```

## Keep the services' secrets in Secret documents

A `Secret` document is a config document, unrelated to the secrets file. It holds values that
the node's services read, such as the access token of a private registry, and it reaches the node
with the rest of the node's config. In the cluster-metal template, a file such as
`cluster/registry.yaml` gives the three nodes one, which a `Registry` names in a `secretRef`, as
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

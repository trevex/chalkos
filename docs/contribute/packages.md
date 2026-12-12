---
title: "Packages and programs"
description: "Every Go program in cmd and package in pkg, grouped by area, with what each one does"
---

# Packages and programs

This page lists every Go program in `cmd/` and every package in `pkg/`, grouped by area. Use it to
find where a piece of logic lives before you change it. Each directory of `cmd/` is a main that
wires packages up; the logic lives in `pkg/`. Paths in the package tables are relative to `pkg/`.
[Architecture for developers](architecture.md) shows how the areas fit together.

Every directory of `cmd/` and `pkg/` that holds Go code other than tests, outside `testdata`, needs
a row of its own. A directory without Go code, such as `pkg/api` or `pkg/secureboot/microsoft`,
has none. The `docs` check fails on a directory without a row and on a row without Go code.

## Command-line tools

chalkctl, chalklab, chalkbuild and chalkcfg are cobra command trees in importable packages. Each of
`pkg/chalklab`, `pkg/chalkbuild` and `pkg/chalkcfg` exports `NewCommand()`, and `pkg/chalkctl`
exports `New(Options)`, which takes the flavor plugins a program passes. Each returns the root command, and
each package also exports `Execute(ctx, root)`, which runs it and returns the exit code. Another
program can add their trees to its own, and tests run commands in-process with their output
captured.

These four and chalkd share `pkg/cli`. Its `Execute` prints a command's error and sets
the exit status:

- 2, with the command's usage, after a usage error, such as a wrong number of arguments, an
  unknown flag or a required flag not set;
- 1 after another error;
- 130 in chalkctl after an error once Ctrl+C cancelled it;
- the status of a `cli.Status` error, which prints nothing, for a command that said why it failed
  itself, such as `chalkd tcp-connect`, which exits with 124 after a timeout.

chalkd's tree in `pkg/chalkd/daemon` runs through the same `Execute`, by way of `chalkd.Execute`,
which prints each error a failed command joins on a line of its own. Each package keeps its help
texts in `help.go`. A test requires a short and a long description and an example on every visible
command, because they become the [command reference](../reference/cli/index.md). chalkcfg runs on
nodes, which have no logins, so it has no `completion` command.

| Program | What its main does |
| --- | --- |
| `cmd/chalkctl` | Runs `chalkctl.New` without flavor plugins, with a context that Ctrl+C cancels. A flavor's own program passes its plugins. |
| `cmd/chalklab` | The same for `chalklab.NewCommand()`. |
| `cmd/chalkbuild` | The same for `chalkbuild.NewCommand()`. |
| `cmd/chalkcfg` | Runs `chalkcfg.NewCommand()` on a node. |
| `cmd/docgen` | Writes the command reference and checks the commands the documentation shows. |

| Package | What it does |
| --- | --- |
| `chalkctl` | The chalkctl command tree, built by `New` with the flavor plugins a program passes. |
| `chalkctl/flavor` | The interfaces of chalkctl's flavor plugins, its adapters of the SDK flavors: the plugin, its optional hooks for commands, status output, flags and the wording of revocation errors, and the `Host` through which a plugin reaches the cluster and its nodes. |
| `chalkctl/contexts` | chalkctl's contexts: reads and writes `$XDG_CONFIG_HOME/chalkos/config.yaml`, whose named contexts each name cluster files, a cluster, and a client file or secrets file, with mode 0600 in a 0700 directory, and the client files chalkctl keeps for contexts in `clients/`. chalklab writes its labs' contexts through it too. |
| `chalklab` | The chalklab command tree. |
| `chalkbuild` | The chalkbuild command tree. |
| `chalkcfg` | The chalkcfg command tree: reads the documents below `/run/chalkos/config` and the kinds the image's schemas name, and prints them. |
| `version` | chalkos's version and the git revision of the build, which the linker sets from `version.nix` and, in the flake's chalkctl and chalkbuild alone, from the flake's revision, and the `version` command of chalkctl and chalkbuild that prints them. |
| `fleet` | Reads cluster files, a file or a folder of them: Clusters with their images, files and secrets file, their MachinePools and the pools' Machines, which name each node, the address chalkctl reaches it at, its image and its config files, and renders each pool's `nodeTemplate` for its machines. It checks every document and reference on load, gives one cluster to work on, and passes each node's documents through the filters its caller gives, which chalkctl takes from its flavor plugins, and names no flavor. |
| `fleet/v1alpha1` | The Kubernetes API types of the chalkos controller, group `fleet.chalkos.dev`: Cluster, MachinePool, Machine and MachineConfig, whose specs carry the cluster files' fields, and Operation, a one-off request on a cluster such as a rotation or a run of a flavor operation, with their deepcopy code, which `nix run .#generate` writes. The controller's repository generates the CRDs and the API reference from them. |
| `fleet/kube` | Builds one cluster of a Kubernetes namespace from its `fleet.chalkos.dev` objects, read through a controller-runtime `client.Reader`: the Cluster, the MachinePools and Machines whose `clusterRef` names it and the MachineConfigs their `configs` name become cluster documents, and its Endpoint objects documents every node gets first. `FromCluster` goes the other way for `chalkctl cluster import`: it turns a cluster of files into a paused Cluster, its MachinePools and Machines, a MachineConfig per config file and per MachineConfig of the files, and a Secret `<machineconfig>-values` per MachineConfig with Secret values, which the documents name as `kubernetes://` sources. `Objects.Files` writes the `chalkos.yaml` of `chalkctl cluster export`. `Location` names a namespace of a Kubernetes cluster as `kubernetes://<context>/<namespace>` and gives a client of the kubeconfig's context. |
| `sdk` | What chalkctl and other clients share to reach, check and install chalkos nodes: admin credentials from a cluster's secrets, connections to nodes in maintenance mode and in normal mode, the contract of an image, the check of a node's config against it, the install in place, and when the secrets' CAs expire. |
| `sdk/engine` | The orchestration engine: it plans and runs upgrades, reboots and deliveries from a flavor's descriptor or Go policy, keeps a cluster's run lock and run record in a directory of run files, and takes the fencing token every command that changes nodes takes, one generation above the record's and every token its nodes hold. |
| `sdk/engine/kube` | A cluster's runs in Kubernetes, which the chalkos controller shares with any other executor (chalkctl does not take the Lease yet): `RunStore`, an engine store on the Cluster's `status.run` that redacts Secret values from the record before it saves it, and `Lease`, the cluster's Lease `chalkos-cluster-<cluster>` of `coordination.k8s.io` that says who may run. The fencing token stays in the run record. |
| `sdk/flavor` | What a flavor declares once for every program: its name, image facts, validators, documents, CAs, status, roles, revocation and cluster checks, the cluster and nodes it reads them from, and the errors that name a node. |
| `sdk/bringup` | A cluster's bring-up from its descriptor's `bootstrap` and `join`: the bootstrap on one node with its materials first and the cluster ID it records, the check of an initialized cluster's ID, and the joins wave by wave, behind endpoint checks. It reports each node that joined to a callback, and, once the nodes without materials joined, waits for the nodes it is told to await: nodes that hold materials from a bring-up that stopped before it reported their join. It reports each node once per bring-up. `Cluster` runs it on a cluster of cluster files, with materials cut from the secrets store and the TCP and TLS checks of its Endpoint documents that `chalkctl status --endpoints` also runs; chalkctl and the chalkos controller share it, and orchestration tests run the bring-up against fake nodes. |
| `sdk/hookcall` | One call of a hook through a node's `HookService`, with its `DENIED`, `RETRY` and failed answers as errors a caller acts on, and its arguments as a trail shows them, credentials hidden. `chalkctl node hook` and the operation runner share it. |
| `sdk/materials` | What a node receives of its cluster's materials: the cut by the image's shares for the node's role, with the leaves issued for it, and the preflight of a command that delivers to a cluster's nodes, which refuses an image that declares a material the secrets file lacks and warns of materials whose generation parameters changed. |
| `sdk/operation` | The runner of a flavor's operations: hook calls on the nodes their CEL selects by declared roles, leaves issued from the cluster's managed CAs, templates rendered and outputs written, with credentials kept out of the trail. A run of an operation with `derivesFrom` returns the versions of the materials it read, which `Versions` and `Changed` compare with the secrets'. |
| `sdk/phase` | The runner of a descriptor's phases that no engine run holds, `remove` and `revoke`, and of a bootstrap's actions: each action's hook on the target or on the nodes its `on` selects, through `HookService`, a `RETRY` asked again after its delay. |
| `sdk/revocation` | A change of one cluster's revocation lists, which chalkctl's `node revoke`, `unrevoke`, `prune-revoked` and `remove` and the chalkos controller share: the cluster's token with the catch-up trust, its pending revocations, the write of the lists into the store, the flavor's revoke phase, recorded pending when it fails, the remove phase, and the push of the new trust. Each is a call of its own, so a caller can record what it writes before it writes it. |
| `sdk/rotate` | A rotation's nodes as cluster files give them, which chalkctl `rotate` and the chalkos controller share: `Nodes`, the coordinators first and each group in name order, each with its documents and its image's declarations; `Coordinator`, whether the flavors' roles or the image descriptor make a node a coordinator; and `Waits`, which ends a rotation on a failed delivery, a node waited for longer than the timeout or a node silent for too long. |
| `sdk/rotation` | The rotation driver of chalkctl and other clients of the SDK: a rotation of the secrets' CAs and keys, run one bounded step per call and saved through a store that refuses a save of a version that moved on. It runs the cluster CA's and the node issuer's rotations itself and a material or group as the flavor's descriptor declares it, through its hooks, and skips the nodes the revocation lists refuse. Its finish waits at guards: times, the descriptor's `finishGuards`, and the caller's outputs that a rotated material made stale. |
| `sdk/runsetup` | The setup of a run on a cluster's nodes that chalkctl and the chalkos controller share: calls that name the node, the token a run takes and what taking it found, the cluster's pending revocations, the trust bundle pushed to the nodes or given to those that missed it, and the renewer of node certificates. |
| `sdk/secretsource` | The resolution of Secret documents' `spec.sources`: a `Resolver` reads each provider URI, such as chalkctl's `file://`, `sops://` and `age://`, and `Resolve` fills a node's Secrets with the values, or with placeholders for a reader that decrypts nothing. |
| `sdk/secretsource/kube` | A `secretsource.Resolver` that reads `kubernetes://<secret>/<key>` sources from the Secrets of the cluster's namespace through a controller-runtime `client.Reader`, and `Store`, a cluster's secrets file in a Secret: the one the Cluster's `spec.secrets` names, else a managed `<cluster>-secrets` of the type `fleet.chalkos.dev/secrets` with the cluster's label. `Save` replaces the key `secrets.json` over the `resourceVersion` it read and moves the store version on. `ImportStore` creates the store from a secrets file and keeps its store version. `TrustStatus` gives the Cluster's `status.trust` from its secrets. |
| `sdk/deliver` | The front ends of config deliveries and upgrades that chalkctl and the controller share: the cluster files' cluster with each node's config and image contract read once, the config diff, the preflight checks of materials, cutoffs and fields every node holds alike, `Front`, which prepares each node's delivery, and `Upgrade`, which picks each node's image and checks its config. They report what they do through callbacks. |
| `client` | Connections to chalkd, each with one way to verify the node: by fingerprint in maintenance mode, by the cluster CA otherwise; the names chalkd's status gives the OS's certificates and trusted values; and the reason of a node's refusal, which a client matches on. |
| `clientfile` | Client files: a user's certificate of a cluster CA with the cluster CAs that verify the nodes, as `chalkctl client new` writes them. It takes `pki` and `jsonfile` alone, so chalkbuild reads a client file without linking the node API. |
| `agefile` | Files encrypted with age, as the age CLI handles them: recipients and identity files of age keys, SSH keys and plugins, encryption to recipients and decryption of binary and armored files. The secrets file, its age sources and the Bootstrap CA's key of `chalkbuild` use it. |
| `clustersecrets` | One cluster's secrets file, version 5: its cluster CA, its node issuer, the recovery secret and the materials its images declare, which `Sync` and `Prune` keep in step with the declarations, the file's age encryption, the rotation of what it holds, and the lock and in-place replacement of the file, which keeps its previous version. |
| `lab` | QEMU VMs, swtpm, the lab switch and console and the lab's supervisor, for chalklab and the end-to-end tests. |
| `lab/labtest` | The harness of end-to-end tests, chalkos's and a flavor's: the run's fixtures with their images linked, VMs with the test firmware and a TPM, labs created through chalklab, chalkctl runs with the cluster files and the secrets, client certificates and connections to a node's chalkd, an NTP server for the nodes, the VMs' screens and the waits; `chalkos.lib.e2eCheck` sets the variables it reads. |
| `filecopy` | Copies a disk image without its holes and a plain file to a new one, for chalklab, the lab and image signing. |

## Node agent

| Program | What its main does |
| --- | --- |
| `cmd/chalkd` | Calls `daemon.Main`: the one chalkd of every image. |
| `cmd/chalkos-module-policy` | `load` loads and activates the image's signed module policy in the initrd, before switch-root, and records the outcome for chalkd. |

| Package | What it does |
| --- | --- |
| `api/node/v1`, `api/node/v1/nodev1connect` | The messages and Connect client and server of the node API, generated by `buf generate`. |
| `api/hook/v1`, `api/hook/v1/hookv1connect` | The hook protocol: the messages and Connect client and server of HookService, and the envelope chalkd and a hook program exchange. Generated by `buf generate`. |
| `hook` | Writes hook programs: read and write hooks with their results, the JSON Schema of their arguments and facts from Go types, their description, and `Serve`, which answers a program's request; the hook table of an image. |
| `hook/display` | The display schema `status.chalkos.dev/v1` of a flavor's status hooks: the blocks of a status, their schema, and the status hooks a descriptor names. |
| `orchestration` | A flavor's orchestration descriptor: its Go types and decoding, the bundle with the hook table and their digest, the CEL environment of each place in the descriptor with its version helpers, and the checks an image's build runs against the hooks' descriptions. |
| `hook/runner` | Runs hook programs as transient units, reads what a hook or a command fact writes to standard error line by line and writes each line to the journal as it comes, cut at 4 KiB. |
| `chalkd` | The node API server, with the permissions of each NodeService method and HookService, which runs the image's hooks; and chalkd's work at boot: the node certificate's renewal and the health check. |
| `chalkd/daemon` | chalkd's `Main`: builds chalkd's cobra command tree with `chalkd.NewCommand` and runs it with `chalkd.Execute`: `serve` (chalkd.service), `load-config` (chalkos-config.service), `health` (chalkos-health.service), `check` (an image's checker, which another image's chalkd runs), and the commands of `chalkd/units`. A flavor's commands are its own binary's. Loads the credentials `serve` starts with. |
| `platform` | Whether the image runs on the container platform, by `/etc/chalkos/cmdline`, and where a container keeps what a node reads from its own kernel: the store it runs and the ID of its boot. |
| `containerinit` | `chalkd container-init`, PID 1 of a container node: does what nixos-init does in a node's initrd and the container runtime leaves undone, then runs the image's systemd in its place, without a shell. |
| `chalkd/rpc` | What chalkd's handlers share to serve RPCs: the permission of a procedure, with its modes, least role, console access and fencing; errors with codes and reasons; the verified peer of a call; and the recheck of its fencing token. |
| `nodetrust` | What a flavor's services use to reach other nodes of their cluster with the node's own certificate: the node's key and certificate, granted to a unit as systemd credentials, and the public trust chalkd keeps current in `/run/chalkos/node`. |
| `fencefile` | The file on STATE, `chalkd/fence.json`, that holds the newest fencing token a node accepted, as chalkd reads and raises it and an install seeds it. |
| `chalkd/renewal` | Renews a certificate, or a set of them, once it is due, for the node certificate and a flavor's own; without anything to renew it with, it logs once that the certificate is due. |
| `chalkd/units` | The commands that the units and diagnostics of the common modules run as `chalkd <command>` in place of shell scripts: `apply-links` (chalkos-links.service), `chrony-dhcp` (chalkos-chrony-dhcp.service), `chrony-reload-sources` (chrony's effect) and `tcp-connect` (the diagnostic). |
| `flavor` | Reads the flavor an image carries from `/etc/chalkos/flavor`, for the `flavor` of Info and Contract. |
| `pki` | The cluster CA and node issuer and how long before their expiry a CA is warned of, client and node certificates and their checks, client roles, PEM keys and certificate bundles. |
| `trustlists` | The revocation list and the retired names as the secrets file signs them, `trust.json`, which holds them on a node, and the check that refuses a certificate by its name, which chalkd runs. |
| `diagnostics` | Reads the image's `diagnostics.json`, checks a call's arguments against their parameters' types, builds the command line, and runs it as a transient systemd unit with a sandbox of its own. |
| `askpassword` | A systemd password agent: answers the password requests that `ask.*` files in `/run/systemd/ask-password` name. |
| `tool` | Runs the command-line tools chalkd, the installer and the storage code drive, such as cryptsetup, sfdisk and systemctl. |
| `tool/systemctl` | Asks systemd about units through the tool runner: their properties, whether they are active, the failed units and the units of a target. |
| `command` | Runs a program of the image's store with bounded output, for command facts and outputs; a failure keeps standard error out of its error. It also follows a path's links within an image's store, stops a transient unit or reads why one failed, and holds the properties every sandbox of the image's programs shares. |

## Image, install and upgrade

| Package | What it does |
| --- | --- |
| `arch` | The architectures chalkos builds images for, with every name and number each goes by. |
| `image` | Reads a disk image: its partitions from `repart-output.json`, its store and hash tree, the UKI and boot loader off its ESP, and the provenance `metadata.json` names. |
| `imagepart` | Describes the parts an image is sent in, its store, hash tree, UKI and boot loader, by size and SHA-256, and receives them from a stream. |
| `imagesign` | Signs an image's boot loader and UKIs, in place or in a signed copy of an image directory, and with each UKI the module policy it carries. |
| `modulepolicy` | Loads the image's IPE module policy in the initrd and records the outcome, and decides for chalkd whether the kernel enforces it: enforced, not enforced, failed, tampered or off. |
| `ociimage` | Reads, writes, pulls and pushes chalkos images as OCI artifacts: one manifest whose config is the image header and whose layers are the store, hash tree, UKI, boot loader and contract. |
| `imagepull` | Pulls a chalkos image from a registry, checked as a node checks it, into an image directory with a raw disk image as nix build lays it out, or into the OCI layout the registry serves; `chalkbuild pull` and chalklab run it through `chalkbuild.Registry`. |
| `install` | Installs a node in place or from the installer, step by step and repeatable: STATE, the ESP, the UEFI boot entries, wiping the target and the system region's definitions each have a file, and `parts.go` holds the steps of an install from the installer. |
| `installstate` | What an install leaves on STATE, and whether STATE holds an installed node: the node's credentials and trust, its config slot and the installed marker. The installer writes it onto the node's disk, and `chalkctl node state` into the directory a container node mounts as `/state`. |
| `repartdef` | Reads the systemd-repart definitions of an image's system region, the ESP, two store slots and STATE, and the sizes they fix. `install` checks a disk against them, and `imagepull` lays out slot A by them without linking `install`. |
| `upgrade` | Writes an image into the inactive slot and stages it there (`Install`), makes the staged image the next boot (`Activate`), or both (`Upgrade`); the image header and the checks of its UKI and boot loader an install shares; the booted entry and the provenance record. |
| `storeslot` | The store slots of a disk and the writer an upgrade and an install share: retire a slot, write and verify the store, activate the slot. |
| `fatfs` | Formats a FAT file system at an offset in a file, such as the ESP of a raw disk image, and reads, lists and writes its files there, without mounting it or running a tool. `image`, `imagesign` and `imagepull` read and write an image's ESP with it. |
| `esp` | Lists the UKIs on an ESP with the image and generation each boots, writes a UKI under a temporary name, reads the UKI of an image staged in the inactive slot, and removes and names UKIs, for an install and an upgrade. |
| `uki` | Reads a UKI's os-release and command line and an EFI binary's architecture, finds the module policy in its first initrd, and refuses an image version systemd-boot would order its entry by. |
| `verity` | Reads and checks dm-verity hash trees. |
| `secureboot` | Signs an EFI binary for Secure Boot with an Authenticode signature, and checks one as Secure Boot firmware does, against db and dbx read from the firmware or against given certificates. Its `microsoft/` directory holds Microsoft's KEK, UEFI and option ROM CA certificates, which `chalkctl secureboot enroll --microsoft` enrols. |
| `atomicfile` | Replaces a file in one step through a synced temporary file, and syncs directories, so a crash leaves the old content or the new. Writes a new file that must not exist yet, and takes the file locks that keep two processes apart. |

## Storage

| Program | What its main does |
| --- | --- |
| `cmd/chalkos-storage` | Opens STATE and sets up the volumes in the initrd, runs as a systemd generator for the other volumes, and prints the storage facts the storage kinds' rules read. |

| Package | What it does |
| --- | --- |
| `storage` | Storage sections, disk references and pins, repart definitions, and the changes a delivered section makes to the recorded one. |
| `storage/gpt` | Reads and changes partition tables with sfdisk under the disk's lock, waiting a bounded time for it, writes the GPT of a disk image, and names the partition types of the system region. |
| `storage/hostops` | The host operations the installer, an upgrade and the storage code share: mounts, LUKS and dm-verity volumes, the mount table, and the blkid probe. `Ops` is the interface the installer, an upgrade and the storage setup call, and that tests replace with a fake. `Tools` implements it and runs mount, umount, systemd-cryptsetup and veritysetup; it is the one place their command lines are written. `Probe`, `Content` and `Type` run blkid on a `tool.Runner`. |
| `storage/node` | Storage on the node: STATE, volumes, VAR and the generator's units; the storage changes chalkd makes and the volumes an install creates and enrols. |

## Config pipeline

| Program | What its main does |
| --- | --- |
| `cmd/chalkos-render` | Renders the outputs of the `chalkosLib.render.template`, `.documents` and `.jq` renderers and the built-in output `networkd` on a node, in an output's sandbox. Runs the outputs' checks `run`, `each` and `chrony`, and the jq validators of `chalkosLib.validate.jq` as `chalkos-render validate-jq`. The renderers trust what the schemas, the rules and the validators check, refuse what only they see, such as networkd's unit names, and keep guards, as internal errors, where a bad value would break their output. |
| `cmd/chalkos-rules` | `check` checks an image when it is built: every rule compiles within the cost limit and reads facts the image declares, the effects act on units the image has, every output and validator is a program of its store, and every definition is one chalkd can run, as `contract.Load` checks it. `test` runs the image's tests, `chalkos.tests`, through `pkg/check` as chalkd checks a delivery, and writes the files, refusals and effects each test got. |
| `cmd/chalkos-networkd-schema` | Writes the spec schemas of the networkd kinds from systemd's gperf tables, for the image build. |

| Package | What it does |
| --- | --- |
| `config` | Config documents: parsing, the rules of a set, defaults, the redacted form that programs read, the hash, and the translation into the identity the node applies, which runs the translator of the image's flavor after the common part. |
| `config/slot` | Keeps a node's config on STATE, a slot per image with its identity, and writes it for the node's units: the documents below `/run/chalkos/config` and the secrets the granted units load as credentials. |
| `constants` | The values chalkos's Nix library and its Go code share, from `constants.json`, which `lib/kinds/api.nix` reads too: the API groups and their version, networkd's kinds, the patterns of document and output names and the normalisers of uniqueness declarations. |
| `identity` | The node's identity, the form its config translates to, which the node applies at boot: the hostname, platform, network and storage every image has, and a part for each flavor that adds one, by the flavor's name. The package does not interpret the flavors' parts. |
| `schema` | Reads an image's `metadata.json` and the JSON Schemas of its kinds, checks documents against them and fills in their defaults. |
| `materials` | The managed materials an image declares in `/etc/chalkos/secrets.json`: their types and generation parameters, the leaves issued from them, what each role receives and the units granted them, decoded and checked. chalkd, chalkctl and the SDK read it. It also lays out a node's materials below `/state/materials` with their index and digests, and copies the granted ones to `/run/chalkos/materials/<unit>`. |
| `contract` | Loads an image's contract from one directory, `/etc/chalkos` on a node or the directory `chalkos-rules` checks: the schemas, the facts, effects, services, outputs, validators and diagnostics they declare, each definition checked as chalkd needs it. It compiles the change rules and the effects' rules once, when they are first asked for. |
| `jsonfile` | Reads a JSON file an image may leave out, such as `facts.json`, `effects.json` or `outputs.json`, with each definition by name checked, and decodes JSON that must hold one value of known fields. |
| `rules` | Compiles the change rules of an image's schemas, with chalkos's CEL functions, and evaluates them against a config, the config it replaces and the node's facts. |
| `facts` | Loads the facts change rules read: files, and commands of the image's store run in a sandbox. |
| `check` | Checks a node's config as an image does, in four stages, the methods of `check.Image`: `Translate`, `Rules`, `Validate` and `Render`. Each returns a `*check.Refusal` for a config it refuses. `Run` runs them in order and plans the effects, for `chalkd check` and an install in place. A delivery runs them between chalkd's checks of the machine, and the SDK runs the first three without the node's facts and with the validators its flavors link. |
| `api/check/v1`, `api/check/v1/checkv1connect` | What chalkd and an image's checker exchange: the `Input` chalkd writes to `chalkd check`, the `Result` it reads back, and FactsService, which serves the checker the node's facts. Generated by `buf generate`. |
| `imagecheck` | Runs an image's `chalkd check` from the image's own store in a sandboxed transient unit, with the image's store over `/nix/store`, and serves it the node's facts over a Unix socket. |
| `outputs` | Runs the programs of an image that read a node's config, renderers and validators, on one input and with one runner: in a sandbox of their own, as an unprivileged user, with their reports of refusals read alike. It swaps rendered outputs in by a symlink rename and records their hashes and failures, and runs the validators the SDK's flavors link in-process on the same input. |
| `outputs/networkd` | The built-in output `networkd`: the Link, NetDev and Network documents as systemd-networkd units, with their names from the image's schemas, and the units a flavor's renderer adds or appends to before it writes them. `chalkos-render networkd` runs it. |
| `outputs/render` | Helpers for an output's renderer in Go, such as a flavor's: a document's name, a field of one value or a list, a value as a systemd unit file writes it, the document a reference names, and internal errors told apart from refusals. |
| `reason` | Why a node refused a request, as a domain and a name, such as `chalkos.dev/STALE_FENCE`: the node's own reasons, the shape of a change rule's reason, and the interface of an error that gives one. It takes the standard library and `constants` alone, so the programs every image and the initrd carry name reasons without linking the node API. |
| `refusals` | The format in which an output's renderer or a validator reports what it refuses of a node's documents: one JSON object on standard output, each refusal naming a document's kind and name and a field's path. |
| `effects` | Reads the image's `services.json`, the units granted config kinds, and `effects.json`, what a delivery does to those units and to chalkd, and refuses an effect chalkd could not carry out. Carries out the due effects on the units: the reloads, the commands and the restarts, in the units' order. |
| `nodeconfig` | Applies the running image's config slot, chosen by `usrhash=`, at boot (`chalkd load-config`) and after every apply: the hostname and `/run/chalkos/node.json`; writes the config's documents and secrets for the granted units, and renders the outputs at boot, networkd's units and chrony's servers among them. |
| `networkdschema` | Generates the spec schemas of the networkd kinds from systemd's gperf tables. |

## Names and references

| Package | What it does |
| --- | --- |
| `imageref` | Reads container image references as config names them: a repository with its registry, a tag, a digest, or both. A tag of the form vX.Y.Z carries the version of what the image runs. |
| `dns` | The syntax of DNS names and of DNS record data, which the rules' `isDNSName()` and `isRecordData()` check. It takes the standard library alone, so a renderer built without chalkos's other packages can share it. |

## Console and status

| Program | What its main does |
| --- | --- |
| `cmd/chalkos-console` | Runs the console on tty1, in place of a login prompt. `CHALKOS_CONSOLE_ACTIONS=1` in its unit's environment offers the actions. |

| Package | What it does |
| --- | --- |
| `console` | The console on a machine's screen: a live view of the node that chalkd serves on its console socket, with a header of the node's identity and health, tabs for its status, network, storage and logs, the tab of the image's flavor, which its status hooks fill, and actions for a node that chalkctl cannot reach. |
| `statusview` | Writes a node's status as people read it: what `chalkctl status` prints and the console shows, a flavor's section from its status hooks, and the disks of `chalkctl disks`. |

## Shared helpers

| Package | What it does |
| --- | --- |
| `cli` | What the command trees of chalkctl, chalkd, chalklab, chalkbuild and chalkcfg share: usage errors and their exit status, errors that carry an exit status of their own, the root and group commands, positional argument checks and flags that take one of a set of values. |
| `poll` | Checks a condition again and again until it passes, a timeout passes or the context ends, keeping the last check's error. |
| `strs` | Joins values into the lists of messages and flags: by their `String`, or names as prose, such as "a, b and c". |

## Test helpers

Test helpers live in packages of their own:

| Package | What it provides |
| --- | --- |
| `askpassword/askpasswordtest` | Password requests made as systemd makes them, which record the answers. |
| `chalkd/chalkdtest` | A test image's effects, for the tests that run chalkd's server. |
| `chalkd/rpc/rpctest` | Checks of the node API against the permissions of its procedures, and of the arguments chalkd's commands refuse. |
| `chalkd/renewal/renewaltest` | Runs a renewal in a synctest bubble and hands the test each check. |
| `cli/clitest` | Checks of the programs' cobra command trees. |
| `console/consoletest` | A fake client and test nodes for the console, and helpers that run it on a terminal of 80 columns and 25 lines and compare its screen. |
| `golden` | Compares a test's output with a golden file, which `go test -update` rewrites. |
| `hook/hooktest` | Checks that a hook program keeps the hook protocol: its description, standard output, exit statuses, deadlines and answers. |
| `image/imagetest` | Small disk images, db signers, signed EFI binaries and reads and writes of a test image's ESP. |
| `ociimage/ocitest` | In-memory OCI registries and small chalkos images. |
| `pki/pkitest` | Node issuers. |
| `schema/schematest` | The fixture schemas of `test/fixtures`. |
| `sdk/sim` | Simulations of a flavor's bundle: scenarios of clusters, images, runs, scripted answers, health and faults, decoded strictly from YAML or JSON, and a flavor's model of its hooks in CEL, with built-in invariants checked as it runs. Triggers at a time or an event start runs, open answers' windows and inject faults while the engine runs against `simnode` clusters in a synctest bubble; each run gives its trail and record, which the scenario's expectations and golden file check. |
| `sdk/simnode` | A simulated cluster for the engine in the test's process: the node API, and HookService answering each hook from a script. Reboots take a boot time and can fall back or hang, and requests a latency, both drawn from a seed. Each executor reaches the nodes through its own view, which a crash cuts off. Each request and change is an event at the bubble's virtual time. |
| `sdk/simrand` | Keyed random decisions for simulations: each draw depends on the seed and a stable name of the decision point only, so goroutine order does not change it. |
| `sdk/rotation/rotationtest` | Fake chalkd nodes that answer a rotation: their trust, certificate and status, and hooks from scripts, served over TLS or in process, and an in-memory `rotation.Store`. |
| `sdk/deliver/delivertest` | Cluster files of a small cluster with an image directory of the fixture schemas, for the tests of `deliver` and its callers. |
| `clustersecrets/secretstest` | Secrets files with a cluster of the `chalktest` flavor whose materials are those its declarations declare. |
| `sdk/sdktest` | In-process chalkd nodes served over TLS, for the tests that dial them. |
| `secureboot/secureboottest` | TPM event logs as firmware writes them. |
| `storage/hostops/hostopstest` | A fake host that keeps its mounts and device-mapper volumes in maps. |
| `storage/storagetest` | The sysfs, udev and `/dev` trees of a host's disks. |
| `testwait` | `Eventually` waits in real time for a condition, and `Bubble` runs a test in a synctest bubble with a fake clock. |
| `tool/tooltest` | A fake tool runner that records commands and answers them by prefix. |
| `uki/ukitest` | Small UKIs. |
| `upgrade/upgradetest` | A small image that a UKI boots, and a partition of a disk image as a file. |

Sources: the directories of `cmd/` and `pkg/`, and each package's doc comment.

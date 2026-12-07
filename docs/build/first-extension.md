---
title: "Write your first extension"
description: "Add a config kind, a rendered file, a test and a unit to the lab's image, then change the config on a node"
---

# Write your first extension

This tutorial adds an extension to the image of a lab that chalklab runs. The extension declares a
config kind, `Hardware`, which records who made a node's server and which model it is. The image
renders each node's `Hardware` document into an environment file, and a unit logs its contents.
At the end you have built the kind's schema, checked the nodes' config, tested the extension, run
it on the lab and changed it on a node. It takes about 15 minutes, most of it for the image build
and the lab.

The extension is `examples/extensions/hardware.nix` of the chalkos repository.

## Before you begin

You need:

- the directory `quickstart` of the [quick start](../get-started/quick-start.md), under git, with
  `flake.lock` and `secrets.json`, and the machine the quick start needs;
- no lab of that directory that still runs, and none of its files still exported. If the quick
  start's lab runs, remove it as its last section does, with `chalklab destroy` and
  `unset CHALKOSCONFIG CHALKOSFLEET`: chalkctl reads the fleet documents `$CHALKOSFLEET` names
  before the lab directory's `chalkos.yaml`;
- some Nix: NixOS modules and their options.

Run every command of this page in the lab directory, in the shell `nix develop` opens.

## Add a second node

The extension shows a node with a document of the new kind beside one without, so the lab gets a
second node, `node2`. Add it to the pool `vms` in `chalkos.yaml`:

```yaml title="chalkos.yaml"
  machines:
    node1: {address: 192.168.123.11, files: [nodes/node1.yaml]}
    node2: {address: 192.168.123.12, files: [nodes/node2.yaml]}
```

Give it its own file, with its own address and MAC address:

```yaml title="nodes/node2.yaml"
apiVersion: storage.chalkos.dev/v1alpha1
kind: SystemDisk
metadata: {name: system}
spec:
  disk: {path: /dev/vda}
---
apiVersion: networkd.chalkos.dev/v1alpha1
kind: Network
metadata: {name: 10-lab}
spec:
  match: {macAddress: "52:54:00:7b:00:12"}
  network: {address: [192.168.123.12/24]}
```

And give its virtual machine that MAC address in `chalklab.yaml`:

```yaml title="chalklab.yaml"
  nodes:
    node1: {mac: "52:54:00:7b:00:11"}
    node2: {mac: "52:54:00:7b:00:12"}
```

## Write the extension

The output renders a file from a template. Create `extensions/hardware.env.tmpl`:

```text title="extensions/hardware.env.tmpl"
--8<-- "examples/extensions/hardware.env.tmpl"
```

The template is Go's `text/template`. It reads the node's `Hardware` documents as
`.documents.Hardware` and writes one variable per field. `quote` writes a value as a
double-quoted string, and `default` gives the empty string for a missing asset tag.

Create `extensions/hardware.nix`, the module that declares the kind, the output and the unit:

```nix title="extensions/hardware.nix"
--8<-- "examples/extensions/hardware.nix:head"
--8<-- "examples/extensions/hardware.nix:tail"
```

The module has four parts:

- `chalkos.kinds.Hardware` declares the kind, in the group `hardware.example.org`. Each option of
  `spec` becomes a field. An option without a default, such as `vendor`, is required.
- `chalkos.outputs.hardware` renders `hardware.env` from the node's `Hardware` documents with the
  template.
- `chalkos.effects.hardware-info` restarts the unit when the output's files change.
- `systemd.services.hardware-info` reads the rendered file as its environment and prints one line
  with `echo`. The `-` before the path lets the unit start on a node without the file, and
  `Environment` gives the values it prints then. systemd expands the variables in `ExecStart`
  itself, so the unit needs no shell, as [Keep an image shell-free](shell-free.md) explains.

Add the module to the image `node-kvm` in `flake.nix`:

```diff
             name = "node-kvm";
             platform = "kvm";
+            modules = [ ./extensions/hardware.nix ];
```

The next sections build parts of the image on their own, from its evaluated NixOS system, and run
its tests as the flake's checks. Export both from the flake's outputs, beside the package:

```diff
       packages.${system}.node-kvm = images.node-kvm;
+
+      # The image's evaluated NixOS system, whose build outputs build on their own.
+      nixosConfigurations = chalkos.lib.nixosOf images;
+
+      # nix flake check: the image's tests, chalkos.tests.
+      checks.${system} = chalkos.lib.testsOf images;
```

Nix reads a flake from the files git tracks, so add the new files to git:

```sh
git add extensions flake.nix chalkos.yaml chalklab.yaml nodes
```

## Look at the kind's schema

The image carries a JSON Schema for each kind it accepts. chalkctl and chalkd check every document
against it. Build the schemas without building the image:

```console
$ nix build .#nixosConfigurations.node-kvm.config.system.build.chalkosSchemas
$ ls result
chalkos.dev_v1alpha1_Host.json
chalkos.dev_v1alpha1_Secret.json
hardware.example.org_v1alpha1_Hardware.json
...
time.chalkos.dev_v1alpha1_TimeSync.json
```

`hardware.example.org_v1alpha1_Hardware.json` is the new kind's. Its `spec` holds the three
options:

```console
$ nix run nixpkgs#jq -- .properties.spec result/hardware.example.org_v1alpha1_Hardware.json
{
  "additionalProperties": false,
  "properties": {
    "assetTag": {
      "anyOf": [
        {
          "minLength": 1,
          "type": "string"
        },
        {
          "type": "null"
        }
      ],
      "default": null,
      "description": "Asset tag of the server, if it has one.",
      "examples": [
        "HL-0042"
      ]
    },
    "model": {
      "description": "Model of the node's server.",
      "examples": [
        "SYS-E300-9D"
      ],
      "minLength": 1,
      "type": "string"
    },
    "vendor": {
      "description": "Vendor of the node's server.",
      "examples": [
        "Supermicro"
      ],
      "minLength": 1,
      "type": "string"
    }
  },
  "required": [
    "model",
    "vendor"
  ],
  "type": "object"
}
```

`lib.types.nonEmptyStr` became a string of at least one character. `vendor` and `model` are
required, and `assetTag` may be null. `additionalProperties: false` refuses a field the kind does
not declare.

## Give node2 a Hardware document

Add this document to the end of `nodes/node2.yaml`, after a `---` line:

```yaml
apiVersion: hardware.example.org/v1alpha1
kind: Hardware
metadata: {name: hardware}
spec: {vendor: Supermicro, model: SYS-E300-9D}
```

node1 gets no `Hardware` document, so its unit finds no file.

## Check the config against the image

Build the image where the fleet documents name it, and check each node's config against it with
[`chalkctl validate`](../reference/cli/chalkctl_validate.md):

```console
$ nix build .#node-kvm -o images/node-kvm
$ chalkctl validate
node1: valid for the image node-kvm (node-kvm on kvm, root hash 5425995f5799), config cff86e2957830b9ec4a10a6f6966660695c5a332fca12103d59f79ab4c1ccc15
node2: valid for the image node-kvm (node-kvm on kvm, root hash 5425995f5799), config d8ddf99001390c55c88d34312a8ce7db6eee5f3d08a19f47e4b5fc50f90eaa55
```

Your root hash and config versions differ. To see the schema refuse a mistake, misspell `model` as
`modle` in `nodes/node2.yaml` and run the check again:

```console
$ chalkctl validate
node1: valid for the image node-kvm (node-kvm on kvm, root hash 5425995f5799), config cff86e2957830b9ec4a10a6f6966660695c5a332fca12103d59f79ab4c1ccc15
chalkctl: the config of 1 node is invalid:
node node2: Hardware "hardware": - at '/spec': additional properties 'modle' not allowed
- at '/spec': missing property 'model'
```

The refusal names the node, the document and the field. Change `modle` back to `model`.

## Test the extension

A test gives the image a config and compares what it renders with golden files: files you checked
once by eye. It runs in the Nix sandbox, without a node.

Create the test's config, `extensions/hardware-examples/server.yaml`:

```yaml title="extensions/hardware-examples/server.yaml"
--8<-- "examples/extensions/hardware-examples/server.yaml"
```

Declare the test in `extensions/hardware.nix`, after `chalkos.outputs.hardware`. It has no golden
files yet:

```nix
chalkos.tests.hardware-server = {
  config = ./hardware-examples/server.yaml;
};
```

Add the file to git and build what each test of the image got:

```console
$ git add extensions
$ nix build .#nixosConfigurations.node-kvm.config.system.build.chalkosTestResults
$ cat result/summary.txt
PASS chrony-empty
PASS chrony-servers
PASS hardware-server
PASS networkd-none
PASS networkd-static
PASS networkd-vlan
$ cat result/hardware-server/outputs/hardware/hardware.env
VENDOR="Supermicro"
MODEL="SYS-E300-9D"
ASSET_TAG="HL-0042"
```

The `chrony` and `networkd` tests are chalkos's own, which every image carries.
`hardware.env` holds what the unit should read, so keep it as the golden files:

```sh
mkdir -p extensions/tests/server
cp -r --no-preserve=mode result/hardware-server/outputs/hardware extensions/tests/server/hardware
git add extensions
```

Name the directory in the test, so every later build compares the rendered file with it:

```nix
--8<-- "examples/extensions/hardware.nix:test"
```

Run the flake's checks, which run the image's tests:

```console
$ nix flake check
evaluating flake...
...
checking flake output 'checks'...
checking derivation checks.x86_64-linux.node-kvm...
derivation evaluated to /nix/store/8qbr0jljylickbwk0h9kmxdzxr3fypzq-chalkos-tests.drv
...
running 3 flake checks...
building '/nix/store/yfskai0apdkv2ikjckxy016gds554p4z-chalkos-tests.json.drv'...
building '/nix/store/g1c3dr2wb0lwf5q4cafm9xxbkvldx2zr-chalkos-test-results.drv'...
building '/nix/store/8qbr0jljylickbwk0h9kmxdzxr3fypzq-chalkos-tests.drv'...
all checks passed!
```

A change to the template that alters `hardware.env` now fails the check, with a diff.

## Run the extension on the lab

The tests change nothing in the image, so `images/node-kvm` is still current. Create the lab with
[`chalklab create`](../reference/cli/chalklab_create.md), which installs both nodes:

```console
$ chalklab create --secrets=secrets.json
creating the lab's Secure Boot keys in /home/alice/.local/state/chalklab/quickstart/keys
copying the image of node1 from /home/alice/quickstart/images/node-kvm
copying the image of node2 from /home/alice/quickstart/images/node-kvm
starting node1, node2
...
node2 is installed and reboots

the lab quickstart runs node1, node2; next:
  export CHALKOSCONFIG=/home/alice/.local/state/chalklab/quickstart/chalkctl.json
  export CHALKOSFLEET=/home/alice/.local/state/chalklab/quickstart/chalkos.yaml
...
```

Export the client file and the lab's fleet documents, as `chalklab create` printed, so chalkctl can
reach the nodes. Then read the unit's journal on each node
with [`chalkctl logs`](../reference/cli/chalkctl_logs.md):

```console
$ export CHALKOSCONFIG=~/.local/state/chalklab/quickstart/chalkctl.json
$ export CHALKOSFLEET=~/.local/state/chalklab/quickstart/chalkos.yaml
$ chalkctl logs node2 --unit=hardware-info.service
2026-11-16T10:54:36+00:00 node2 systemd[1]: Starting hardware-info.service...
2026-11-16T10:54:36+00:00 node2 echo[508]: hardware: Supermicro SYS-E300-9D
2026-11-16T10:54:36+00:00 node2 systemd[1]: Finished hardware-info.service.
$ chalkctl logs node1 --unit=hardware-info.service
2026-11-16T10:54:17+00:00 node1 systemd[1]: Starting hardware-info.service...
2026-11-16T10:54:18+00:00 node1 echo[522]: hardware: unknown unknown
2026-11-16T10:54:18+00:00 node1 systemd[1]: Finished hardware-info.service.
```

node2 logs its document. node1 has none, so its `hardware.env` is empty and the unit prints the
values of its `Environment`.

## Change the document on node2

Give node2's server an asset tag. Change the document's `spec` in `nodes/node2.yaml`:

```yaml
apiVersion: hardware.example.org/v1alpha1
kind: Hardware
metadata: {name: hardware}
spec: {vendor: Supermicro, model: SYS-E300-9D, assetTag: LAB-0001}
```

Check the config, then deliver it to node2 with
[`chalkctl config apply`](../reference/cli/chalkctl_config_apply.md). Delivering config needs the secrets
file:

```console
$ chalkctl validate
node1: valid for the image node-kvm (node-kvm on kvm, root hash 5425995f5799), config cff86e2957830b9ec4a10a6f6966660695c5a332fca12103d59f79ab4c1ccc15
node2: valid for the image node-kvm (node-kvm on kvm, root hash 5425995f5799), config 9307d1da8a3a17a8e611ded2cdbdd577692950cc6eb963ce1712ecf656a25416
$ chalkctl config apply node2 --secrets=secrets.json
node2: config 0 added, 0 removed, 1 changed
restarted hardware-info.service
node2 runs config 9307d1da8a3a17a8e611ded2cdbdd577692950cc6eb963ce1712ecf656a25416
```

The node rendered a new `hardware.env`, and the effect restarted the unit. No new image was
needed. The unit's journal shows the new line:

```console
$ chalkctl logs node2 --unit=hardware-info.service
...
2026-11-16T10:55:02+00:00 node2 systemd[1]: Starting hardware-info.service...
2026-11-16T10:55:02+00:00 node2 echo[1173]: hardware: Supermicro SYS-E300-9D LAB-0001
2026-11-16T10:55:02+00:00 node2 systemd[1]: Finished hardware-info.service.
```

## Check that it worked

[`chalkctl status`](../reference/cli/chalkctl_status.md) lists the new output among the node's outputs, rendered:

```console
$ chalkctl status node2
node2: healthy
config 9307d1da8a3a17a8e611ded2cdbdd577692950cc6eb963ce1712ecf656a25416 (the fleet documents')
previous config d8ddf99001390c55c88d34312a8ce7db6eee5f3d08a19f47e4b5fc50f90eaa55 (config rollback restores it)
platform kvm (the fleet documents')
image 5425995f5799, booted from chalkos_1.efi
VOLUME  DISK    MOUNT POINT  STATE
var     system  /var         mounted
OUTPUT    HASH          STATE
chrony    0af9b0bd41ca  rendered
hardware  e81d9a3cbe14  rendered
networkd  195ac3c4ec51  rendered
...
```

Remove the lab with [`chalklab destroy`](../reference/cli/chalklab_destroy.md) when you are done:

```console
$ chalklab destroy
removed the lab in /home/alice/.local/state/chalklab/quickstart
```

The exported variables still name the removed lab's files, so clear them before chalkctl reads
other fleet documents:

```sh
unset CHALKOSCONFIG CHALKOSFLEET
```

## What next

- [`examples/extensions`](https://github.com/chalkos-dev/chalkos/tree/main/examples/extensions) holds
  this extension beside a second one, `Rack`, whose rule reads a fact about the node.
- [How an extension fits together](index.md#how-an-extension-fits-together) shows where each part
  runs and which parts can refuse a delivery.
- [Develop and debug an extension](develop-an-extension.md) runs the checks from the fastest
  build to a node and lists the common errors.
- [Declare a config kind](declare-a-kind.md) starts the how-to pages, one task each.
- The [extension API](../reference/extension-api.md) lists every option and `chalkosLib` helper.

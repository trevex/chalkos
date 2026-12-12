---
title: "Testing"
description: "Unit, namespace, evaluation and end-to-end tests, and when to write which"
---

# Testing

chalkos has five kinds of tests: Go unit tests, tests in a network namespace or on disk image
files, Nix evaluation and build checks, image tests of what an image makes of a config, and
end-to-end tests that boot virtual machines. Each change is proved at the cheapest level that
can prove it, because the VM tests take minutes and gigabytes of memory each, and the whole suite
runs on a developer's machine. This page explains each kind, where it lives and how to run it.

## Which test to write?

Start at the top of the table and go down only when the level above cannot show the behaviour.

| Kind | Where | Proves | Cost |
| --- | --- | --- | --- |
| Go unit test | next to the code, `*_test.go` in `pkg/` and `cmd/` | logic, parsing, error paths, command output | seconds |
| Namespace or disk-image test | `pkg/install/parts_test.go`, `pkg/upgrade/lab_test.go`, the `chrony-dhcp` check | partition tables and file systems written by the real tools, a unit's command in a network namespace | seconds |
| Evaluation test | `test/nix/eval.nix`, `test/nix/kinds.nix` | the arguments of `mkImage` and `mkImages`, option defaults, assertions, what a module sets in an image, config kinds | one evaluation |
| Image test | `chalkos.tests` of a module, with golden files such as those in `examples/extensions/tests` | the files an image renders from a config, the refusals it gives and the effects a change takes; with `chalkosLib.simulation`, the runs of the image's descriptor and hooks in scenarios | one run of the image's renderers and validators, or of the engine in virtual time |
| Build check | `nix/checks/` | what an image build produces: kernel modules, sizes, the bootspec | one image build |
| Container test | `test/container/`, `nix run .#container-test` | what a node of the container platform does in Docker: its state, config apply, logs, a restart, and what chalkd refuses | one image build and a minute of Docker |
| End-to-end test | `test/e2e/` | behaviour that needs a booted node: firmware, Secure Boot, the TPM, the initrd, an install or upgrade | minutes and 2 GiB or more per VM |

## Run a subset

Run one package's Go tests, or one test of it, in the development shell. Build one flake check by
its name, with its log:

```sh
go test ./pkg/<pkg>/ -run TestX
nix build -L .#checks.x86_64-linux.<name>
```

`<pkg>` is a package below `pkg/`, `TestX` a test function's name and `<name>` a check of the
tables below. `go test ./...` from the repository's root also runs the end-to-end tests in
`test/e2e`, which boot VMs once the variables they need are set. The development shell sets those
of the firmware test.

## Go unit tests

Unit tests run with `go test` and take no privileges. Commands are tested in-process through
`NewCommand`, with their output captured. Run them in the [development shell](development.md):

```sh
go test ./pkg/... ./cmd/...
```

The `go-unit` check runs the same with `-v` in the Nix sandbox and fails when any test was
skipped or none ran, because a test skips when a tool or variable it needs is missing; a check
that passed on skipped tests would prove nothing.

The `go-lint` check fails when gofmt would change a Go file, or when go vet or staticcheck
reports a finding in `pkg/`, `cmd/` or `test/`. It compiles the end-to-end tests without running
them, so it also catches their dead code. [Development setup](development.md#format-and-lint)
shows how to run the same tools in the development shell.

### Compare output with a golden file

A test whose output is long, such as a rendered status, compares
it with a golden file through `pkg/golden`. `golden.Check` compares the output with the
file and fails with the output when they differ. `golden.JSON` turns a value into indented JSON
first. Golden files live in the package's `testdata/`, such as
`pkg/statusview/testdata/status.golden`. After a change of the output, rewrite them and review
the diff before you commit it:

```sh
go test ./pkg/statusview/ -run TestX -update
```

### Test helpers

Shared fakes and fixtures live in packages named after the package they serve, with the suffix
`test`. Use one of them before you write a fake of your own:

| Package | Stands in for | Used by |
| --- | --- | --- |
| `pkg/tool/tooltest` | the programs a `tool.Runner` runs, such as systemctl and sfdisk: records each command line and answers it by rules | `pkg/chalkd`, `pkg/install` |
| `pkg/storage/hostops/hostopstest` | `hostops.Ops`: mounts, LUKS and device-mapper volumes | `pkg/install`, `pkg/upgrade` |
| `pkg/storage/storagetest` | the sysfs, udev database and `/dev` trees a `storage.Host` reads | `pkg/chalkd`, `pkg/install` |
| `pkg/upgrade/upgradetest` | an image of random data that a UKI boots, and a partition of a disk image file | `pkg/upgrade`, `pkg/install` |
| `pkg/image/imagetest` | a small chalkos disk image: an ESP with systemd-boot and a UKI, the hash tree and the store | `pkg/chalkctl`, `pkg/chalkbuild` |
| `pkg/uki/ukitest` | a PE image with the sections of a UKI | `pkg/chalkd`, `pkg/chalkctl` |
| `pkg/ociimage/ocitest` | OCI registries served from memory, with or without credentials, and small chalkos images to push to them | `pkg/chalkctl`, `pkg/chalkbuild` |
| `pkg/secureboot/secureboottest` | TPM event logs as firmware writes them | `pkg/chalkd`, `pkg/chalkctl` |
| `pkg/pki/pkitest` | the cluster's CAs | no package's tests at present |
| `pkg/schema/schematest` | the fixture schemas of `test/fixtures`, loaded or copied | `pkg/chalkctl`, `cmd/chalkos-rules` |
| `pkg/chalkd/chalkdtest` | a test image's effects, for tests that run chalkd's server | `pkg/chalkctl`, `pkg/chalkd`, `pkg/chalkd/daemon` |
| `pkg/chalkd/rpc/rpctest` | the node API checked against the permissions of its procedures, and the arguments chalkd's commands refuse | `pkg/chalkd`, `pkg/chalkd/daemon` |
| `pkg/chalkd/renewal/renewaltest` | the waits of a `Renewal`, run in the test's synctest bubble, which hands the test each check | `pkg/chalkd` |
| `pkg/clustersecrets/secretstest` | a cluster's secrets file of the `chalktest` flavor whose materials are those its declarations declare | `pkg/chalkctl`, `pkg/chalkd`, `pkg/clustersecrets`, `pkg/sdk`, `pkg/sdk/secretsource/kube` |
| `pkg/sdk/sdktest` | a chalkd node served over TLS, in maintenance mode or normal mode with a node certificate, for the tests that dial it | `pkg/sdk`, `pkg/chalkctl` |
| `pkg/sdk/simnode` | a simulated cluster for the engine, served in the test's process: the node API, and HookService answering each hook from a script; each request and change is an event at the bubble's virtual time | `pkg/sdk/engine`, `pkg/sdk/sim` |
| `pkg/sdk/sim` | scenarios of clusters, images, runs, scripted answers, health and faults, decoded strictly from YAML or JSON, whose triggers fire at a time or an event; the engine runs each against `simnode` clusters in a synctest bubble and gives its trail, record and events | `pkg/sdk/sim/cmd`, flavor repositories' Go tests |
| `pkg/sdk/sim/cmd` | chalksim, the simulator's CLI, as a test binary: `chalksim run`, `explore` and `check` of scenario files | `chalkos.tests` simulation tests, `system.build.chalksim` |
| `pkg/sdk/deliver/delivertest` | the cluster files of a small cluster: the pool lab, whose nodes run the image test-metal, an image directory of the fixture schemas built for metal | `pkg/sdk/deliver` |
| `pkg/sdk/rotation/rotationtest` | a chalkd node that answers a rotation as chalkd does: the trust, certificate and materials it was delivered and its status, with events in order, holds that stall a node, and an in-memory `rotation.Store` that records the transitions saved and can refuse or fail a save | `pkg/sdk/rotation`, `pkg/chalkctl` |
| `pkg/lab/labtest` | the harness of the end-to-end tests: VMs with the test firmware and a TPM, labs created through chalklab, chalkctl, client certificates and connections to chalkd, an NTP server and the waits | `test/e2e`, flavor repositories' end-to-end tests |
| `pkg/console/consoletest` | the console's node: a fake client, the nodes it shows, and a terminal of 80 by 25 to compare its screen | `pkg/console` |
| `pkg/askpassword/askpasswordtest` | systemd's password requests: an `ask.*` file and the socket that records the answers | `pkg/askpassword`, `pkg/console` |
| `pkg/cli/clitest` | checks of a program's cobra command tree | `pkg/chalkctl`, `pkg/chalkbuild` |
| `pkg/golden` | expected output kept in `testdata/`, as [Compare output with a golden file](#compare-output-with-a-golden-file) describes | `pkg/statusview`, `pkg/chalkctl`, `pkg/client`, `pkg/hook` |
| `pkg/testwait` | waits on time or on I/O, as [Wait in tests](#wait-in-tests) describes | `pkg/chalkd` |
| `pkg/hook/hooktest` | a hook program run as chalkd runs it: its description, standard output, exit statuses, deadline handling and answers | `pkg/hook`, a flavor's own hook programs |

The `ci-tiers` check fails when `pkg/golden`, `pkg/testwait` or a package of `pkg/`
whose name ends in `test` has no row here.

A test of chalkd's server in `pkg/chalkd` starts from one of its fixtures, each built on the one
before. `newTestServer` returns a server in a given mode whose paths point at fixture trees, with
`vda` as the boot disk. `installedServer` is a normal-mode server of node `n1` whose STATE records
its storage section, and `configServer` one that runs the base config with a demo output and
effect. `trialServer` is `configServer` whose trial deadlines stop with the test, and
`stagedServer` is `configServer` after an upgrade without a reboot. `enrolServer` is a maintenance server with
firmware in Setup Mode or not. Each returns the server and its `tooltest.Runner`, except
`trialServer` and `enrolServer`.

## Wait in tests

A test waits for an event: no test calls `time.Sleep` to let something happen.
`pkg/testwait` gives the two ways to wait:

| Wait | Use it for | How it works |
| --- | --- | --- |
| `testwait.Bubble(t, f)` | Timers, channels and polling loops inside the test's own process. | Runs `f` in a `testing/synctest` bubble with a fake clock that starts at the real time, so certificates the test issues are valid. A sleep in the bubble costs no wall time, and `synctest.Wait` returns once every other goroutine of the bubble is blocked. |
| `testwait.Eventually(t, what, check)` | Real I/O that no fake clock reaches: servers, sockets and child processes. | Calls `check` until it holds, after 1 ms and then twice as long each time up to 100 ms. It fails the test, naming `what`, after a minute. |

Inside a bubble, `f` must not call `t.Run` or `t.Parallel`. A test with subtests starts a bubble in
each subtest's body instead.

Production code keeps no clock seams and no timing knobs for tests. Durations are constants, and a
test that needs time to pass runs in a bubble. Add a seam only when production needs it.

## Tests in a namespace or on a disk image

Some behaviour depends on the kernel or on real tools, but not on a booted node. These tests
run them in isolation:

- The install tests in `pkg/install/parts_test.go` and the upgrade tests in
  `pkg/upgrade/lab_test.go` partition a disk image file with the real sfdisk, and
  systemd-repart for an install, and stand in for the ESP's
  mount, LUKS, the TPM and the firmware's variables with directories and fakes. They stop an
  install or upgrade before each change it makes and check that the disk still boots, so they
  cover interruptions that a VM test could reach only one at a time.
- The `chrony-dhcp` check runs the `chalkos-chrony-dhcp` unit's command in a network namespace,
  with a stub of chronyc, and checks which time servers networkd learned become chrony's.

Prefer this level for anything about partitions, file systems or interfaces.

## Evaluation tests and build checks

`test/nix/eval.nix` holds evaluation tests in the form of `lib.runTests`: each `test*`
attribute has an `expr` and an `expected` value. They evaluate images with `mkImages` and check
their arguments, the images' options and assertions, and what the images set; a test that an
evaluation fails uses `builtins.tryEval`. The `eval` check fails its build with the tests that
failed, each with its expected value and its result, and `eval-kinds` does the same for
`test/nix/kinds.nix`, the tests of config kinds, outputs, effects, facts and validators, and
`release-eval` for `test/nix/release.nix`, the tests of the release images. A failed
test fails only its check, so a `nix build` of several checks still builds the others. A test
whose expression throws fails as well, but another evaluation error, such as a missing
attribute, fails the evaluation of every check. `eval.nix` and `kinds.nix` take their
helpers from `test/nix/lib.nix`: `fails`, `refuses`, `worker`, `installer`, `etcJSON` and
`hasPackage`. Here `w` is the image `worker-metal` without a flavor, which eval.nix evaluates
once:

```nix
testStateHasItsOwnPartitionType = {
  expr = w.systemd.repart.partitions."50-state".Type;
  expected = "480b7842-1236-1abb-0339-e5503b43122a";
};
```

Build checks test what an image build produces, without booting it. They live in `nix/checks/`:
`image.nix` checks an image's files, `hardening.nix` holds the checks of no shell, no exec from
writable mounts other than an image's exec paths, and the units' sandboxes with their
allow-lists, `units/` runs an image's unit scripts in namespaces, one file a check, and
`repo.nix` holds the checks of the Go code, the documentation, the workflows and the examples. `units/` also holds `image-checker`,
which boots one NixOS VM, as an image's checker needs systemd. `release.nix` holds the checks
of the release images and the SBOMs, `e2e.nix` the end-to-end checks, built with `chalkos.lib.e2eCheck` as a flavor's are, `eval.nix` the evaluation
tests, `tiers.nix` the tiers CI runs the checks in, `default.nix` the `ci-tiers` check, and
`lib.nix` what they share, with the shell functions the check scripts call: `fail`, `retry` and
`refuses`, and for the unit checks `netns`, `veth`, `forwarding`, `document` and `stub`. The
test scripts of `units/` are `writeShellApplication` scripts, so shellcheck runs on them when
they build.

| Check | What it checks |
| --- | --- |
| `kernel-modules` | An image's module tree holds its groups' modules and no others, and its out-of-tree modules as files rather than links. The tool refuses unknown modules and missing dependencies. |
| `image-size` | The test images and the installer stay within the ceilings in `nix/testing/image-sizes.nix` and hold no Python, and the fit check every image build runs refuses images that leave no room. Its measure of each image agrees with `pkg/verity`. |
| `bootspec` | An image's bootspec names the UKI on the ESP and no initrd. |
| `no-shell` | The plain image, an image without a flavor built as a release builds its images, and the release images link no `/bin/sh`, have no activation script and no shell on the system path, and build without the debug tools or `chalkos.shell.allow`, so no shell is in their systems or their initrds. The plain image's container variant builds its OCI image, whose content holds no shell, and its system has no bash `init`. |
| `no-shell-calls` | No ELF file of the plain and release images' systems and initrds imports `system`, `popen` or `wordexp` or holds `/bin/sh`, unless the allow-list in `nix/checks/hardening.nix` gives the reason it never runs a shell on a node. The images' console keymaps load with the decompression tools disabled, and their initrds carry the zlib that kbd opens for gzipped keymaps and fonts. |
| `noexec-mounts` | The plain image's writable file systems are mounted `nosuid,nodev,noexec` and its `/dev` `nosuid,noexec`. The plain image has no exec paths, and those an image's modules add in `chalkos.storage.execPaths` reach the storage generator, which mounts them. Every unit of chalkos's modules on the plain image and the installer runs programs from the store alone, unless `mayExec` in `nix/checks/hardening.nix` gives the reason it may not. |
| `unit-sandbox` | Every unit of chalkos's modules on those images has a capability bounding set short of the full one, unless `mayRunAsFullRoot` in `nix/checks/hardening.nix` gives the reason it keeps every capability. |
| `module-policy` | The KVM test image's UKI carries the module policy in its first archive, with the store's root hash, padded to its slot's size. |
| `image-checker` | An image's `chalkd check` in its sandbox on a NixOS VM, with a second store: the image's renderer and command fact run from it, a renderer's refusal comes back, the sandbox hides `/run/chalkos`, and another user reaches neither the facts socket nor the result. |
| `rules` | The images' rules compile, the outputs' checks pass the files they should and refuse broken ones, and a broken rule, effect, output or diagnostic fails its image. |
| `sbom` | The SBOMs of the KVM test image, chalkctl and chalkbuild build and are valid SPDX 2.3 and CycloneDX, with licences, as [Release images](ci.md#release-images) describes. |
| `image-tests` | The image tests of the test image, the test image with an orchestration descriptor and the examples' image pass: their outputs render the golden files, and their refusals and effects are those expected. |
| `example-extensions` | The extensions example's image builds, and `chalkctl validate` accepts its YAML, `Rack` and `Hardware` documents included, with it. |
| `quick-start` | The flake that [Quick start](../get-started/quick-start.md) shows evaluates with this checkout as its chalkos: its image, without a flavor, and its dev shell. |
| `image-contract` | An image directory describes itself and carries the schemas of its kinds. |
| `image-oci` | The test image's OCI layout: one manifest of the chalkos artifact type, whose header names the image directory's root hash and platform, whose layers are the image's parts and contract in order, whose annotations are those `metadata.json` names, and whose contract holds the directory's `metadata.json`. |
| `chrony-dhcp` | The `chalkos-chrony-dhcp` unit's command: the time servers networkd learned are chrony's when the node's `TimeSync` takes them, and none are otherwise. chrony's effect reloads the sources of a chronyd that runs alone. |
| `fixtures` | Every node of the end-to-end fixtures has config its image accepts, as `chalkctl validate` checks it. |
| `nix-lint` | The Nix files are formatted as `nix fmt` formats them, hold no unused binding or argument (deadnix) and pass statix, except for the lints `statix.toml` leaves out. |
| `module-paths` | No path of the repository holds a character `golang.org/x/mod/zip` refuses when it builds this module's zip for `go get`. |
| `security-insights` | `security-insights.yml` is valid against the schema of the OpenSSF Security Insights version it names. |
| `ci-tiers` | Every check is in exactly one tier of `nix/checks/tiers.nix`, and `.github/labels.yml` has a label for each end-to-end check and the label `ci-failure`. This page or `ci.md` names every check other than the `release-image-<name>` checks, and this page names every file of `test/e2e/*_test.go` and every test helper package of `pkg/`. See [Continuous integration](ci.md#tiers). |
| `api-generated` | The generated API code is what buf generates from the proto files. |
| `docs` | The documentation site builds strictly, the commands, config documents and Nix files its pages show are valid, and `docs/contribute/packages.md` has a row for each directory of Go code. |
| `docs-generated` | The pages generated from the code are those in the repository. |
| `deepcopy-generated` | The deepcopy code of the Kubernetes API types in `pkg/fleet/v1alpha1` is what controller-gen generates; `nix run .#generate` writes it. |
| `workflows` | The GitHub workflows pass actionlint, with shellcheck for their scripts, and the scripts of `.github/scripts` pass shellcheck and their test. |
| `renovate` | Renovate's configuration passes its validator, as [Dependencies](dependencies.md) describes. |
| `release-eval` | The evaluation tests of `test/nix/release.nix`: every release image's repository, tag, provenance and annotations, without a build. No release publishes a node image at present, so the tests have no image to check. |
| `release-image-<name>` | One release image builds, with its OCI image layout and SBOM, as [Release images](ci.md#release-images) describes. There is none while a release publishes no node image. |

## Image tests

An image test, a test of `chalkos.tests`, runs a config file through the checks chalkd runs for a
delivery, at build time and without a node: the kinds' schemas, the change rules, the validators,
every output's renderer and check, and the plan of effects. It compares the files an output
renders with golden files, the refusals with those it expects, and for a change from `before`, the
effects taken. [Test an extension](../build/test-an-extension.md) describes the fields and the
results. `cmd/chalkos-rules test` runs the tests, and `modules/node/runtime/tests.nix` declares
them and builds `chalkosTestResults` and `chalkosTests`.

chalkos's own modules carry image tests:

- `modules/node/kinds/networkd.nix` and `modules/node/time.nix` turn each file of
  `modules/node/examples/networkd` and `modules/node/examples/chrony` into a test that the
  image accepts it, renders every output and passes their checks, through
  `chalkosLib.exampleTests`.
- The test image's `Greeting` output has a test per file of `modules/testing/greeting-examples`.
- `modules/testing/orchestration.nix` gives the test image an orchestration descriptor of the
  `chalktest` flavor and an orchestration test of it, with its golden trail below
  `modules/testing/orchestration`.
- The examples' image carries the Rack and Hardware extension tests, with golden files below
  `examples/extensions/tests`.

The `image-tests` check builds `chalkosTests` of the test image, of the test image with the
orchestration descriptor and of the examples' image. A golden file that differs fails it with a
diff and a command that takes what was rendered:

```sh
nix build -L .#checks.x86_64-linux.image-tests
```

To take new golden files after a change of a renderer, read each diff, then run the command the
log prints after it, with `DIR` the golden directory, such as `examples/extensions/tests/server/hardware`.
A new test's outputs have no golden directories yet, so each output that renders files fails
with a diff against no files. Create the test's directory first, and run each command without
`rm -r DIR &&`, as there is no directory to remove.

## End-to-end tests

The end-to-end tests in `test/e2e` boot chalkos images in QEMU with OVMF, Secure Boot and a software
TPM, through the same `pkg/lab` code chalklab uses, and drive
the nodes with the real chalkctl. Most tests read the probe's facts on the serial console. A test
of a VM without a serial port reads its screen as text instead: `pkg/lab` takes QEMU's screendump
and matches each character cell against the console font that the test image loads and that
`CHALKLAB_CONSOLE_FONT` names, and it types on the VM's keyboard through QMP. Each check runs one
test or a group of them:

| Check | Test | VMs |
| --- | --- | --- |
| `e2e-image` | The test image without Secure Boot, then without its serial port and TPM; volumes on a second disk. | 1 per test |
| `e2e-secureboot` | Secure Boot refuses an unsigned image, and dm-verity a tampered store. | 1 per test |
| `e2e-install` | An install in place after the enrolment of Secure Boot keys, with a second disk. | 1 |
| `e2e-installer` | The installer installs onto a disk that holds an LVM volume group, three times. | 1 |
| `e2e-iso` | The installer's ISO, signed as chalkbuild signs it, boots, enrols Secure Boot keys and installs onto a blank disk. | 1 |
| `e2e-upgrade` | Upgrades through a mirror with credentials, a rollback, a fallback from an image that never turns healthy, and the module policy. | 1 |
| `e2e-core` | A cluster of two nodes of the `chalktest` flavor that chalklab runs: NTP, node certificate renewal, cluster CA and node issuer rotation, and revocation. | 2 |

`e2e-image` runs two tests. The first boots the unsigned test image, installs it in place and
checks the store, the root, STATE, VAR and the console's keymap and font. It then boots the node
without its serial port and its TPM: STATE asks for the recovery key on the screen, which the test
reads with the test image's console font and answers on the keyboard, and the console on tty1
answers a password request. The second test checks each volume of a layout on the system disk and
a data disk, before and after a reset.

`e2e-installer` installs under Secure Boot three times: streamed from the host with
`--wipe-disk` and cancelled while it writes slot A, refused by the image's validator once the
store is on the disk, and continued on the disk from a registry the test serves, with the node's
credentials. `e2e-upgrade` pulls each upgrade through a mirror endpoint that asks for credentials,
rolls back, takes an operator's upgrade with a pending config, and falls back from an image that
never turns healthy. Its first boot also tries, as root, to load a kernel module from outside the
image, which the test hands to the node on a disk of its own: IPE refuses it, and the node's status
shows the module policy as enforced.

`e2e-core` creates a lab of two nodes, c1 and c2, through chalklab, which installs them. Their
clocks follow the test's NTP server; each renews its node certificate with `chalkctl node renew`;
the cluster CA rotates through its phases, and the nodes refuse a client of the old cluster CA after the
finish; the node issuer rotates, and c1 refuses a node certificate of the old one; and `chalkctl node
revoke c2` has c1 refuse c2's node certificate and chalkctl refuse to renew c2, until
`chalkctl node unrevoke c2` lets it back.

A test of several phases runs them in order as subtests, and a failed phase stops the rest.

Each test lives in a file of its own in `test/e2e`; the other files hold the steps the tests
share. The `ci-tiers` check fails when a file of `test/e2e/*_test.go` has no row here:

| File | Holds | Run by |
| --- | --- | --- |
| `image_test.go`, `storage_test.go` | `TestImageBootsWithoutSecureBoot`, `TestStorageVolumes` | `e2e-image` |
| `secureboot_test.go` | `TestSecureBootRejectsUnsignedImage`, `TestVerityRejectsTamperedStore` | `e2e-secureboot` |
| `install_test.go` | `TestInstallInPlace` | `e2e-install` |
| `installer_test.go` | `TestInstallerInstallsOntoLVMDisk`, `TestInstallerISOBoots` | `e2e-installer`, `e2e-iso` |
| `upgrade_test.go` | `TestUpgrade` | `e2e-upgrade` |
| `core_test.go`, `lab_test.go` | `TestCoreCluster`, creating a lab through chalklab | `e2e-core` |
| `helpers_test.go`, `chalkd_test.go` | `TestMain`, the steps of `pkg/lab/labtest` under short names, preparing disks and images, reaching a node's chalkd | every check |
| `registry_test.go` | registries the tests serve, of chalkos images | `e2e-installer`, `e2e-upgrade` |

A VM gets 2 CPUs and 2048 MiB of memory unless its test asks for less, on a 16 GiB sparse disk.

### Keep the VM tests few and small

Every VM test adds minutes to the suite and memory to the machine that runs it, and the whole
suite runs on a developer's machine, not only in CI. Hold to these rules:

- Prove behaviour with unit, namespace, disk-image and evaluation tests first.
- Add VM coverage only for what needs a booted node: firmware, Secure Boot, the TPM, the
  initrd, systemd units, or several nodes together.
- Add assertions to an existing end-to-end test rather than a new check.
- Keep a VM's memory at what the test needs, and state the memory, CPUs and running time of a
  new or changed VM test in its change.

## Flake checks

Every check builds with `nix build`, and a change runs the checks of the parts it touches:

| Part changed | Checks |
| --- | --- |
| Go code in `pkg/` or `cmd/` | `go-unit`, `go-lint`, and the end-to-end checks covering the behaviour |
| End-to-end tests in `test/e2e` | `go-lint`, and the end-to-end checks of the changed tests |
| `api/chalkos/*/v1/*.proto` | `api-generated`, `docs-generated`, `go-unit`, `go-lint` |
| The Kubernetes API types in `pkg/fleet/v1alpha1` | `deepcopy-generated`, `go-unit`, `go-lint` |
| Command help, option descriptions | `docs-generated`, `docs` |
| Pages in `docs/` | `docs` |
| Modules in `modules/` or `lib/` | `eval`, `eval-kinds`, `image-tests`, `noexec-mounts`, `unit-sandbox`, and the build and end-to-end checks of what the module does |
| `examples/extensions` | `example-extensions`, `image-tests` |
| Kernel modules, closure, image size | `kernel-modules`, `image-size`, `bootspec`, `no-shell`, `no-shell-calls` |
| The module policy: `pkg/modulepolicy`, `modules/node/base/module-policy.nix` | `module-policy`, `kernel-modules`, `go-unit`, `e2e-upgrade` |
| Mount options, exec paths and units' sandboxes: `modules/node/base/exec-paths.nix`, `chalkosLib.internal.noExec` | `noexec-mounts`, `unit-sandbox`, `eval` |
| An image's checker: `pkg/imagecheck`, `chalkd check` | `image-checker`, `go-unit`, `go-lint`, `e2e-upgrade` |
| The node's clock: `modules/node/time.nix`, the `TimeSync` kind | `chrony-dhcp`, `eval`, `eval-kinds`, `image-tests`, `e2e-core` |
| Trust, certificates, rotations and revocation: `pkg/pki`, `pkg/clustersecrets`, `pkg/sdk/rotation`, `chalkctl rotate`, `node renew`, `node revoke` | `go-unit`, `go-lint`, `e2e-core` |
| OCI images: `pkg/ociimage`, `pkg/chalkbuild` | `go-unit`, `go-lint`, `image-oci`, `e2e-installer`, `e2e-upgrade` |
| The console: `pkg/console`, `cmd/chalkos-console` | `go-unit`, `go-lint`, `e2e-image` |
| Status: `pkg/statusview` | `go-unit`, `go-lint`, and its golden files in `testdata/` |
| A new or removed directory of Go code in `cmd/` or `pkg/` | `docs`, which wants a row in `docs/contribute/packages.md` for each directory of Go code and none for another |
| `.github/workflows` | `workflows` |
| `security-insights.yml` | `security-insights` |
| The release images: `nix/release.nix`, `version.nix` | `release-eval`, and the `release-image-<name>` checks |
| `.github/renovate.json5` | `renovate` |
| `nix/checks/tiers.nix`, `.github/labels.yml`, a new check, a new end-to-end test file or test helper package | `ci-tiers` |

Run one check, with its log:

```sh
nix build -L .#checks.x86_64-linux.e2e-upgrade
```

Run the whole suite, which needs `/dev/kvm` and a Nix builder with the `kvm` system feature for
the end-to-end checks:

```sh
nix flake check
```

## When an end-to-end test fails

A failed test keeps its VM directory, with the console log, the firmware variables, the TPM's
state and the disk overlay, and logs the directory's path and the last 200 lines of the
console. In the Nix sandbox the directory is gone once the build ends, so the console lines in
the build log are what is left; `nix log` prints that log again afterwards. To keep the
directory, run the test binary on the host: `nix build .#chalklab-e2e` builds it, and it reads
the same variables the check sets.

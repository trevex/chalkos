---
title: "Nix code"
description: "How chalkos's Nix code is laid out, what a module gets, where a new helper goes and the practices the Nix code follows"
---

# Nix code

chalkos's Nix code builds chalkos's programs and images and runs its checks. This page covers
where each part lives, what the modules hold, which arguments a chalkos NixOS module receives,
where a new helper belongs and the practices new Nix code follows.
[Architecture for developers](architecture.md) shows where the Nix and Go halves meet.

## Where Nix code lives

The repository's top level holds what chalkos is and what its users use: the Go code, `modules/`,
`lib/`, `examples/`, `docs/` and `test/`. `nix/` holds how the repository builds
and checks it.

| Path | What it holds |
| --- | --- |
| `flake.nix` | The flake's inputs and outputs. Each output is built in a file the flake imports. |
| `version.nix` | chalkos's version, the one place it is written: the flake's `lib.version`, the version of every Go program and the tag of the release images come from it. release-please changes it on a release, on the line its `x-release-please-version` comment marks. |
| `lib/` | The flake's `lib`: chalkosLib plus `mkImage`, `mkInstaller`, `mkImages` and their helpers (`default.nix`). chalkosLib (`chalkos.nix`) is a function of nixpkgs's `lib` alone, with no `pkgs` and no store paths. `mkImage` (`images.nix`) evaluates one image and `mkImages` a cluster's; their arguments are declared in `images-arguments.nix`. |
| `modules/` | The NixOS modules of the images: `node/` (every image), `platforms/`, `installer/` and `testing/`. |
| `test/nix/` | The evaluation tests, which the `eval` and `eval-kinds` checks run. |
| `nix/` | How the repository builds and checks chalkos, one entry per kind of file. |

`nix/` holds these entries:

| Path | What it holds |
| --- | --- |
| `nix/overlay/` | `default.nix`, the overlay that adds `pkgs.chalkos`, the scope of chalkos's packages, and the scope's helpers: `build-go-program.nix` (`buildGoProgram`), `go-paths.nix` (`treeGoPaths`), `trim-package.nix` (`trimPackage`) and `container-disk.nix` (`containerDisk`, the KubeVirt containerDisk of a KVM image). |
| `nix/packages/` | The scope's packages, one file each, named as the package. The overlay finds them with `lib.packagesFromDirectoryRecursive`. |
| `nix/outputs/` | The flake outputs that one file builds: `packages.nix`, `apps.nix` and `shell.nix`, the development shell. |
| `nix/release.nix` | The images a release publishes, the flake output `releaseImages`. [Continuous integration](ci.md#release-images) describes them. |
| `nix/sbom.nix`, `nix/sbom-spdx.jq` | The SBOMs of the images, which `mkImage` attaches as `sbom`, and of Go programs such as chalkctl and chalkbuild, and the conversion of bombon's CycloneDX to SPDX. The flake exports them as `lib.sbom`, so chalkos and other repositories build SBOMs through `chalkos.lib.sbom { inherit pkgs; }`, not by importing the file. |
| `nix/docs/` | The docs output: `default.nix` builds the site and the generated reference pages, `nav.py` checks the site's navigation, and `templates/` holds the openings of the options pages and the end of the extension API's. |
| `nix/checks/` | The flake's checks. `hardening.nix` holds those of the shell-free and noexec images and the units' sandboxes, with the allow-lists a new unit or package may need an entry in. |
| `nix/testing/` | The test images, their fixtures and the test environment that the checks, the apps and the development shell share. |

## What the modules and lib hold

| Directory | What it holds |
| --- | --- |
| `modules/node/` | The NixOS modules of every image: `base/` (appliance, closure, diagnostics, disk, image directory, storage, the links below `/usr`), `kinds/` (`chalkos.kinds`, `chalkos.facts`, networkd's kinds and the kinds every image accepts), `runtime/` (grants, `chalkos.outputs`, `chalkos.validators`, `chalkos.effects`, `chalkos.tests`, chalkcfg on the system path), `examples/` (the networkd and chrony examples that become image tests), and a file each for the kernel, chalkd, the console, the kernel's consoles, diagnostics, the network, time, secrets, settings, the flavor option, the orchestration descriptor and upgrades. |
| `modules/platforms/` | `metal` and `kvm`. |
| `modules/installer/` | The installer image and its ISO. |
| `modules/testing/` | The test probe, the test image's partition sizes, the test-only config kind `Greeting` with its output and effect, and the `chalktest` flavor: its hooks in `hooks.nix`, its service `chalktest-agent` with its materials, `Manifest` kind and output in `agent.nix`, and in `orchestration.nix` a descriptor with an orchestration test of it, which the `image-tests` check adds to the test image. |
| `lib/` | `mkImage`, `mkInstaller`, `mkImages` and the helpers over their result (`images.nix`); their arguments as module options (`images-arguments.nix`); and `chalkos.nix`, which builds `chalkosLib`. `chalkosLib` is the module argument of every image's modules and, beside `mkImages`, the flake's `lib`. The functions the modules share are reached through `chalkosLib.internal`: `kinds/` and `refuse.nix`. `cel.nix` is public as `chalkosLib.cel`, beside `chalkosLib.exampleTests` and `chalkosLib.sandbox.rootNoCaps`, so a flavor outside chalkos can use them. |

The shared functions in `lib/` are these:

- `kinds/`: the JSON Schema converter, the chalkcfg commands of `get`, the option types both
  recognise, and the API groups of chalkos's own kinds. It also holds the check of the kinds a
  grant, an output, a validator or an effect names, which lists every kind the image does not
  declare, Secret, and for an output or a validator the withheld kinds.
- `cel.nix`: CEL that change rules and effects share, which `chalkosLib.cel` exports.
- `refuse.nix`: `refuse`, which throws every problem a module finds in one message, and the
  phrases the messages share.

## What a module gets

Every module of an image gets these arguments in addition to NixOS's own:

- `lib`: nixpkgs's library, unchanged.
- `chalkosLib`: chalkos's library, which holds the
  [extension API](../reference/extension-api.md#chalkoslib) and `chalkosLib.internal`.
  `lib/images.nix` passes it as a special argument, so `imports` and option declarations can use
  it. Submodules do not receive it. Code inside a module, submodules included, uses the module's
  argument, the same way it uses `pkgs` and `config`. mkImage refuses a `specialArgs.chalkosLib`
  of its caller.
- `pkgs`, with `pkgs.chalkos`: chalkos's programs, its Go toolchain `pkgs.chalkos.go`, the Go
  program builder `pkgs.chalkos.buildGoProgram`, `pkgs.chalkos.treeGoPaths`, the source paths
  of the whole Go tree, and `pkgs.chalkos.trimPackage`, which copies the programs and libraries
  of a package that an image runs, without its shell scripts and without a reference to the
  original. A module that leaves part of a package out of the image uses it.
- The `specialArgs` given to mkImage or mkImages.

The flake exports the overlay that adds `pkgs.chalkos` as `overlays.default`. mkImage adds it
to an image's nixpkgs with `lib.mkBefore`, so the image's own overlays can override chalkos's
packages with `pkgs.chalkos.overrideScope`.

## Where a new helper goes

1. If it needs only `lib`, add it to chalkosLib in `lib/`, under `internal` unless extensions
   should call it.
2. If it builds a derivation that the flake or an image ships, it is a file in `nix/packages/`,
   named as the package. The overlay adds every file there to the scope, so a new package needs
   no other change. A package file takes its dependencies by name, as `callPackage` passes them.
   A file that takes an argument with the same name as a member of the scope gets that argument
   passed explicitly in `nix/overlay/default.nix`.
3. If one module uses it, put it in a file next to that module. A derivation that a module builds
   from its config is a file the module calls with `pkgs.callPackage`.

Every other file below `modules/` is a NixOS module that another module lists in its `imports`,
and it takes what it needs as module arguments. The exception is a data file that a module and a
flake output share. No module imports a file and passes it arguments by hand, and no module
imports a file of `nix/` by path. Nothing extends `lib` with `lib.extend`, because nixpkgs reserves
`lib` for its own library.

## Practices

New Nix code follows these practices:

- Every input is a flake input, with no lookup paths such as `<nixpkgs>` and no fetch without a
  hash, so a build depends on the lock file alone.
- No import from derivation, so evaluation never waits for a build.
- A package's source is a file set (`lib.fileset`) of the paths it reads, so a change elsewhere
  rebuilds no image.
- `let … in` over `rec { }`, and `inherit (x) …` over `with x;`, so every name's origin is
  visible. A few older files still use `rec` and `with`.
- Variables, module arguments and the scope's functions, such as `buildGoProgram`, are
  lowerCamelCase. Package attributes, such as `chalkos-render`, are lowercase with dashes.
- Argument sets are sorted alphabetically.
- Every option has a type and a description, plus an example when its value is not obvious.
- A module refuses bad input with `chalkosLib.internal.refuse`, which reports every problem in
  one message, rather than with a bare `throw` or `assert`.
- A part of an image that can be turned off sets its config under `lib.mkIf` of its `enable`
  option, so a disabled part leaves nothing in the image.
- chalkosLib holds no store paths. Anything that needs `pkgs` is a package in the scope.
- An evaluation test in `test/nix/` covers option behaviour, and a unit check covers a script. A VM
  test is for behaviour nothing smaller can show; [Testing](testing.md) explains the levels.

## Format and lint

`nix fmt` formats the Nix files. The `nix-lint` check fails on files nixfmt would change, on
unused bindings and arguments that deadnix finds, and on statix findings. `statix.toml` turns
off the `repeated_keys` lint and gives the reason.
[Development setup](development.md#format-and-lint) shows how to run the tools by hand.

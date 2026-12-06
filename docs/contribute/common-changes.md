---
title: "Common changes"
description: "Checklists for adding a node API method, a chalkctl command or a built-in kind, and for supporting a flavor of your own"
---

# Common changes

This page lists the steps of the changes contributors make most often. Each checklist names every
file to touch and the checks that prove the change. Run the commands in the
[development shell](development.md#enter-the-development-shell).
[Code conventions](conventions.md) gives the rules each change follows, and
[Architecture for developers](architecture.md#where-to-change-what) maps other changes to their
files.

## Add a node API method

The node API is `NodeService` in `api/chalkos/node/v1/node.proto`. A flavor's API is a service of
its own, which the flavor's repository declares and serves through its chalkd plugin; the steps
differ where noted.

1. Declare the RPC and its request and response messages in the proto file. Its comment says
   what it does, and ends with the modes and least role it is available in, such as
   `Available in normal mode to operators.` A flavor's RPC adds the flavor:
   `Available in normal mode to admins, on images with the acmedb flavor.` When the console may
   call it, add `The console may call it.`
2. Generate the Go code and the API reference page:

    ```sh
    buf generate
    ```

    This writes `pkg/api/node/v1/` and `docs/reference/api.md`.

3. Implement the handler. A node API method is a method of `*Server` in `pkg/chalkd`. A flavor's
   method belongs to its chalkd plugin.
4. Give the procedure its permission: the modes, the least role and the console's access. The
   node API's are in `permissions` in `pkg/chalkd/server.go`, and a flavor's come from its
   plugin's `Permissions`. chalkd refuses a procedure without an entry.
5. Run the permission test of the API: `TestNodeAPIPermissions` in `pkg/chalkd/server_test.go`,
   or the flavor's own. Both call `flavortest.CheckAPI`, which
   fails unless each RPC's comment and its permission agree.
6. Call the method from chalkctl. `client.Conn` embeds the generated `NodeServiceClient`, so a
   command calls `conn.<Method>`. A flavor's chalkctl plugin creates its service's client on the
   connection.
7. Add the command that uses it, as the next checklist describes, and the tests of the handler.
8. Build the checks `api-generated`, `docs-generated`, `go-unit` and `go-lint`.

## Add a chalkctl command

1. Write the command in `pkg/chalkctl`, built with `a.command`, or a flavor's command in the
   flavor's chalkctl plugin. Give it `Use`, `Short`, `Long` and `Example`. A command that
   reaches nodes registers its flags through `flavor.NodeFlags`: `Register` for the secrets file
   alone, `RegisterClient` when a client file may run it.
2. Put its long description and examples in `help.go` of the same package, beside the other
   commands' help. `TestCommandsDescribed` fails for a visible command without a short or long
   description or an example.
3. Add it to the tree: in `newCommand` in `pkg/chalkctl/chalkctl.go`, or in the flavor plugin's
   `Commands`, by the group it joins.
4. A command that takes `--config` goes into the list of `client new`'s help in
   `pkg/chalkctl/help.go`. `TestClientNewNamesClientCommands` compares the two.
5. Test it in-process with `newTestApp`, and with a chalkd that the test app's `startNode` serves
   when the command reaches a node, as the tests beside it do.
6. Regenerate the command reference and the navigation:

    ```sh
    nix run .#docgen
    ```

7. Name the command on the hand-written pages it affects, such as the
   [command cheat sheet](../reference/cheat-sheet.md).
8. Build the checks `go-unit`, `go-lint`, `docs-generated` and `docs`.

A chalklab or chalkbuild command follows the same steps in `pkg/chalklab` or `pkg/chalkbuild`.

## Add a built-in kind

A built-in kind is one every image accepts, such as `TimeSync`. A flavor's kinds live in the
flavor's modules instead.

1. Declare the kind in a file of `modules/node/kinds/builtin/`, as
   `builtin groups.<group> // { description = ...; spec = { ... }; }`, the way `time.nix` declares
   `TimeSync`. A new file goes into the imports of `modules/node/kinds/builtin/default.nix`, and a
   new API group into `groups` in `pkg/constants/constants.json`, which `lib/kinds/api.nix` and
   the Go code read.
2. Use the kind in the module of its area: an output that renders from it, an effect, or a unit
   that reads it. `modules/node/time.nix` renders chrony's sources from `TimeSync`.
3. When Go code reads the kind, translate it in `pkg/config`. Add its schema to
   `test/fixtures/kinds/builtin` and the kind to `testBuiltinSchemasMatchFixtures` in
   `test/nix/kinds.nix`, which holds the image's schema and the fixture equal.
4. Add evaluation tests to `test/nix/kinds.nix` for its defaults, rules and refusals.
5. Add image tests. Example files in `modules/node/examples/<area>/` become tests through
   `chalkos.tests = chalkosLib.exampleTests "<area>" ./examples/<area>;`. A test of
   `chalkos.tests.<name>` with `outputs` compares the rendered files with golden directories.
6. Regenerate the kinds' reference and the built-ins page with `nix run .#docgen`.
7. Build the checks `eval-kinds`, `eval`, `image-tests`, `rules` and `docs-generated`, and
   `go-unit` when Go code reads the kind.

## Support a flavor of your own

chalkos ships no flavor. A flavor lives in the repository of the distribution that builds it, such
as [chalk8s](https://github.com/chalkos-dev/chalk8s) for Kubernetes and
[chalknos](https://github.com/chalkos-dev/chalknos) for routers, which stay on chalkos v0.15 until
they are rebuilt on chalkos's coming format release. A change to chalkos that a flavor needs goes
into the generic parts the flavor builds on, so every flavor can use it.
[Flavors](internals/flavors.md) describes the plugin interfaces.

1. A flavor's modules set `chalkos.flavor = "<flavor>";`, which writes the flavor's name to
   `/etc/chalkos/flavor`, and declare its hooks and orchestration descriptor, as
   [Orchestrate a flavor](../build/orchestrate-a-flavor.md) shows. The test images' `chalktest`
   flavor in `modules/testing/hooks.nix`, with its service in `modules/testing/agent.nix`, is the
   example in this repository.
2. Its kinds take an API group of a domain the flavor's authors control, as
   [Declare a kind](../build/declare-a-kind.md) describes. `pkg/constants/constants.json` names
   only chalkos's own groups.
3. Go plugins are optional. When a flavor needs one, extend the interface it implements, in
   `pkg/sdk/flavor`, `pkg/chalkd/flavor` or `pkg/chalkctl/flavor`, with an optional interface
   that a program finds by type assertion, and document it on [Flavors](internals/flavors.md).
4. Test the change with the `acmedb` flavor of `pkg/chalkctl/thirdparty_test.go`,
   `pkg/chalkd/thirdparty_test.go` and `pkg/chalkd/daemon/flavors_test.go`, or with `chalktest`
   when it concerns hooks or the descriptor. `chalkosLib.orchestrationTest` tests a run of a
   descriptor, as [Image tests](testing.md#image-tests) describes.
5. Add a row for each new directory of Go code to [Packages and programs](packages.md).
6. Build the checks `go-unit`, `go-lint`, `docs-generated`, `docs`, `eval`, `eval-kinds` and
   `image-tests`. Extend an existing end-to-end test before you add one, as
   [Keep the VM tests few and small](testing.md#keep-the-vm-tests-few-and-small) asks.

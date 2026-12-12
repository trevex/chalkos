---
title: "Write a flavor out of tree"
description: "Build a flavor in a repository of its own: a service granted the node's certificate, hooks as thin clients of it, effects, the delivery check and the boot's health, on a stock chalkd"
---

# Write a flavor out of tree

This page is for an author who builds a distribution on chalkos in a repository of its own, such
as a database or a cluster manager. At the end the flavor runs on a stock chalkd and the stock
modules. Its long-running work is a systemd service of its own. The service talks to the same
service on the other nodes with the node's certificate, reloads when a delivery changes its
config, and keeps the boot unhealthy until it is ready. Its hooks are short programs that ask the
service. chalkd contains no code of the flavor.

The examples use the database flavor `acmedb` of the other pages, whose service `acmedb-agent`
runs one leader and replicas. The chalkos repository carries a flavor built this way, `chalktest`,
which its end-to-end tests run. [The chalktest flavor](#the-chalktest-flavor) lists its files.

## Before you begin

- You have written a hook, as [Write a hook](write-a-hook.md) shows, and know the flavor's
  module from [Images and platforms](images-and-platforms.md#add-a-flavor).
- Your flavor's nodes run the same chalkos release the flake pins.

## What a flavor is made of

Each part is an option of the flavor's NixOS module, which the flake's images import. chalkd reads
the options' results from the image when it boots and on every delivery. No part needs a change to
chalkd.

| Part | Option | Page |
| --- | --- | --- |
| the flavor's name | `chalkos.flavor` | [Images and platforms](images-and-platforms.md#add-a-flavor) |
| the service | `systemd.services.<unit>` | this page |
| its config and secrets | `systemd.services.<unit>.chalkos.kinds`, `chalkos.secrets.grantTo` | [Read config in a service](read-config.md), [Pass secrets to a service](pass-secrets.md) |
| what a delivery tells it | `chalkos.effects` | [React to changes](react-to-changes.md) |
| files derived from the config and the image | `chalkos.outputs`, `chalkos.flavorFacts` | [Render config files](render-config.md) |
| hooks | `chalkos.hooks` | [Write a hook](write-a-hook.md) |
| the check of every delivery | `chalkos.nodeHooks.deliveryCheck` | [Orchestrate a flavor](../reference/orchestration.md#the-delivery-check) |
| the boot's health | `chalkos.upgrade.healthUnits` | this page |
| node certificate renewal | `chalkos.secrets.shares`, `chalkos.nodeCertificate.renewVia` | this page |
| the service's own certificates in Status | `chalkos.certificates`, `chalkos.trusts` | this page |

## Lay out the repository

The flavor's repository is a flake that takes chalkos as an input, and a Go module that imports
the public packages of chalkos. A flavor's programs need two of them: `pkg/hook` for hook programs
and `pkg/nodetrust` for the service's TLS with other nodes.

```text
acmedb/
├── flake.nix              # chalkos as an input; mkImages with the module below
├── go.mod                 # requires github.com/chalkos-dev/chalkos
├── cmd/acmedb/            # the service and the commands its units run
├── cmd/acmedb-hooks/      # the hook program, thin clients of the service
└── modules/acmedb.nix     # the flavor's module
```

<!-- x-release-please-start-version -->
```nix title="flake.nix"
{
  inputs.chalkos.url = "github:chalkos-dev/chalkos/v0.35.1";

  outputs =
    { chalkos, ... }:
    let
      system = "x86_64-linux";
      pkgs = chalkos.inputs.nixpkgs.legacyPackages.${system};
      # buildGoModule of ./cmd/acmedb and ./cmd/acmedb-hooks.
      acmedb = pkgs.callPackage ./package.nix { };
      images = chalkos.lib.mkImages {
        bootstrapCA = ./bootstrap-ca.pem;
        images = [
          {
            name = "db-metal";
            platform = "metal";
            modules = [ (import ./modules/acmedb.nix { inherit acmedb; }) ];
          }
        ];
      };
    in
    {
      packages.${system} = { inherit (images) db-metal installer; };
      checks.${system} = chalkos.lib.testsOf images;
    };
}
```
<!-- x-release-please-end -->

## Run the flavor's service

The service is a unit of the module, sandboxed like any chalkos service. `Type = "notify"` lets the
service tell systemd when it is ready, which the boot's health check waits for.
`RuntimeDirectory` holds the socket the hooks ask, and `StateDirectory` holds what the service
keeps across boots. STATE (`/state`) belongs to chalkd.

```nix title="modules/acmedb.nix"
{ acmedb }:
{ chalkosLib, config, ... }:
{
  chalkos.flavor = "acmedb";

  systemd.services.acmedb-agent = {
    description = "acmedb agent";
    wantedBy = [ "multi-user.target" ];
    # The Member documents, as files below /run/chalkos/config.
    chalkos.kinds = [ "Member" ];
    serviceConfig = chalkosLib.sandbox.hardened // {
      RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ];
      Type = "notify";
      ExecStart = "${acmedb}/bin/acmedb agent";
      ExecReload = "${acmedb}/bin/acmedb agent reload";
      RuntimeDirectory = "acmedb";   # /run/acmedb/agent.sock
      StateDirectory = "acmedb";     # /var/lib/acmedb
      Restart = "on-failure";
    };
  };
}
```

The service signals readiness once it serves. A `STATUS=` line says what it waits for, and the
health check's message shows it:

```go title="cmd/acmedb/agent.go"
// notify sends state to systemd, as sd_notify does.
func notify(state string) error {
	conn, err := net.Dial("unixgram", os.Getenv("NOTIFY_SOCKET"))
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write([]byte(state))
	return err
}

notify("STATUS=waiting for the leader to answer")
// …
notify("READY=1")
```

## Give the service its config and secrets

A unit reads the config kinds it is granted in `chalkos.kinds`, and the materials and leaves it is
granted in `chalkos.secrets.grantTo` as systemd credentials. A kind that embeds objects of its own
apiVersion, kind and metadata, such as manifests the service applies as they are, may embed a
Secret, so the kind is withheld. Its documents reach only the units granted the kind, as
credentials `document_<Kind>.<name>.json`, and no output, validator or rule reads them.

```nix
chalkos.kinds.Bundle = {
  group = "acmedb.example.org";
  version = "v1alpha1";
  withheld = true;
  spec.objects = lib.mkOption {
    type = lib.types.listOf chalkosLib.types.embeddedObject;
    default = [ ];
    description = "Objects the agent applies as they are.";
  };
};
systemd.services.acmedb-agent.chalkos.kinds = [ "Member" "Bundle" ];
chalkos.secrets = {
  materials.clusterToken = { type = "random"; bytes = 32; };
  shares = [ { to = chalkosLib.cel "true"; key = [ "clusterToken" ]; } ];
  grantTo."acmedb-agent.service" = [ "node" "clusterToken" ];
};
```

```text
$ ls $CREDENTIALS_DIRECTORY        # inside acmedb-agent.service
document_Bundle.base.json  material_clusterToken.value  material_node.cert.pem  material_node.key.pem
```

chalkd restarts a granted unit when a delivery changes its materials, and when the node's
certificate is renewed, since a unit reads its credentials when it starts.

## Tell the service about a delivery

A delivery tells the service what changed through effects, which run after chalkd wrote the config
and swapped the rendered files in:

```nix
chalkos.effects.acmedb-agent = chalkosLib.reloadOn { kinds = [ "Member" "Bundle" ]; } [
  "acmedb-agent.service"
];
```

| Change | What tells the service |
| --- | --- |
| a document of a kind it reads | an effect on `kinds` |
| a file an output renders | an effect on `outputs` |
| a condition of the config | an effect with `when` |
| its materials or the node's certificate | chalkd restarts it; no effect needed |
| the node's trust | the files below `/run/chalkos/node` change in place |

A file the service derives from the config and from the image is an output. The image's flavor
facts are part of its store, so a renderer takes them as an argument:

```nix
chalkos.flavorFacts.engine = "17.2";
chalkos.outputs.acmedb-cluster = {
  inputs = [ "Member" ];
  render = [
    "${acmedb}/bin/acmedb" "render" "cluster"
    "--facts" "${config.environment.etc."chalkos/flavor-facts.json".source}"
  ];
};
```

## Talk to the other nodes as the node

`node` in `grantTo` gives the unit the node's certificate and key. chalkd keeps the node's public
trust in `/run/chalkos/node`, and `pkg/nodetrust` builds TLS configurations from both. They accept a
peer only as a node of the cluster that the revocation and retired lists do not refuse, and they
read the trust again at each handshake, so the service follows a rotation or a revocation without
a restart.

```go title="cmd/acmedb/peers.go"
creds := os.Getenv("CREDENTIALS_DIRECTORY")
ln, err := tls.Listen("tcp", ":7443", nodetrust.ServerConfig(nodetrust.Dir, creds))
// …
d := tls.Dialer{Config: nodetrust.ClientConfig(nodetrust.Dir, creds)}
conn, err := d.DialContext(ctx, "tcp", "10.0.0.12:7443")
```

Before its install a node holds no certificate, and `nodetrust.Credential` fails. A service that
runs in that boot as well serves no peers until chalkd restarts it with a certificate.

## Renew the node certificates within the cluster

A node renews its own certificate when it holds the cluster's node issuer with its key. The flavor
shares the node issuer with some nodes, and the other nodes renew through chalkd at an Endpoint of the
config:

```nix
chalkos.secrets.shares = [
  { to = chalkosLib.cel ''node.name in ["db-1", "db-2", "db-3"]''; key = [ "nodeIssuer" ]; }
];
chalkos.nodeCertificate.renewVia.endpoint = chalkosLib.cel "'issuers'";
```

```yaml title="cluster/issuers.yaml"
apiVersion: chalkos.dev/v1alpha1
kind: Endpoint
metadata: {name: issuers}
spec: {addresses: [10.0.0.11, 10.0.0.12, 10.0.0.13]}
```

The node that signs logs each certificate it issues:

```text
$ chalkctl logs db-1 --unit=chalkd.service
Dec 06 17:02:11 db-1 chalkd[612]: issued a node certificate for db-4
```

Without either option, `chalkctl node renew` renews the node.

## Write the hooks as clients of the service

The service holds the state and the long-lived connections. A hook program connects to the
service's socket, asks, and answers. It stays a short process with a small sandbox. `hardened`
allows Unix sockets, so the hook needs nothing more.

```go title="cmd/acmedb-hooks/main.go"
hook.Read("leader", func(ctx context.Context, _ hook.Call, _ hook.None) hook.Result[leaderFacts] {
	var f leaderFacts
	if err := agent.Ask(ctx, "/run/acmedb/agent.sock", "leader", &f); err != nil {
		return hook.Retry[leaderFacts](2*time.Second, "the agent does not answer: %v", err)
	}
	return hook.OK(f, "%s leads", f.Leader)
}),
```

A hook that needs a material itself declares it. chalkd grants the hook's transient unit the
material as it grants a service:

```nix
chalkos.hooks.rotate-token = chalkosLib.hook {
  program = hooksProgram;
  role = "admin";
  materials = [ "clusterToken" ];   # $CREDENTIALS_DIRECTORY/material_clusterToken.value
};
```

chalkd runs a write hook under the node's change lock, so no delivery changes the node while it
runs. While a delivery holds the lock, chalkd answers the call itself, and the caller tries again:

```text
$ chalkctl node hook db-2 member-remove --arg member=db-4
db-2  member-remove  RETRY  "the node is busy with a config delivery" (retry in 5s)
```

## Hold off a delivery while the service is busy

The service holds no lock of chalkd's. A delivery that must wait, such as one during a membership
change, waits on the delivery check's `RETRY`, which chalkctl repeats for up to 2 minutes. The
check asks the service, as any hook does:

```go
hook.DeliveryCheck("check-delivery", func(ctx context.Context, _ hook.Call, d hook.Delivery) hook.Result[hook.DeliveryFacts] {
	var busy string
	if err := agent.Ask(ctx, "/run/acmedb/agent.sock", "busy", &busy); err == nil && busy != "" {
		return hook.Retry[hook.DeliveryFacts](5*time.Second, "%s", busy)
	}
	return hook.OK(hook.DeliveryFacts{}, "")
}),
```

```nix
chalkos.hooks.check-delivery = chalkosLib.hook { program = hooksProgram; };
chalkos.nodeHooks.deliveryCheck = config.chalkos.hooks.check-delivery;
```

[The delivery check](../reference/orchestration.md#the-delivery-check) lists what the hook receives and
what chalkd does with each answer.

## Keep the boot unhealthy until the service is ready

`chalkos.upgrade.healthUnits` names units a boot needs active. While one is still activating, as a
notify service is until it sends `READY=1`, the health check waits. An inactive one fails the boot,
and the node falls back to the image it ran before.

```nix
chalkos.upgrade.healthUnits = [ "acmedb-agent.service" ];
```

```text
$ chalkctl upgrade db-2 --image ./result
db-2: upgrade to 5d0a19f3c2e7 failed: rolled back to 9f8e7d6c5b4a
  units the image requires are not active: acmedb-agent.service is activating ("waiting for the leader to answer")
```

## Report the service's certificates

A certificate the service keeps itself, outside the node's materials, goes in Status by its name:

```nix
chalkos.certificates.acmedb-server = {
  file = "/var/lib/acmedb/pki/server.crt";
  optional = true;   # until the agent first writes it
};
```

```text
$ chalkctl status db-1
…
certificates:
  acmedb-server  expires 2027-12-06
```

## Test the flavor

The image's build checks the module: the hook table against the hook program's description, the
delivery check's shape, the health units against the image's units, the grants against the
materials, and the outputs and rules with `chalkos.tests`.
[Test an extension](test-an-extension.md) runs those checks, and [Write a hook](write-a-hook.md#test-it)
tests the hook program. Run the service's own Go tests as any Go program's.

On nodes, `chalkctl node hook` calls each hook, and the hooks that ask the service show what it
holds:

```text
$ chalkctl node hook db-1 leader
db-1  leader  OK  "db-1 leads"
{
  "leader": "db-1"
}
```

### Run end-to-end tests on VMs

An end-to-end test boots the flavor's images in chalklab VMs and checks the cluster through
chalkctl. The Go package `pkg/lab/labtest` is the harness chalkos's own end-to-end tests use: it
creates a lab through chalklab, reaches each node's chalkd and waits for what a test checks.
`chalkos.lib.e2eCheck` defines the flake check that builds the test package and runs it with the
variables the harness reads.

The tests read their fixtures from a directory of their own: the lab, the cluster files of its
nodes and `images.json`, which maps where the cluster files expect each image to the variable
that names the image's directory:

```text
acmedb/
└── test/
    ├── e2e/
    │   └── cluster_test.go
    └── fixtures/
        ├── images.json        # {"lab/images/db-kvm": "ACMEDB_KVM_IMAGE_DIR"}
        ├── lab.json           # test-only, from chalkctl gen secrets --cluster lab --plaintext
        └── lab/
            ├── lab.yaml       # the chalklab Lab: its nodes and their cluster
            └── cluster.yaml   # the Cluster with its image at images/db-kvm, its secrets, and its nodes
```

chalklab installs a cluster's nodes with the secrets file its Cluster names, relative to the
cluster file, so `cluster.yaml` names `lab.json`:

```yaml title="test/fixtures/lab/cluster.yaml"
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: lab}
spec:
  flavor: acmedb
  images:
    db-kvm: {source: {directory: images/db-kvm}}
  secrets: {file: {path: ../lab.json}}
```

A lab of several clusters, such as the flavor's cluster beside a router cluster on one lab
network, gives each Cluster its own secrets file, and chalklab installs each node with its
cluster's, as [Labs of several clusters](labs-of-several-clusters.md) describes. Fixtures that do not hold the secrets file name `../secrets.json`, where
`labtest.Setup` links `CHALKLAB_SECRETS` in its copy of the fixtures.

The images' Bootstrap CA must be the cluster CA of `lab.json`, so chalkctl can install the nodes.
Extract it from the public half with `jq -r '.ca[0]' lab.pub.json > bootstrap-ca.pem`, which
`bootstrapCA = ./bootstrap-ca.pem;` names. The keys are public once committed: use the file for
tests alone.

The test package calls `labtest.Setup` in `TestMain` and starts the lab in each test:

```go title="test/e2e/cluster_test.go"
package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/lab/labtest"
)

var fixtures string

func TestMain(m *testing.M) {
	dir, cleanup, err := labtest.Setup()
	if err != nil {
		panic(err)
	}
	fixtures = dir
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func TestLeaderElected(t *testing.T) {
	labtest.RequireEnv(t, "CHALKLAB_CHALKLAB", "ACMEDB_KVM_IMAGE_DIR")
	dir := labtest.VMDir(t)
	l := labtest.StartLab(t, dir, "acmedb", filepath.Join(fixtures, "lab/lab.yaml"))
	clusterFile := filepath.Join(l.State, "chalkos.yaml")
	labtest.WaitFor(t, 5*time.Minute, "a leader", func() error {
		out, err := labtest.ChalkctlAt(t, nil, clusterFile, "node", "hook", "db-1", "leader")
		if err != nil || !strings.Contains(out, "OK") {
			return fmt.Errorf("no leader yet: %v", err)
		}
		return nil
	})
}
```

`labtest.ChalkctlAt` runs chalkctl with the cluster files and the secrets file, and with a node
given, at that node's address. Beside chalkctl, a test reaches a node's API directly:
`labtest.ClientCertificate` issues a client certificate of a role from the test secrets' cluster CA,
`labtest.DialNode` connects to an installed node with it, verifying the node by name, and
`labtest.WaitForNode` waits until an installed node answers.

The nodes reach the host at `10.0.2.2` on their user-mode network. `labtest.StartNTP` answers NTP
there on port 12300, which a TimeSync of the lab's nodes names, so their clocks synchronise:

```yaml
apiVersion: time.chalkos.dev/v1alpha1
kind: TimeSync
metadata: {name: time}
spec:
  dhcp: false
  servers: [{host: 10.0.2.2, nts: false, port: 12300}]
```

Do not route `10.0.2.2` through another node, as [Reach the host from the
nodes](labs-of-several-clusters.md#reach-the-host-from-the-nodes) explains. A test that needs a
listener of its own behind another node forwards a guest address of its own to it with
`chalklab create --guest-forward`, which `labtest.StartLab` passes on, and routes that address
instead:

```go
ln, _ := net.Listen("tcp", "127.0.0.1:0")
l := labtest.StartLab(t, dir, "acmedb", labFile, "--guest-forward", "10.0.2.100:8080="+ln.Addr().String())
```

The flake defines the check from the images, the Go module and the fixtures. chalklab boots
images of the `kvm` platform, so mkImages's list holds one, `db-kvm` here:

```nix title="flake.nix"
# The outputs of the flake above, with an e2e check beside the images' tests.
{
  checks.${system} = chalkos.lib.testsOf images // {
    e2e-cluster = chalkos.lib.e2eCheck {
      name = "acmedb-e2e-cluster";
      # The flavor's buildGoModule package, whose source holds ./test/e2e.
      goPackage = acmedb;
      package = "./test/e2e";
      run = "^TestLeaderElected$";
      images.ACMEDB_KVM_IMAGE_DIR = images.db-kvm;
      secrets = ./test/fixtures/lab.json;
      fixtures = ./test/fixtures;
    };
  };
}
```

`e2eCheck` takes these arguments:

| Argument | What it is |
| --- | --- |
| `name` | The check's derivation name. |
| `run` | The `-test.run` pattern of the tests to run. |
| `secrets` | The test secrets file, `CHALKLAB_SECRETS`, which `labtest.Setup` links at `secrets.json` in its copy of the fixtures unless they hold that file. |
| `package` | The package of the tests, which the check builds with `go test -c`; `./test/e2e` by default. |
| `goPackage` | The flavor's own `buildGoModule` package, whose source holds `package`: the check builds the tests from its source and vendored modules, so the flavor keeps one `vendorHash`. |
| `src`, `vendorHash` | A Go module to build the tests from in place of `goPackage`, with its own vendor hash. |
| `program` | A test program already built, as a package with `meta.mainProgram`, in place of the above. |
| `images` | Each image directory by the variable the tests read it from. |
| `fixtures` | The directory of `CHALKLAB_FIXTURES`, which `labtest.Setup` copies, linking the images where `images.json` says. |
| `tools`, `vars` | Further programs on the check's `PATH` and further variables. |
| `timeout` | The tests' `-test.timeout`, `60m` by default. |

The check needs KVM: it sets `requiredSystemFeatures = [ "kvm" ]`, and fails when a test skips or
none passes. It sets the firmware, `CHALKLAB_CHALKCTL` and `CHALKLAB_CHALKLAB` from the chalkos
release the flake pins. Run it alone:

```text
$ nix build .#checks.x86_64-linux.e2e-cluster -L
...
acmedb-e2e-cluster> --- PASS: TestLeaderElected (184.31s)
acmedb-e2e-cluster> PASS
```

Each VM takes 2 CPUs and up to 2 GiB of memory, so keep such tests few and give each lab the
fewest nodes its test needs.

## The chalktest flavor

The chalkos repository's test images carry `chalktest`, a flavor built as this page describes,
which the end-to-end tests `TestUpgrade` and `TestCoreCluster` run on VMs:

| File | What it holds |
| --- | --- |
| `modules/testing/agent.nix` | `chalktest-agent`, granted `node` and the withheld `Manifest` kind; a reload effect, `healthUnits`, `chalkos.certificates.agent`, the output `chalktest-facts` from the flavor facts, the material `chalktestToken`, the node issuer shared with `c1` and `renewVia` |
| `test/fixtures/agent` | the agent: a notify service with a Unix socket for the hooks and an mTLS listener for the other nodes' agents through `pkg/nodetrust` |
| `modules/testing/hooks.nix` | the hooks, among them the delivery check and the thin clients `agent-status` and `agent-dial`, and `material-digest` with `materials` |
| `test/fixtures/hooks/fixture` | the hook program |

## What next

- [Orchestrate a flavor](orchestrate-a-flavor.md) tells chalkctl and the controller in which order to change the
  flavor's nodes, and which hooks to call around each change.
- [Release your own images](release-your-images.md) publishes the flavor's images.
- [Pass secrets to a service](pass-secrets.md) declares the flavor's materials and leaves.

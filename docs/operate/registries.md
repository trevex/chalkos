---
title: "Registries and mirrors"
description: "Give nodes the credentials of a private registry, and pull images through a mirror"
---

# Registries and mirrors

This page is for an operator whose cluster files name an image in a registry, as
[Publish images to a registry](../build/publish-images.md) pushes one. At the end each node holds
the credentials of a private registry in its config, and pulls through a mirror before it asks the
registry itself. The examples on this page are for nodes that pull from `ghcr.io` through a mirror
on the local network. Their documents go in a file that every node gets, such as
`cluster/registry.yaml`.

A node pulls its own image at an install and at an upgrade. chalkctl sends it the image's
reference by digest, and chalkd pulls the image with the `Registry` and `Mirror` documents of its
config. chalkos's own modules read these documents for nothing else. An image whose modules run a
container runtime can render the same documents into that runtime's config, as an extension
renders any kind.

## Before you begin

You need the workstation that [Set up your workstation](workstation.md) describes, with the secrets
file `site.age`, and cluster files that names an image by `source.oci`.

chalkctl reads the image's manifest, header and contract on your workstation, through the same
`Mirror` and `Registry` documents as the node. It reads them without the values of `Secret`
documents, so it authenticates with the credentials of your docker config, also to a host whose
`Registry` has a password. The chalkos controller reads the same way, with the docker config of
its pod. The workstation needs a connection to the registry or to a mirror's endpoint, and so does
each node.

## Give the nodes the registry's credentials

A `Registry` document gives the credentials for one registry host. Its password comes from a
`Secret`:

```yaml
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
  data: {token: <token>}
```

`<token>` stands for the registry's access token. Put both documents in a file that every node
gets, such as a file in `cluster/`.

The config holds one `Registry` per host. `host` is the registry's host as the image reference
names it. chalkd matches it in any case and as image references name registries, so `docker.io`
matches `index.docker.io`. A `Registry` gives `username` and `password` together, or neither for
anonymous pulls. A public registry that serves the image anonymously needs no `Registry`.

chalkd reads the credentials from one config:

- At an upgrade, from the config the upgrade delivers. An upgrade without config, such as one
  with an operator client file, uses the config the node runs.
- At an install, from the config the install delivers, because the installer has no config of
  its own.

## Allow a registry that serves plain HTTP

chalkd pulls over HTTPS only and trusts the certificate authorities of the image's system trust
store, unless the `Registry` names a CA, as
[Verify a registry by its own CA](#verify-a-registry-by-its-own-ca) describes. A registry that
serves only plain HTTP, such as one in a lab, needs `insecure: true`:

```yaml
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: lab}
spec:
  host: registry.lab:5000
  insecure: true
```

chalkd never falls back to plain HTTP by itself, also not for a registry at a private or loopback
address such as `localhost:5000`. chalkctl's commands on the cluster and the chalkos controller
follow the same rule when they read the image. Without `insecure`, a request to such a registry
over plain HTTP fails with
`plain HTTP to <host> is refused: set insecure: true in the Registry of the host to allow it`.

`chalkbuild push`, `chalkbuild pull`, `chalkbuild copy` and `chalklab create` run on the operator's machine and read
no `Registry` or `Mirror` documents. They use the credentials of the docker config and reach a
loopback or private address over plain HTTP without a `Registry`. For a registry that asks for a
client certificate, such as a cluster's own registry, they take `--client-file`, and trust the
client file's cluster CA beside the system's roots. For a registry of another private CA, `--ca`
names the CA certificates that verify it in place of both, as
[Publish images to a registry](../build/publish-images.md#push-to-a-clusters-registry-or-a-registry-of-a-private-ca)
shows.

With `insecure`, the credentials and the image travel unencrypted, so anyone on the network path
can read the credentials. The image stays protected, because the node checks every byte against
the digests chalkctl read and against the root hash. Set `insecure` only for a registry on a
trusted network.

## Verify a registry by its own CA

A registry whose certificate chains to a CA outside the system trust store needs a `Registry` with
`ca`. A registry that asks for a client certificate needs `clientCertificate` too. The chalkos-k8s
[cluster registry](https://k8s.chalkos.dev/k8s/cluster-registry/) does both: its certificate is
issued by the cluster CA, and it serves only readers with a certificate of that CA. This `Registry`
lets the cluster's own nodes read from one of its endpoints:

```yaml
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: cp1-registry}
spec:
  host: "[fdc8:a1b2:c3d4:ff::11]:5000"
  ca: cluster
  clientCertificate: cluster
```

| Field | Value | Meaning |
| --- | --- | --- |
| `ca` | unset | The system trust store verifies the host. |
| | `cluster` | The reader's cluster CAs verify the host, and nothing else does. |
| | PEM certificates | These certificates verify the host, and nothing else does. |
| `clientCertificate` | unset | The reader presents no client certificate. |
| | `cluster` | The reader presents its certificate of its own cluster CA when the host asks for one. |

`ca` replaces the system trust store for that host. It adds nothing to it.

### Know what `cluster` means for each reader

The same documents direct every program that reads the image, and each holds a certificate of its
cluster CA:

| Reader | `ca: cluster` trusts | `clientCertificate: cluster` presents |
| --- | --- | --- |
| chalkd, at an upgrade | the cluster CAs the node trusts now, old and new during a CA rotation | the node's certificate, the current one at each TLS handshake |
| chalkd, at an install | the cluster CAs of the trust bundle the install sends | the node certificate the install sends |
| chalkctl with `--secrets` | the cluster CAs of the secrets file | an admin certificate that chalkctl issues for the run |
| chalkctl with a client file | the cluster CA of the client file | the client file's certificate |
| the chalkos controller | the Cluster's CAs, from its store | an admin certificate of the Cluster's CA |

chalkctl takes the client file from `--client` or the context of the command's cluster, as it does
to reach a node. A command without either flag, such as `chalkctl validate`, reads with the client
file when there is one. chalklab and chalkbuild read no `Registry` documents and no contexts; their
`--client-file` flag names the client file, whose cluster CA they trust, and `--ca` replaces the
CAs that verify the registry.

A node renews its certificate in place, and a pull that is running when the certificate changes
presents the new one at its next handshake.

### Trust a private CA

For a registry whose certificate chains to a CA of your own, give that CA as PEM in `ca`:

```yaml
apiVersion: oci.chalkos.dev/v1alpha1
kind: Registry
metadata: {name: internal}
spec:
  host: registry.example.internal
  ca: |
    -----BEGIN CERTIFICATE-----
    MIIB…
    -----END CERTIFICATE-----
```

`ca` holds one or more `CERTIFICATE` blocks. A PEM `ca` is copied by hand: when that CA rotates,
give the `Registry` the new CA before the registry's certificate changes. A `Registry` may set both
`ca` and `insecure: true`. `insecure` still allows plain HTTP, and `ca` verifies the host whenever
it speaks HTTPS.

`chalkctl validate` refuses a `ca` that is neither `cluster` nor PEM certificates:

```text
Registry internal: ca is clustre; give cluster, or the PEM certificates that verify the host
```

A `ca` with a `BEGIN CERTIFICATE` line whose certificates do not parse fails later, when chalkctl
reads the image or chalkd reads an upgrade's config, with `Registry "internal": ca: <reason>`.

### Expect the reader's certificate to decide

A wrong or missing `ca` fails the TLS handshake with
`x509: certificate signed by unknown authority`. A registry that needs a client certificate and
gets none either refuses the TLS handshake with `certificate required`, before any HTTP response,
or answers 401; set `clientCertificate: cluster` in its `Registry` so the reader presents its
certificate. In each case the reader passes over the source and asks the next one, as
[Expect a failing endpoint to pass the pull on](#expect-a-failing-endpoint-to-pass-the-pull-on)
describes. When the last source fails too, the error names each endpoint it passed over:

```text
the image node-metal of node cp1: Get "https://ghcr.io/v2/": dial tcp: lookup ghcr.io: no such host, after the mirror https://[fdc8:a1b2:c3d4:ff::11]:5000/v2/ghcr.io: Get "https://[fdc8:a1b2:c3d4:ff::11]:5000/v2/": tls: failed to verify certificate: x509: certificate signed by unknown authority
```

## Pull through a mirror

A `Mirror` document puts endpoints in front of one registry host:

```yaml
apiVersion: oci.chalkos.dev/v1alpha1
kind: Mirror
metadata: {name: ghcr}
spec:
  registry: ghcr.io
  endpoints: [https://mirror.lan/ghcr]
```

chalkd tries each endpoint in order, then the registry. chalkctl and the chalkos controller try
the same sources in the same order when they read the image. On an endpoint they ask for the same
repository and digest below the registry API's root, which the endpoint's path gives:

| Endpoint | API root | Manifest of `ghcr.io/example/node-metal` |
| --- | --- | --- |
| `https://mirror.lan` | `/v2` | `https://mirror.lan/v2/example/node-metal/manifests/…` |
| `https://mirror.lan/ghcr` | `/ghcr/v2` | `https://mirror.lan/ghcr/v2/example/node-metal/manifests/…` |
| `https://mirror.lan/ghcr/v2` | `/ghcr/v2` | `https://mirror.lan/ghcr/v2/example/node-metal/manifests/…` |
| `https://[fdc8:…::11]:5000/v2/ghcr.io` | `/v2/ghcr.io` | `https://[fdc8:…::11]:5000/v2/ghcr.io/example/node-metal/manifests/…` |

A path with a `v2` segment is the API root as written. Any other path is a prefix, and the API is
at `<path>/v2`. The last row is the layout of a registry that keeps the images of several hosts
below their host's name, as containerd's `override_path` reads an endpoint. The chalkos-k8s
cluster registry keeps images that way, so a `Mirror` of `ghcr.io` names its endpoints like this:

```yaml
apiVersion: oci.chalkos.dev/v1alpha1
kind: Mirror
metadata: {name: ghcr}
spec:
  registry: ghcr.io
  endpoints:
    - https://[fdc8:a1b2:c3d4:ff::11]:5000/v2/ghcr.io
    - https://[fdc8:a1b2:c3d4:ff::12]:5000/v2/ghcr.io
```

Each endpoint's host needs its own `Registry`, such as the one in
[Verify a registry by its own CA](#verify-a-registry-by-its-own-ca). The containerd `hosts.toml`
that chalkos renders for a flavor sets `override_path = true` for such an endpoint.

Each endpoint authenticates with the `Registry` of its own host, here `mirror.lan`, or
anonymously without one. The credentials of `ghcr.io` go to `ghcr.io` alone. An `https://`
endpoint is reached over HTTPS only. An `http://` endpoint needs a `Registry` of its host with
`insecure: true`, and chalkctl and chalkd refuse a config without it.

chalkd reads the `Mirror` documents from the same config as the `Registry` documents.

## Expect a failing endpoint to pass the pull on

chalkd passes over an endpoint and asks the next source when the endpoint:

- cannot be reached, refuses the connection or fails the TLS handshake;
- gives no manifest and header within 30 seconds;
- answers 401, 403, 404, 429 or a 5xx status, as a pull-through cache can when it lacks a layer;
- sends no data for two minutes after a layer starts.

The manifest comes from the first source that serves it. Each layer starts at that source and
moves on under the same rules. A source that serves bytes other than those of the pinned digest,
or a header or layer sizes other than those chalkctl sent, fails the pull at once, without asking
the next source.

When the last source fails too, the error names the source it ended at, followed by
`after the mirror <endpoint>: <error>` for each endpoint it passed over.

## Check that it worked

`chalkctl validate` checks the `Registry` and `Mirror` documents with the rest of each node's
config:

```sh
chalkctl validate
```

Then upgrade one node, as [Upgrade nodes](upgrade.md) describes:

```sh
chalkctl upgrade node1 --secrets=site.age
```

The node pulls the image with the delivered config. A run that ends with
`upgraded 1 node to <new>` pulled it. `<new>` stands for the image's name.

## If something goes wrong

- `the mirror <endpoint> is plain HTTP; set insecure: true in the Registry of <host> to allow it`:
  add a `Registry` of the endpoint's host with `insecure: true`.
- `plain HTTP to <host> is refused: set insecure: true in the Registry of the host to allow it`:
  the registry or an endpoint redirected to plain HTTP.
- The registry refuses the pull with 401 or 403: compare the `Registry`'s `host` with the host as the
  image reference names it, port included. A registry that asks for a client certificate needs
  `clientCertificate: cluster` in the `Registry` of its host.
- `x509: certificate signed by unknown authority`: the host's certificate chains to a CA that the
  `Registry`'s `ca` does not hold. Set `ca: cluster` for a registry of the cluster CA, or give the
  registry's CA as PEM.

## What next

- [Publish images to a registry](../build/publish-images.md) pushes the image and names it in the
  cluster files.
- [Ports and firewall](../reference/ports-and-firewall.md#connections-a-node-makes) lists the
  connections a node makes.
- [Config kinds](../reference/kinds.md#registry) lists every field of `Registry` and `Mirror`.

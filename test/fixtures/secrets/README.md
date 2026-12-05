# Test secrets

These keys and certificates are for the chalkos tests alone. They are public: anyone can read
them here and in any Nix store that holds the test images. Never trust them, or anything they
sign, outside the test VMs.

- `secrets.json`: a version 4 secrets file, as `chalkctl gen secrets --plaintext` and
  `chalkctl secrets sync` write it for the fleet documents of `test/fixtures/clusters`. It holds
  the OS CA and the recovery secret, and a part for each of the fixtures' clusters: `test` (the
  test images' flavor `chalktest`), `routers` (router flavor), and `lab`, `bgp` and `ha`
  (Kubernetes flavor). Each cluster has its own node CA, named after it. Each Kubernetes cluster has its own
  Kubernetes, front-proxy, etcd and kubelet serving CAs, service-account key and encryption key,
  under the names the Kubernetes images declare. `nix/testing/secrets.nix` builds the package
  `test-secrets` from it, with its public half `secrets.pub.json`.
- `secureboot/`: the Secure Boot keys PK, KEK and db with their certificates.
  `nix/testing/secureboot.nix` builds the package `test-secureboot` from them, with an OVMF
  variable store that has them enrolled.

The files are checked in so that every machine builds the same test images, and a binary cache
serves images that match the secrets beside them. `generate.sh` writes them anew; run it in the
development shell to rotate them.

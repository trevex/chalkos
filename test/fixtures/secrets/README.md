# Test secrets

These keys and certificates are for the chalkos tests alone. They are public: anyone can read
them here and in any Nix store that holds the test images. Never trust them, or anything they
sign, outside the test VMs.

- `test.json`: a version 5 secrets file, as `chalkctl gen secrets --cluster test --plaintext` and
  `chalkctl secrets sync` write it for the cluster files of `test/fixtures/clusters`. It holds
  the fixtures' cluster `test`, of the test images' flavor `chalktest`: its cluster CA, its node
  issuer, its recovery secret and the flavor's material `chalktestToken`.
  `nix/testing/secrets.nix` builds the package `test-secrets` from it, with its public half
  `test.pub.json` and `bootstrap-ca.pem`, the cluster CA the test images carry as their
  Bootstrap CA.
- `secureboot/`: the Secure Boot keys PK, KEK and db with their certificates.
  `nix/testing/secureboot.nix` builds the package `test-secureboot` from them, with an OVMF
  variable store that has them enrolled.

The files are checked in so that every machine builds the same test images, and a binary cache
serves images that match the secrets beside them. `generate.sh` writes them anew; run it in the
development shell to rotate them.

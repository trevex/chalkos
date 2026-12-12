# The source paths of the Go programs built from the whole tree, chalkctl, chalklab, the e2e tests
# and the container test, and of the go-unit and go-lint checks, besides go.mod and go.sum.
{ lib }:
[
  ../../cmd
  ../../pkg
  ../../test/container
  ../../test/e2e
  ../../test/fixtures
  # The proto files, whose RPC comments chalkd's tests hold to the permissions tables.
  (lib.fileset.fileFilter (f: f.hasExt "proto") ../../api/chalkos)
]

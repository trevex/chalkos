# chalkos-registry, the OCI registry of the Kubernetes flavor's cluster registry: distribution's
# registry handlers with the filesystem storage driver alone, behind chalkos's TLS and
# authorisation, stripped.
{ buildGoProgram }:
buildGoProgram {
  pname = "chalkos-registry";
  paths = [
    ../../cmd/chalkos-registry
    ../../pkg/registry
    # The roles of client certificates, and the OS CAs' bundle.
    ../../pkg/pki
    # The revocation list and retired names of chalkd's trust.json.
    ../../pkg/trustlists
  ];
  ldflags = [
    "-s"
    "-w"
  ];
}

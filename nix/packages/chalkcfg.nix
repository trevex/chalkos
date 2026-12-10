# chalkcfg, which prints a node's config documents. Every image carries it, so it is
# statically linked and stripped, and takes only the packages it imports.
{ buildGoProgram }:
buildGoProgram {
  pname = "chalkcfg";
  paths = [
    ../../cmd/chalkcfg
    ../../pkg/atomicfile
    ../../pkg/constants
    ../../pkg/chalkcfg
    ../../pkg/config
    ../../pkg/identity
    ../../pkg/imageref
    ../../pkg/cli
    ../../pkg/strs
    ../../pkg/jsonfile
    ../../pkg/reason
    ../../pkg/networkdschema
    ../../pkg/pki
    ../../pkg/schema
    ../../pkg/storage
  ];
  ldflags = [
    "-s"
    "-w"
  ];
}

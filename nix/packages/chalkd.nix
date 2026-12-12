# chalkd, the node agent. It takes only the packages it imports, so other Go changes do not
# rebuild the images. withTests keeps the tests in its source, for the image-checker check, which
# builds those of pkg/imagecheck.
{
  buildGoProgram,
  withTests ? false,
}:
buildGoProgram {
  pname = "chalkd";
  inherit withTests;
  paths = [
    ../../cmd/chalkd
    ../../pkg/api
    ../../pkg/arch
    ../../pkg/atomicfile
    ../../pkg/constants
    ../../pkg/containerinit
    ../../pkg/chalkd
    ../../pkg/check
    ../../pkg/client
    ../../pkg/command
    ../../pkg/config
    ../../pkg/contract
    ../../pkg/diagnostics
    ../../pkg/dns
    ../../pkg/effects
    ../../pkg/esp
    ../../pkg/facts
    ../../pkg/fencefile
    ../../pkg/fatfs
    ../../pkg/hook
    ../../pkg/identity
    ../../pkg/image
    ../../pkg/imagepart
    ../../pkg/imagecheck
    ../../pkg/install
    ../../pkg/installstate
    ../../pkg/cli
    ../../pkg/poll
    ../../pkg/strs
    ../../pkg/jsonfile
    ../../pkg/materials
    ../../pkg/flavor
    ../../pkg/modulepolicy
    ../../pkg/nodeconfig
    ../../pkg/orchestration
    ../../pkg/ociimage
    ../../pkg/outputs
    ../../pkg/pki
    ../../pkg/platform
    ../../pkg/nodetrust
    ../../pkg/trustlists
    ../../pkg/reason
    ../../pkg/repartdef
    ../../pkg/refusals
    ../../pkg/rules
    ../../pkg/networkdschema
    ../../pkg/schema
    # The flavor contract chalkd's plugins return.
    ../../pkg/imageref
    ../../pkg/secureboot
    ../../pkg/storage
    ../../pkg/storeslot
    ../../pkg/tool
    ../../pkg/uki
    ../../pkg/upgrade
    ../../pkg/verity
    ../../pkg/version
  ];
  ldflags = [
    "-s"
    "-w"
  ];
}

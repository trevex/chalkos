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
    ../../pkg/chalkd
    ../../pkg/check
    ../../pkg/client
    ../../pkg/clustersecrets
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
    ../../pkg/cli
    ../../pkg/poll
    ../../pkg/strs
    ../../pkg/jsonfile
    ../../pkg/materials
    ../../pkg/kubernetes
    ../../pkg/flavor
    ../../pkg/modulepolicy
    ../../pkg/nodeconfig
    ../../pkg/orchestration
    ../../pkg/ociimage
    ../../pkg/outputs
    ../../pkg/pki
    ../../pkg/trustlists
    ../../pkg/reason
    ../../pkg/refusals
    ../../pkg/router
    ../../pkg/rules
    ../../pkg/networkdschema
    ../../pkg/schema
    # The flavor contract and the SDK flavors chalkd's plugins return: the Kubernetes flavor's
    # image facts alone, and the router flavor, whose status reads the router's status view.
    ../../pkg/sdk/flavor
    ../../pkg/sdk/flavors/kubernetes/kubefacts
    ../../pkg/sdk/flavors/router
    ../../pkg/statusview
    ../../pkg/imageref
    ../../pkg/secureboot
    ../../pkg/storage
    ../../pkg/storeslot
    ../../pkg/frr/credentials
    ../../pkg/frr/status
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

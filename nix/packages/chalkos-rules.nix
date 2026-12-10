# chalkos-rules, which checks an image's change rules when the image is built. It runs at build
# time alone, so no image carries it.
{ buildGoProgram }:
buildGoProgram {
  pname = "chalkos-rules";
  paths = [
    ../../cmd/chalkos-rules
    ../../pkg/atomicfile
    ../../pkg/constants
    ../../pkg/check
    ../../pkg/command
    ../../pkg/config
    ../../pkg/contract
    ../../pkg/diagnostics
    ../../pkg/dns
    ../../pkg/effects
    ../../pkg/facts
    ../../pkg/hook/runner
    ../../pkg/identity
    ../../pkg/strs
    ../../pkg/jsonfile
    ../../pkg/outputs
    ../../pkg/reason
    ../../pkg/refusals
    ../../pkg/rules
    ../../pkg/networkdschema
    ../../pkg/pki
    ../../pkg/schema
    ../../pkg/imageref
    ../../pkg/storage
    ../../pkg/tool
  ];
}

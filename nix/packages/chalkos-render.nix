# chalkos-render renders chalkosLib.render.template and .documents and the built-in output
# networkd, checks the files of outputs, and runs chalkosLib.validate.jq's validators. Every image
# carries it, so it is stripped and takes the standard library and these packages alone.
{ buildGoProgram }:
buildGoProgram {
  pname = "chalkos-render";
  paths = [
    ../../cmd/chalkos-render
    ../../pkg/jsonfile
    # The built-in output networkd, and the helpers of renderers in Go.
    ../../pkg/outputs/networkd
    ../../pkg/outputs/render
    # Writes the networkd kinds' schemas, whose names it reads.
    ../../pkg/networkdschema
    # The values Nix and Go share, which the refusals read.
    ../../pkg/constants
    # The format of the refusals chalkd reads.
    ../../pkg/refusals
  ];
  ldflags = [
    "-s"
    "-w"
  ];
}

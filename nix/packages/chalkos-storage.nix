# chalkos-storage, statically linked because it runs in the initrd.
{ buildGoProgram }:
buildGoProgram {
  pname = "chalkos-storage";
  paths = [
    ../../cmd/chalkos-storage
    ../../pkg/atomicfile
    ../../pkg/constants
    ../../pkg/poll
    ../../pkg/strs
    ../../pkg/jsonfile
    ../../pkg/storage
    ../../pkg/reason
    ../../pkg/tool
  ];
  ldflags = [
    "-s"
    "-w"
  ];
}

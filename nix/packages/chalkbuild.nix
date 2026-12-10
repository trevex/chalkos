# chalkbuild, which runs no other program. The flake's package and each image's oci build it
# the same way, from the chalkos scope of the nixpkgs at hand, as they build chalkd. It takes only
# the packages it imports, so other Go changes do not rebuild the oci outputs.
{
  buildGoProgram,
}:
buildGoProgram {
  pname = "chalkbuild";
  paths = [
    ../../cmd/chalkbuild
    ../../pkg/agefile
    ../../pkg/api/node
    ../../pkg/arch
    ../../pkg/atomicfile
    ../../pkg/chalkbuild
    ../../pkg/cli
    ../../pkg/client
    ../../pkg/command
    ../../pkg/config
    ../../pkg/constants
    ../../pkg/esp
    ../../pkg/fatfs
    ../../pkg/fencefile
    ../../pkg/filecopy
    ../../pkg/identity
    ../../pkg/image
    ../../pkg/imagepart
    ../../pkg/imagepull
    ../../pkg/imageref
    ../../pkg/imagesign
    ../../pkg/install
    ../../pkg/jsonfile
    ../../pkg/modulepolicy
    ../../pkg/networkdschema
    ../../pkg/ociimage
    ../../pkg/pki
    ../../pkg/poll
    ../../pkg/reason
    ../../pkg/schema
    ../../pkg/secureboot
    ../../pkg/storage
    ../../pkg/storeslot
    ../../pkg/strs
    ../../pkg/tool
    ../../pkg/uki
    ../../pkg/upgrade
    ../../pkg/verity
    ../../pkg/version
  ];
}

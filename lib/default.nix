# chalkos's library, the flake's lib output: the helpers the images' modules get as chalkosLib,
# here built from chalkos's nixpkgs for code outside an image, the functions of images.nix, which
# build a cluster's images, e2eCheck of e2e.nix, which runs end-to-end tests in chalklab VMs, and
# chalkos's version. bombon builds each image's SBOM.
{
  nixpkgs,
  overlay,
  bombon,
}:
import ./chalkos.nix { inherit (nixpkgs) lib; }
// import ./images.nix {
  defaultNixpkgs = nixpkgs;
  inherit overlay bombon;
}
// import ./e2e.nix {
  defaultNixpkgs = nixpkgs;
  inherit overlay;
}
// {
  # chalkos's version, from version.nix, such as "0.1.0".
  version = import ../version.nix;
}

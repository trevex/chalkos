# chalkos's library, the flake's lib output: the helpers the images' modules get as chalkosLib,
# here built from chalkos's nixpkgs for code outside an image, the functions of images.nix, which
# build a cluster's images, e2eCheck of e2e.nix, which runs end-to-end tests in chalklab VMs, docs
# of docs.nix, which builds the documentation sites of chalkos and its flavors, sbom, which builds
# the SBOMs of images and Go programs, and chalkos's version.
{
  nixpkgs,
  overlay,
  bombon,
}:
let
  # The SBOM functions of nix/sbom.nix, built from pkgs: program, the CycloneDX SBOM of a Go
  # program; validate, the shell functions validate-spdx and validate-cyclonedx, which a check
  # runs with validateInputs on its PATH; and image, an image's SPDX SBOM, which mkImage attaches
  # as sbom. bombon, which only image needs, is imported lazily.
  sbom =
    { pkgs }:
    import ../nix/sbom.nix {
      inherit pkgs;
      bombon = import bombon { inherit pkgs; };
    };
in
import ./chalkos.nix { inherit (nixpkgs) lib; }
// import ./images.nix {
  defaultNixpkgs = nixpkgs;
  inherit overlay sbom;
}
// import ./e2e.nix {
  defaultNixpkgs = nixpkgs;
  inherit overlay;
}
// {
  docs = import ./docs.nix;
  inherit sbom;
  # chalkos's version, from version.nix, such as "0.1.0".
  version = import ../version.nix;
}

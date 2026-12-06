{
  description = "A chalkos lab cluster that chalklab runs on this machine";

  inputs.chalkos.url = "github:trevex/chalkos/v0.15.0"; # x-release-please-version

  outputs =
    { self, chalkos, ... }:
    let
      system = "x86_64-linux";
      pkgs = chalkos.inputs.nixpkgs.legacyPackages.${system};
      # An image of your own for both nodes, in place of the published one chalkos.yaml names;
      # cp1's Node document makes it the control plane. It carries the OS CA of secrets.pub.json,
      # the public part of the secrets chalkctl gen secrets writes, so in maintenance mode it
      # accepts only the cluster's clients.
      images = chalkos.lib.mkImages {
        osCA = ./secrets.pub.json;
        # The commit the images are built from, which chalkctl shows beside an image's root hash.
        revision = self.rev or self.dirtyRev or null;
        images = [
          {
            name = "node-kvm";
            platform = "kvm";
            modules = [ chalkos.nixosModules.kubernetes ];
          }
        ];
      };
    in
    {
      # nix build .#node-kvm -o images/node-kvm: the image where the fleet documents, chalkos.yaml,
      # point once its source names the directory.
      packages.${system}.node-kvm = images.node-kvm;

      # The image's evaluated NixOS system, whose build outputs a guide builds on its own, such as
      # the image's schemas:
      # nix build .#nixosConfigurations.node-kvm.config.system.build.chalkosSchemas
      nixosConfigurations = chalkos.lib.nixosOf images;

      # nix flake check: the image's tests, chalkos.tests.
      checks.${system} = chalkos.lib.testsOf images;

      # nix develop: chalklab and chalkctl of the chalkos this flake pins, and kubectl.
      devShells.${system}.default = pkgs.mkShellNoCC {
        packages = [
          chalkos.packages.${system}.chalklab
          chalkos.packages.${system}.chalkctl
          pkgs.kubectl
        ];
      };
    };
}

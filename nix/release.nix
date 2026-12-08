# The images a release of chalkos publishes, by the name of the repository each is pushed to below
# ghcr.io/chalkos-dev/chalkos: <repository>-<platform> for each kind of image below, on metal and KVM.
# Each is mkImage's image, with its repository and tag besides: the tag is v<version> of
# version.nix, which the images record as their tag, with the commit's revision. They carry no OS
# CA, so in maintenance mode they accept any client until they are installed, and are unsigned:
# whoever enrols Secure Boot keys signs them. Their manifests name chalkos's source, its licence
# Apache-2.0 and, as the time they were created, the commit's. A KVM image also carries its
# containerDisk, which a release pushes to <name>-disk, such as base-kvm-disk, with the same tag.
{
  self,
  lib,
}:
let
  inherit (self.lib) version;
  tag = "v${version}";
  registry = "ghcr.io/chalkos-dev/chalkos";
  platforms = [
    "metal"
    "kvm"
  ];
  # The commit's time in RFC 3339, from lastModifiedDate, which is YYYYMMDDHHMMSS in UTC.
  created =
    let
      d = builtins.substring;
      date = self.lastModifiedDate;
    in
    "${d 0 4 date}-${d 4 2 date}-${d 6 2 date}T${d 8 2 date}:${d 10 2 date}:${d 12 2 date}Z";
  annotations = {
    "org.opencontainers.image.source" = "https://github.com/chalkos-dev/chalkos";
    "org.opencontainers.image.licenses" = "Apache-2.0";
  }
  // lib.optionalAttrs (self ? lastModifiedDate) {
    "org.opencontainers.image.created" = created;
  };
  # Each kind of image, { repository; name; modules; }: the start of its repository's and of its
  # image's name, and its modules. A release publishes no node images for now.
  kinds = [ ];
  imagesOf =
    kind:
    let
      images = self.lib.mkImages {
        bootstrapCA = null;
        inherit tag;
        revision = self.rev or self.dirtyRev or null;
        modules = [ { chalkos.imageDirectory.annotations = annotations; } ];
        images = map (platform: {
          name = "${kind.name}-${platform}";
          inherit platform;
          inherit (kind) modules;
        }) platforms;
      };
    in
    map (
      platform:
      let
        name = "${kind.repository}-${platform}";
        image = images."${kind.name}-${platform}";
      in
      lib.nameValuePair name (
        image
        // {
          repository = "${registry}/${name}";
          inherit tag;
          # Its SPDX SBOM, a release's <name>.spdx.json: the image's own, named by its repository
          # and created at the commit's time.
          sbom = image.sbom.override (
            { inherit name; } // lib.optionalAttrs (self ? lastModifiedDate) { inherit created; }
          );
        }
        # A KVM image's containerDisk goes to <name>-disk with the same tag. It holds the same
        # image, so it shares the image's SBOM.
        // lib.optionalAttrs (image ? containerDisk) {
          containerDisk = image.containerDisk // {
            repository = "${registry}/${name}-disk";
            inherit tag;
          };
        }
      )
    ) platforms;
in
lib.listToAttrs (lib.concatMap imagesOf kinds)

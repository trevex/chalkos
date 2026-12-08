# Evaluation tests of the images a release publishes, nix/release.nix, and of version.nix, which
# release-please updates. Returns the tests in the form of lib.runTests, which the release-eval
# check runs.
{
  lib,
  self,
  images,
}:
let
  inherit (self.lib) version;
  tag = "v${version}";
  # Each published image by its repository's name: its image name, platform and flavor. A release
  # publishes no node images for now.
  expected = { };
  config = i: i.nixos.config;
  # The lines of each file release-please updates, an entry of its extra-files: a path or a
  # {type, path}.
  extraFiles =
    map (file: file.path or file)
      (lib.importJSON ../../release-please-config.json).packages.".".extra-files;
  extraFileLines = map (
    file: lib.splitString "\n" (builtins.readFile (../.. + "/${file}"))
  ) extraFiles;
  # The mentions of a release of chalkos a line holds: the chalkos input of a flake, a page or a
  # download of a release, and a published image by its tag.
  releaseMentions =
    line:
    map lib.head (
      lib.filter lib.isList (
        builtins.split "((github:)?chalkos-dev/chalkos/(releases/(download|tag)/)?v[0-9]+\\.[0-9]+\\.[0-9]+|ghcr\\.io/chalkos-dev/chalkos/[a-z0-9.-]+:v[0-9]+\\.[0-9]+\\.[0-9]+)" line
      )
    );
  # The pages, the README, and the files of the examples, which name releases of chalkos.
  mentionFiles =
    let
      root = toString ../..;
      textual =
        f:
        lib.any (e: lib.hasSuffix e f) [
          ".md"
          ".nix"
          ".yaml"
          ".yml"
          ".sh"
          ".json5"
          ".txt"
        ];
    in
    [ "README.md" ]
    ++ lib.filter textual (
      map (f: lib.removePrefix "${root}/" (toString f)) (
        lib.concatMap lib.filesystem.listFilesRecursive [
          ../../docs
          ../../examples
        ]
      )
    );
  # The x.y.z versions a line names.
  versions =
    line: lib.concatLists (lib.filter lib.isList (builtins.split "([0-9]+\\.[0-9]+\\.[0-9]+)" line));
in
{
  # The published images, each named after its repository below ghcr.io/chalkos-dev/chalkos and tagged
  # v<version>.
  testImages = {
    expr = lib.mapAttrs (_: i: { inherit (i) name platform flavor; }) images;
    inherit expected;
  };
  testRepositories = {
    expr = lib.mapAttrs (_: i: { inherit (i) repository tag; }) images;
    expected = lib.mapAttrs (name: _: {
      repository = "ghcr.io/chalkos-dev/chalkos/${name}";
      inherit tag;
    }) expected;
  };
  # Each KVM image's containerDisk goes to the image's repository with -disk, with the same tag, and
  # its system region is as large as the docs say; a metal image has none.
  testContainerDisks = {
    expr = lib.mapAttrs (
      _: i:
      if i ? containerDisk then
        {
          inherit (i.containerDisk) repository tag;
          derivation = lib.isString i.containerDisk.drvPath;
          inherit ((config i).chalkos.disk) systemRegionSize;
        }
      else
        null
    ) images;
    expected = lib.mapAttrs (
      name: image:
      if image.platform == "kvm" then
        {
          repository = "ghcr.io/chalkos-dev/chalkos/${name}-disk";
          inherit tag;
          derivation = true;
          # 1 MiB, the 1 GiB ESP, two slots of 3 GiB and 128 MiB, the 128 MiB STATE and 1 MiB, as
          # Run an image in KubeVirt on the Releases page names it.
          systemRegionSize = 7920943104;
        }
      else
        null
    ) expected;
  };
  # Every image and its OCI image layout evaluate to a derivation.
  testDerivations = {
    expr = lib.all (i: lib.isString i.drvPath && lib.isString i.oci.drvPath) (lib.attrValues images);
    expected = true;
  };
  # Each image's SBOM, the image's own, is named after its repository: <name>.spdx.json.
  testSBOMs = {
    expr = lib.mapAttrs (_: i: lib.substring 33 (-1) (baseNameOf i.sbom.drvPath)) images;
    expected = lib.mapAttrs (name: _: "${name}.spdx.json.drv") expected;
  };
  # The images carry no bootstrap CA and record the release's tag and the commit's revision.
  testProvenance = {
    expr = lib.mapAttrs (_: i: {
      inherit ((config i).chalkos.maintenance) bootstrapCA;
      inherit ((config i).chalkos) provenance;
    }) images;
    expected = lib.mapAttrs (_: _: {
      bootstrapCA = null;
      provenance = {
        inherit tag;
        revision = self.rev or self.dirtyRev or null;
      };
    }) expected;
  };
  # The manifests' annotations: the tag as the version, the revision, chalkos's source and
  # licence, and the commit's time in RFC 3339.
  testAnnotations = {
    expr = lib.mapAttrs (
      _: i:
      let
        a = (config i).chalkos.imageDirectory.annotations;
        created = a."org.opencontainers.image.created";
      in
      removeAttrs a [ "org.opencontainers.image.created" ]
      // {
        created = builtins.match "[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z" created != null;
      }
    ) images;
    expected = lib.mapAttrs (
      _: _:
      {
        "org.opencontainers.image.version" = tag;
        "org.opencontainers.image.source" = "https://github.com/chalkos-dev/chalkos";
        "org.opencontainers.image.licenses" = "Apache-2.0";
        created = true;
      }
      // lib.optionalAttrs (self ? rev || self ? dirtyRev) {
        "org.opencontainers.image.revision" = self.rev or self.dirtyRev;
      }
    ) expected;
  };
  # release-please's generic updater sets the version on the line its marker comment ends.
  testVersionFile = {
    expr = map (builtins.match ''"([0-9]+\.[0-9]+\.[0-9]+)" # x-release-please-version'') (
      lib.filter (lib.hasInfix "x-release-please-version") (
        lib.splitString "\n" (builtins.readFile ../../version.nix)
      )
    );
    expected = [ [ version ] ];
  };
  # Between its start and end markers the generic updater replaces every x.y.z, so a block in the
  # files it updates names no other, such as an IPv4 address.
  testVersionBlocks =
    let
      blockLines =
        lines:
        (lib.foldl'
          (
            state: line:
            if lib.hasInfix "x-release-please-start" line then
              state // { inBlock = true; }
            else if lib.hasInfix "x-release-please-end" line then
              state // { inBlock = false; }
            else if state.inBlock then
              state // { lines = state.lines ++ [ line ]; }
            else
              state
          )
          {
            inBlock = false;
            lines = [ ];
          }
          lines
        ).lines;
    in
    {
      expr = lib.unique (lib.concatMap (lines: lib.concatMap versions (blockLines lines)) extraFileLines);
      expected = [ version ];
    };
  # Every mention of a chalkos release is one release-please updates: on a line with its marker,
  # or between its start and end markers, in a file of its extra-files. A mention it does not
  # update names an old release once the next is out. The result names each other mention by its
  # file and line.
  testReleaseMentions = {
    expr = lib.concatMap (
      file:
      let
        listed = lib.elem file extraFiles;
      in
      (lib.foldl'
        (
          state: line:
          let
            n = state.n + 1;
            marked = listed && (state.inBlock || lib.hasInfix "x-release-please-version" line);
            stale = releaseMentions line;
          in
          {
            inherit n;
            inBlock =
              if lib.hasInfix "x-release-please-start" line then
                true
              else if lib.hasInfix "x-release-please-end" line then
                false
              else
                state.inBlock;
            found =
              state.found ++ lib.optional (!marked && stale != [ ]) "${file}:${toString n}: ${toString stale}";
          }
        )
        {
          n = 0;
          inBlock = false;
          found = [ ];
        }
        (lib.splitString "\n" (builtins.readFile (../.. + "/${file}")))
      ).found
    ) mentionFiles;
    expected = [ ];
  };
  # The generic updater replaces every x.y.z of a line its marker comment ends, so such a line
  # names no other, such as a dependency's version.
  testVersionLines = {
    expr = lib.unique (
      lib.concatMap versions (
        lib.filter (lib.hasInfix "x-release-please-version") (lib.concatLists extraFileLines)
      )
    );
    expected = [ version ];
  };
}

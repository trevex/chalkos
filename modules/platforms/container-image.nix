# The container platform's image, mkImage's output: image/, the directory chalkctl reads
# (metadata.json, the schemas and the contract files), and oci, the runnable OCI image as a layer
# stream for docker load. The OCI image holds the system's closure, /etc laid out as NixOS's
# setup-etc lays it out at boot, the file that names the image's store to chalkd and the mount
# points the runtime fills; chalkd container-init is its entry point. The root hash is the SHA-256
# of the system's store path: it names the image's content, as a node's dm-verity root hash does,
# and its config slot.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  name = config.chalkos.image.name;
  toplevel = config.system.build.toplevel;
  chalkd = pkgs.chalkos.chalkd;
  rootHash = builtins.hashString "sha256" (builtins.unsafeDiscardStringContext toplevel.outPath);
  # The image's root, whose /etc holds NixOS's links and .mode files; the OCI image's layer
  # copies it and applies the modes, which the store does not keep.
  rootfs = pkgs.runCommand "${name}-rootfs" { } ''
    mkdir -p $out/etc
    cp -a ${config.system.build.etc}/etc/. $out/etc/
    chmod -R u+w $out/etc
    ln -s ${config.system.build.etc}/etc $out/etc/static
    mkdir -p $out/etc/chalkos $out/etc/credstore $out/etc/credstore.encrypted
    ln -s ${toplevel} $out/etc/chalkos/system
    echo "usrhash=${rootHash}" > $out/etc/chalkos/cmdline
    # systemd mounts a machine ID of the start over the empty file.
    : > $out/etc/machine-id
    # systemd refuses to run with an empty /usr.
    mkdir -p $out/usr/lib
    ln -s ../../etc/os-release $out/usr/lib/os-release
    mkdir -p $out/state $out/var $out/run $out/tmp $out/srv $out/home $out/root $out/proc $out/sys $out/dev
    # container.nix leaves the network namespace's sysctls alone in sysctl.d; any other key is the
    # host kernel's.
    if grep -HnEv '^[[:space:]]*([#;]|$|-?net\.)' $out/etc/sysctl.d/*.conf; then
      echo "the container platform's /etc/sysctl.d sets keys outside net.*, which are its host kernel's" >&2
      exit 1
    fi
  '';
  oci = pkgs.dockerTools.streamLayeredImage {
    name = "chalkos/${name}";
    tag = builtins.substring 0 12 rootHash;
    # The root as files rather than links into the store. setup-etc copies an entry with a .mode
    # file, with that mode, and links the others; fakeroot keeps the modes, root's, for the layer.
    fakeRootCommands = ''
      cp -a ${rootfs}/. .
      chmod -R u+w .
      chmod 1777 tmp
      # systemd-tmpfiles cannot change modes on the read-only root.
      chmod 0700 etc/credstore etc/credstore.encrypted root
      find etc -name '*.mode' | while read -r m; do
        f=''${m%.mode}
        mode=$(cat "$m")
        if [ "$mode" != direct-symlink ]; then
          cp --remove-destination "$(readlink -f "$f")" "$f"
          chmod "$mode" "$f"
        fi
        # Every file of the layer is root's; an entry of another owner would lose it.
        for owner in "$f.uid" "$f.gid"; do
          if [ -e "$owner" ] && ! grep -qxE '\+0|root' "$owner"; then
            echo "/$f belongs to $(cat "$owner") rather than root, which the container image cannot keep" >&2
            exit 1
          fi
        done
        rm -f "$m" "$f.uid" "$f.gid"
      done
    '';
    config = {
      Entrypoint = [
        (lib.getExe chalkd)
        "container-init"
      ];
      Env = [ "container=docker" ];
      StopSignal = "SIGRTMIN+3";
    };
  };
  # The OCI image holds no shell: the system's check, on what the image packs besides.
  noShell = pkgs.runCommand "${name}-oci-no-shell" { } ''
    ${lib.optionalString config.system.build.chalkosShellsChecked ''
      source ${config.system.build.chalkosNoShell}
      chalkosNoShell "the container image" ${
        pkgs.closureInfo {
          rootPaths = [
            rootfs
            chalkd
          ];
        }
      }
    ''}
    touch $out
  '';
  metadata = config.system.build.chalkosMetadataWith {
    inherit name;
    args = "--arg rootHash ${rootHash}";
    rootHash = "$rootHash";
  };
in
{
  system.build.chalkosImage = lib.mkForce (
    pkgs.runCommand "${name}-image"
      {
        inherit noShell;
        inherit (config.chalkos.imageDirectory) checks;
      }
      ''
        mkdir -p $out/image
        cp ${metadata} $out/image/metadata.json
        ln -s ${config.system.build.chalkosSchemas} $out/image/schemas
        ${config.system.build.chalkosContractLinks "$out/image"}
        ln -s ${oci} $out/oci
      ''
  );
}

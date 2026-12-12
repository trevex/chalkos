# The kernel modules of an image: a filtered copy of nixpkgs's prebuilt module tree, so the
# kernel and the binary cache stay as they are. Groups name directories of the tree where they
# can, so a kernel update brings a subsystem's new drivers along; module names fill the gaps.
# The copy also holds the modules of boot.extraModulePackages, as files of its own, so it is the
# image's one module tree: the running system's, the initrd's and the one /lib/modules shows
# containers, which need no store to read it.
# Modules need no signatures: they live in the dm-verity store, whose root hash the signed UKI
# pins, and the module policy (base/module-policy.nix) lets the kernel load modules from that
# store and the initrd alone. The groups of the hardware an image may run on are declared here;
# the modules of a feature, such as the base firewall or a flavor, declare theirs and add them
# while the feature is on.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.chalkos.kernel;
  inherit (pkgs.stdenv.hostPlatform) isx86_64;
  tool = pkgs.chalkos.kernel-modules;
  full = lib.getOutput "modules" config.boot.kernelPackages.kernel;

  groups = {
    storage = {
      directories = [
        "drivers/ata"
        "drivers/nvme"
        "drivers/scsi"
        "drivers/message/fusion"
        "drivers/block"
        "drivers/md"
        "drivers/usb/storage"
        "drivers/cdrom"
        "drivers/mmc"
      ];
    };
    network = {
      directories = [
        "drivers/net/ethernet"
        "drivers/net/phy"
        "drivers/net/mdio"
        "drivers/net/pcs"
        "drivers/net/usb"
        "drivers/net/bonding"
        "drivers/net/team"
        "drivers/net/vxlan"
        "drivers/net/wireguard"
        "drivers/net/ipvlan"
        "net/8021q"
        "net/bridge"
        "net/ipv4"
        "net/ipv6"
        "net/xfrm"
        "net/key"
        "net/tls"
        # The queueing disciplines and filters of networkd's Network documents, such as CAKE.
        "net/sched"
      ];
      modules = [
        # networkd's DHCP client and chalkd's address announcements use packet sockets.
        "af_packet"
        "macvlan"
        "macvtap"
        "tun"
        "veth"
        "dummy"
        "geneve"
        "ifb"
        "vrf"
        "netconsole"
      ];
    };
    virtualisation = {
      directories = [
        "drivers/virtio"
        "drivers/hv"
        "drivers/net/hyperv"
        "drivers/net/vmxnet3"
        "drivers/xen"
        "drivers/virt"
        "drivers/misc/vmw_vmci"
        "net/vmw_vsock"
      ];
      modules = [
        "virtio_net"
        "virtio_blk"
        "virtio_scsi"
        "virtio_console"
        "virtio_rng"
        "xen_netfront"
        "xen_blkfront"
        "hv_storvsc"
        "hyperv_keyboard"
        "vmw_pvscsi"
        "qemu_fw_cfg"
        # AWS's ENA and Google's gVNIC.
        "ena"
        "gve"
      ]
      ++ lib.optionals isx86_64 [
        "ptp_kvm"
        # VMware's memory balloon and its guest clock.
        "vmw_balloon"
        "ptp_vmw"
      ];
    };
    filesystems = {
      directories = [
        "fs/ext4"
        "fs/xfs"
        "fs/btrfs"
        "fs/fat"
        "fs/nls"
        "fs/erofs"
        "fs/overlayfs"
        "fs/fuse"
        "fs/nfs"
        # CephFS and SMB, which CSI drivers mount.
        "fs/ceph"
        "fs/smb"
        "fs/isofs"
        # systemd mounts these: efivars, which chalkd writes, the ESP's automount and configfs.
        "fs/efivarfs"
        "fs/autofs"
        "fs/configfs"
      ];
      modules = [
        "ext2"
        # NFS with Kerberos.
        "rpcsec_gss_krb5"
      ];
    };
    platform = {
      directories = [
        "drivers/char/tpm"
        "drivers/char/ipmi"
        "drivers/char/hw_random"
        "drivers/watchdog"
        "drivers/edac"
        "drivers/hwmon"
        # SMBus, which watchdogs such as iTCO_wdt, IPMI over SSIF and sensors use.
        "drivers/i2c/busses"
        "drivers/acpi"
        "drivers/firmware"
        "drivers/cpufreq"
        "drivers/powercap"
        "drivers/thermal"
        "drivers/dma"
        "drivers/pci"
        "drivers/crypto"
        "crypto"
        "fs/pstore"
        # The console's keyboard.
        "drivers/hid"
        "drivers/input/keyboard"
        "drivers/input/serio"
        "drivers/usb/host"
      ]
      ++ lib.optionals isx86_64 [
        "arch/x86/crypto"
        "arch/x86/events"
        "arch/x86/kernel"
      ];
      modules = [
        "evdev"
        "input_leds"
        "i2c_dev"
      ]
      # Intel's LPC bridge, which iTCO_wdt needs.
      ++ lib.optional isx86_64 "lpc_ich";
    };
    gpu.directories = [
      "drivers/gpu"
      "drivers/accel"
      "drivers/video"
    ];
    sound.directories = [
      "sound"
      "drivers/soundwire"
    ];
    media.directories = [ "drivers/media" ];
    wireless.directories = [
      "drivers/net/wireless"
      "net/wireless"
      "net/mac80211"
      "net/rfkill"
      "drivers/bluetooth"
      "net/bluetooth"
    ];
    infiniband.directories = [ "drivers/infiniband" ];
    can.directories = [
      "drivers/net/can"
      "net/can"
    ];
    industrial.directories = [ "drivers/iio" ];
  };
  baseGroups = [
    "storage"
    "network"
    "virtualisation"
    "filesystems"
    "platform"
  ];

  # Group names as the option descriptions list them: `a`, `b` and `c`; `a` for one, and none for
  # an empty list.
  listed =
    list:
    let
      quoted = map (n: "`${n}`") list;
    in
    if lib.length quoted < 2 then
      lib.concatStrings quoted
    else
      lib.concatStringsSep ", " (lib.init quoted) + " and " + lib.last quoted;

  # A name chalkos.kernel.groups lacks fails the evaluation of the tree, which builds without
  # the system's assertions; with allModules, which filters nothing, it goes unreported.
  unknown = lib.filter (name: !cfg.groups ? ${name}) (lib.unique cfg.moduleGroups);
  selected = chalkosLib.internal.refuse (lib.optional (unknown != [ ])
    "chalkos.kernel.moduleGroups names ${lib.concatStringsSep ", " unknown}, which chalkos.kernel.groups does not declare; it declares ${lib.concatStringsSep ", " (lib.attrNames cfg.groups)}"
  ) (map (name: cfg.groups.${name}) (lib.unique cfg.moduleGroups));
  # With allModules, . is every directory of the tree.
  directories =
    if cfg.allModules then [ "." ] else lib.unique (lib.concatMap (g: g.directories or [ ]) selected);
  names =
    if cfg.allModules then
      [ ]
    else
      lib.unique (lib.concatMap (g: g.modules or [ ]) selected ++ cfg.extraModules);
  extras = config.boot.extraModulePackages;

  tree =
    pkgs.runCommand "${config.boot.kernelPackages.kernel.name}-modules-filtered"
      {
        directories = lib.concatLines directories;
        names = lib.concatLines names;
        passAsFile = [
          "directories"
          "names"
        ];
        passthru = { inherit directories names extras; };
      }
      ''
        ${lib.getExe tool} filter ${full} $out $directoriesPath $namesPath \
          ${lib.escapeShellArgs extras}
      '';

  # What the image loads by name, which the tree must hold.
  loaded = lib.unique (
    config.boot.kernelModules
    ++ config.boot.initrd.kernelModules
    ++ config.boot.initrd.availableKernelModules
  );
  check =
    pkgs.runCommand "kernel-modules-check"
      {
        loaded = lib.concatLines loaded;
        passAsFile = [ "loaded" ];
      }
      ''
        ${lib.getExe tool} check ${config.system.modulesTree} $loadedPath
        touch $out
      '';
in
{
  options.chalkos.kernel = {
    groups = lib.mkOption {
      type = lib.types.attrsOf (
        lib.types.submodule {
          options = {
            directories = lib.mkOption {
              type = lib.types.listOf lib.types.str;
              default = [ ];
              example = [ "drivers/net/ethernet" ];
              description = ''
                Directories of the kernel's module tree, relative to its `kernel/` directory,
                whose modules the group holds, with those of their subdirectories. A directory
                without modules fails the build.
              '';
            };
            modules = lib.mkOption {
              type = lib.types.listOf lib.types.str;
              default = [ ];
              example = [ "tun" ];
              description = ''
                Kernel modules the group holds besides those of its directories. A name the
                kernel does not know fails the build.
              '';
            };
          };
        }
      );
      default = { };
      description = ''
        Groups of kernel modules by name, which `chalkos.kernel.moduleGroups` selects. chalkos
        declares the groups of the hardware an image may run on and of its base software:
        ${listed (lib.attrNames groups)}. The module of a feature declares the group the feature
        needs, such as the base firewall's `firewall`, and adds it to
        `chalkos.kernel.moduleGroups` while the feature is on.
      '';
    };
    moduleGroups = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      example = [ "gpu" ];
      description = ''
        Groups of `chalkos.kernel.groups` whose modules the image carries. Every image carries
        ${listed (baseGroups ++ [ "firewall" ])}; the flavor an image runs adds the groups it
        needs, and an image's modules add to them, for example `[ "gpu" ]`; `lib.mkForce`
        replaces them. A name that `chalkos.kernel.groups` does not declare fails the
        evaluation. Modules from `boot.extraModulePackages` are always included whole, with the
        modules of the kernel they depend on.
      '';
    };
    extraModules = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "kvm_amd" ];
      description = ''
        Kernel modules the image carries besides its groups, with what they depend on. A name
        the kernel does not know fails the build.
      '';
    };
    allModules = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Carry every module of the kernel instead of the groups and names.";
    };
  };

  config = {
    chalkos.kernel.groups = groups;
    chalkos.kernel.moduleGroups = baseGroups;
    # NixOS joins the trees of the list into one of links; with the one tree, its links lead to
    # the tree's files.
    system.modulesTree = lib.mkForce [ tree ];
    # A module the image loads that its tree lacks, or one a module of the tree depends on, fails
    # the build, not the boot.
    # A container loads no module of its own.
    chalkos.imageDirectory.checks = lib.mkIf (!config.boot.isContainer) [ check ];
    system.build.chalkosKernelModules = tree;
    system.build.chalkosKernelModulesCheck = check;
  };
}

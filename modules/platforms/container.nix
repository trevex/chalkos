# The container platform: an image that runs as an OCI container on its host's kernel, for tests
# and labs, with systemd as PID 1 behind chalkd container-init. A container has no kernel,
# initrd, boot loader, udev or disk of its own: the image builds none, leaves the host's
# kernel-wide state alone, and builds a runnable OCI image (container-image.nix) in place of a
# disk image. chalkd finds the platform by /etc/chalkos/cmdline and refuses what a container
# cannot do.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  # The kernel-wide sysctls that chalkos's and NixOS's own modules set: in a container they are
  # its host's kernel's, and a privileged container would change them. NixOS's defaults yield to
  # any other value, which the assertion below then names; chalkos's own and NixOS's poweroff
  # command are set without a priority, so the platform forces them.
  nixosDefaultSysctls = [
    # NixOS's config/sysctl.nix and system/boot/systemd.nix
    "kernel.kptr_restrict"
    "vm.max_map_count"
    "fs.inotify.max_user_instances"
    "fs.inotify.max_user_watches"
    "kernel.pid_max"
  ];
  forcedSysctls = [
    # base/appliance.nix
    "fs.protected_fifos"
    "fs.protected_regular"
    "kernel.panic"
    "kernel.panic_on_oops"
    # NixOS's system/boot/shutdown.nix
    "kernel.poweroff_cmd"
  ];
  global = lib.filter (k: !lib.hasPrefix "net." k && config.boot.kernel.sysctl.${k} != null) (
    lib.attrNames config.boot.kernel.sysctl
  );
in
{
  imports = [ ./container-image.nix ];

  boot.isContainer = true;
  # nixos-init and the /etc overlay run in an initrd alone; the OCI image carries /etc built.
  system.nixos-init.enable = lib.mkForce false;
  system.etc.overlay.enable = lib.mkForce false;
  # The runtime mounts /, /run, /dev, /dev/shm and the volumes.
  fileSystems = lib.mkForce { };
  # Nodes resolve with systemd-resolved, not with the host's resolv.conf.
  networking.useHostResolvConf = lib.mkForce false;

  # No console, getty or virtual terminal: /dev/console is the container's tty, and a privileged
  # container sees the host's terminals.
  chalkos.consoles = lib.mkForce [ "console" ];
  chalkos.console.enable = lib.mkForce false;
  console.enable = false;
  services.getty.enable = false;
  services.logind.settings.Login = {
    NAutoVTs = 0;
    ReserveVT = 0;
  };
  # The host's debugfs, tracefs, configfs and fusectl, and the machine ID's commit.
  systemd.suppressedSystemUnits = [
    "sys-kernel-debug.mount"
    "sys-kernel-tracing.mount"
    "sys-kernel-config.mount"
    "sys-fs-fuse-connections.mount"
    # container-init mounts the node's machine ID from STATE over /etc/machine-id: there is none
    # to commit.
    "systemd-machine-id-commit.service"
  ];
  # The runtime owns eth0, which networkd leaves unmanaged, and containerlab adds the other links
  # after the start: no link would ever come online.
  systemd.network.wait-online.enable = false;
  # NixOS's 00-nixos.conf makes /var/empty immutable, which on a privileged container's /var
  # volume keeps the runtime from removing the volume. tmpfiles applies every h line of a path in
  # the order of the files' names, so this later file's clears the flag again.
  systemd.tmpfiles.settings.container."/var/empty".h.argument = "-i";
  # The runtime unmounts the container's file systems once systemd exits.
  systemd.shutdownRamfs.enable = false;
  # The kernel's log and its watchdogs are the host's.
  services.journald.settings.Journal.ReadKMsg = false;
  systemd.settings.Manager = {
    RuntimeWatchdogSec = "off";
    RebootWatchdogSec = "off";
    KExecWatchdogSec = "off";
  };
  # chrony serves time and never sets the host's clock or its RTC.
  services.chrony.extraFlags = [ "-x" ];
  services.chrony.enableRTCTrimming = false;

  # Only the network namespace's sysctls are the container's: container-init leaves /proc/sys/net
  # alone writable, so systemd-sysctl runs on that condition rather than its own.
  boot.kernel.sysctl =
    lib.genAttrs nixosDefaultSysctls (_: lib.mkOverride 900 null)
    // lib.genAttrs forcedSysctls (_: lib.mkForce null);
  # The sysctl.d files of systemd and NixOS besides boot.kernel.sysctl's: the core pattern and ASLR
  # entropy are the host's alone, and of systemd's defaults the network namespace's keys stay.
  # container-image.nix fails the build on a non-net.* key in any sysctl.d file.
  environment.etc."sysctl.d/50-coredump.conf".enable = false;
  environment.etc."sysctl.d/55-nixos-aslr-entropy.conf".enable = false;
  environment.etc."sysctl.d/50-default.conf".source = lib.mkForce (
    pkgs.runCommand "50-default.conf" { } ''
      grep -E '^-?net\.' ${config.systemd.package}/example/sysctl.d/50-default.conf > $out
    ''
  );
  systemd.services.systemd-sysctl.unitConfig.ConditionPathIsReadWrite = [
    ""
    "/proc/sys/net/"
  ];
  assertions = [
    {
      assertion = global == [ ];
      message = "the container platform sets net.* sysctls alone, which the container's network namespace owns; the others are its host's kernel's: set ${lib.concatStringsSep ", " global} on the host instead, or set them to null on this platform";
    }
  ];

  # NixOS's bash stage-2 init: container-init runs systemd itself.
  system.systemBuilderCommands = lib.mkAfter ''
    rm $out/init
  '';
}

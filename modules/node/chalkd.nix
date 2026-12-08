# chalkd, the node agent, and the unit that applies the node's identity and config at boot. Images
# built with a bootstrap CA carry its certificate, so chalkd in maintenance mode only accepts that
# CA's clients.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  inherit (pkgs.chalkos) chalkd;
  inherit (config.chalkos.maintenance) bootstrapCA;
  # /dev/console is the last of the kernel's consoles. tty0, the foreground terminal, and tty1 are
  # the terminal the console runs on: while it runs there, chalkd keeps off /dev/console, and the
  # console shows the fingerprint and addresses.
  consoleLast =
    lib.elem (lib.head (lib.splitString "," (lib.last config.chalkos.consoles))) [
      "tty0"
      "tty1"
    ]
    && config.chalkos.console.enable;
  output = if consoleLast then "journal" else "journal+console";
in
{
  options.chalkos.maintenance.bootstrapCA = lib.mkOption {
    type = lib.types.nullOr lib.types.path;
    default = null;
    description = ''
      The bootstrap CA the image carries, from which chalkd in maintenance mode accepts client
      certificates; null accepts any client until the node is installed. mkImage and mkInstaller
      set it, in every image and the installer, from their
      [`bootstrapCA`](mkimages.md#bootstrapca) argument, which describes the file; the image's
      build refuses a file that holds a private key.
    '';
  };

  config = {
    systemd.services.chalkos-config = {
      description = "Apply the node's config";
      wantedBy = [ "sysinit.target" ];
      # STATE is mounted by the initrd; networkd and every service that reads a credential come
      # later.
      after = [ "local-fs.target" ];
      before = [
        "sysinit.target"
        "network-pre.target"
        "systemd-networkd.service"
      ];
      wants = [ "network-pre.target" ];
      unitConfig.DefaultDependencies = false;
      serviceConfig = chalkosLib.sandbox.noExec // {
        Type = "oneshot";
        RemainAfterExit = true;
        ExecStart = "${lib.getExe chalkd} load-config";
      };
    };

    systemd.services.chalkd = {
      description = "chalkos node agent";
      wantedBy = [ "multi-user.target" ];
      after = [
        "network.target"
        "chalkos-config.service"
        # Install enrolls TPM2 keyslots. Pulling tpm2.target in would wait for a TPM on nodes
        # that have none.
        "tpm2.target"
      ];
      # chalkd is the only way to reach the node, so it never stops restarting.
      startLimitIntervalSec = 0;
      # Tools Install, ApplyConfig and ResetVolume run; repart formats with the mkfs tools, the
      # ESP of a disk the installer lays out with dosfstools.
      path = [
        config.systemd.package
        pkgs.cryptsetup
        pkgs.util-linux
        pkgs.dosfstools
        pkgs.e2fsprogs
        pkgs.xfsprogs
        pkgs.btrfs-progs
        pkgs.efibootmgr
      ];
      serviceConfig = {
        ExecStart = "${lib.getExe chalkd} serve";
        Restart = "always";
        RestartSec = 5;
        # chalkd lets the calls and changes that run end for up to 60 seconds when it stops.
        TimeoutStopSec = 90;
        # The fingerprint and addresses must reach the console in maintenance mode: through
        # /dev/console, the serial ports that chalkos-serial-log@ copies them to, or the console on
        # the screen.
        StandardOutput = output;
        StandardError = output;

        # chalkd mounts volumes the host must see, writes efivars and sets the hostname, so it gets
        # no file system or UTS namespace: no ProtectSystem, PrivateTmp, PrivateDevices,
        # ProtectHostname and the like. ProtectKernelLogs and NoExecPaths stay off too, as systemd
        # gives them a mount namespace that stops chalkd's mounts reaching the host.
        NoNewPrivileges = true;
        # cryptsetup and systemd-cryptenroll use the kernel crypto API through AF_ALG, and the
        # tools chalkd runs, such as networkctl and udevadm, talk AF_NETLINK.
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
          "AF_NETLINK"
          "AF_ALG"
        ];
        LockPersonality = true;
        RestrictRealtime = true;
        SystemCallArchitectures = "native";
        ProtectClock = true;
      };
    };

    # The image's checker: the chalkd of a node that runs another image finds it as
    # sw/bin/chalkd of this image's system and runs its `chalkd check` on config for this image
    # before this image boots.
    environment.systemPackages = [ chalkd ];

    networking.firewall.allowedTCPPorts = [ 50000 ];

    # The image carries the bootstrap CA's certificates alone; chalkd refuses any that is no CA.
    environment.etc."chalkos/bootstrap-ca.pem" = lib.mkIf (bootstrapCA != null) {
      source = pkgs.runCommand "bootstrap-ca.pem" { } ''
        if grep -q 'PRIVATE KEY' ${bootstrapCA}; then
          echo "bootstrapCA ${bootstrapCA} holds a private key; give the bootstrap CA's certificates alone" >&2
          exit 1
        fi
        if ! grep -q 'BEGIN CERTIFICATE' ${bootstrapCA}; then
          echo "bootstrapCA ${bootstrapCA} holds no PEM certificate" >&2
          exit 1
        fi
        cp ${bootstrapCA} $out
      '';
    };
  };
}

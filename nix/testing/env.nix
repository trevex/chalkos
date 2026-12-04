# Tools and variables the Go tests need, shared by the dev shell, the flake checks and the apps.
{ pkgs, self }:
let
  chalkPkgs = self.packages.${pkgs.stdenv.hostPlatform.system};
  secureboot = chalkPkgs.test-secureboot;
in
rec {
  tools = [
    # Headless, from the binary cache; the tests deny it io_uring, whose main loop loses TPM
    # emulator commands.
    pkgs.qemu_test
    pkgs.swtpm
    # sbverify and sbsign, which the signing tests check the signatures they write against.
    pkgs.sbsigntool
    # mtools and fsck.vfat, which the FAT tests check the file systems they write against, and
    # mkfs.vfat, which systemd-repart runs when the install tests lay out a disk.
    pkgs.mtools
    pkgs.dosfstools
    # veritysetup, which the verity tests check their trees against.
    pkgs.cryptsetup
    # openssl, which the module policy's signing test checks its signatures against.
    pkgs.openssl
    # sfdisk, with which the upgrade tests partition a disk image, and blkid and the file system
    # tools systemd-repart runs when the install tests lay out theirs.
    pkgs.util-linux
    pkgs.e2fsprogs
    # VM-to-VM networking, and the forwards that reach registries the tests serve.
    pkgs.vde2
    pkgs.socat
    # Interfaces for the tests of the virtual IPs, which run in a network namespace of their own.
    pkgs.iproute2
  ];

  vars = {
    CHALKLAB_OVMF_CODE = "${pkgs.OVMFFull.fd}/FV/OVMF_CODE.fd";
    CHALKLAB_OVMF_VARS = "${pkgs.OVMFFull.fd}/FV/OVMF_VARS.fd";
    CHALKLAB_OVMF_VARS_ENROLLED = "${secureboot}/OVMF_VARS.enrolled.fd";
    CHALKLAB_SB_KEYS = "${secureboot}";
    # Any valid PE binary works for the signing tests; systemd-boot is small and always available.
    CHALKOS_TEST_EFI = "${pkgs.systemd}/lib/systemd/boot/efi/systemd-bootx64.efi";
    # The install tests lay out disk images with the systemd-repart the images run; systemd itself
    # stays off the PATH.
    CHALKOS_TEST_REPART = "${pkgs.systemd}/bin/systemd-repart";
    # The install tests also lay out a disk as the test image would be installed.
    CHALKOS_TEST_IMAGE_DEFINITIONS = "${chalkPkgs.test-repart-definitions}";
    # The Kubernetes test image's secrets.json, which secretstest's declarations must equal.
    CHALKOS_TEST_KUBERNETES_SECRETS_JSON = "${chalkPkgs.test-kubernetes-secrets-json}";
    # The font of the test images' consoles, console.font of modules/testing/test-image.nix, with
    # which the e2e tests read a VM's screen.
    CHALKLAB_CONSOLE_FONT = "${pkgs.kbd}/share/consolefonts/default8x16.psfu.gz";
  };

  # The variables of every e2e test: they install nodes with the real chalkctl, from the test
  # clusters' fixtures.
  e2eVars = {
    CHALKLAB_CHALKCTL = pkgs.lib.getExe pkgs.chalkos.chalkctl;
    CHALKLAB_SECRETS = "${chalkPkgs.test-secrets}/secrets.json";
    CHALKLAB_FIXTURES = "${../../test/fixtures/clusters}";
  };

  # The variables that name the image directories the e2e tests boot.
  imageDirs = pkgs.lib.mapAttrs (_: dir: "${dir}") {
    CHALKLAB_IMAGE_DIR = chalkPkgs.test-image;
    CHALKLAB_UPGRADE_IMAGE_DIR = chalkPkgs.test-upgrade-image;
    CHALKLAB_UNHEALTHY_IMAGE_DIR = chalkPkgs.test-unhealthy-image;
    CHALKLAB_K8S_IMAGE_DIR = chalkPkgs.test-kubernetes-image;
    CHALKLAB_K8S_HA_IMAGE_DIR = chalkPkgs.test-kubernetes-ha-image;
    CHALKLAB_K8S_HA_UPGRADE_IMAGE_DIR = chalkPkgs.test-kubernetes-ha-upgrade-image;
    CHALKLAB_ROUTER_IMAGE_DIR = chalkPkgs.test-router-image;
    CHALKLAB_INSTALLER_DIR = chalkPkgs.test-installer;
    CHALKLAB_GENERIC_INSTALLER_DIR = chalkPkgs.installer;
  };

  # The variables of an e2e test: those of every Go test and every e2e test, the image
  # directories of the variables names lists, and the further variables extra.
  e2eEnv = names: extra: vars // e2eVars // pkgs.lib.getAttrs names imageDirs // extra;
}

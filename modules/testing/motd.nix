# Test-only, for the container platform's test: a config kind, an output rendered from it and a
# unit that logs it, all without a shell. chalkd restarts the unit when the output changes.
{
  chalkosLib,
  config,
  lib,
  pkgs,
  ...
}:
let
  file = "${config.chalkos.outputs.motd.dir}/motd";
in
{
  chalkos.kinds.Motd = {
    group = "motd.example.org";
    version = "v1alpha1";
    spec.message = lib.mkOption {
      type = lib.types.nonEmptyStr;
      description = "What the unit logs.";
    };
  };
  chalkos.outputs.motd = {
    inputs = [ "Motd" ];
    render = chalkosLib.render.template ./motd.tmpl;
  };
  chalkos.effects.chalktest-motd = chalkosLib.restartOn { outputs = [ "motd" ]; } [
    "chalktest-motd.service"
  ];
  systemd.services.chalktest-motd = {
    description = "Log the node's Motd";
    wantedBy = [ "multi-user.target" ];
    after = [ "chalkos-config.service" ];
    unitConfig.ConditionPathExists = file;
    serviceConfig = {
      Type = "oneshot";
      # Active after it ran, so chalkd's try-restart runs it again.
      RemainAfterExit = true;
      ExecStart = "${pkgs.coreutils}/bin/cat ${file}";
    };
  };
}

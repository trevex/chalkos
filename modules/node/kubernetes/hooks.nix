# The Kubernetes flavor's hooks, which chalkd's Kubernetes plugin serves: a node renews its node
# certificate on a control plane of its cluster through issue-node-certificate, which takes the
# node role alone; chalkctl shuts out a retired node name through revoke, which an admin calls on
# a control plane under a fence.
{
  chalkosLib,
  config,
  lib,
  ...
}:
{
  config = lib.mkIf config.chalkos.kubernetes.enable {
    chalkos.hooks.issue-node-certificate = chalkosLib.hook {
      builtin = true;
      role = "node";
    };
    chalkos.hooks.revoke = chalkosLib.hook {
      builtin = true;
      role = "admin";
    };
  };
}

# The Kubernetes flavor's managed secrets: the cluster's four CAs, the service-account key and the
# encryption key, which chalkctl generates per cluster, and the kubelet client certificate issued
# for each worker. Control-plane nodes receive every material with its key and the node CA, with
# which they renew node certificates; workers receive the certificates of the Kubernetes and kubelet
# serving CAs and their kubelet's certificate. Kubernetes reads its materials itself, so no unit is
# granted any.
{
  chalkosLib,
  config,
  lib,
  ...
}:
let
  inherit (chalkosLib) cel;
  ca = commonName: {
    type = "x509-ca";
    subject.commonName = commonName;
    lifetime = "10y";
    group = "cas";
  };
in
{
  config = lib.mkIf config.chalkos.kubernetes.enable {
    chalkos.secrets = {
      materials = {
        ca = ca "kubernetes";
        frontProxyCA = ca "front-proxy-ca";
        etcdCA = ca "etcd-ca";
        kubeletServingCA = ca "kubelet-serving-ca";
        serviceAccountKey = {
          type = "signing-key";
          algorithm = "ecdsa-p256";
        };
        encryptionKey = {
          type = "named-symmetric-key";
          bytes = 32;
          nameTemplate = "chalkos-{time}";
        };
      };
      leaves.kubeletClient = {
        from = "ca";
        subject = {
          commonName = cel "'system:node:' + node.name";
          organizations = [ "system:nodes" ];
        };
        usages = [ "client" ];
        lifetime = "1y";
      };
      shares = [
        {
          to = cel "role.coordinator";
          key = [
            "ca"
            "frontProxyCA"
            "etcdCA"
            "kubeletServingCA"
            "serviceAccountKey"
            "encryptionKey"
            "nodeCA"
          ];
        }
        {
          to = cel "!role.coordinator";
          trust = [
            "ca"
            "kubeletServingCA"
          ];
          leaves = [ "kubeletClient" ];
        }
      ];
    };
  };
}

package kubernetes

// Exported for the external tests, which import chalkd's Kubernetes plugin, through the fixtures
// of node_test.go and image_test.go, and so can't live in this package.
var EtcdMemberRefusal = etcdMemberRefusal

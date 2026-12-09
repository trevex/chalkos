// Package kube keeps a cluster's runs in Kubernetes, for the chalkos controller and any other
// executor that shares both: the run record in the Cluster's status.run, through RunStore, and the
// cluster's Lease of coordination.k8s.io, chalkos-cluster-<cluster> in the Cluster's namespace,
// through Lease. The record holds the fencing token; the Lease says who may run. chalkctl does not
// take the Lease yet.
package kube

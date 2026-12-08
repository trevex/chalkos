// Package runsetup is the setup of a run on a cluster's nodes that chalkctl and the chalkos
// controller share: calls that name the node, the token a run takes and what taking it found,
// the cluster's pending revocations, the trust bundle pushed to the nodes or given to those that
// missed it, and the renewer of node certificates. It reports what it finds through callbacks.
package runsetup

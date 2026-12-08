// Package rotation runs the rotations of a cluster's secrets on its nodes, one bounded step per
// call: the driver behind chalkctl rotate and a Cluster API provider's rotations. A Store keeps the
// secrets and the rotation they record, and the caller passes the nodes on every call. The driver
// runs the cluster CA's and the node issuer's rotations itself, since every node takes part in
// them; a material or group rotates as the flavor's descriptor declares it, through the flavor's
// hooks, or generically without a declaration. It asks the flavors its caller passes for the nodes
// that hold the node issuer, and leaves out the nodes the secrets' lists revoke or retire. It names
// no flavor.
package rotation

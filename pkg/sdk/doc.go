// Package sdk is what chalkctl and other clients of chalkd share: admin credentials from a
// cluster's secrets, connections to nodes in maintenance mode and in normal mode, the contract of
// an image, the check of a node's config against it, as the node would check it, and the expiry
// of a cluster's CAs.
//
// A flavor takes part through a flavor.Flavor, which a caller passes in a flavor.Set to the
// functions that ask flavors; the package names no flavor itself. Its optional parts are the
// interfaces of pkg/sdk/flavor. The flavors' own parts live in pkg/sdk/flavors/<flavor>.
package sdk

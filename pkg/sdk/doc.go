// Package sdk is what chalkctl and other clients of chalkd share: admin credentials from a
// cluster's secrets, connections to nodes in maintenance mode and in normal mode, the contract of
// an image, the check of a node's config against it, as the node would check it, and the expiry
// of a cluster's CAs.
//
// A flavor takes part through a Flavor, which a caller passes to the functions that ask flavors;
// the package names no flavor itself. A Flavor adds what it does through optional interfaces: the
// facts its images carry, the validators it links, the documents a node gets, the payloads it
// issues and `CAs` for the CAs it holds. The flavors' own parts live in pkg/sdk/flavors/<flavor>.
package sdk

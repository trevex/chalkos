// Package deliver is the front end of config deliveries and upgrades that chalkctl and the
// chalkos controller share. It reads a cluster's fleet documents once per node (each node's
// config and the contract of its image), compares a node's config with the one it runs, runs the
// preflight checks of a delivery, and prepares each node's request for the engine: Front for a
// delivery of config, Upgrade for an upgrade to the fleet documents' images. ClusterDeclarations
// reads the materials a cluster's images declare, which its secrets are generated from. It reports
// what it does through callbacks, so a command prints it and a controller records it.
package deliver

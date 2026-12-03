package kubernetes

import (
	"github.com/trevex/chalkos/pkg/constants"
	"github.com/trevex/chalkos/pkg/reason"
)

// Group is the Kubernetes flavor's API group, the domain of its reasons.
var Group = constants.Groups["kubernetes"]

// The Kubernetes flavor's reasons.
var (
	// ReasonRevokedListFull: the revoked nodes' list has no room for another node.
	ReasonRevokedListFull = reason.Reason{Domain: Group, Name: "REVOKED_LIST_FULL"}
	// ReasonBootstrappedAlready: the node is an etcd member of a cluster already.
	ReasonBootstrappedAlready = reason.Reason{Domain: Group, Name: "BOOTSTRAPPED_ALREADY"}
)

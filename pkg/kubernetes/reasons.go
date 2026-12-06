package kubernetes

import (
	"github.com/trevex/chalkos/pkg/constants"
	"github.com/trevex/chalkos/pkg/reason"
)

// Group is the Kubernetes flavor's API group, the domain of its reasons.
var Group = constants.Groups["kubernetes"]

// The Kubernetes flavor's reasons.
var (
	// ReasonRevokedListFull: the retired names' list has no room for another name.
	ReasonRevokedListFull = reason.Reason{Domain: Group, Name: "REVOKED_LIST_FULL"}
	// ReasonBootstrappedAlready: the node is an etcd member of a cluster already.
	ReasonBootstrappedAlready = reason.Reason{Domain: Group, Name: "BOOTSTRAPPED_ALREADY"}
	// ReasonNotAControlPlane: the node signs no node certificates; control planes do.
	ReasonNotAControlPlane = reason.Reason{Domain: Group, Name: "NOT_A_CONTROL_PLANE"}
	// ReasonNotIssuable: the node's trust says no certificate is issued for the name now.
	ReasonNotIssuable = reason.Reason{Domain: Group, Name: "NOT_ISSUABLE"}
	// ReasonBadCertificateRequest: the certificate request is malformed, unsigned or for a key
	// other than ECDSA P-256.
	ReasonBadCertificateRequest = reason.Reason{Domain: Group, Name: "BAD_CERTIFICATE_REQUEST"}
	// ReasonBadNodeName: the name is no Kubernetes node name, which no node could register as.
	ReasonBadNodeName = reason.Reason{Domain: Group, Name: "BAD_NODE_NAME"}
)

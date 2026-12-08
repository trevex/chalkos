package client

// The names chalkd's status gives the certificates and the trusted values it reports, in
// CertificateStatus.name and TrustStatus.name. Clients find an entry by these names; each
// flavor names its own certificates.
const (
	// NameNode is the node's own certificate, which chalkd serves with.
	NameNode = "node"
	// NameClusterCA is a CA of the node's cluster, which issues the node issuers and client
	// certificates.
	NameClusterCA = "cluster CA"
	// NameNodeIssuer is a CA of the cluster that issues node certificates, which control planes
	// renew them with.
	NameNodeIssuer = "node issuer"
)

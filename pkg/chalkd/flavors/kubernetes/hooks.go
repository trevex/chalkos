package kubernetes

import (
	"context"
	"slices"
	"time"

	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/hook"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/reason"
)

// IssueNodeCertificateHook is the built-in hook through which a node renews its node certificate
// on a control plane of its cluster.
const IssueNodeCertificateHook = "issue-node-certificate"

// issueRetry is when a node asks again after a renewal that failed for a reason of the control
// plane's own, such as an unreadable share.
const issueRetry = time.Minute

// issueReasons are the refusals of issue-node-certificate.
var issueReasons = []reason.Reason{k8s.ReasonNotAControlPlane, k8s.ReasonNotIssuable, k8s.ReasonBadCertificateRequest}

type issueArgs struct {
	// CertificateRequest is the PKCS #10 request (DER) for the node's new key.
	CertificateRequest []byte `json:"certificateRequest"`
}

type issueFacts struct {
	// CertificateChain is the new node certificate and its node CA (PEM).
	CertificateChain string `json:"certificateChain"`
}

var _ flavor.Hooks = (*Plugin)(nil)

// Hooks are the Kubernetes flavor's built-in hooks: issue-node-certificate, through which a node
// renews its node certificate, and revoke, which shuts out a retired name.
func (p *Plugin) Hooks() []hook.Handler {
	reasons := make([]string, len(issueReasons))
	for i, r := range issueReasons {
		reasons[i] = r.String()
	}
	return []hook.Handler{
		hook.Read(IssueNodeCertificateHook, p.issueNodeCertificate, hook.Reasons(reasons...)),
		hook.Write(k8s.RevokeHook, p.revoke, hook.Reasons(revokeReasons...)),
	}
}

// issueNodeCertificate issues the calling node a node certificate for exactly the names of the
// certificate it called with: the request's own names are ignored. It changes nothing on the
// control plane, so it reads alone: no fence, and nothing is kept of a call.
func (p *Plugin) issueNodeCertificate(_ context.Context, c hook.Call, a issueArgs) hook.Result[issueFacts] {
	if c.Peer == nil {
		return hook.Denied[issueFacts](k8s.ReasonBadCertificateRequest.String(), "the hook issues a certificate for the names of the calling node's, and the call presents none")
	}
	names := pki.NamesOf(c.Peer)
	chain, err := p.issueFor(names, a.CertificateRequest, time.Now())
	if err != nil {
		if r, _ := client.ReasonOf(err); slices.Contains(issueReasons, r) {
			return hook.Denied[issueFacts](r.String(), "%v", err)
		}
		return hook.Retry[issueFacts](issueRetry, "%v", err)
	}
	c.Log.Info("issued a node certificate", "node", names.CommonName)
	return hook.OK(issueFacts{CertificateChain: chain}, "issued %s a node certificate", names.CommonName)
}

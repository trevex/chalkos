package rotation

import (
	"context"
	"errors"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// caRotations runs the rotations every node takes part in, whatever its flavor: the cluster CA's
// and the node issuer's, delivered through ApplyConfig.
type caRotations struct{}

var _ rotations = caRotations{}

func (caRotations) CheckStart(context.Context, *Run) error { return nil }

// Converge runs a phase: the accept and finish deliver every node the trust bundle of the
// secrets, which holds the cluster CAs and the node issuers, the old and the new while either
// rotates; the switch the new node issuer, or the node issuer the new cluster CA signed anew, to
// the nodes that hold it; and the refresh every node a certificate of it. After the switch, every phase first
// gives the new node CA to a node that holds another, as one first passed then, so it does not
// issue from the old one, and the node CA's finish gives a certificate of it to a node that serves
// none yet, as one added since the refresh, before the trust leaves the old node CA out.
func (caRotations) Converge(ctx context.Context, r *Run) ([]NodeWait, error) {
	rot := r.Rotation()
	if rot.Phase == clustersecrets.PhaseSwitch {
		return switchNodeCA(ctx, r)
	}
	if rot.Phase == clustersecrets.PhaseRefresh || rot.Phase == clustersecrets.PhaseFinish {
		if waits, err := lateNodeCAHolders(ctx, r); err != nil || len(waits) > 0 {
			return waits, err
		}
	}
	switch {
	case rot.Phase == clustersecrets.PhaseRefresh:
		return refreshNodeCertificates(ctx, r)
	case rot.Phase == clustersecrets.PhaseFinish:
		if waits, err := refreshLateNodeCertificates(ctx, r); err != nil || len(waits) > 0 {
			return waits, err
		}
	}
	return trustBundles(ctx, r)
}

func (caRotations) Complete(context.Context, *Run) error { return nil }

// PausesAfter stops the cluster CA's rotation after its accept phase, so client files trust the
// new cluster CA before it issues the nodes' certificates, and after its refresh, before the old
// one goes. The node issuer's runs in one go: clients trust it through the cluster CA, which stays.
func (caRotations) PausesAfter(t clustersecrets.Target, phase clustersecrets.Phase) bool {
	return t.IsCA() && (phase == clustersecrets.PhaseAccept || phase == clustersecrets.PhaseRefresh)
}

// Paused finds nothing on the nodes: what the operator does at the cluster CA's pauses is to
// issue client files from the secrets.
func (caRotations) Paused(context.Context, *Run) ([]string, error) { return nil, nil }

func (caRotations) FinishGuard(context.Context, *Run, bool) (*Guard, error) { return nil, nil }

// Finished: what a client trusts is in its file, which the finish of the cluster CA's rotation
// cannot reach.
func (caRotations) Finished(t clustersecrets.Target) (string, string) {
	if t.IsNodeCA() {
		return "every node serves a certificate of the new node CA and accepts node peers of it alone", ""
	}
	return "every node trusts the new value alone", "Client files issued during the rotation still trust the old cluster CA besides the new one when they verify the nodes, so whoever holds the old CA's key could pose as a node to them; issue them again."
}

// trustBundles has every node trust the cluster CAs and the node issuers of the secrets.
func trustBundles(ctx context.Context, r *Run) ([]NodeWait, error) {
	s := r.Secrets()
	bundle, err := sdk.TrustBundleOf(s)
	if err != nil {
		return nil, err
	}
	// The node issuer's finish has the nodes trust the new node issuer alone; the secrets accept
	// the old one until the rotation ends, so a node that missed the refresh is still reached.
	if rot := r.Rotation(); rot.Target == clustersecrets.TargetNodeCA && rot.Phase == clustersecrets.PhaseFinish {
		bundle.NodeIssuer = []byte(s.NodeIssuer.Current.Certificate)
	}
	cas, err := pki.Fingerprints(string(bundle.ClusterCa))
	if err != nil {
		return nil, err
	}
	issuers, err := pki.Fingerprints(string(bundle.NodeIssuer))
	if err != nil {
		return nil, err
	}
	return r.Converge(ctx, r.names(), Convergence{
		What: "to trust the cluster CAs and node issuers",
		Done: "%s trusts the " + strs.Count(len(cas), "cluster CA") + " and the " + strs.Count(len(issuers), "node issuer") + " of the secrets",
		Deliver: func(ctx context.Context, name string) error {
			return r.Deliver(ctx, name, &nodev1.ApplyConfigRequest{Trust: bundle})
		},
		Check: func(_ context.Context, name string, st *nodev1.StatusResponse) error {
			if err := Trusts(st, client.NameClusterCA, cas, ""); err != nil {
				return err
			}
			return Trusts(st, client.NameNodeIssuer, issuers, "")
		},
	}), nil
}

// NoNodeCAHolders is what the node CA's switch says, indented, on a cluster where no node holds the
// node CA, as a cluster without Kubernetes; a client may say how it issues node certificates
// instead.
const NoNodeCAHolders = "no node renews node certificates itself; nothing to deliver"

// switchNodeCA delivers the secrets' node CA to the nodes that hold it.
func switchNodeCA(ctx context.Context, r *Run) ([]NodeWait, error) {
	holders := r.NodeCAHolders()
	if len(holders) == 0 {
		r.SayOnce("  %s", NoNodeCAHolders)
		return nil, nil
	}
	c, err := nodeCAHeld(r)
	if err != nil {
		return nil, err
	}
	c.Done = "%s renews node certificates with the new node CA"
	return r.Converge(ctx, holders, c), nil
}

// lateNodeCAHolders delivers the secrets' node CA, in a phase after the switch, to the nodes that
// hold it and hold another, as a control plane first passed since, and names each; it says nothing
// of the others, which the switch named.
func lateNodeCAHolders(ctx context.Context, r *Run) ([]NodeWait, error) {
	c, err := nodeCAHeld(r)
	if err != nil {
		return nil, err
	}
	c.Deliver = func(ctx context.Context, name string) error {
		r.SayOnce("  %s does not renew node certificates with the new node CA yet; sending it the node CA", name)
		return r.DeliverMaterials(ctx, name)
	}
	return r.Converge(ctx, r.NodeCAHolders(), c), nil
}

// nodeCAOf is the node issuer of the secrets, with its fingerprint.
func (r *Run) nodeCAOf(string) (pki.CertKey, string, error) {
	ca := r.Secrets().NodeIssuer.Current.CertKey()
	fp, err := FingerprintOf(ca.Certificate)
	return ca, fp, err
}

// nodeCAHeld is the convergence of a node to hold the secrets' node CA of its cluster, which its
// materials carry, without lines to say.
func nodeCAHeld(r *Run) (Convergence, error) {
	return Convergence{
		What:    "to hold the new node CA",
		Deliver: r.DeliverMaterials,
		Check: func(_ context.Context, name string, st *nodev1.StatusResponse) error {
			_, nodeCA, err := r.nodeCAOf(name)
			if err != nil {
				return err
			}
			if c := heldNodeCA(st); c == nil || c.Fingerprint != nodeCA {
				return errors.New("holds another node CA")
			}
			return UnitsRestarted(name, st)
		},
	}, nil
}

// heldNodeCA is the node CA the node holds: the certificate of its material nodeCA, as chalkd
// reports it, else the one a flavor reports as the node CA; nil without either.
func heldNodeCA(st *nodev1.StatusResponse) *nodev1.CertificateStatus {
	if c := CertificateOf(st, "material "+materials.NodeCA); c != nil {
		return c
	}
	return CertificateOf(st, client.NameNodeIssuer)
}

// refreshNodeCertificates gives every node a certificate of the secrets' node CA, unless it serves
// one already.
func refreshNodeCertificates(ctx context.Context, r *Run) ([]NodeWait, error) {
	c, err := nodeCertificates(r)
	if err != nil {
		return nil, err
	}
	c.Done = "%s serves a certificate of the new node CA"
	c.Already = "%s serves a certificate of the new node CA already"
	return r.Converge(ctx, r.names(), c), nil
}

// refreshLateNodeCertificates gives a certificate of the secrets' node CA to the nodes that do not
// serve one at the node CA's finish, as a node added since the refresh, and names each; it says
// nothing of the others, which the refresh named.
func refreshLateNodeCertificates(ctx context.Context, r *Run) ([]NodeWait, error) {
	c, err := nodeCertificates(r)
	if err != nil {
		return nil, err
	}
	deliver := c.Deliver
	c.Deliver = func(ctx context.Context, name string) error {
		r.SayOnce("  %s does not serve a certificate of the new node CA yet; sending it one", name)
		return deliver(ctx, name)
	}
	return r.Converge(ctx, r.names(), c), nil
}

// nodeCertificates is the convergence of a node to serve a certificate of the secrets' node CA of
// its cluster, without lines to say.
func nodeCertificates(r *Run) (Convergence, error) {
	return Convergence{
		What: "to serve a certificate of the new node CA",
		Deliver: func(ctx context.Context, name string) error {
			n, err := r.node(name)
			if err != nil {
				return err
			}
			ca, _, err := r.nodeCAOf(name)
			if err != nil {
				return err
			}
			cert, err := pki.IssueNode(ca, sdk.NodeNames(name, n.Documents), time.Now())
			if err != nil {
				return err
			}
			return r.Deliver(ctx, name, &nodev1.ApplyConfigRequest{NodeCertificate: []byte(cert.Certificate), NodeKey: []byte(cert.Key)})
		},
		Check: func(_ context.Context, name string, st *nodev1.StatusResponse) error {
			_, nodeCA, err := r.nodeCAOf(name)
			if err != nil {
				return err
			}
			return IssuedBy(st, client.NameNode, nodeCA)
		},
	}, nil
}

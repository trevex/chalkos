package rotation

import (
	"context"
	"errors"
	"fmt"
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

// Converge runs a phase: the accept and finish deliver every node the trust bundle of the secrets,
// which holds the cluster CAs and the node issuers, the old and the new while either rotates; the
// switch the new node issuer, or the node issuer the new cluster CA signed anew, to the nodes that
// hold it; and the refresh every node a certificate of it. After the switch, every phase first
// gives the new node issuer to a node that holds another, as one first passed then, so it does not
// issue from the old one, and the node issuer's finish gives a certificate of it to a node that
// serves none yet, as one added since the refresh, before the trust leaves the old node issuer out.
func (caRotations) Converge(ctx context.Context, r *Run) ([]NodeWait, error) {
	rot := r.Rotation()
	if rot.Phase == clustersecrets.PhaseSwitch {
		return switchNodeIssuer(ctx, r)
	}
	if rot.Phase == clustersecrets.PhaseRefresh || rot.Phase == clustersecrets.PhaseFinish {
		if waits, err := lateNodeIssuerHolders(ctx, r); err != nil || len(waits) > 0 {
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

// PausesAfter never pauses: nodes serve the new cluster CA's cross certificate from the refresh
// to the finish, so a client that trusts the old one alone still verifies them, and the finish
// waits for the old cluster CA's client certificates to expire (FinishGuard).
func (caRotations) PausesAfter(clustersecrets.Target, clustersecrets.Phase) bool { return false }

func (caRotations) Paused(context.Context, *Run) ([]string, error) { return nil, nil }

// FinishGuard holds the cluster CA's finish, unless now, until the longest a certificate lives,
// plus the clock skew chalkos tolerates, has passed since the switch: every client certificate the
// old cluster CA issued with a lifetime the secrets record has expired by then,
// as clients are issued from the new one once every node accepts it. The node issuer's finish
// waits for nothing.
func (caRotations) FinishGuard(_ context.Context, r *Run, now bool) (*Guard, error) {
	if !r.Target().IsCA() || now {
		return nil, nil
	}
	s := r.Secrets()
	lifetime := s.CutoffLifetime()
	// A client issued just before the switch by a host whose clock runs ahead of the driver's
	// expires up to that much later; pki.ClockSkew is the clock difference chalkos tolerates, by
	// which every issuer backdates its certificates.
	until := r.Rotation().Switched.Add(lifetime + pki.ClockSkew)
	if !time.Now().Before(until) {
		return nil, nil
	}
	return &Guard{
		Reason:      fmt.Sprintf("the finish waits until %s, when the last client certificate of the old cluster CA expires (longest certificate lifetime %s)", until.UTC().Format(time.RFC3339), lifetime),
		Until:       until,
		Overridable: true,
	}, nil
}

// Finished: what a client trusts is in its file, which the finish of the cluster CA's rotation
// cannot reach.
func (caRotations) Finished(t clustersecrets.Target) (string, string) {
	if t.IsNodeIssuer() {
		return "every node serves a certificate of the new node issuer and accepts node peers of it alone", ""
	}
	return "every node trusts the new value alone", "Client files issued before the switch whose certificates have not expired, as after a finish forced before then, are refused now; those issued during the rotation still trust the old cluster CA besides the new one when they verify the nodes, so whoever holds the old CA's key could pose as a node to them. After a leak of the old CA's key, issue them again."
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
	if rot := r.Rotation(); rot.Target == clustersecrets.TargetNodeIssuer && rot.Phase == clustersecrets.PhaseFinish {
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

// NoNodeIssuerHolders is what the node issuer's switch says, indented, on a cluster where no node
// holds the node issuer, as a cluster without Kubernetes; a client may say how it issues node
// certificates instead.
const NoNodeIssuerHolders = "no node renews node certificates itself; nothing to deliver"

// switchNodeIssuer delivers the secrets' node issuer to the nodes that hold it.
func switchNodeIssuer(ctx context.Context, r *Run) ([]NodeWait, error) {
	holders := r.NodeIssuerHolders()
	if len(holders) == 0 {
		r.SayOnce("  %s", NoNodeIssuerHolders)
		return nil, nil
	}
	c, err := nodeIssuerHeld(r)
	if err != nil {
		return nil, err
	}
	c.Done = "%s renews node certificates with the new node issuer"
	return r.Converge(ctx, holders, c), nil
}

// lateNodeIssuerHolders delivers the secrets' node issuer, in a phase after the switch, to the
// nodes that hold it and hold another, as a control plane first passed since, and names each; it
// says nothing of the others, which the switch named.
func lateNodeIssuerHolders(ctx context.Context, r *Run) ([]NodeWait, error) {
	c, err := nodeIssuerHeld(r)
	if err != nil {
		return nil, err
	}
	c.Deliver = func(ctx context.Context, name string) error {
		r.SayOnce("  %s does not renew node certificates with the new node issuer yet; sending it the node issuer", name)
		return r.DeliverMaterials(ctx, name)
	}
	return r.Converge(ctx, r.NodeIssuerHolders(), c), nil
}

// nodeIssuerOf is the node issuer of the secrets, with its fingerprint.
func (r *Run) nodeIssuerOf(string) (pki.CertKey, string, error) {
	ca := r.Secrets().NodeIssuer.Current.CertKey()
	fp, err := FingerprintOf(ca.Certificate)
	return ca, fp, err
}

// nodeIssuerHeld is the convergence of a node to hold the secrets' node issuer of its cluster,
// which its materials carry, without lines to say.
func nodeIssuerHeld(r *Run) (Convergence, error) {
	return Convergence{
		What:    "to hold the new node issuer",
		Deliver: r.DeliverMaterials,
		Check: func(_ context.Context, name string, st *nodev1.StatusResponse) error {
			_, nodeIssuer, err := r.nodeIssuerOf(name)
			if err != nil {
				return err
			}
			if c := heldNodeIssuer(st); c == nil || c.Fingerprint != nodeIssuer {
				return errors.New("holds another node issuer")
			}
			return UnitsRestarted(name, st)
		},
	}, nil
}

// heldNodeIssuer is the node issuer the node holds: the certificate of its material nodeIssuer, as
// chalkd reports it, else the one a flavor reports as the node issuer; nil without either.
func heldNodeIssuer(st *nodev1.StatusResponse) *nodev1.CertificateStatus {
	if c := CertificateOf(st, "material "+materials.NodeIssuer); c != nil {
		return c
	}
	return CertificateOf(st, client.NameNodeIssuer)
}

// refreshNodeCertificates gives every node a certificate of the secrets' node issuer, unless it
// serves one already.
func refreshNodeCertificates(ctx context.Context, r *Run) ([]NodeWait, error) {
	c, err := nodeCertificates(r)
	if err != nil {
		return nil, err
	}
	c.Done = "%s serves a certificate of the new node issuer"
	c.Already = "%s serves a certificate of the new node issuer already"
	return r.Converge(ctx, r.names(), c), nil
}

// refreshLateNodeCertificates gives a certificate of the secrets' node issuer to the nodes that do
// not serve one at the node issuer's finish, as a node added since the refresh, and names each; it
// says nothing of the others, which the refresh named.
func refreshLateNodeCertificates(ctx context.Context, r *Run) ([]NodeWait, error) {
	c, err := nodeCertificates(r)
	if err != nil {
		return nil, err
	}
	deliver := c.Deliver
	c.Deliver = func(ctx context.Context, name string) error {
		r.SayOnce("  %s does not serve a certificate of the new node issuer yet; sending it one", name)
		return deliver(ctx, name)
	}
	return r.Converge(ctx, r.names(), c), nil
}

// nodeCertificates is the convergence of a node to serve a certificate of the secrets' node issuer
// of its cluster, without lines to say.
func nodeCertificates(r *Run) (Convergence, error) {
	return Convergence{
		What: "to serve a certificate of the new node issuer",
		Deliver: func(ctx context.Context, name string) error {
			n, err := r.node(name)
			if err != nil {
				return err
			}
			ca, _, err := r.nodeIssuerOf(name)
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
			_, nodeIssuer, err := r.nodeIssuerOf(name)
			if err != nil {
				return err
			}
			return IssuedBy(st, client.NameNode, nodeIssuer)
		},
	}, nil
}

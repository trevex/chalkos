package rotation

import (
	"context"
	"errors"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk"
	"github.com/trevex/chalkos/pkg/strs"
)

// caRotations runs the rotations every node takes part in, whatever its flavor: the OS CA's and
// the node CA's, delivered through ApplyConfig.
type caRotations struct{}

var _ Rotations = caRotations{}

func (caRotations) Kinds() []clustersecrets.RotationKind {
	return []clustersecrets.RotationKind{clustersecrets.RotateOSCA, clustersecrets.RotateNodeCA}
}

func (caRotations) CheckStart(context.Context, *Run) error { return nil }

// Converge runs a phase: the OS CA's accept and finish deliver the OS CAs to trust, the switch the
// new node CA to the nodes that hold it, and the refresh every node a certificate of it. Nodes
// trust the new node CA through the OS CA that issued it, so the node CA's accept changes no node,
// and its finish only those that do not hold it or serve a certificate of it yet, as a node added
// since the switch or the refresh. After the switch, every phase first gives the new node CA to a
// node that holds another, as one first passed then, so it does not issue from the old one.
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
	case rot.Kind == clustersecrets.RotateNodeCA && rot.Phase == clustersecrets.PhaseFinish:
		return refreshLateNodeCertificates(ctx, r)
	case rot.Kind == clustersecrets.RotateNodeCA:
		r.SayOnce("  every node trusts the OS CA the new node CA chains to; nothing to deliver")
		return nil, nil
	}
	return trustOSCAs(ctx, r)
}

func (caRotations) Complete(context.Context, *Run) error { return nil }

// PausesAfter stops the OS CA's rotation after its accept phase, so client files trust the new
// OS CA before it issues the nodes' certificates, and after its refresh. The node CA's runs in one
// go: nodes trust it through the OS CA, which stays.
func (caRotations) PausesAfter(kind clustersecrets.RotationKind, phase clustersecrets.Phase) bool {
	return kind == clustersecrets.RotateOSCA && (phase == clustersecrets.PhaseAccept || phase == clustersecrets.PhaseRefresh)
}

// Paused finds nothing on the nodes: what the operator does at the OS CA's pauses is to issue
// client files, images and installer media from the secrets.
func (caRotations) Paused(context.Context, *Run) ([]string, error) { return nil, nil }

func (caRotations) FinishGuard(context.Context, *Run, bool) (*Guard, error) { return nil, nil }

// Finished: what a client trusts is in its file, which the finish of the OS CA's rotation cannot
// reach.
func (caRotations) Finished(kind clustersecrets.RotationKind) (string, string) {
	if kind == clustersecrets.RotateNodeCA {
		return "every node serves a certificate of the new node CA, and certificates of the old one stay valid until they expire, since both chain to the same OS CA", ""
	}
	return "every node trusts the new value alone", "Client files issued during the rotation still trust the old OS CA besides the new one when they verify the nodes, so whoever holds the old OS CA's key could pose as a node to them; issue them again."
}

// trustOSCAs has every node trust the OS CAs of the secrets.
func trustOSCAs(ctx context.Context, r *Run) ([]NodeWait, error) {
	bundle := r.Secrets().OSCABundle()
	want, err := pki.Fingerprints(bundle)
	if err != nil {
		return nil, err
	}
	return r.Converge(ctx, r.names(), Convergence{
		What: "to trust the OS CAs",
		Done: "%s trusts the " + strs.Count(len(want), "OS CA") + " of the secrets",
		Deliver: func(ctx context.Context, name string) error {
			return r.Deliver(ctx, name, &nodev1.ApplyConfigRequest{Trust: []byte(bundle)})
		},
		Check: func(_ context.Context, _ string, st *nodev1.StatusResponse) error {
			return Trusts(st, client.NameOSCA, want, "")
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

// nodeCAHeld is the convergence of a node to hold the secrets' node CA, which its materials carry,
// without lines to say.
func nodeCAHeld(r *Run) (Convergence, error) {
	nodeCA, err := FingerprintOf(r.Secrets().NodeCA().Certificate)
	if err != nil {
		return Convergence{}, err
	}
	return Convergence{
		What:    "to hold the new node CA",
		Deliver: r.DeliverMaterials,
		Check: func(_ context.Context, _ string, st *nodev1.StatusResponse) error {
			if c := CertificateOf(st, client.NameNodeCA); c == nil || c.Fingerprint != nodeCA {
				return errors.New("holds another node CA")
			}
			return nil
		},
	}, nil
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

// nodeCertificates is the convergence of a node to serve a certificate of the secrets' node CA,
// without lines to say.
func nodeCertificates(r *Run) (Convergence, error) {
	s := r.Secrets()
	nodeCA, err := FingerprintOf(s.NodeCA().Certificate)
	if err != nil {
		return Convergence{}, err
	}
	return Convergence{
		What: "to serve a certificate of the new node CA",
		Deliver: func(ctx context.Context, name string) error {
			n, err := r.node(name)
			if err != nil {
				return err
			}
			cert, err := pki.IssueNode(s.NodeCA(), sdk.NodeNames(name, n.Documents), time.Now())
			if err != nil {
				return err
			}
			return r.Deliver(ctx, name, &nodev1.ApplyConfigRequest{NodeCertificate: []byte(cert.Certificate), NodeKey: []byte(cert.Key)})
		},
		Check: func(_ context.Context, _ string, st *nodev1.StatusResponse) error {
			return IssuedBy(st, client.NameNode, nodeCA)
		},
	}, nil
}

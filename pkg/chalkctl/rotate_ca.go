package chalkctl

import (
	"context"
	"errors"
	"slices"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkctl/layer"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/internal/strs"
	"github.com/trevex/chalkos/pkg/pki"
	sdkrotation "github.com/trevex/chalkos/pkg/sdk/rotation"
)

// caRotation runs the rotations every node takes part in, whatever its layers: chalkctl delivers
// them through ApplyConfig. r is nil where only the kinds are asked for.
type caRotation struct{ r *rotation }

var _ layer.Rotation = caRotation{}

func (caRotation) Kinds() []clustersecrets.RotationKind {
	return []clustersecrets.RotationKind{clustersecrets.RotateOSCA, clustersecrets.RotateNodeCA}
}

func (caRotation) CheckStart(context.Context, layer.Rotating, clustersecrets.RotationKind) error {
	return nil
}

func (c caRotation) ApplyRotation(ctx context.Context, _ layer.Rotating, kind clustersecrets.RotationKind, phase clustersecrets.Phase) error {
	if kind == clustersecrets.RotateNodeCA {
		return c.r.applyNodeCA(ctx, phase)
	}
	return c.r.applyOSCA(ctx, phase)
}

// PausesAfter stops the OS CA's rotation after its accept phase, so client files trust the new
// OS CA before it issues the nodes' certificates, and after its refresh. The node CA's runs in one
// go: nodes trust it through the OS CA, which stays.
func (caRotation) PausesAfter(kind clustersecrets.RotationKind, phase clustersecrets.Phase) bool {
	return kind == clustersecrets.RotateOSCA && (phase == clustersecrets.PhaseAccept || phase == clustersecrets.PhaseRefresh)
}

func (c caRotation) Paused(_ context.Context, _ layer.Rotating, rot clustersecrets.Rotation) error {
	r := c.r
	if rot.Phase == clustersecrets.PhaseAccept {
		r.Say("Every node trusts the old and the new OS CA. Issue new client files now with chalkctl client new: they carry both OS CAs and work throughout the rotation and after it. Client files from before the rotation stop verifying the nodes from the switch on and are refused at the finish. Then continue with chalkctl rotate %s --resume, which makes the new OS CA issue.", rot.Kind)
		return nil
	}
	r.Say("Every node serves a certificate of the new node CA and trusts the old and the new OS CA. Client files from before the rotation cannot verify the nodes any more and are refused after the finish: issue new ones with chalkctl client new. Build images and installer media again from %s; older ones trust the old OS CA alone, and installing from them fails. Then remove the old OS CA with chalkctl rotate %s --finish.", r.publicFile(), rot.Kind)
	return nil
}

func (caRotation) FinishGuard(context.Context, layer.Rotating, clustersecrets.RotationKind, bool) error {
	return nil
}

// Finished: what a client trusts is in its file, which the finish of the OS CA's rotation cannot
// reach.
func (caRotation) Finished(kind clustersecrets.RotationKind) (string, string) {
	if kind == clustersecrets.RotateNodeCA {
		return "every node serves a certificate of the new node CA, and certificates of the old one stay valid until they expire, since both chain to the same OS CA", ""
	}
	return "every node trusts the new value alone", "Client files issued during the rotation still trust the old OS CA besides the new one when they verify the nodes, so whoever holds the old OS CA's key could pose as a node to them; issue them again with chalkctl client new."
}

// applyNodeCA runs a phase of the node CA's rotation. Nodes trust the new node CA through the OS
// CA that issued it, so its accept and finish change no node; the switch delivers it to the nodes
// that hold the node CA, and the refresh gives every node a certificate of it.
func (r *rotation) applyNodeCA(ctx context.Context, phase clustersecrets.Phase) error {
	switch phase {
	case clustersecrets.PhaseSwitch:
		return r.switchNodeCA(ctx)
	case clustersecrets.PhaseRefresh:
		return r.refreshNodeCertificates(ctx)
	}
	r.Say("  every node trusts the OS CA the new node CA chains to; nothing to deliver")
	return nil
}

// applyOSCA runs a phase of the OS CA's rotation: nodes trust both OS CAs, the nodes that hold
// the node CA get the new one, every node a certificate of it, and finally nodes trust the new OS
// CA alone.
func (r *rotation) applyOSCA(ctx context.Context, phase clustersecrets.Phase) error {
	switch phase {
	case clustersecrets.PhaseAccept, clustersecrets.PhaseFinish:
		bundle := r.file.secrets.OSCABundle()
		want, err := pki.Fingerprints(bundle)
		if err != nil {
			return err
		}
		done := "%s trusts the " + strs.Count(len(want), "OS CA") + " of the secrets file"
		return layer.EachNode(r.allNodes(), func(name string) error {
			return layer.Converge(ctx, r, name, "to trust the OS CAs", done, "",
				func() error { return r.deliver(ctx, name, &nodev1.ApplyConfigRequest{Trust: []byte(bundle)}) },
				func(st *nodev1.StatusResponse) error { return sdkrotation.Trusts(st, client.NameOSCA, want, "") })
		})
	case clustersecrets.PhaseSwitch:
		return r.switchNodeCA(ctx)
	case clustersecrets.PhaseRefresh:
		return r.refreshNodeCertificates(ctx)
	}
	return nil
}

// switchNodeCA delivers the secrets file's node CA to the nodes that hold it and waits until each
// does.
func (r *rotation) switchNodeCA(ctx context.Context) error {
	nodeCA, err := sdkrotation.FingerprintOf(r.file.secrets.NodeCA.Certificate)
	if err != nil {
		return err
	}
	holders, err := nodeCAHolders(r.cluster)
	if err != nil {
		return err
	}
	holders = slices.DeleteFunc(holders, func(name string) bool { return r.revoked[name] })
	if len(holders) == 0 {
		r.Say("  no node renews node certificates itself; chalkctl node renew issues them from the new node CA")
		return nil
	}
	return layer.EachNode(holders, func(name string) error {
		return layer.Converge(ctx, r, name, "to hold the new node CA", "%s renews node certificates with the new node CA", "",
			func() error { return r.DeliverPayloads(ctx, name) },
			func(st *nodev1.StatusResponse) error {
				if c := sdkrotation.CertificateOf(st, client.NameNodeCA); c == nil || c.Fingerprint != nodeCA {
					return errors.New("holds another node CA")
				}
				return nil
			})
	})
}

// refreshNodeCertificates gives every node a certificate of the secrets file's node CA, unless
// it serves one already.
func (r *rotation) refreshNodeCertificates(ctx context.Context) error {
	s := r.file.secrets
	nodeCA, err := sdkrotation.FingerprintOf(s.NodeCA.Certificate)
	if err != nil {
		return err
	}
	return layer.EachNode(r.allNodes(), func(name string) error {
		// A node renewed since, or in an earlier run, keeps its certificate.
		return layer.Converge(ctx, r, name, "to serve a certificate of the new node CA", "%s serves a certificate of the new node CA", "%s serves a certificate of the new node CA already",
			func() error {
				names, err := r.cluster.certNames(name)
				if err != nil {
					return err
				}
				cert, err := pki.IssueNode(s.NodeCA, names, time.Now())
				if err != nil {
					return err
				}
				return r.deliver(ctx, name, &nodev1.ApplyConfigRequest{NodeCertificate: []byte(cert.Certificate), NodeKey: []byte(cert.Key)})
			},
			func(st *nodev1.StatusResponse) error { return sdkrotation.IssuedBy(st, client.NameNode, nodeCA) })
	})
}

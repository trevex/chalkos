package rotation

import (
	"context"
	"slices"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
)

// materialRotations rotates a material or group whose flavor's descriptor declares no rotation of
// it: every phase delivers each holder its materials as the secrets have them then, one holder at
// a time, and the rotation pauses nowhere. Accept delivers the new value accepted besides the current one, switch makes it
// current with the old one accepted, refresh delivers again, and finish drops the old one.
type materialRotations struct{}

var _ rotations = materialRotations{}

func (materialRotations) CheckStart(context.Context, *Run) error { return nil }

// Converge delivers the holders of the rotation's materials their materials in turn, until each
// reports those the secrets give it now.
func (materialRotations) Converge(ctx context.Context, r *Run) ([]NodeWait, error) {
	holders, err := r.holders(func(string) bool { return true })
	if err != nil {
		return nil, err
	}
	return r.ConvergeInTurn(ctx, holders, materialConvergence(r), func(context.Context, string) *NodeWait { return nil }), nil
}

// holders are the nodes that take part that keep hold to, in the order passed, whose cut holds
// a material of the rotation.
func (r *Run) holders(keep func(name string) bool) ([]string, error) {
	rot := r.Rotation()
	var holders []string
	for _, n := range r.Nodes() {
		if !keep(n.Name) {
			continue
		}
		ms, err := r.cut(n)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(ms.GetMaterials(), func(m *nodev1.Material) bool { return slices.Contains(rot.Materials, m.GetName()) }) {
			holders = append(holders, n.Name)
		}
	}
	return holders, nil
}

// materialConvergence delivers a holder its materials until it holds them as the secrets give it
// now and its granted units run with them.
func materialConvergence(r *Run) Convergence {
	return Convergence{
		What:    "to hold its materials as the secrets have them",
		Done:    "%s holds its materials as the secrets have them",
		Deliver: r.DeliverMaterials,
		Check: func(_ context.Context, name string, st *nodev1.StatusResponse) error {
			return holds(r, name, st)
		},
	}
}

func (materialRotations) Complete(context.Context, *Run) error { return nil }

func (materialRotations) PausesAfter(clustersecrets.Target, clustersecrets.Phase) bool { return false }

func (materialRotations) Paused(context.Context, *Run) ([]string, error) { return nil, nil }

func (materialRotations) FinishGuard(context.Context, *Run, bool) (*Guard, error) { return nil, nil }

func (materialRotations) Finished(clustersecrets.Target) (string, string) {
	return "every holder has the new value only", ""
}

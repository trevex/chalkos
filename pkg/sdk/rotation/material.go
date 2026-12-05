package rotation

import (
	"context"
	"errors"
	"slices"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/materials"
	sdkmaterials "github.com/trevex/chalkos/pkg/sdk/materials"
)

// materialRotations rotates a material or group no flavor rotates itself: every phase delivers
// each holder its materials as the secrets have them then, one holder at a time, and the rotation
// pauses nowhere. Accept delivers the new value accepted besides the current one, switch makes it
// current with the old one accepted, refresh delivers again, and finish drops the old one.
type materialRotations struct{}

var _ Rotations = materialRotations{}

// Rotates claims every target of materials the cluster's images declare.
func (materialRotations) Rotates(t clustersecrets.Target, d *materials.Declarations) bool {
	if t.IsOSCA() || t.IsNodeCA() {
		return false
	}
	names, err := t.Materials(d)
	return err == nil && len(names) > 0
}

func (materialRotations) CheckStart(context.Context, *Run) error { return nil }

// Converge delivers the holders of the rotation's materials their materials in turn, until each
// reports those the secrets give it now.
func (materialRotations) Converge(ctx context.Context, r *Run) ([]NodeWait, error) {
	rot := r.Rotation()
	var holders []string
	for _, n := range r.Nodes() {
		ms, err := r.cut(n)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(ms.GetMaterials(), func(m *nodev1.Material) bool { return slices.Contains(rot.Materials, m.GetName()) }) {
			holders = append(holders, n.Name)
		}
	}
	c := Convergence{
		What:    "to hold its materials as the secrets have them",
		Done:    "%s holds its materials as the secrets have them",
		Deliver: r.DeliverMaterials,
		Check: func(_ context.Context, name string, st *nodev1.StatusResponse) error {
			n, err := r.node(name)
			if err != nil {
				return err
			}
			cut, err := r.cut(n)
			if err != nil {
				return err
			}
			if !sdkmaterials.Current(st.GetMaterials(), cut) {
				return errors.New("holds other materials than the secrets give it")
			}
			return UnitsRestarted(name, st)
		},
	}
	return r.ConvergeInTurn(ctx, holders, c, func(context.Context, string) *NodeWait { return nil }), nil
}

func (materialRotations) Complete(context.Context, *Run) error { return nil }

func (materialRotations) PausesAfter(clustersecrets.Target, clustersecrets.Phase) bool { return false }

func (materialRotations) Paused(context.Context, *Run) ([]string, error) { return nil, nil }

func (materialRotations) FinishGuard(context.Context, *Run, bool) (*Guard, error) { return nil, nil }

func (materialRotations) Finished(clustersecrets.Target) (string, string) {
	return "every holder has the new value only", ""
}

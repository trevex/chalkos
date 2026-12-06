package rotation

import (
	"context"
	"slices"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Rotations is what runs the rotation of some targets: the driver's own for the OS CA and the node
// CA, a flavor for the materials it rotates itself, and the driver's generic rotation of a
// material for the others. The driver asks every flavor passed.
type Rotations interface {
	// Rotates reports whether it runs t's rotation; d are the declarations of the images of t's
	// cluster.
	Rotates(t clustersecrets.Target, d *materials.Declarations) bool
	// CheckStart refuses to start a rotation of r's target, as on a cluster without the nodes it
	// runs through. It runs before the rotation is saved; r.Rotation() is the Rotation of the
	// target in its accept phase, with the materials it changes and nothing else.
	CheckStart(ctx context.Context, r *Run) error
	// Converge converges the phase r.Rotation() is in on the nodes, a bounded unit of work, as
	// Run.Converge and Run.ConvergeInTurn do, and returns the nodes that have not confirmed it;
	// none once every node did. It runs on every Step, also once the phase is applied.
	Converge(ctx context.Context, r *Run) ([]NodeWait, error)
	// Complete runs, once every node confirmed a phase not yet applied, what follows it before
	// it is recorded applied, such as a restart of addons; a failed save repeats it, so it is
	// safe to repeat.
	Complete(ctx context.Context, r *Run) error
	// PausesAfter reports whether a rotation of t pauses once every node applied phase. A
	// target that does not pause after its refresh finishes without a pause.
	PausesAfter(t clustersecrets.Target, phase clustersecrets.Phase) bool
	// Paused returns what only the nodes can tell about the pause after r's phase, as Gate.Notes,
	// such as the Secrets that hold tokens of an old key; none is nil. What the operator does
	// next is the caller's to say.
	Paused(ctx context.Context, r *Run) ([]string, error)
	// FinishGuard returns the wait the finish of r's target asks for, nil when it may run; now is
	// Request.Now where the target pauses after its refresh, false otherwise. The driver sets the
	// Guard's Target.
	FinishGuard(ctx context.Context, r *Run, now bool) (*Guard, error)
	// Finished says what the end of a rotation of t leaves, as Finished.State and Advice.
	Finished(t clustersecrets.Target) (state, advice string)
}

// rotators are what runs each target with the flavors: the driver's own for the OS CA and the
// node CA, then every flavor that rotates targets, in the flavors' order, then the driver's
// generic rotation of materials.
func rotators(flavors flavor.Set) []Rotations {
	rs := append([]Rotations{caRotations{}}, flavor.Hooks[Rotations](flavors)...)
	return append(rs, materialRotations{})
}

// rotatorOf is what runs t with the flavors and the declarations of t's cluster; nil when
// nothing does. A rotation the secrets record, rot, whose materials an image change since its
// begin dropped or moved to another group, continues as the generic rotation of the materials
// its record names, whatever flavor claims its target now.
func rotatorOf(flavors flavor.Set, t clustersecrets.Target, d *materials.Declarations, rot *clustersecrets.Rotation) Rotations {
	if rot != nil && len(rot.Materials) > 0 {
		if names, err := t.Materials(d); err != nil || !slices.Equal(names, rot.Materials) {
			return materialRotations{}
		}
	}
	for _, r := range rotators(flavors) {
		if r.Rotates(t, d) {
			return r
		}
	}
	return nil
}

package rotation

import (
	"context"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

// rotations is what runs the rotation of a target: the driver's own for the cluster CA and the node
// issuer, the rotation the flavor's descriptor declares for a material or group, or the generic
// rotation of a material.
type rotations interface {
	// CheckStart refuses to start a rotation of r's target, as on a cluster without the nodes it
	// runs through. It runs before the rotation is saved; r.Rotation() is the Rotation of the
	// target in its accept phase, with the materials it changes and nothing else.
	CheckStart(ctx context.Context, r *Run) error
	// Converge converges the phase r.Rotation() is in on the nodes, a bounded unit of work, as
	// Run.Converge and Run.ConvergeInTurn do, and returns the nodes that have not confirmed it;
	// none once every node did. It runs on every Step, also once the phase is applied.
	Converge(ctx context.Context, r *Run) ([]NodeWait, error)
	// Complete runs, once every node confirmed a phase not yet applied, what follows it before
	// it is recorded applied; a failed save repeats it, so it is safe to repeat.
	Complete(ctx context.Context, r *Run) error
	// PausesAfter reports whether a rotation of t pauses once every node applied phase. A
	// target that does not pause after its refresh finishes without a pause.
	PausesAfter(t clustersecrets.Target, phase clustersecrets.Phase) bool
	// Paused returns what only the nodes can tell about the pause after r's phase, as Gate.Notes;
	// none is nil. What the operator does next is the caller's to say.
	Paused(ctx context.Context, r *Run) ([]string, error)
	// FinishGuard returns the wait the finish of r's target asks for, nil when it may run; now is
	// Request.Now where the target pauses after its refresh, false otherwise. The driver sets the
	// Guard's Target.
	FinishGuard(ctx context.Context, r *Run, now bool) (*Guard, error)
	// Finished says what the end of a rotation of t leaves, as Finished.State and Advice.
	Finished(t clustersecrets.Target) (state, advice string)
}

// rotatorOf is what runs t with the bundle and the declarations of t's cluster. A rotation the
// secrets record, rot, whose materials an image change since its begin dropped or moved to another
// group, continues as the generic rotation of the materials its record names, whatever the
// descriptor declares now.
func rotatorOf(b *orchestration.Bundle, t clustersecrets.Target, d *materials.Declarations, rot *clustersecrets.Rotation) (rotations, error) {
	if t.IsCA() || t.IsNodeIssuer() {
		return caRotations{}, nil
	}
	names, err := t.Materials(d)
	if rot != nil && len(rot.Materials) > 0 && (err != nil || !slices.Equal(names, rot.Materials)) {
		return materialRotations{}, nil
	}
	if err != nil {
		return nil, err
	}
	switch dr, ok, err := descriptorRotationOf(b, t); {
	case err != nil:
		return nil, err
	case ok:
		return dr, nil
	}
	return materialRotations{}, nil
}

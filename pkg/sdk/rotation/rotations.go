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
	// FinishGuards returns every guard of r's target's finish that holds, with their Kind, Name
	// and Overridable set; the driver sets their Target. With finishNow a rotation does not ask an
	// overridable hook guard: it returns it unasked, with Hook nil, and the driver passes it.
	FinishGuards(ctx context.Context, r *Run, finishNow bool) ([]Guard, error)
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

package rotation

import (
	"context"
	"fmt"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/internal/strs"
)

// prune has every layer drop the revoked nodes the finished rotation of kind left nothing to let
// back in, and returns the lines that say what each dropped, the failed prunes and the warnings
// of the prunes skipped. With keep, nothing is pruned: the revoked nodes whose revocations were
// not refreshed hold what the rotation handed out. Nor is a layer whose revocations the secrets
// record as not refreshed asked to prune, whether or not the layer checks that itself. failed
// are the prunes that failed, which leave the rotation ended all the same.
func (r *Run) prune(ctx context.Context, kind clustersecrets.RotationKind, keep bool) (lines, failed, warnings []string) {
	if keep {
		return nil, nil, []string{"the revoked nodes were not pruned: their revocations were not refreshed, and pruning could drop those that hold what the rotation handed out"}
	}
	for _, l := range r.d.Layers {
		rl, ok := l.(Revoking)
		if !ok {
			continue
		}
		if names := r.s.UnrefreshedOf(rl.Name()); len(names) > 0 {
			warnings = append(warnings, fmt.Sprintf("the %s layer was not asked to prune its revoked nodes: the secrets record the revocations of %s as not refreshed, and pruning could drop them while what they were handed is valid; refresh them, then prune them",
				rl.Name(), strs.And(names)))
			continue
		}
		line, err := rl.PruneRevoked(ctx, r, kind)
		if err != nil {
			failed = append(failed, "the revoked nodes were not pruned: "+err.Error())
			continue
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, failed, warnings
}

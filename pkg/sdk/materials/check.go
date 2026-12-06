// Package materials is the SDK's part of the managed materials images declare: the preflight of a
// command that delivers to a cluster's nodes, which refuses images that declare materials the
// secrets file lacks.
package materials

import (
	"fmt"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
)

// CheckDeclared is the preflight of a command that delivers to a cluster's nodes: it refuses
// images that declare materials the secrets file lacks, naming chalkctl secrets sync, or holds as
// another type, which no sync fixes, and returns a warning for each material whose generation
// parameters changed. image names the image in messages, as <name>@<the first 12 hex digits of
// its root hash>. Nil declarations, an image that declares nothing, pass.
func CheckDeclared(s clustersecrets.Secrets, cluster, image string, d *materials.Declarations) (warnings []string, err error) {
	if d == nil {
		return nil, nil
	}
	var lacking, otherType []string
	for _, m := range s.Missing(cluster, d) {
		if m.What == clustersecrets.OtherType {
			otherType = append(otherType, fmt.Sprintf("%s (%s; %s)", m.Material, m.Type, m.Detail))
		} else {
			lacking = append(lacking, fmt.Sprintf("%s (%s)", m.Material, m.Type))
		}
	}
	if len(otherType) > 0 {
		return nil, fmt.Errorf("cluster %s: the image %s declares materials the secrets file holds as another type:\n  %s. A material keeps its type, so declare a new name; nothing was delivered",
			cluster, image, strings.Join(otherType, ", "))
	}
	if len(lacking) > 0 {
		return nil, fmt.Errorf("cluster %s: the image %s declares materials the secrets file lacks:\n  %s. Generate them with chalkctl secrets sync --cluster %s; nothing was delivered",
			cluster, image, strings.Join(lacking, ", "), cluster)
	}
	for _, c := range s.Adopt(cluster, d) {
		warnings = append(warnings, fmt.Sprintf("cluster %s: material %s: generation parameters changed; rotate to adopt them", cluster, c.Material))
	}
	return warnings, nil
}

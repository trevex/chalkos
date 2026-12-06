package clustersecrets

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// What a rotation changes besides a cluster's materials: the fleet's OS CA, and a cluster's node
// CA.
const (
	TargetOSCA   = "os-ca"
	TargetNodeCA = "node-ca"
)

// Target is a rotation's target: the fleet's OS CA, a cluster's node CA, or a material or a group
// of materials a cluster's images declare. Cluster is empty for the OS CA.
type Target struct {
	Cluster, Name string
}

// IsOSCA and IsNodeCA report whether t is a core target.
func (t Target) IsOSCA() bool   { return t.Name == TargetOSCA }
func (t Target) IsNodeCA() bool { return t.Name == TargetNodeCA }

// String is the target as chalkctl rotate takes it: os-ca or <cluster>/<name>.
func (t Target) String() string {
	if t.Cluster == "" {
		return t.Name
	}
	return t.Cluster + "/" + t.Name
}

// ParseTarget reads a rotate argument against the fleet's clusters, in name order: os-ca,
// <cluster>/<name>, or <name> alone while the fleet has one cluster.
func ParseTarget(arg string, clusters []string) (Target, error) {
	if arg == TargetOSCA {
		return Target{Name: TargetOSCA}, nil
	}
	cluster, name, prefixed := strings.Cut(arg, "/")
	if arg == "" {
		return Target{}, errors.New("no target; name one as os-ca or <cluster>/<material or group>")
	}
	if !prefixed {
		name = arg
		switch len(clusters) {
		case 1:
			return Target{Cluster: clusters[0], Name: name}, nil
		case 0:
			return Target{}, fmt.Errorf("the fleet documents have no cluster to rotate %s of", name)
		}
		return Target{}, fmt.Errorf("the fleet has the clusters %s; name the target as <cluster>/%s", strs.And(clusters), name)
	}
	switch {
	case cluster == "" || name == "" || strings.Contains(name, "/"):
		return Target{}, fmt.Errorf("%q is no target; name one as os-ca or <cluster>/<material or group>", arg)
	case name == TargetOSCA:
		return Target{}, errors.New("os-ca is the fleet's; name it without a cluster")
	case !slices.Contains(clusters, cluster):
		return Target{}, fmt.Errorf("no cluster %s in the fleet documents (they have: %s)", cluster, strings.Join(clusters, ", "))
	}
	return Target{Cluster: cluster, Name: name}, nil
}

// Materials are the materials t rotates in d, the declarations of its cluster's images: the
// material of its name, or every material whose group is its name, in name order; none for a core
// target. A leaf is refused with the material that issues it, and a material of a group with the
// group: a group's materials rotate together.
func (t Target) Materials(d *materials.Declarations) ([]string, error) {
	if t.IsOSCA() || t.IsNodeCA() {
		return nil, nil
	}
	if t.Name == "" {
		return nil, fmt.Errorf("no target of cluster %s named", t.Cluster)
	}
	if d == nil || len(d.Materials) == 0 {
		return nil, fmt.Errorf("the images of cluster %s declare no materials, so it has no %s to rotate", t.Cluster, t.Name)
	}
	if m, ok := d.Materials[t.Name]; ok {
		if m.Group != "" {
			return nil, fmt.Errorf("%s rotates with its group %s; rotate %s", t.Name, m.Group, Target{t.Cluster, m.Group})
		}
		return []string{t.Name}, nil
	}
	if leaf, ok := d.Leaves[t.Name]; ok {
		from := leaf.From
		if g := d.Materials[from].Group; g != "" {
			return nil, fmt.Errorf("%s is a leaf, issued per node; rotate %s, the group of %s, which issues it", t.Name, g, from)
		}
		return nil, fmt.Errorf("%s is a leaf, issued per node; rotate %s, which issues it", t.Name, from)
	}
	var names []string
	for _, name := range slices.Sorted(maps.Keys(d.Materials)) {
		if d.Materials[name].Group == t.Name {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("cluster %s declares no material or group %s (it has: %s)", t.Cluster, t.Name, strings.Join(Targets(d), ", "))
	}
	return names, nil
}

// Targets are what a cluster with the declarations d rotates besides its node CA: its groups and
// the materials of none, in name order.
func Targets(d *materials.Declarations) []string {
	if d == nil {
		return nil
	}
	seen := map[string]bool{}
	for name, m := range d.Materials {
		if m.Group != "" {
			name = m.Group
		}
		seen[name] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

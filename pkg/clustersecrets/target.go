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

// What a rotation changes besides the cluster's materials: its cluster CA and its node issuer.
const (
	TargetCA         = "ca"
	TargetNodeIssuer = "node-issuer"
)

// Target is a rotation's target: a cluster's CA, its node issuer, or a material or a group of
// materials its images declare.
type Target struct {
	Cluster, Name string
}

// IsCA and IsNodeIssuer report whether t is a core target.
func (t Target) IsCA() bool         { return t.Name == TargetCA }
func (t Target) IsNodeIssuer() bool { return t.Name == TargetNodeIssuer }

// String is the target as chalkctl rotate takes it: <cluster>/<name>.
func (t Target) String() string { return t.Cluster + "/" + t.Name }

// ParseTarget reads a rotate argument against the clusters the documents name, in name order:
// <cluster>/<name>, or <name> alone while they name one cluster.
func ParseTarget(arg string, clusters []string) (Target, error) {
	if arg == "os-ca" || strings.HasSuffix(arg, "/os-ca") {
		return Target{}, errors.New("os-ca is gone: each cluster has its own CA; rotate <cluster>/ca")
	}
	cluster, name, prefixed := strings.Cut(arg, "/")
	if arg == "" {
		return Target{}, errors.New("no target; name one as <cluster>/ca, <cluster>/node-issuer or <cluster>/<material or group>")
	}
	if !prefixed {
		name = arg
		switch len(clusters) {
		case 1:
			return Target{Cluster: clusters[0], Name: name}, nil
		case 0:
			return Target{}, fmt.Errorf("the documents have no cluster to rotate %s of", name)
		}
		return Target{}, fmt.Errorf("the documents have the clusters %s; name the target as <cluster>/%s", strs.And(clusters), name)
	}
	switch {
	case cluster == "" || name == "" || strings.Contains(name, "/"):
		return Target{}, fmt.Errorf("%q is no target; name one as <cluster>/ca, <cluster>/node-issuer or <cluster>/<material or group>", arg)
	case !slices.Contains(clusters, cluster):
		return Target{}, fmt.Errorf("no cluster %s in the documents (they have: %s)", cluster, strings.Join(clusters, ", "))
	}
	return Target{Cluster: cluster, Name: name}, nil
}

// Materials are the materials t rotates in d, the declarations of its cluster's images: the
// material of its name, or every material whose group is its name, in name order; none for a core
// target. A leaf is refused with the material that issues it, and a material of a group with the
// group: a group's materials rotate together.
func (t Target) Materials(d *materials.Declarations) ([]string, error) {
	if t.IsCA() || t.IsNodeIssuer() {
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

// Targets are what a cluster with the declarations d rotates besides its CA and node issuer: its
// groups and the materials of none, in name order.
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

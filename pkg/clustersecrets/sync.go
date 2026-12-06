package clustersecrets

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/materials"
)

// ClusterDeclarations are a fleet cluster and what its images declare: nil Declarations when its
// images are not at hand, which adds the cluster and changes none of its materials.
type ClusterDeclarations struct {
	Name, Flavor string
	Declarations *materials.Declarations
}

// What Sync, Prune and Missing report of a material.
const (
	Generated          = "generated"
	Orphaned           = "orphaned"
	DeclaredAgain      = "declared again"
	RotateToAdopt      = "rotate to adopt"
	Removed            = "removed"
	DeclarationsUnread = "declarations not read"
	Lacking            = "missing"
	OtherType          = "of another type"
)

// Change is what Sync or Prune did to one material, or what Missing found, for chalkctl to print.
type Change struct {
	Cluster, Material string
	Type              materials.Type
	// Description is the type and what the material is generated from, such as "random, 32
	// bytes", where the declaration is at hand; else the type alone.
	Description string
	// What is "generated", "orphaned", "declared again", "rotate to adopt", "removed",
	// "declarations not read", "missing" or "of another type".
	What   string
	Detail string
}

// Changed reports whether the change changed the file: a rotation to adopt, declarations not read,
// a missing material and one of another type change nothing.
func (c Change) Changed() bool {
	return c.What != RotateToAdopt && c.What != DeclarationsUnread && c.What != Lacking && c.What != OtherType
}

// AnyChanged reports whether any of the changes changed the file.
func AnyChanged(changes []Change) bool {
	return slices.ContainsFunc(changes, Change.Changed)
}

// Sync brings the file in step with the fleet's clusters and their declarations: it adds the
// clusters it lacks with their node CA, generates every declared material it lacks, marks orphaned
// those no cluster image declares any more and reports those whose generation parameters changed,
// which a rotation adopts. It never replaces a value. A material whose declared type differs from
// the file's, and declarations that generate a file Validate refuses, are errors, and Sync then
// changes nothing. It leaves StoreVersion as it is; the
// command that writes the file moves it on.
func (s *Secrets) Sync(clusters []ClusterDeclarations, now time.Time) ([]Change, error) {
	next, err := s.Clone()
	if err != nil {
		return nil, err
	}
	var changes []Change
	for _, cd := range slices.SortedFunc(slices.Values(clusters), func(a, b ClusterDeclarations) int { return strings.Compare(a.Name, b.Name) }) {
		c := next.Clusters[cd.Name]
		if c == nil {
			if err := next.AddCluster(cd.Name, cd.Flavor, now); err != nil {
				return nil, err
			}
			c = next.Clusters[cd.Name]
			changes = append(changes, Change{Cluster: cd.Name, Material: materials.NodeCA, Type: materials.X509CA, Description: string(materials.X509CA), What: Generated})
		} else if err := next.CheckFlavor(cd.Name, cd.Flavor); err != nil {
			return nil, err
		}
		if cd.Declarations == nil {
			changes = append(changes, Change{Cluster: cd.Name, What: DeclarationsUnread})
			continue
		}
		cc, err := syncCluster(cd.Name, c, cd.Declarations, now)
		if err != nil {
			return nil, err
		}
		changes = append(changes, cc...)
	}
	if err := next.Validate(); err != nil {
		return nil, fmt.Errorf("the synced secrets file: %w", err)
	}
	*s = next
	return changes, nil
}

// CheckFlavor refuses the flavor the fleet documents give a cluster the file holds with another:
// a cluster keeps its flavor. A cluster the file lacks has any.
func (s Secrets) CheckFlavor(cluster, flavor string) error {
	if c := s.Clusters[cluster]; c != nil && c.Flavor != flavor {
		return fmt.Errorf("cluster %s: the secrets file holds it as a cluster of %s and the fleet documents as one of %s; a cluster keeps its flavor", cluster, flavorName(c.Flavor), flavorName(flavor))
	}
	return nil
}

func flavorName(flavor string) string {
	if flavor == "" {
		return "no flavor"
	}
	return "the flavor " + flavor
}

// syncCluster brings one cluster in step with its declarations.
func syncCluster(name string, c *Cluster, d *materials.Declarations, now time.Time) ([]Change, error) {
	var changes []Change
	for _, m := range slices.Sorted(maps.Keys(d.Materials)) {
		declared := d.Materials[m]
		change := Change{Cluster: name, Material: m, Type: declared.Type, Description: declared.Describe()}
		have := c.Materials[m]
		switch {
		case have == nil:
			v, err := GenerateValue(declared, now)
			if err != nil {
				return nil, fmt.Errorf("cluster %s: material %s: %w", name, m, err)
			}
			if c.Materials == nil {
				c.Materials = map[string]*Material{}
			}
			c.Materials[m] = &Material{Type: declared.Type, Current: v, Declaration: declared.Digest()}
			change.What = Generated
		case have.Type != declared.Type:
			return nil, fmt.Errorf("cluster %s: material %s is %s in the secrets file and %s in the image's declarations; a material keeps its type, so declare a new name", name, m, have.Type, declared.Type)
		case have.Orphaned:
			have.Orphaned = false
			change.What = DeclaredAgain
		}
		if change.What != "" {
			changes = append(changes, change)
		}
		if have != nil && have.Declaration != "" && have.Declaration != declared.Digest() {
			changes = append(changes, Change{Cluster: name, Material: m, Type: declared.Type, Description: declared.Describe(), What: RotateToAdopt,
				Detail: fmt.Sprintf("generation parameters changed (declaration %s → %s)", shortDigest(have.Declaration), shortDigest(declared.Digest()))})
		}
	}
	for _, m := range slices.Sorted(maps.Keys(c.Materials)) {
		have := c.Materials[m]
		if _, ok := d.Materials[m]; ok || have.Orphaned {
			continue
		}
		have.Orphaned = true
		changes = append(changes, Change{Cluster: name, Material: m, Type: have.Type, Description: string(have.Type), What: Orphaned})
	}
	return changes, nil
}

// shortDigest is a digest cut to its first twelve hex digits, as chalkctl prints digests.
func shortDigest(digest string) string {
	if digest == "" {
		return "none"
	}
	if len(digest) > len("sha256:")+12 {
		return digest[:len("sha256:")+12] + "…"
	}
	return digest
}

// Prune removes the cluster's orphaned materials but those the declarations, what the cluster's
// images declare now, declare again: their mark is stale, so Prune clears it and keeps them.
func (s *Secrets) Prune(cluster string, d *materials.Declarations) []Change {
	if s.Clusters[cluster] == nil {
		return nil
	}
	s.own()
	c := s.Clusters[cluster]
	var changes []Change
	for _, m := range slices.Sorted(maps.Keys(c.Materials)) {
		have := c.Materials[m]
		if !have.Orphaned {
			continue
		}
		if d != nil {
			if declared, ok := d.Materials[m]; ok {
				have.Orphaned = false
				changes = append(changes, Change{Cluster: cluster, Material: m, Type: have.Type, Description: declared.Describe(), What: DeclaredAgain})
				continue
			}
		}
		delete(c.Materials, m)
		changes = append(changes, Change{Cluster: cluster, Material: m, Type: have.Type, Description: string(have.Type), What: Removed})
	}
	return changes
}

// Missing are the materials the declarations declare and the cluster's part of the file lacks, or
// holds marked orphaned, which a sync clears, in name order; every declared material when the file
// holds no such cluster. A material the file holds as another type is "of another type", which no
// sync fixes.
func (s Secrets) Missing(cluster string, d *materials.Declarations) []Change {
	if d == nil {
		return nil
	}
	var missing []Change
	for _, m := range slices.Sorted(maps.Keys(d.Materials)) {
		declared := d.Materials[m]
		change := Change{Cluster: cluster, Material: m, Type: declared.Type, Description: declared.Describe(), What: Lacking}
		if c := s.Clusters[cluster]; c != nil && c.Materials[m] != nil {
			have := c.Materials[m]
			switch {
			case have.Type != declared.Type:
				change.What, change.Detail = OtherType, fmt.Sprintf("%s in the secrets file", have.Type)
			case !have.Orphaned:
				continue
			}
		}
		missing = append(missing, change)
	}
	return missing
}

// Adopt lists the cluster's materials whose generation parameters differ from the declarations',
// which a rotation adopts.
func (s Secrets) Adopt(cluster string, d *materials.Declarations) []Change {
	c := s.Clusters[cluster]
	if c == nil || d == nil {
		return nil
	}
	var adopt []Change
	for _, m := range slices.Sorted(maps.Keys(d.Materials)) {
		declared := d.Materials[m]
		if have := c.Materials[m]; have != nil && have.Type == declared.Type && have.Declaration != "" && have.Declaration != declared.Digest() {
			adopt = append(adopt, Change{Cluster: cluster, Material: m, Type: declared.Type, Description: declared.Describe(), What: RotateToAdopt})
		}
	}
	return adopt
}

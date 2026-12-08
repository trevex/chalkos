package clustersecrets

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/materials"
)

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
	Material string
	Type     materials.Type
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

// Sync brings the file in step with the declarations of the cluster's images: it generates every
// declared material it lacks, marks orphaned those no image declares any more and reports those
// whose generation parameters changed, which a rotation adopts. It never replaces a value. nil
// declarations, of images not at hand, change nothing. Declarations of another flavor than the
// file's, a material whose declared type differs from the file's, and declarations that generate a
// file Validate refuses, are errors, and Sync then changes nothing. It leaves StoreVersion as it
// is; the command that writes the file moves it on.
func (s *Secrets) Sync(d *materials.Declarations, now time.Time) ([]Change, error) {
	if d == nil {
		return []Change{{What: DeclarationsUnread}}, nil
	}
	if err := s.CheckFlavor(d.Flavor); err != nil {
		return nil, err
	}
	next, err := s.Clone()
	if err != nil {
		return nil, err
	}
	changes, err := next.sync(d, now)
	if err != nil {
		return nil, err
	}
	if err := next.Validate(); err != nil {
		return nil, fmt.Errorf("the synced secrets file: %w", err)
	}
	*s = next
	return changes, nil
}

// CheckFlavor refuses a flavor other than the one the file holds the cluster as: a cluster keeps
// its flavor.
func (s Secrets) CheckFlavor(flavor string) error {
	if s.Flavor != flavor {
		return fmt.Errorf("cluster %s: the secrets file holds it as a cluster of %s and the documents as one of %s; a cluster keeps its flavor", s.Cluster, flavorName(s.Flavor), flavorName(flavor))
	}
	return nil
}

func flavorName(flavor string) string {
	if flavor == "" {
		return "no flavor"
	}
	return "the flavor " + flavor
}

// sync brings the materials in step with the declarations.
func (s *Secrets) sync(d *materials.Declarations, now time.Time) ([]Change, error) {
	name := s.Cluster
	var changes []Change
	for _, m := range slices.Sorted(maps.Keys(d.Materials)) {
		declared := d.Materials[m]
		change := Change{Material: m, Type: declared.Type, Description: declared.Describe()}
		have := s.Materials[m]
		switch {
		case have == nil:
			v, err := GenerateValue(declared, now)
			if err != nil {
				return nil, fmt.Errorf("cluster %s: material %s: %w", name, m, err)
			}
			if s.Materials == nil {
				s.Materials = map[string]*Material{}
			}
			s.Materials[m] = &Material{Type: declared.Type, Current: v, Declaration: declared.Digest()}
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
			changes = append(changes, Change{Material: m, Type: declared.Type, Description: declared.Describe(), What: RotateToAdopt,
				Detail: fmt.Sprintf("generation parameters changed (declaration %s → %s)", shortDigest(have.Declaration), shortDigest(declared.Digest()))})
		}
	}
	for _, m := range slices.Sorted(maps.Keys(s.Materials)) {
		have := s.Materials[m]
		if _, ok := d.Materials[m]; ok || have.Orphaned {
			continue
		}
		have.Orphaned = true
		changes = append(changes, Change{Material: m, Type: have.Type, Description: string(have.Type), What: Orphaned})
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

// Prune removes the orphaned materials but those the declarations, what the cluster's images
// declare now, declare again: their mark is stale, so Prune clears it and keeps them.
func (s *Secrets) Prune(d *materials.Declarations) []Change {
	s.own()
	var changes []Change
	for _, m := range slices.Sorted(maps.Keys(s.Materials)) {
		have := s.Materials[m]
		if !have.Orphaned {
			continue
		}
		if d != nil {
			if declared, ok := d.Materials[m]; ok {
				have.Orphaned = false
				changes = append(changes, Change{Material: m, Type: have.Type, Description: declared.Describe(), What: DeclaredAgain})
				continue
			}
		}
		delete(s.Materials, m)
		changes = append(changes, Change{Material: m, Type: have.Type, Description: string(have.Type), What: Removed})
	}
	return changes
}

// Missing are the materials the declarations declare and the file lacks, or holds marked
// orphaned, which a sync clears, in name order. A material the file holds as another type is "of
// another type", which no sync fixes.
func (s Secrets) Missing(d *materials.Declarations) []Change {
	if d == nil {
		return nil
	}
	var missing []Change
	for _, m := range slices.Sorted(maps.Keys(d.Materials)) {
		declared := d.Materials[m]
		change := Change{Material: m, Type: declared.Type, Description: declared.Describe(), What: Lacking}
		if have := s.Materials[m]; have != nil {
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

// Adopt lists the materials whose generation parameters differ from the declarations', which a
// rotation adopts.
func (s Secrets) Adopt(d *materials.Declarations) []Change {
	if d == nil {
		return nil
	}
	var adopt []Change
	for _, m := range slices.Sorted(maps.Keys(d.Materials)) {
		declared := d.Materials[m]
		if have := s.Materials[m]; have != nil && have.Type == declared.Type && have.Declaration != "" && have.Declaration != declared.Digest() {
			adopt = append(adopt, Change{Material: m, Type: declared.Type, Description: declared.Describe(), What: RotateToAdopt})
		}
	}
	return adopt
}

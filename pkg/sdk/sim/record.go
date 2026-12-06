package sim

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/simnode"
)

// loadRecord reads a run record, as chalkctl keeps it in its run directory.
func loadRecord(path string) (*engine.Record, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rec engine.Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if rec.ID == "" {
		return nil, fmt.Errorf("%s: the record names no run", path)
	}
	return &rec, nil
}

// recordImages are the images an upgrade's record stages, as scenario images: by name, with the
// root hash the record gives.
func recordImages(rec *engine.Record) []Image {
	var images []Image
	for _, name := range slices.Sorted(maps.Keys(rec.Inputs.Images)) {
		images = append(images, Image{Name: name, Root: rec.Inputs.Images[name].To})
	}
	return images
}

// imageOf is the image the record's upgrade gives node, "" for none.
func imageOf(rec *engine.Record, node string) string {
	for name, img := range rec.Inputs.Images {
		if slices.Contains(img.Nodes, node) {
			return name
		}
	}
	return ""
}

// fromRecord sets the nodes as the record left them, before New serves them: each node holds
// the record's fence; an upgrade's node runs its image once Done, keeps it staged once Staged or
// held, and staged and activated from its activation on.
func fromRecord(nodes []*simnode.Node, rec *engine.Record, images map[string]Image) {
	states := map[string]engine.NodeState{}
	for _, st := range rec.Plan {
		for name, n := range st.Nodes {
			states[name] = n.State
		}
	}
	for _, n := range nodes {
		name := n.Name
		if rec.Fence.Generation > 0 {
			n.Fence = &nodev1.Fence{Cluster: rec.Fence.Cluster, Generation: rec.Fence.Generation, Executor: rec.Fence.Executor}
		}
		image := imageOf(rec, name)
		if image == "" {
			continue
		}
		root := images[image].root()
		switch states[name] {
		case engine.Done, engine.NodeReady, engine.Releasing:
			n.Running = root
		case engine.Staged, engine.Holding:
			n.Staged = root
		case engine.Activating, engine.Rebooting:
			n.Staged, n.Active = root, true
		}
	}
}

// expand completes the scenario from the run records its clusters start from: their images join
// the scenario's, and a run that resumes a cluster's record takes from it what it does not set.
// It gives the records by cluster.
func (sc Scenario) expand() (Scenario, map[string]*engine.Record, error) {
	records := map[string]*engine.Record{}
	for i, c := range sc.Clusters {
		if c.From == "" {
			continue
		}
		rec, err := loadRecord(c.From)
		if err != nil {
			return sc, nil, fmt.Errorf("clusters[%d].from: %w", i, err)
		}
		records[c.Name] = rec
		sc.Images = slices.Clone(sc.Images)
		for _, img := range recordImages(rec) {
			k := slices.IndexFunc(sc.Images, func(have Image) bool { return have.Name == img.Name })
			switch {
			case k < 0:
				sc.Images = append(sc.Images, img)
			case sc.Images[k].Root == "":
				sc.Images[k].Root = img.Root
			case sc.Images[k].Root != img.Root:
				return sc, nil, fmt.Errorf("images[%d].root: %s is not %s, the root of %s that run %s staged", k, sc.Images[k].Root, img.Root, img.Name, rec.ID)
			}
		}
	}
	sc.Runs = slices.Clone(sc.Runs)
	for i, r := range sc.Runs {
		if rec := records[r.Resume]; rec != nil {
			sc.Runs[i] = resumeOf(r, rec)
			sc.Runs[i].Cluster = cmpOr(r.Cluster, r.Resume)
		}
	}
	return sc, records, nil
}

// resumeOf completes a run that resumes cluster c's record from it: its executor, kind, image,
// nodes and flags are the record's unless it sets them.
func resumeOf(r Run, rec *engine.Record) Run {
	r.Executor = cmpOr(r.Executor, rec.Executor)
	if r.Kind == "" {
		r.Kind = rec.Kind
	}
	if r.Image == "" && len(rec.Inputs.Images) == 1 {
		for name := range rec.Inputs.Images {
			r.Image = name
		}
	}
	if r.Nodes == nil {
		r.Nodes = rec.Inputs.Nodes
	}
	if r.Flags.MaxUnavailable == 0 {
		r.Flags.MaxUnavailable = rec.Inputs.MaxUnavailable
	}
	r.Flags.AllowDisruption = r.Flags.AllowDisruption || rec.Inputs.AllowDisruption
	if r.Flags.MaxPause == 0 {
		r.Flags.MaxPause, _ = time.ParseDuration(rec.Inputs.MaxPause)
	}
	if r.Flags.Set == nil && len(rec.Inputs.Set) > 0 {
		r.Flags.Set = map[string]map[string]any{}
		for fl, flags := range rec.Inputs.Set {
			r.Flags.Set[fl] = map[string]any{}
			for k, v := range flags {
				r.Flags.Set[fl][k] = v
			}
		}
	}
	return r
}

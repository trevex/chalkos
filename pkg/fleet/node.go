package fleet

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// NodeConfig is a node's config as the fleet documents give it.
type NodeConfig struct {
	// Name is the node's name, which its node certificate carries.
	Name string
	// Cluster and Pool name the node's cluster and the pool that lists it.
	Cluster, Pool string
	// Documents are the documents of the node's files, in their order, as the set's filters leave
	// them.
	Documents []config.Document
	// ImageName is the name of the image the node's pool names; ImageDir is that image's
	// directory, absolute, or ImageOCI its reference in a registry, as its source names one of
	// them.
	ImageName, ImageDir, ImageOCI string
	// Image is the image's metadata.json, of its directory or its contract layer, once Resolve
	// read it. It stays on the operator's machine: the documents chalkctl delivers carry no root
	// hash.
	Image *schema.Metadata
	// documentPaths records the source file for each document.
	documentPaths map[config.ID]string
	// set is the set the config comes from, which reads an image in a registry once.
	set *Set
}

// readTimeout bounds each read of an image in a registry, so that a registry that accepts a
// connection and never answers stops the command instead of hanging it.
var readTimeout = 2 * time.Minute

// artifactRead is an OCI image as Set.Artifact read it, or why it could not.
type artifactRead struct {
	artifact *ociimage.Artifact
	err      error
}

// Files are the config files of a node in order: the Fleet's, its cluster's, its pool's, then its
// own. Each path or glob must name a file; a glob's files come in name order, and a file named
// twice counts where it comes first. Its errors name the node.
func (c *Cluster) Files(node string) ([]string, error) {
	p := c.Pool(node)
	if p == nil {
		return nil, c.noNode(node)
	}
	s := c.set
	patterns := slices.Concat(s.Fleet.Spec.Files, c.Spec.Files, p.Spec.Files, p.Spec.Machines[node].Files)
	files, err := s.expand(patterns)
	if err != nil {
		return nil, fmt.Errorf("node %s: %w", node, err)
	}
	return files, nil
}

// Node builds a node's config from its files, its pool's nodeTemplate rendered for it and its
// pool's image: their documents, of which no two share a kind and a name, as the set's filters
// leave them.
func (c *Cluster) Node(name string) (*NodeConfig, error) {
	files, err := c.Files(name)
	if err != nil {
		return nil, err
	}
	s := c.set
	var docs []config.Document
	seen := map[config.ID]string{}
	for _, f := range files {
		read, err := s.read(f)
		if err != nil {
			return nil, fmt.Errorf("node %s: %w", name, err)
		}
		for _, d := range read {
			// The set reads a file once for every node that gets it; each node gets its own copy,
			// so that changing one node's documents changes no other's.
			d.Object = schema.DeepCopy(d.Object).(map[string]any)
			if other, ok := seen[d.ID()]; ok {
				return nil, fmt.Errorf("node %s: %s and %s both hold %s", name, s.rel(other), s.rel(f), d)
			}
			seen[d.ID()] = f
			docs = append(docs, d)
		}
	}
	p := c.Pool(name)
	if p.template != nil {
		rendered, err := p.template.render(machineObject(name, p))
		if err != nil {
			return nil, fmt.Errorf("node %s: %s %s: %w", name, KindMachinePool, p.Name, err)
		}
		for _, d := range rendered {
			if other, ok := seen[d.ID()]; ok {
				return nil, fmt.Errorf("node %s: %s and the nodeTemplate of %s %s both hold %s", name, s.rel(other), KindMachinePool, p.Name, d)
			}
			seen[d.ID()] = p.Path
			docs = append(docs, d)
		}
	}
	source := s.Fleet.Spec.Images[p.Spec.ImageName].Source
	nc := &NodeConfig{
		Name: name, Cluster: c.name, Pool: p.Name, ImageName: p.Spec.ImageName,
		ImageDir: source.Directory, ImageOCI: source.OCI, set: s, documentPaths: seen,
	}
	for _, filter := range s.filters {
		docs = filter(docs)
	}
	nc.Documents = docs
	return nc, nil
}

// machineObject is the machine a nodeTemplate reads: the machine its pool lists or a Machine
// document declares, as one object.
func machineObject(name string, p *Pool) map[string]any {
	m := p.Spec.Machines[name]
	facts := m.Facts
	if facts == nil {
		facts = map[string]any{}
	}
	return map[string]any{
		"metadata": map[string]any{"name": name},
		"spec": map[string]any{
			"poolRef": map[string]any{"name": p.Name},
			"address": m.Address,
			"facts":   facts,
			"locked":  m.Locked,
		},
	}
}

// Documents are the node's documents, as Node gives them.
func (c *Cluster) Documents(node string) ([]config.Document, error) {
	nc, err := c.Node(node)
	if err != nil {
		return nil, err
	}
	return nc.Documents, nil
}

// noNode is the error for a node the cluster does not have.
func (c *Cluster) noNode(node string) error {
	return fmt.Errorf("the cluster %s of the fleet %s has no node %s; its nodes are %s", c.name, c.set.Display(c.Path), node, strings.Join(c.NodeNames(), ", "))
}

// DocumentPath gives the source file of a document of the node.
func (c *NodeConfig) DocumentPath(id config.ID) string { return c.documentPaths[id] }

// StaticAddresses are the node's static addresses, as its Network documents give them.
func (c *NodeConfig) StaticAddresses() []string { return config.StaticAddresses(c.Documents) }

// Artifact is the node's image in a registry, read once per set.
func (c *NodeConfig) Artifact() (*ociimage.Artifact, error) {
	if c.ImageOCI == "" || c.set == nil {
		return nil, fmt.Errorf("the image %s of node %s comes from no registry", c.ImageName, c.Name)
	}
	a, err := c.set.Artifact(c.ImageOCI)
	if err != nil {
		return nil, fmt.Errorf("the image %s of node %s: %w", c.ImageName, c.Name, err)
	}
	return a, nil
}

// Resolve reads the metadata.json of the node's image once, from its directory or registry. The
// node's documents stay as its files give them, so its config's version does not change with
// every build of its image.
func (c *NodeConfig) Resolve() (schema.Metadata, error) {
	if c.Image != nil {
		return *c.Image, nil
	}
	if c.ImageOCI != "" {
		a, err := c.Artifact()
		if err != nil {
			return schema.Metadata{}, err
		}
		// Read checked it against the image's header: its root hash and platform.
		md := a.Metadata
		c.Image = &md
		return md, nil
	}
	file := filepath.Join(c.ImageDir, "metadata.json")
	md, err := schema.ReadMetadata(c.ImageDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return schema.Metadata{}, fmt.Errorf("the image %s of node %s: %s has no metadata.json; build the image or link its directory there", c.ImageName, c.Name, c.ImageDir)
	case err != nil:
		return schema.Metadata{}, fmt.Errorf("the image %s of node %s: %w", c.ImageName, c.Name, err)
	}
	switch {
	case md.RootHash == "":
		return schema.Metadata{}, fmt.Errorf("the image %s of node %s: %s names no root hash", c.ImageName, c.Name, file)
	case !schema.IsRootHash(md.RootHash):
		return schema.Metadata{}, fmt.Errorf("the image %s of node %s: %s names the root hash %q, which is not 64 lower-case hex digits", c.ImageName, c.Name, file, md.RootHash)
	case md.Name == "":
		return schema.Metadata{}, fmt.Errorf("the image %s of node %s: %s names no image name; it is no node image", c.ImageName, c.Name, file)
	case md.Platform == "":
		return schema.Metadata{}, fmt.Errorf("the image %s of node %s: %s names no platform", c.ImageName, c.Name, file)
	}
	c.Image = &md
	return md, nil
}

// Artifact reads the OCI image ref names once per set, and so once per command; later calls
// return the first call's result. A read runs under the context Load was given, for readTimeout
// at most.
func (s *Set) Artifact(ref string) (*ociimage.Artifact, error) {
	// The lock is held across the read, so reads of different references wait for each other;
	// a fleet's nodes name few images, and every node waits for its image anyway.
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.artifacts[ref]; ok {
		return r.artifact, r.err
	}
	parent := s.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, readTimeout)
	defer cancel()
	a, err := ociimage.Read(ctx, ref, authn.DefaultKeychain)
	if err != nil && parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("the registry of %s did not answer within %s: %w", ref, readTimeout, err)
	}
	if s.artifacts == nil {
		s.artifacts = map[string]artifactRead{}
	}
	s.artifacts[ref] = artifactRead{a, err}
	return a, err
}

// expand lists the files of paths and globs, each of which must name one at least, once each in
// the order they are first named. A glob skips the directories it matches; a path that names a
// directory alone is refused.
func (s *Set) expand(patterns []string) ([]string, error) {
	var files []string
	seen := map[string]bool{}
	for _, p := range patterns {
		matches, err := filepath.Glob(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.rel(p), err)
		}
		var named, dirs []string
		for _, m := range matches {
			// A glob matches a link whose target is gone as well.
			info, err := os.Stat(m)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", s.rel(p), err)
			}
			if info.IsDir() {
				dirs = append(dirs, m)
				continue
			}
			named = append(named, m)
		}
		if len(named) == 0 {
			if len(dirs) > 0 {
				return nil, fmt.Errorf("%s names only the directory %s; name its files, such as %s", s.rel(p), s.rel(dirs[0]), filepath.Join(s.rel(dirs[0]), "*.yaml"))
			}
			return nil, fmt.Errorf("%s names no file", s.rel(p))
		}
		for _, f := range named {
			if !seen[f] {
				seen[f] = true
				files = append(files, f)
			}
		}
	}
	return files, nil
}

// read parses a config file once; nodes that read it side by side may each parse it.
func (s *Set) read(file string) ([]config.Document, error) {
	s.parsedMu.Lock()
	docs, ok := s.parsed[file]
	s.parsedMu.Unlock()
	if ok {
		return docs, nil
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	docs, err = config.Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.rel(file), err)
	}
	s.parsedMu.Lock()
	s.parsed[file] = docs
	s.parsedMu.Unlock()
	return docs, nil
}

// rel is a path or glob as messages name it: relative to the directory of the fleet documents
// where it is below it.
func (s *Set) rel(p string) string {
	for _, dir := range []string{s.dir, escapeGlob(s.dir)} {
		if r, err := filepath.Rel(dir, p); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
	}
	return p
}

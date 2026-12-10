package fleet

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// NodeConfig is a node's config as the cluster files give it.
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
	// docs are the documents the config comes from, which read an image in a registry once.
	docs *Documents
}

// readTimeout bounds each read of an image in a registry, so that a registry that accepts a
// connection and never answers stops the command instead of hanging it.
var readTimeout = 2 * time.Minute

// artifactRead is an OCI image as Documents.Artifact read it, or why it could not.
type artifactRead struct {
	artifact *ociimage.Artifact
	err      error
}

// Files are the config files of a node in order: its cluster's, its pool's, then its own. Each path or glob must name a file; a glob's files come in name order, and a file named
// twice counts where it comes first. Its errors name the node.
func (c *Cluster) Files(node string) ([]string, error) {
	p := c.Pool(node)
	if p == nil {
		return nil, c.noNode(node)
	}
	patterns := slices.Concat(c.Spec.Files, p.Spec.Files, p.Spec.Machines[node].Files)
	files, err := c.docs.source.Expand(patterns)
	if err != nil {
		return nil, fmt.Errorf("node %s: %w", node, err)
	}
	return files, nil
}

// Expand lists the config files of paths and globs as the cluster's files hold them, resolved,
// each naming one at least, once each in the order first named, as Files does for a node.
func (c *Cluster) Expand(patterns []string) ([]string, error) { return c.docs.source.Expand(patterns) }

// ReadConfig parses a config file of the cluster, as Expand lists it, once per load of the
// documents; the caller must not change the documents it returns.
func (c *Cluster) ReadConfig(file string) ([]config.Document, error) { return c.docs.read(file) }

// Node builds a node's config from its files, its pool's nodeTemplate rendered for it and its
// pool's image: their documents, of which no two share a kind and a name, as the set's filters
// leave them.
func (c *Cluster) Node(name string) (*NodeConfig, error) {
	files, err := c.Files(name)
	if err != nil {
		return nil, err
	}
	s := c.docs
	var docs []config.Document
	seen := map[config.ID]string{}
	for _, f := range files {
		read, err := s.read(f)
		if err != nil {
			return nil, fmt.Errorf("node %s: %w", name, err)
		}
		for _, d := range read {
			// The documents read a file once for every node that gets it; each node gets its own copy,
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
	source := c.Spec.Images[p.Spec.ImageName].Source
	nc := &NodeConfig{
		Name: name, Cluster: c.name, Pool: p.Name, ImageName: p.Spec.ImageName,
		ImageDir: source.Directory, ImageOCI: source.OCI, docs: s, documentPaths: seen,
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
	return fmt.Errorf("the cluster %s of %s has no node %s; its nodes are %s", c.name, c.docs.Display(c.Path), node, strings.Join(c.NodeNames(), ", "))
}

// DocumentPath gives the source file of a document of the node.
func (c *NodeConfig) DocumentPath(id config.ID) string { return c.documentPaths[id] }

// StaticAddresses are the node's static addresses, as its Network documents give them.
func (c *NodeConfig) StaticAddresses() []string { return config.StaticAddresses(c.Documents) }

// Artifact is the node's image in a registry, read once per load of the documents through the
// Mirror and Registry documents of the node that reads it first, as RegistrySources gives them.
func (c *NodeConfig) Artifact() (*ociimage.Artifact, error) {
	if c.ImageOCI == "" || c.docs == nil {
		return nil, fmt.Errorf("the image %s of node %s comes from no registry", c.ImageName, c.Name)
	}
	a, err := c.docs.artifact(c.ImageOCI, c.Documents)
	if err != nil {
		return nil, fmt.Errorf("the image %s of node %s: %w", c.ImageName, c.Name, err)
	}
	return a, nil
}

// RegistrySources are the sources of ref for the node: the Mirror and Registry documents of its
// own config, read as the documents' Registry reader.
func (c *NodeConfig) RegistrySources(ref string) ([]ociimage.Source, error) {
	return c.docs.sources(ref, c.Documents)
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

// artifact reads the OCI image ref names once per load of the documents, and so once per command,
// through the Mirror and Registry documents among docs; later calls return the first call's
// result, whatever their documents. A read runs under the context the documents were read with,
// for readTimeout at most.
func (s *Documents) artifact(ref string, docs []config.Document) (*ociimage.Artifact, error) {
	// The lock is held across the read, so reads of different references wait for each other;
	// a cluster's nodes name few images, and every node waits for its image anyway.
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
	sources, err := s.sources(ref, docs)
	var a *ociimage.Artifact
	if err == nil {
		a, err = ociimage.Read(ctx, ref, sources)
	}
	if err != nil && parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("the registry of %s did not answer within %s: %w", ref, readTimeout, err)
	}
	if err != nil {
		if _, rerr := s.reader(); rerr != nil {
			err = fmt.Errorf("%w (the credentials for registries did not load: %v)", err, rerr)
		}
	}
	if s.artifacts == nil {
		s.artifacts = map[string]artifactRead{}
	}
	s.artifacts[ref] = artifactRead{a, err}
	return a, err
}

// reader is who reads images in registries, as Options.Registry gave it once; on its error, the
// default keychain alone, and readerErr says why.
func (s *Documents) reader() (r ociimage.Reader, readerErr error) {
	if s.registry != nil {
		if r, readerErr = s.registry(); readerErr == nil {
			return r, nil
		}
	}
	return ociimage.Reader{Keychain: authn.DefaultKeychain}, readerErr
}

// sources are the sources of ref through the Mirror and Registry documents among docs, for the
// documents' reader, or those Options.Sources gives.
func (s *Documents) sources(ref string, docs []config.Document) ([]ociimage.Source, error) {
	if s.sourcesOf != nil {
		return s.sourcesOf(ref)
	}
	regs, err := config.RegistriesOf(docs, nil)
	if err != nil {
		return nil, err
	}
	r, _ := s.reader()
	return ociimage.RegistrySources(ref, regs, r)
}

// Artifact reads the OCI image ref names once per load of the cluster's documents, as
// NodeConfig.Artifact does, through the Mirror and Registry documents of the first node, by name,
// that runs it; through the registry alone when no node does.
func (c *Cluster) Artifact(ref string) (*ociimage.Artifact, error) {
	for _, name := range c.NodeNames() {
		p := c.Pool(name)
		if c.Spec.Images[p.Spec.ImageName].Source.OCI != ref {
			continue
		}
		// A node that does not build reads its image nowhere; the next one may.
		if nc, err := c.Node(name); err == nil {
			return c.docs.artifact(ref, nc.Documents)
		}
	}
	return c.docs.artifact(ref, nil)
}

// read parses a config file of the documents' source once; nodes that read it side by side may
// each parse it.
func (s *Documents) read(file string) ([]config.Document, error) {
	s.parsedMu.Lock()
	docs, ok := s.parsed[file]
	s.parsedMu.Unlock()
	if ok {
		return docs, nil
	}
	docs, err := s.source.Read(file)
	if err != nil {
		return nil, err
	}
	s.parsedMu.Lock()
	s.parsed[file] = docs
	s.parsedMu.Unlock()
	return docs, nil
}

// rel is a path or glob as messages name it: relative to the directory of the cluster files
// where it is below it.
func (s *Documents) rel(p string) string { return rel(s.dir, p) }

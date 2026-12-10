// Package fleet reads cluster files: Clusters with their images, config and secrets, the
// MachinePools and Machines that name them, and the MachineConfigs they name. A Cluster names its
// flavor, its images, the config its nodes get and where its secrets are, and a pool the image,
// the config and the nodes of part of a cluster. Config comes from MachineConfigs, which configs
// names, and from config files, which files names. Load reads a file or a folder of files, whose
// paths are relative to the file that declares them and whose file lists allow globs;
// Documents.Cluster gives one cluster to work on. Read takes documents already read, such as the
// chalkos controller's objects, which name MachineConfigs alone.
package fleet

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
)

const (
	// APIVersion is the API version of cluster files.
	APIVersion = apiGroup + "/v1alpha1"
	// DefaultFile is what chalkctl reads in the current directory when neither --file nor
	// $CHALKOSFILE names cluster files.
	DefaultFile = "chalkos.yaml"
	// Env names the cluster files when --file does not.
	Env = "CHALKOSFILE"
	// ClusterEnv names the cluster of the cluster files a command runs on when --cluster does
	// not.
	ClusterEnv = "CHALKOSCLUSTER"
)

// apiGroup is the API group of cluster documents.
const apiGroup = "fleet.chalkos.dev"

// The kinds chalkctl reads.
const (
	KindCluster       = "Cluster"
	KindMachinePool   = "MachinePool"
	KindMachine       = "Machine"
	KindMachineConfig = "MachineConfig"
)

// controllerKinds are kinds of cluster files that only the chalkos controller reads.
var controllerKinds = []string{
	"ProvisionClass", "Provision", "Endpoint", "Operation", "CronOperation", "OperationPolicy",
}

// Metadata names a document.
type Metadata struct {
	Name string `json:"name"`
}

// Document is a cluster document as it is written.
type Document[S any] struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       S        `json:"spec"`
}

// Ref names another document.
type Ref struct {
	Name string `json:"name"`
}

// Image is an image of a cluster's catalogue.
type Image struct {
	Source ImageSource `json:"source"`
}

// ImageSource is where an image comes from, exactly one of: the directory of an image build, as
// nix build makes it, or the image's reference in an OCI registry.
type ImageSource struct {
	Directory string `json:"directory,omitempty"`
	// OCI names the image's registry and a tag or a digest, such as ghcr.io/example/node-metal:v1.
	OCI string `json:"oci,omitempty"`
}

// SecretsSource is where a cluster's secrets are. chalkctl reads file alone.
type SecretsSource struct {
	File      *SecretsFile   `json:"file,omitempty"`
	SecretRef *Ref           `json:"secretRef,omitempty"`
	OpenBao   map[string]any `json:"openbao,omitempty"`
}

// SecretsFile is a secrets file, age or SOPS, relative to the Cluster document.
type SecretsFile struct {
	Path string `json:"path"`
}

// BootstrapClient is a client certificate of a Bootstrap CA, with its key, that installs the
// cluster's machines in maintenance mode when their image carries that CA: exactly one of a file,
// which chalkctl reads, and a kubernetes.io/tls Secret, which the chalkos controller reads.
type BootstrapClient struct {
	File      *BootstrapClientFile `json:"file,omitempty"`
	SecretRef *Ref                 `json:"secretRef,omitempty"`
}

// BootstrapClientFile is a PEM file of a client certificate and its key, relative to the Cluster
// document.
type BootstrapClientFile struct {
	Path string `json:"path"`
}

// RotationPolicy says whether the controller rotates a cluster's CAs and materials in their
// renewal window.
type RotationPolicy struct {
	Auto bool `json:"auto"`
}

// Rollout are a cluster's defaults for runs, which a pool narrows.
type Rollout struct {
	MaxUnavailable  int    `json:"maxUnavailable,omitempty"`
	StopOnFailure   *bool  `json:"stopOnFailure,omitempty"`
	Trial           string `json:"trial,omitempty"`
	AllowDisruption bool   `json:"allowDisruption,omitempty"`
}

// ClusterSpec is a Cluster's spec.
type ClusterSpec struct {
	// Flavor is the flavor every image of the cluster carries; empty for plain images.
	Flavor string `json:"flavor,omitempty"`
	// Images are the cluster's images by name, which its pools name in imageName.
	Images map[string]Image `json:"images,omitempty"`
	// Configs are the MachineConfigs every node gets first; Files the config files it gets
	// next, resolved.
	Configs []Ref          `json:"configs,omitempty"`
	Files   []string       `json:"files,omitempty"`
	Secrets *SecretsSource `json:"secrets,omitempty"`
	// BootstrapClients are what an install presents to a machine whose image carries a Bootstrap
	// CA: the first of them that CA issued.
	BootstrapClients []BootstrapClient `json:"bootstrapClients,omitempty"`
	Rollout          *Rollout          `json:"rollout,omitempty"`
	RotationPolicy   *RotationPolicy   `json:"rotationPolicy,omitempty"`
}

// PoolSpec is a MachinePool's spec.
type PoolSpec struct {
	ClusterRef Ref      `json:"clusterRef"`
	ImageName  string   `json:"imageName"`
	Configs    []Ref    `json:"configs,omitempty"`
	Files      []string `json:"files,omitempty"`
	Rollout    *Rollout `json:"rollout,omitempty"`
	// NodeTemplate are documents rendered for each machine of the pool, ${} CEL over machine.
	NodeTemplate []map[string]any   `json:"nodeTemplate,omitempty"`
	Machines     map[string]Machine `json:"machines,omitempty"`
}

// Machine is a machine of a pool: where chalkctl reaches it, its own config, values its pool's
// nodeTemplate reads, and whether runs over the whole cluster leave it out.
type Machine struct {
	Address string         `json:"address,omitempty"`
	Configs []Ref          `json:"configs,omitempty"`
	Files   []string       `json:"files,omitempty"`
	Facts   map[string]any `json:"facts,omitempty"`
	Locked  bool           `json:"locked,omitempty"`
}

// MachineSpec is a standalone Machine document's spec: a machine, its cluster and the pool it
// belongs to.
type MachineSpec struct {
	ClusterRef Ref `json:"clusterRef"`
	PoolRef    Ref `json:"poolRef"`
	Machine
}

// MachineConfigSpec is a MachineConfig's spec: config documents, as a config file holds them.
type MachineConfigSpec struct {
	Documents []map[string]any `json:"documents"`
}

// MachineConfig is a MachineConfig of the documents: config documents that configs name.
type MachineConfig struct {
	Name string
	// Path is the file that declares it, against whose directory the relative sources of its
	// Secret documents resolve; for documents Read built, what holds it, such as
	// "MachineConfig/lab-common".
	Path      string
	Documents []config.Document
	// label names it in messages.
	label string
}

// Filter takes the documents a node gets from those of its files, such as a flavor that gives
// some kinds only to some nodes. It returns docs or a new slice, and changes no document.
type Filter func(docs []config.Document) []config.Document

// Documents are cluster files read together, from one file or a folder: Clusters with their
// pools and machines, every path as its source resolves it and every reference checked. A command
// builds one cluster of them.
type Documents struct {
	// Path is the file or folder Load read the documents from, absolute; empty when built by
	// Read.
	Path     string
	clusters map[string]*Cluster
	// files are the files Load read, absolute, in read order.
	files []string

	filters []Filter
	// fs resolves, lists and reads the config files the documents name; Read's documents name
	// none.
	fs fileSource
	// configs are the MachineConfigs of the documents by name.
	configs map[string]*MachineConfig
	// endpoints are the documents every node gets first, as Options.Endpoints gives them.
	endpoints []config.Document
	// registry is who reads images in registries, as Options.Registry gives it, called once.
	registry func() (ociimage.Reader, error)
	// sourcesOf gives the sources of an image in place of the documents, as Options.Sources does.
	sourcesOf func(ref string) ([]ociimage.Source, error)
	// ctx is the context of the command that loaded the documents, which ends their reads of
	// registries.
	ctx context.Context
	// dir is the directory paths in messages are relative to: Path's, or Path when it is one.
	dir string
	// parsed holds the documents of each config file read so far, by path; parsedMu guards it, as
	// chalkctl builds nodes' configs side by side.
	parsedMu sync.Mutex
	parsed   map[string][]config.Document
	// mu guards artifacts, each OCI image read so far, or why it could not be read, by reference.
	mu        sync.Mutex
	artifacts map[string]artifactRead
	// display maps each file of the documents to how messages name it.
	display map[string]string
}

// Cluster is a Cluster of the documents with its pools, its paths absolute. It is what chalkctl's
// flavors read as a flavor.Cluster.
type Cluster struct {
	name string
	// Path is the file that declares it.
	Path  string
	Spec  ClusterSpec
	Pools []*Pool
	docs  *Documents
}

// Pool is a MachinePool of a cluster with its machines, its paths absolute.
type Pool struct {
	Name string
	// Path is the file that declares it.
	Path string
	Spec PoolSpec
	// declared is the file of each machine a Machine document declares; the pool's Path declares
	// the others.
	declared map[string]string
	// template is the pool's nodeTemplate with its expressions compiled; nil without one.
	template *nodeTemplate
}

// Name is the cluster's name, which its nodes' fences and its run files carry.
func (c *Cluster) Name() string { return c.name }

// RotationPolicy is the cluster's rotation policy: its own, else automatic rotation.
func (c *Cluster) RotationPolicy() RotationPolicy {
	if p := c.Spec.RotationPolicy; p != nil {
		return *p
	}
	return RotationPolicy{Auto: true}
}

// Image is the cluster's image of the name a pool gives.
func (c *Cluster) Image(name string) (Image, error) {
	img, ok := c.Spec.Images[name]
	if !ok {
		return Image{}, fmt.Errorf("the images of Cluster %s define no %s", c.name, name)
	}
	return img, nil
}

// SecretsFile is the absolute path of the secrets file the Cluster names in
// spec.secrets.file.path; empty without one.
func (c *Cluster) SecretsFile() string {
	if s := c.Spec.Secrets; s != nil && s.File != nil {
		return s.File.Path
	}
	return ""
}

// BootstrapClientFiles are the absolute paths of the files spec.bootstrapClients names, in order;
// its Secrets are the controller's.
func (c *Cluster) BootstrapClientFiles() []string {
	var paths []string
	for _, b := range c.Spec.BootstrapClients {
		if b.File != nil {
			paths = append(paths, b.File.Path)
		}
	}
	return paths
}

// MachineConfig is the MachineConfig of the documents of the name; nil when they hold none.
func (c *Cluster) MachineConfig(name string) *MachineConfig { return c.docs.configs[name] }

// MachineConfigs are the MachineConfigs the cluster's configs name, at every level, in the order
// first named.
func (c *Cluster) MachineConfigs() []*MachineConfig {
	var out []*MachineConfig
	seen := map[string]bool{}
	add := func(refs []Ref) {
		for _, r := range refs {
			if mc := c.docs.configs[r.Name]; mc != nil && !seen[r.Name] {
				seen[r.Name] = true
				out = append(out, mc)
			}
		}
	}
	add(c.Spec.Configs)
	for _, p := range c.Pools {
		add(p.Spec.Configs)
		for _, n := range slices.Sorted(maps.Keys(p.Spec.Machines)) {
			add(p.Spec.Machines[n].Configs)
		}
	}
	return out
}

// Partial is false: cluster files give every node's documents.
func (c *Cluster) Partial() bool { return false }

// NodeNames are the cluster's nodes, sorted.
func (c *Cluster) NodeNames() []string {
	var names []string
	for _, p := range c.Pools {
		names = append(names, slices.Collect(maps.Keys(p.Spec.Machines))...)
	}
	slices.Sort(names)
	return names
}

// Pool is the pool that lists the node; nil for a node of another cluster.
func (c *Cluster) Pool(node string) *Pool {
	for _, p := range c.Pools {
		if _, ok := p.Spec.Machines[node]; ok {
			return p
		}
	}
	return nil
}

// Declaration names the document that declares the node, for messages: "MachinePool servers
// (chalkos.yaml)" for a machine its pool lists, "Machine node4 (machines.yaml)" for a machine of
// its own document. It is empty for a node the cluster does not have.
func (c *Cluster) Declaration(node string) string {
	p := c.Pool(node)
	if p == nil {
		return ""
	}
	if file, ok := p.declared[node]; ok {
		return fmt.Sprintf("%s %s (%s)", KindMachine, node, c.docs.Display(file))
	}
	return fmt.Sprintf("%s %s (%s)", KindMachinePool, p.Name, c.docs.Display(p.Path))
}

// DeclaredIn is the file that declares the node: its Machine document's, else its pool's. It is
// empty for a node the cluster does not have.
func (c *Cluster) DeclaredIn(node string) string {
	p := c.Pool(node)
	if p == nil {
		return ""
	}
	return cmp.Or(p.declared[node], p.Path)
}

// OwnDocument tells whether a Machine document of its own declares the node, rather than its
// pool's machines.
func (c *Cluster) OwnDocument(node string) bool {
	p := c.Pool(node)
	if p == nil {
		return false
	}
	_, ok := p.declared[node]
	return ok
}

// Rollout is the node's rollout: the cluster's, narrowed by its pool's.
func (c *Cluster) Rollout(node string) Rollout {
	var r Rollout
	if c.Spec.Rollout != nil {
		r = *c.Spec.Rollout
	}
	p := c.Pool(node)
	if p == nil || p.Spec.Rollout == nil {
		return r
	}
	pr := *p.Spec.Rollout
	if pr.MaxUnavailable > 0 && (r.MaxUnavailable == 0 || pr.MaxUnavailable < r.MaxUnavailable) {
		r.MaxUnavailable = pr.MaxUnavailable
	}
	if pr.Trial != "" && (r.Trial == "" || shorter(pr.Trial, r.Trial)) {
		r.Trial = pr.Trial
	}
	// A pool that sets a rollout allows disruption only where its cluster does too.
	r.AllowDisruption = r.AllowDisruption && pr.AllowDisruption
	return r
}

// NodesRollout is how a run over some nodes of a cluster rolls out.
type NodesRollout struct {
	// MaxUnavailable is the smallest maxUnavailable of the nodes' rollouts, 1 without one.
	MaxUnavailable int
	// Trial is the shortest trial of the nodes' rollouts when every node's rollout has one, else 0.
	Trial time.Duration
	// AllowDisruption is set when every node's rollout allows disruption.
	AllowDisruption bool
}

// RolloutOf is the rollout of a run over the nodes: each node's rollout, the cluster's narrowed by
// its pool's, narrowed again across the nodes. A node of no pool has no rollout: it sets no
// maxUnavailable, has no trial and allows no disruption.
func (c *Cluster) RolloutOf(nodes []string) NodesRollout {
	r := NodesRollout{AllowDisruption: len(nodes) > 0}
	trials := len(nodes) > 0
	for _, n := range nodes {
		if c.Pool(n) == nil {
			trials, r.AllowDisruption = false, false
			continue
		}
		ro := c.Rollout(n)
		if m := ro.MaxUnavailable; m > 0 && (r.MaxUnavailable == 0 || m < r.MaxUnavailable) {
			r.MaxUnavailable = m
		}
		// Build checked that a trial parses, so only a node without one fails here.
		if d, err := time.ParseDuration(ro.Trial); err != nil || d <= 0 {
			trials = false
		} else if r.Trial == 0 || d < r.Trial {
			r.Trial = d
		}
		r.AllowDisruption = r.AllowDisruption && ro.AllowDisruption
	}
	if !trials {
		r.Trial = 0
	}
	r.MaxUnavailable = max(r.MaxUnavailable, 1)
	return r
}

// shorter tells whether the duration a is shorter than b; Build checked that both parse.
func shorter(a, b string) bool {
	da, _ := time.ParseDuration(a)
	db, _ := time.ParseDuration(b)
	return da < db
}

// ClusterNames are the names of the Clusters the documents declare, in name order.
func (s *Documents) ClusterNames() []string { return slices.Sorted(maps.Keys(s.clusters)) }

// Cluster is the Cluster of the name with its pools and machines.
func (s *Documents) Cluster(name string) (*Cluster, error) {
	if c, ok := s.clusters[name]; ok {
		return c, nil
	}
	return nil, fmt.Errorf("the documents declare no Cluster %s (they have: %s)", name, strings.Join(s.ClusterNames(), ", "))
}

// NodeCluster is the Cluster whose pools list the node.
func (s *Documents) NodeCluster(node string) (*Cluster, error) {
	for _, name := range s.ClusterNames() {
		if c := s.clusters[name]; c.Pool(node) != nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("no pool of the documents lists the node %s", node)
}

// Files are the files Load read, as messages name them, in read order.
func (s *Documents) Files() []string {
	var out []string
	for _, f := range s.files {
		out = append(out, s.Display(f))
	}
	return out
}

// Display is how messages name a file of the documents: as the path they were loaded from gives
// it.
func (s *Documents) Display(file string) string {
	if d, ok := s.display[file]; ok {
		return d
	}
	return s.rel(file)
}

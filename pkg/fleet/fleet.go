// Package fleet reads fleet documents: one Fleet, the Clusters of the fleet and their
// MachinePools and Machines. The Fleet names the images and the files every node gets, a Cluster the
// files its nodes get and its flavor, and a pool the image, the files and the nodes of part of a
// cluster. Load reads the documents from files, whose paths are relative to the file that declares
// them and whose file lists allow globs. Build takes documents already read and a Source of the
// config files they name, such as the chalkos controller's objects.
package fleet

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

const (
	// APIVersion is the API version of fleet documents.
	APIVersion = "fleet.chalkos.dev/v1alpha1"
	// DefaultFile is what chalkctl reads in the current directory when neither --fleet nor
	// $CHALKOSFLEET names fleet documents.
	DefaultFile = "chalkos.yaml"
	// Env names the fleet documents when --fleet does not.
	Env = "CHALKOSFLEET"
)

// The kinds chalkctl reads.
const (
	KindFleet       = "Fleet"
	KindCluster     = "Cluster"
	KindMachinePool = "MachinePool"
	KindMachine     = "Machine"
)

// controllerKinds are kinds of fleet documents that only the chalkos controller reads.
var controllerKinds = []string{
	"ProvisionClass", "Provision", "MachineConfig", "Operation", "CronOperation", "OperationPolicy",
}

// Metadata names a document.
type Metadata struct {
	Name string `json:"name"`
}

// Document is a fleet document as it is written.
type Document[S any] struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       S        `json:"spec"`
}

// Ref names another document of the set.
type Ref struct {
	Name string `json:"name"`
}

// Image is an image of the fleet's catalogue.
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

// SecretsSource is where the fleet's secrets are. chalkctl reads file alone.
type SecretsSource struct {
	File      *SecretsFile   `json:"file,omitempty"`
	SecretRef *Ref           `json:"secretRef,omitempty"`
	OpenBao   map[string]any `json:"openbao,omitempty"`
}

// SecretsFile is a secrets file, age or SOPS, relative to the Fleet document.
type SecretsFile struct {
	Path string `json:"path"`
}

// RotationPolicy says whether the controller rotates material in its renewal window.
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

// FleetSpec is a Fleet's spec.
type FleetSpec struct {
	Images         map[string]Image `json:"images,omitempty"`
	Files          []string         `json:"files,omitempty"`
	Secrets        *SecretsSource   `json:"secrets,omitempty"`
	RotationPolicy *RotationPolicy  `json:"rotationPolicy,omitempty"`
}

// ClusterSpec is a Cluster's spec.
type ClusterSpec struct {
	// Flavor is the flavor every image of the cluster carries; empty for plain images.
	Flavor         string          `json:"flavor,omitempty"`
	DependsOn      []Ref           `json:"dependsOn,omitempty"`
	Files          []string        `json:"files,omitempty"`
	Rollout        *Rollout        `json:"rollout,omitempty"`
	RotationPolicy *RotationPolicy `json:"rotationPolicy,omitempty"`
}

// PoolSpec is a MachinePool's spec.
type PoolSpec struct {
	ClusterRef Ref      `json:"clusterRef"`
	ImageName  string   `json:"imageName"`
	Files      []string `json:"files,omitempty"`
	Rollout    *Rollout `json:"rollout,omitempty"`
	// NodeTemplate are documents rendered for each machine of the pool, ${} CEL over machine.
	NodeTemplate []map[string]any   `json:"nodeTemplate,omitempty"`
	Machines     map[string]Machine `json:"machines,omitempty"`
}

// Machine is a machine of a pool: where chalkctl reaches it, its own files, values its pool's
// nodeTemplate reads, and whether runs over the whole cluster leave it out.
type Machine struct {
	Address string         `json:"address,omitempty"`
	Files   []string       `json:"files,omitempty"`
	Facts   map[string]any `json:"facts,omitempty"`
	Locked  bool           `json:"locked,omitempty"`
}

// MachineSpec is a standalone Machine document's spec: a machine and the pool it belongs to.
type MachineSpec struct {
	PoolRef Ref `json:"poolRef"`
	Machine
}

// Filter takes the documents a node gets from those of its files, such as a flavor that gives
// some kinds only to some nodes. It returns docs or a new slice, and changes no document.
type Filter func(docs []config.Document) []config.Document

// Set is fleet documents as chalkctl reads them: every path as its source resolves it, the clusters
// in dependsOn order.
type Set struct {
	// Path is the file or directory Load read the documents from, absolute; empty when built by
	// Build.
	Path     string
	Fleet    *Fleet
	Clusters []*Cluster

	filters []Filter
	// source resolves, lists and reads the config files the documents name.
	source Source
	// keychain gives the credentials for images in registries; nil is authn.DefaultKeychain.
	keychain authn.Keychain
	// ctx is the context of the command that loaded the set, which ends its reads of registries.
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
	// display maps each fleet file to how messages name it.
	display map[string]string
}

// Fleet is the set's Fleet with its paths absolute.
type Fleet struct {
	Name string
	// Path is the file that declares it.
	Path string
	Spec FleetSpec
}

// Cluster is a Cluster of the set with its pools, its paths absolute. It is what chalkctl's
// flavors read as a flavor.Cluster.
type Cluster struct {
	name string
	// Path is the file that declares it.
	Path  string
	Spec  ClusterSpec
	Pools []*Pool
	set   *Set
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

// RotationPolicy is the cluster's rotation policy: its own, else the Fleet's, else none.
func (c *Cluster) RotationPolicy() RotationPolicy {
	if p := c.Spec.RotationPolicy; p != nil {
		return *p
	}
	if c.set != nil && c.set.Fleet != nil && c.set.Fleet.Spec.RotationPolicy != nil {
		return *c.set.Fleet.Spec.RotationPolicy
	}
	return RotationPolicy{}
}

// Partial is false: fleet documents give every node's documents.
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
		return fmt.Sprintf("%s %s (%s)", KindMachine, node, c.set.Display(file))
	}
	return fmt.Sprintf("%s %s (%s)", KindMachinePool, p.Name, c.set.Display(p.Path))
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

// Cluster is the cluster of the name.
func (s *Set) Cluster(name string) (*Cluster, error) {
	for _, c := range s.Clusters {
		if c.name == name {
			return c, nil
		}
	}
	return nil, fmt.Errorf("the fleet has no cluster %s; its clusters are %s", name, strs.And(s.ClusterNames()))
}

// NodeCluster is the cluster whose pools list the node.
func (s *Set) NodeCluster(node string) (*Cluster, error) {
	for _, c := range s.Clusters {
		if c.Pool(node) != nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("no pool of the fleet %s lists the node %s", s.Fleet.Name, node)
}

// ClusterNames are the clusters' names in dependsOn order.
func (s *Set) ClusterNames() []string {
	var names []string
	for _, c := range s.Clusters {
		names = append(names, c.name)
	}
	return names
}

// Display is how messages name a file of the fleet documents: as the path they were loaded from
// gives it.
func (s *Set) Display(file string) string {
	if d, ok := s.display[file]; ok {
		return d
	}
	return s.rel(file)
}

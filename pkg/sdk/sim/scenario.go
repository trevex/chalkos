// Package sim simulates orchestration runs of a flavor's bundle, its orchestration descriptor and
// hook table, against simulated clusters in virtual time. A Scenario, written as a YAML or JSON
// file or built in Go, gives the clusters, the images, the runs and the hooks' scripted answers;
// Simulate runs it with the real engine against simnode clusters inside a testing/synctest
// bubble and gives each run's trail, record and the history of events.
//
//	sc, err := sim.Load("scenarios/upgrade.yaml")
//	...
//	r := sim.Simulate(t, sc)
//	got := r.Trail("upgrade")
//
// Triggers start runs, open and close the windows of scripted answers and health, and inject
// faults, at a virtual time or at an event: a node's, as simnode records it, or one the simulation
// records of a run ("run upgrade paused", "run upgrade wave 2") or a fault ("down db-2"). Each is
// checked against the scenario's nodes, hooks, runs and executors before the simulation, and one
// that never fired is reported after it.
//
// A flavor's Model answers its hooks from CEL rules over state it keeps per cluster and node,
// reacts to the nodes' events and checks invariants after every event; a scenario's scripted
// answers override it for the calls they match.
//
// A run can be stopped, its executor crashed or its lease lapsed at a trigger; a later run
// resumes it from the record its executor's store kept, as chalkctl --resume does.
//
// An exploration (Explore) runs a scenario over many seeds, each injecting faults at rates the
// scenario's explore gives, every decision keyed by the seed and a stable name of its point.
//
// Built-in invariants hold in every simulation unless a scenario disables them: runs make
// progress and end, the simulation does not deadlock, a run takes the nodes of one wave at a
// time, a crashed executor reaches no node, and no node is left held without a run's record
// naming it. A break is a problem of the simulation.
//
// A scenario's expectations state facts the simulation must show, such as a hook called before
// an event, the order of events, the waves, the nodes rebooted or how a run ended; Result.Expect
// checks the same expectations from Go. A golden file keeps the trails, which go test -update
// rewrites.
package sim

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
)

// APIVersion and Kind are a scenario file's apiVersion and kind.
const (
	APIVersion = "sim.chalkos.dev/v1alpha1"
	Kind       = "Scenario"
)

// Scenario is a simulation: clusters of nodes, the images they run and are given, the runs on
// them, and what the hooks answer. Paths in it are relative to the scenario file's directory, as
// Load resolves them, or to the working directory of a Scenario built in Go.
type Scenario struct {
	// APIVersion and Kind are a file's APIVersion and Kind; a Scenario built in Go leaves them
	// empty.
	APIVersion string `yaml:"apiVersion,omitempty" json:"apiVersion,omitempty"`
	Kind       string `yaml:"kind,omitempty" json:"kind,omitempty"`
	Name       string `yaml:"name,omitempty" json:"name,omitempty"`
	// Bundle is the directory of the bundle under test, its orchestration.json and hooks.json,
	// which every image carries unless it names its own.
	Bundle string `yaml:"bundle,omitempty" json:"bundle,omitempty"`
	// ModelFile is the file of the flavor's Model, which Load reads into Model; a Scenario built
	// in Go sets Model.
	ModelFile string    `yaml:"model,omitempty" json:"model,omitempty"`
	Model     *Model    `yaml:"-" json:"-"`
	Clusters  []Cluster `yaml:"clusters" json:"clusters"`
	Images    []Image   `yaml:"images,omitempty" json:"images,omitempty"`
	Runs      []Run     `yaml:"runs" json:"runs"`
	// Hooks script hooks' answers, Health the cluster health hooks', Faults what goes wrong.
	Hooks  []Answer `yaml:"hooks,omitempty" json:"hooks,omitempty"`
	Health []Health `yaml:"health,omitempty" json:"health,omitempty"`
	Faults []Fault  `yaml:"faults,omitempty" json:"faults,omitempty"`
	// Expect are the facts the simulation must show; Golden is the file of the trails it gives,
	// which go test -update rewrites.
	Expect []Expectation `yaml:"expect,omitempty" json:"expect,omitempty"`
	Golden string        `yaml:"golden,omitempty" json:"golden,omitempty"`
	// Disable turns built-in invariants off by name, each with the reason why.
	Disable map[string]string `yaml:"disable,omitempty" json:"disable,omitempty"`
	// Stall is how long a run may change nothing, DefaultStall when zero; Horizon how long it may
	// take to end, DefaultHorizon when zero.
	Stall   time.Duration `yaml:"stall,omitempty" json:"stall,omitempty"`
	Horizon time.Duration `yaml:"horizon,omitempty" json:"horizon,omitempty"`
	// Boot is the range of a reboot's boot time, as [30s, 90s], drawn per reboot from the seed;
	// Latency a request's. Both are none by default, and [30s, 90s] and [1ms, 40ms] in an
	// exploration.
	Boot    []time.Duration `yaml:"boot,omitempty" json:"boot,omitempty"`
	Latency []time.Duration `yaml:"latency,omitempty" json:"latency,omitempty"`
	// Explore makes the scenario an exploration, which Explore runs.
	Explore *ExploreSpec `yaml:"explore,omitempty" json:"explore,omitempty"`
}

// Cluster is a simulated cluster: its nodes, the image they run and the documents they are
// given.
type Cluster struct {
	Name string `yaml:"name" json:"name"`
	// Image is the image every node runs unless it names its own; empty, an image of the bundle
	// under test without facts.
	Image string `yaml:"image,omitempty" json:"image,omitempty"`
	// Config is the file of the documents every node runs and is given, unless it names its own.
	Config string `yaml:"config,omitempty" json:"config,omitempty"`
	// State sets the model's state of the cluster, beside its defaults.
	State map[string]any `yaml:"state,omitempty" json:"state,omitempty"`
	Nodes []Node         `yaml:"nodes" json:"nodes"`
	// From is the file of a run record, as chalkctl keeps it, that the cluster starts as: its
	// nodes hold the record's fence and the images its upgrade staged, activated or booted, and
	// the store of the record's executor keeps it, for a run that resumes the cluster's name.
	From string `yaml:"from,omitempty" json:"from,omitempty"`
}

// Node is a node of a cluster, or with Group a group of nodes that share the rest of its fields.
type Node struct {
	Name  string `yaml:"name,omitempty" json:"name,omitempty"`
	Group *Group `yaml:"group,omitempty" json:"group,omitempty"`
	// Image replaces the cluster's Image for the node.
	Image string `yaml:"image,omitempty" json:"image,omitempty"`
	// Config replaces the cluster's Config: the file of the documents the node is given. Running
	// is the file of those it runs, when they differ.
	Config  string `yaml:"config,omitempty" json:"config,omitempty"`
	Running string `yaml:"running,omitempty" json:"running,omitempty"`
	// Facts are what the node's facts hook answers, node.status of its flavor; HookFacts replace
	// them for the hooks they name, as a cluster health hook's or a plan hook's.
	Facts     map[string]any            `yaml:"facts,omitempty" json:"facts,omitempty"`
	HookFacts map[string]map[string]any `yaml:"hookFacts,omitempty" json:"hookFacts,omitempty"`
	// State sets the model's state of the node, beside its defaults.
	State map[string]any `yaml:"state,omitempty" json:"state,omitempty"`
	// Materials are the materials the node holds at the start, as its status reports them and
	// node.materials reads them; a delivery of materials replaces them. None when unset.
	Materials *Materials `yaml:"materials,omitempty" json:"materials,omitempty"`
}

// Materials are the materials a node holds: their cluster, the scenario's cluster's when empty,
// the store version they were cut from, and each material by name.
type Materials struct {
	Cluster      string              `yaml:"cluster,omitempty" json:"cluster,omitempty"`
	StoreVersion uint64              `yaml:"storeVersion,omitempty" json:"storeVersion,omitempty"`
	Materials    map[string]Material `yaml:"materials" json:"materials"`
}

// Material is a material a node holds, as its status describes it: its type; whether the node
// holds the key of an x509-ca, a signing-key or a leaf; the validity of an x509-ca's certificate
// or a leaf's; a named-symmetric-key's name; how many values it accepts besides the current one;
// and its digest, the SHA-256 of its name and type when empty.
type Material struct {
	Type      string     `yaml:"type" json:"type"`
	Key       *bool      `yaml:"key,omitempty" json:"key,omitempty"`
	NotBefore *time.Time `yaml:"notBefore,omitempty" json:"notBefore,omitempty"`
	NotAfter  *time.Time `yaml:"notAfter,omitempty" json:"notAfter,omitempty"`
	KeyName   string     `yaml:"keyName,omitempty" json:"keyName,omitempty"`
	Accepted  int        `yaml:"accepted,omitempty" json:"accepted,omitempty"`
	Digest    string     `yaml:"digest,omitempty" json:"digest,omitempty"`
}

// status is what the node's status reports of m, in cluster when m names none.
func (m *Materials) status(cluster string) *nodev1.MaterialsStatus {
	if m == nil {
		return nil
	}
	if m.Cluster != "" {
		cluster = m.Cluster
	}
	index := materials.Index{Cluster: cluster, StoreVersion: m.StoreVersion, Materials: map[string]materials.IndexEntry{}}
	for name, mat := range m.Materials {
		digest := mat.Digest
		if digest == "" {
			sum := sha256.Sum256([]byte(name + "\x00" + mat.Type))
			digest = "sha256:" + hex.EncodeToString(sum[:])
		}
		index.Materials[name] = materials.IndexEntry{Type: materials.Type(mat.Type), Digest: digest, Key: mat.Key, NotBefore: mat.NotBefore, NotAfter: mat.NotAfter, KeyName: mat.KeyName, Accepted: mat.Accepted}
	}
	return index.Status()
}

// Group generates nodes: Count of them, named by the format Name with their number from 1, as
// "w%03d".
type Group struct {
	Name  string `yaml:"name" json:"name"`
	Count int    `yaml:"count" json:"count"`
}

// Image is an image the nodes run or an upgrade gives them.
type Image struct {
	Name string `yaml:"name" json:"name"`
	// Bundle is the directory of the image's bundle, when it is not the bundle under test.
	Bundle string `yaml:"bundle,omitempty" json:"bundle,omitempty"`
	// Facts are the image's flavor facts, node.image.
	Facts map[string]any `yaml:"facts,omitempty" json:"facts,omitempty"`
	// Root is the image's root hash in hex, as a trail names an image without a name by its first
	// twelve digits; empty, the SHA-256 of the image's name.
	Root string `yaml:"root,omitempty" json:"root,omitempty"`
}

// Run is an engine run on a cluster, of one executor.
type Run struct {
	Name    string `yaml:"name" json:"name"`
	Cluster string `yaml:"cluster" json:"cluster"`
	// Executor is the executor that runs it, the run's name when empty.
	Executor string      `yaml:"executor,omitempty" json:"executor,omitempty"`
	Kind     engine.Kind `yaml:"kind" json:"kind"`
	// Image is the image an upgrade gives the nodes.
	Image string `yaml:"image,omitempty" json:"image,omitempty"`
	// Nodes are the nodes the run changes, every node of the cluster when empty; a reboot's one.
	Nodes []string `yaml:"nodes,omitempty" json:"nodes,omitempty"`
	// At is when the run starts.
	At    Trigger `yaml:"at,omitempty" json:"at,omitzero"`
	Flags Flags   `yaml:"flags,omitempty" json:"flags,omitzero"`
	// Stop asks the run to stop at its next safe point, as Ctrl-C does. Crash kills its executor
	// at that instant: its view of the nodes refuses every call, the record it saves after is
	// lost, and its context ends. LeaseLapses makes its lease fail from then on.
	Stop        Trigger `yaml:"stop,omitempty" json:"stop,omitzero"`
	Crash       Trigger `yaml:"crash,omitempty" json:"crash,omitzero"`
	LeaseLapses Trigger `yaml:"leaseLapses,omitempty" json:"leaseLapses,omitzero"`
	// Store is the run's store: StoreOwn, the default, an executor's own, as on a machine of its
	// own, where only the nodes' fences arbitrate between executors; or StoreShared, the
	// cluster's, as several processes on one machine, whose runs take the cluster's run lock in
	// turn.
	Store string `yaml:"store,omitempty" json:"store,omitempty"`
	// Target is the material or group a rotation rotates.
	Target string `yaml:"target,omitempty" json:"target,omitempty"`
	// Resume names the run this one resumes, as chalkctl --resume: it loads the record its
	// executor's store kept and continues it. Its cluster, executor, kind, image, nodes, flags
	// and hand-over are the resumed run's unless it sets them.
	Resume string `yaml:"resume,omitempty" json:"resume,omitempty"`
	// HandOver is what the infrastructure does with the node a disruption hands it over; a
	// disrupt run needs it, and no other kind takes it.
	HandOver *HandOver `yaml:"handOver,omitempty" json:"handOver,omitempty"`
}

// HandOver is a disruption's interruption in a simulation.
type HandOver struct {
	// Do is HandOverReboot, HandOverKeep or HandOverWithdraw.
	Do string `yaml:"do" json:"do"`
	// For is how long the interruption lasts before HandOver returns.
	For time.Duration `yaml:"for,omitempty" json:"for,omitempty"`
}

// What a disruption's infrastructure does with the node it was handed over.
const (
	// HandOverReboot reboots the node in place, as firmware servicing does.
	HandOverReboot = "reboot"
	// HandOverKeep leaves the node its boot, as a live migration does.
	HandOverKeep = "keep"
	// HandOverWithdraw withdraws the request before approval: HandOver hands the node to nobody.
	HandOverWithdraw = "withdraw"
)

// The stores of a run.
const (
	StoreOwn    = "own"
	StoreShared = "shared"
)

// runs are the scenario's runs, a resume completed from the run it resumes.
func (sc Scenario) runs() []Run {
	byName := map[string]Run{}
	for _, r := range sc.Runs {
		byName[r.Name] = r
	}
	out := slices.Clone(sc.Runs)
	for i := range out {
		r := &out[i]
		// A resume of a resume takes from the first run, at most as deep as the runs go.
		seen := map[string]bool{}
		for from, ok := byName[r.Resume]; ok && !seen[from.Name]; from, ok = byName[from.Resume] {
			seen[from.Name] = true
			r.Cluster = cmpOr(r.Cluster, from.Cluster)
			r.Executor = cmpOr(r.Executor, from.Executor)
			if r.Kind == "" {
				r.Kind = from.Kind
			}
			r.Image = cmpOr(r.Image, from.Image)
			r.Store = cmpOr(r.Store, from.Store)
			if r.Nodes == nil {
				r.Nodes = from.Nodes
			}
			if reflect.ValueOf(r.Flags).IsZero() {
				r.Flags = from.Flags
			}
			if r.HandOver == nil {
				r.HandOver = from.HandOver
			}
			if r.Executor == "" {
				r.Executor = from.executor()
			}
		}
	}
	return out
}

// Flags are a run's command-line flags.
type Flags struct {
	MaxUnavailable  int    `yaml:"maxUnavailable,omitempty" json:"maxUnavailable,omitempty"`
	AllowDisruption bool   `yaml:"allowDisruption,omitempty" json:"allowDisruption,omitempty"`
	AllowDegraded   string `yaml:"allowDegraded,omitempty" json:"allowDegraded,omitempty"`
	// MaxPause and Timeout are the engine's defaults when zero; Until is how far the run takes its
	// nodes.
	MaxPause time.Duration `yaml:"maxPause,omitempty" json:"maxPause,omitempty"`
	Timeout  time.Duration `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Until    engine.Until  `yaml:"until,omitempty" json:"until,omitempty"`
	// Set are --set values by flavor and flag.
	Set map[string]map[string]any `yaml:"set,omitempty" json:"set,omitempty"`
}

// Window is when a scripted answer holds: from From, for Lasting or until Until. The zero Window
// is the whole run.
type Window struct {
	From    Trigger       `yaml:"from,omitempty" json:"from,omitzero"`
	Lasting time.Duration `yaml:"lasting,omitempty" json:"lasting,omitempty"`
	Until   Trigger       `yaml:"until,omitempty" json:"until,omitzero"`
}

// IsZero reports whether the window is the whole run.
func (w Window) IsZero() bool { return w.From.IsZero() && w.Lasting == 0 && w.Until.IsZero() }

// Answer scripts a hook's answers: on a node, or any when On is empty, for calls for Target, or
// any; by call, the last one repeating. Answers are "OK [message]", "RETRY [delay [message]]",
// "DENIED REASON [message]", "FAILED [message]" or "HANG". The latest Answer that matches a call
// gives its answers.
type Answer struct {
	Hook    string   `yaml:"hook" json:"hook"`
	On      string   `yaml:"on,omitempty" json:"on,omitempty"`
	Target  string   `yaml:"target,omitempty" json:"target,omitempty"`
	Answers []string `yaml:"answers" json:"answers"`
	Window  `yaml:",inline" json:",inline"`
}

// Health scripts the answer of every cluster health hook of the descriptor, on whichever node the
// engine asks: Answer, or Answers by call on each node, the last one repeating.
type Health struct {
	Answer  string   `yaml:"answer,omitempty" json:"answer,omitempty"`
	Answers []string `yaml:"answers,omitempty" json:"answers,omitempty"`
	Window  `yaml:",inline" json:",inline"`
}

// FaultKind is what a Fault does to its node.
type FaultKind string

// The faults of a node.
const (
	// Down makes the node unreachable while it keeps running; from one executor only with From.
	Down FaultKind = "down"
	// BootFails, FallsBack and BootHangs make its boots unhealthy, come up on the image it ran, or
	// never come up.
	BootFails FaultKind = "bootFails"
	FallsBack FaultKind = "fallsBack"
	BootHangs FaultKind = "bootHangs"
	// LoseAnswers loses the answers of its next Count calls after it took them; Unreached makes
	// its next Count calls not reach it.
	LoseAnswers FaultKind = "loseAnswers"
	Unreached   FaultKind = "unreached"
	// SlowPull makes an upgrade's pull take Lasting.
	SlowPull FaultKind = "slowPull"
	// DeactivateFails makes DeactivateImage fail.
	DeactivateFails FaultKind = "deactivateFails"
)

var faultKinds = []FaultKind{Down, BootFails, FallsBack, BootHangs, LoseAnswers, Unreached, SlowPull, DeactivateFails}

// Fault is something that goes wrong with a node, At an instant and for Lasting, or for good.
type Fault struct {
	Node    string        `yaml:"node" json:"node"`
	Do      FaultKind     `yaml:"do" json:"do"`
	At      Trigger       `yaml:"at,omitempty" json:"at,omitzero"`
	Lasting time.Duration `yaml:"lasting,omitempty" json:"lasting,omitempty"`
	Count   int           `yaml:"count,omitempty" json:"count,omitempty"`
	// From is the executor a Down node is unreachable from, every executor when empty.
	From string `yaml:"from,omitempty" json:"from,omitempty"`
}

// Load reads the scenario file at path, YAML or JSON, strictly: an unknown field, a second
// document or a field of the wrong type is an error that names its line. Its relative paths are
// made relative to path's directory. Load does not check the scenario against its bundle;
// Validate and Simulate do.
func Load(path string) (Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Scenario{}, err
	}
	sc, err := Decode(data)
	if err != nil {
		return Scenario{}, fmt.Errorf("%s: %w", path, err)
	}
	sc.Resolve(filepath.Dir(path))
	if sc.ModelFile != "" {
		if sc.Model, err = LoadModel(sc.ModelFile); err != nil {
			return Scenario{}, fmt.Errorf("%s: model: %w", path, err)
		}
	}
	return sc, nil
}

// Decode reads a scenario, YAML or JSON, as Load does, without resolving its paths.
func Decode(data []byte) (Scenario, error) {
	var sc Scenario
	if err := yaml.Load(data, &sc, yaml.WithKnownFields(), yaml.WithUniqueKeys(), yaml.WithSingleDocument()); err != nil {
		return Scenario{}, err
	}
	if rest := bytes.SplitN(data, []byte("\n---"), 2); len(rest) == 2 && len(bytes.TrimSpace(rest[1])) > 0 {
		return Scenario{}, errors.New("a scenario file holds one document")
	}
	if sc.APIVersion != APIVersion {
		return Scenario{}, fmt.Errorf("apiVersion: %q is not %s", sc.APIVersion, APIVersion)
	}
	if sc.Kind != Kind {
		return Scenario{}, fmt.Errorf("kind: %q is not %s", sc.Kind, Kind)
	}
	return sc, nil
}

// Resolve makes the scenario's relative paths relative to dir, as Load does with the file's
// directory.
func (sc *Scenario) Resolve(dir string) {
	join := func(p *string) {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(dir, *p)
		}
	}
	join(&sc.Bundle)
	join(&sc.Golden)
	join(&sc.ModelFile)
	for i := range sc.Images {
		join(&sc.Images[i].Bundle)
	}
	for i := range sc.Clusters {
		c := &sc.Clusters[i]
		join(&c.Config)
		join(&c.From)
		for j := range c.Nodes {
			join(&c.Nodes[j].Config)
			join(&c.Nodes[j].Running)
		}
	}
}

// bundle is a bundle's files and what the scenario's checks read of them.
type bundle struct {
	orch, hooks []byte
	// secrets is the image's secrets.json, a rotation's declarations; nil without one.
	secrets []byte
	table   *hook.Table
	// health are the descriptor's cluster health hooks.
	health []string
}

// loadBundle reads the bundle in dir.
func loadBundle(dir string) (*bundle, error) {
	b := &bundle{}
	var err error
	if b.orch, err = os.ReadFile(filepath.Join(dir, orchestration.File)); err != nil {
		return nil, err
	}
	if b.hooks, err = os.ReadFile(filepath.Join(dir, "hooks.json")); err != nil {
		return nil, err
	}
	if b.secrets, err = os.ReadFile(filepath.Join(dir, "secrets.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if b.table, err = hook.ParseTable(b.hooks); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	loaded, err := orchestration.Load(b.orch, b.hooks)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	if d := loaded.Descriptor; d != nil && d.Health != nil {
		for _, step := range d.Health.Cluster {
			if !slices.Contains(b.health, step.Hook) {
				b.health = append(b.health, step.Hook)
			}
		}
	}
	return b, nil
}

// world is what a scenario refers to, as Validate builds it: the bundles, the nodes of each
// cluster and the cluster of each node, the hooks of every bundle, the runs and the executors.
type world struct {
	under  *bundle
	images map[string]*bundle
	// model is the scenario's model, compiled; nil without one. records are the run records
	// clusters start from.
	model   *compiled
	records map[string]*engine.Record
	// health are the cluster health hooks of every bundle.
	health    map[string]bool
	nodes     map[string][]string
	clusterOf map[string]string
	hooks     map[string]bool
	runs      map[string]Run
	executors map[string]bool
}

// errs collects a scenario's errors, each with its field's path.
type errs []error

func (e *errs) add(path, format string, args ...any) {
	*e = append(*e, fmt.Errorf("%s: %s", path, fmt.Sprintf(format, args...)))
}

// Validate checks the scenario against itself and its bundles: every name it uses exists, every
// trigger selects events that can happen, and the runs, answers and faults are complete. The
// error lists each problem with its field's path, as "runs[0].image: no image acmedb-3".
func (sc Scenario) Validate() error {
	_, _, err := sc.expanded()
	return err
}

// startsFromRecord reports whether name is a cluster of sc that starts from a record.
func startsFromRecord(sc Scenario, name string) bool {
	return slices.ContainsFunc(sc.Clusters, func(c Cluster) bool { return c.Name == name && c.From != "" })
}

// expanded is the scenario expanded from its records, and its world.
func (sc Scenario) expanded() (Scenario, *world, error) {
	sc, records, err := sc.expand()
	if err != nil {
		return sc, nil, err
	}
	w, err := sc.world()
	if w != nil {
		w.records = records
	}
	return sc, w, err
}

// world validates the scenario and gives what it refers to.
func (sc Scenario) world() (*world, error) {
	if sc.Bundle == "" {
		return nil, errors.New("bundle: no bundle under test")
	}
	under, err := loadBundle(sc.Bundle)
	if err != nil {
		return nil, fmt.Errorf("bundle: %w", err)
	}
	w := &world{under: under, images: map[string]*bundle{}, health: map[string]bool{}, nodes: map[string][]string{}, clusterOf: map[string]string{},
		hooks: map[string]bool{}, runs: map[string]Run{}, executors: map[string]bool{}}
	var e errs
	for name := range under.table.Hooks {
		w.hooks[name] = true
	}
	for _, h := range under.health {
		w.health[h] = true
	}
	for i, img := range sc.Images {
		path := fmt.Sprintf("images[%d]", i)
		switch _, dup := w.images[img.Name]; {
		case img.Name == "":
			e.add(path+".name", "an image needs a name")
		case dup:
			e.add(path+".name", "a second image %s", img.Name)
		}
		b := under
		if img.Bundle != "" {
			if b, err = loadBundle(img.Bundle); err != nil {
				e.add(path+".bundle", "%v", err)
				b = under
			}
			for name := range b.table.Hooks {
				w.hooks[name] = true
			}
			for _, h := range b.health {
				w.health[h] = true
			}
		}
		w.images[img.Name] = b
		if _, err := hex.DecodeString(img.Root); err != nil || img.Root != "" && len(img.Root) != 2*sha256.Size {
			e.add(path+".root", "%q is not %d hex digits", img.Root, 2*sha256.Size)
		}
	}
	image := func(path, name string) {
		if _, ok := w.images[name]; name != "" && !ok {
			e.add(path, "no image %s", name)
		}
	}
	if len(sc.Clusters) == 0 {
		e.add("clusters", "the scenario has no cluster")
	}
	for i, c := range sc.Clusters {
		path := fmt.Sprintf("clusters[%d]", i)
		switch _, dup := w.nodes[c.Name]; {
		case c.Name == "":
			e.add(path+".name", "a cluster needs a name")
		case dup:
			e.add(path+".name", "a second cluster %s", c.Name)
		}
		image(path+".image", c.Image)
		names, nerrs := c.names()
		for _, err := range nerrs {
			e.add(path, "%v", err)
		}
		if len(names) == 0 {
			e.add(path+".nodes", "the cluster has no nodes")
		}
		for _, n := range names {
			if other, ok := w.clusterOf[n]; ok && other != c.Name {
				e.add(path+".nodes", "node %s is a node of cluster %s as well", n, other)
			}
			w.clusterOf[n] = c.Name
		}
		w.nodes[c.Name] = names
		for j, n := range c.Nodes {
			npath := fmt.Sprintf("%s.nodes[%d]", path, j)
			image(npath+".image", n.Image)
			for h := range n.HookFacts {
				if !w.hooks[h] {
					e.add(npath+".hookFacts."+h, "no hook %s", h)
				}
			}
			if c.Config == "" && n.Config == "" {
				e.add(npath+".config", "neither the node nor its cluster gives a config")
			}
		}
	}
	for i, r := range sc.runs() {
		path := fmt.Sprintf("runs[%d]", i)
		if _, ok := w.runs[r.Resume]; r.Resume != "" && (!ok || r.Resume == r.Name) && !startsFromRecord(sc, r.Resume) {
			e.add(path+".resume", "no run %s before it, nor a cluster from a record, to resume", r.Resume)
		}
		switch _, dup := w.runs[r.Name]; {
		case r.Name == "":
			e.add(path+".name", "a run needs a name")
		case dup:
			e.add(path+".name", "a second run %s", r.Name)
		}
		w.runs[r.Name] = r
		w.executors[r.executor()] = true
		nodes, ok := w.nodes[r.Cluster]
		if !ok {
			e.add(path+".cluster", "no cluster %q", r.Cluster)
		}
		for _, n := range r.Nodes {
			if ok && !slices.Contains(nodes, n) {
				e.add(path+".nodes", "no node %s in cluster %s", n, r.Cluster)
			}
		}
		switch r.Kind {
		case engine.KindUpgrade:
			if r.Image == "" {
				e.add(path+".image", "an upgrade needs an image")
			}
			image(path+".image", r.Image)
		case engine.KindReboot:
			if len(r.Nodes) != 1 {
				e.add(path+".nodes", "a reboot reboots one node, not %d", len(r.Nodes))
			}
		case engine.KindDisrupt:
			if len(r.Nodes) != 1 {
				e.add(path+".nodes", "a disruption takes one node, not %d", len(r.Nodes))
			}
			switch {
			case r.HandOver == nil:
				e.add(path+".handOver", "a disruption needs handOver")
			case !slices.Contains([]string{HandOverReboot, HandOverKeep, HandOverWithdraw}, r.HandOver.Do):
				e.add(path+".handOver.do", "%q is not reboot, keep or withdraw", r.HandOver.Do)
			}
		case engine.KindDeliver, engine.KindRollback:
		case KindRotate, KindBringUp:
			if under.secrets == nil {
				e.add(path+".kind", "a %s needs the bundle's secrets.json", r.Kind)
			}
		default:
			e.add(path+".kind", "%q is not upgrade, reboot, disrupt, deliver, rollback, rotate or bring-up", r.Kind)
		}
		if r.Kind != engine.KindDisrupt && r.HandOver != nil {
			e.add(path+".handOver", "only a disrupt run takes handOver")
		}
		if (r.Kind == KindRotate) != (r.Target != "") {
			e.add(path+".target", "a rotation, and only a rotation, names the material or group it rotates")
		}
		if r.Store != "" && r.Store != StoreOwn && r.Store != StoreShared {
			e.add(path+".store", "%q is not own or shared", r.Store)
		}
		if r.Kind != engine.KindUpgrade && r.Image != "" {
			e.add(path+".image", "only an upgrade takes an image")
		}
	}
	if len(sc.Runs) == 0 {
		e.add("runs", "the scenario has no run")
	}
	// Triggers are checked once every run and executor is known.
	for i, r := range sc.Runs {
		w.trigger(&e, fmt.Sprintf("runs[%d].at", i), r.At)
		w.trigger(&e, fmt.Sprintf("runs[%d].stop", i), r.Stop)
		w.trigger(&e, fmt.Sprintf("runs[%d].crash", i), r.Crash)
		w.trigger(&e, fmt.Sprintf("runs[%d].leaseLapses", i), r.LeaseLapses)
	}
	for i, a := range sc.Hooks {
		path := fmt.Sprintf("hooks[%d]", i)
		if !w.hooks[a.Hook] {
			e.add(path+".hook", "no hook %q in the bundles", a.Hook)
		}
		w.node(&e, path+".on", a.On)
		w.node(&e, path+".target", a.Target)
		w.answers(&e, path+".answers", a.Answers)
		w.window(&e, path, a.Window)
	}
	for i, h := range sc.Health {
		path := fmt.Sprintf("health[%d]", i)
		if len(w.health) == 0 {
			e.add(path, "the bundles' descriptors have no cluster health hook")
		}
		switch {
		case (h.Answer == "") == (len(h.Answers) == 0):
			e.add(path, "takes answer or answers")
		case h.Answer != "":
			w.answers(&e, path+".answer", []string{h.Answer})
		default:
			w.answers(&e, path+".answers", h.Answers)
		}
		w.window(&e, path, h.Window)
	}
	for i, f := range sc.Faults {
		path := fmt.Sprintf("faults[%d]", i)
		if f.Node == "" {
			e.add(path+".node", "a fault needs a node")
		}
		w.node(&e, path+".node", f.Node)
		if !slices.Contains(faultKinds, f.Do) {
			e.add(path+".do", "%q is not one of %v", f.Do, faultKinds)
		}
		if f.From != "" && !w.executors[f.From] {
			e.add(path+".from", "no executor %s", f.From)
		}
		if f.From != "" && f.Do != Down {
			e.add(path+".from", "only down takes from")
		}
		if (f.Count > 0) != (f.Do == LoseAnswers || f.Do == Unreached) {
			e.add(path+".count", "loseAnswers and unreached take a count, and only they")
		}
		if f.Do == SlowPull && f.Lasting == 0 {
			e.add(path+".lasting", "slowPull takes how long the pull lasts")
		}
		w.trigger(&e, path+".at", f.At)
	}
	model := sc.Model
	if model == nil && sc.ModelFile != "" {
		if model, err = LoadModel(sc.ModelFile); err != nil {
			e.add("model", "%v", err)
		}
	}
	if model != nil {
		c, err := model.compile(w.hooks, under.table.Flavor)
		if err != nil {
			e = append(e, err)
		}
		w.model = c
	}
	for i, c := range sc.Clusters {
		path := fmt.Sprintf("clusters[%d]", i)
		w.state(&e, path+".state", c.State, func(m *Model) map[string]any { return m.State.Cluster }, model)
		for j, n := range c.Nodes {
			w.state(&e, fmt.Sprintf("%s.nodes[%d].state", path, j), n.State, func(m *Model) map[string]any { return m.State.Node }, model)
		}
	}
	for i, x := range sc.Expect {
		w.expectation(&e, fmt.Sprintf("expect[%d]", i), x)
	}
	for name, why := range sc.Disable {
		if !slices.Contains(builtins, name) {
			e.add("disable."+name, "no built-in invariant %s among %v", name, builtins)
		}
		if why == "" {
			e.add("disable."+name, "says why it is off")
		}
	}
	if sc.Stall < 0 || sc.Horizon < 0 {
		e.add("stall", "stall and horizon are not negative")
	}
	for name, d := range map[string][]time.Duration{"boot": sc.Boot, "latency": sc.Latency} {
		if len(d) > 2 || len(d) == 2 && d[1] < d[0] {
			e.add(name, "takes a duration or a range [from, to]")
		}
	}
	if sc.Explore != nil {
		sc.Explore.check(&e)
	}
	if len(e) > 0 {
		return nil, errors.Join(e...)
	}
	return w, nil
}

// state checks that a scenario's state sets only what the model declares.
func (w *world) state(e *errs, path string, state map[string]any, declared func(*Model) map[string]any, m *Model) {
	if len(state) == 0 {
		return
	}
	if m == nil {
		e.add(path, "state needs a model")
		return
	}
	for k := range state {
		if _, ok := declared(m)[k]; !ok {
			e.add(path+"."+k, "the model's state declares no %s", k)
		}
	}
}

// names are the names of the cluster's nodes, groups expanded, and the errors of its node
// entries.
func (c Cluster) names() ([]string, []error) {
	var names []string
	var errs []error
	seen := map[string]bool{}
	add := func(j int, name string) {
		if seen[name] {
			errs = append(errs, fmt.Errorf("nodes[%d]: a second node %s", j, name))
		}
		seen[name] = true
		names = append(names, name)
	}
	for j, n := range c.Nodes {
		switch {
		case (n.Name == "") == (n.Group == nil):
			errs = append(errs, fmt.Errorf("nodes[%d]: takes name or group", j))
		case n.Group != nil:
			if n.Group.Count < 1 || !strings.Contains(n.Group.Name, "%") {
				errs = append(errs, fmt.Errorf("nodes[%d].group: takes a name with a %% verb and a count from 1", j))
				continue
			}
			for k := range n.Group.Count {
				add(j, fmt.Sprintf(n.Group.Name, k+1))
			}
		default:
			add(j, n.Name)
		}
	}
	return names, errs
}

// executor is the run's executor.
func (r Run) executor() string {
	if r.Executor != "" {
		return r.Executor
	}
	return r.Name
}

// node checks a field that names a node, empty for any.
func (w *world) node(e *errs, path, name string) {
	if _, ok := w.clusterOf[name]; name != "" && !ok {
		e.add(path, "no node %s", name)
	}
}

// answers checks scripted answers.
func (w *world) answers(e *errs, path string, answers []string) {
	if len(answers) == 0 {
		e.add(path, "no answers")
	}
	for i, a := range answers {
		if word, _, _ := strings.Cut(a, " "); !slices.Contains(results, word) {
			e.add(fmt.Sprintf("%s[%d]", path, i), "%q is not %s", a, strings.Join(results, ", "))
		}
	}
}

// window checks a window: Lasting or Until, each only after a From.
func (w *world) window(e *errs, path string, win Window) {
	if win.Lasting != 0 && !win.Until.IsZero() {
		e.add(path, "takes lasting or until, not both")
	}
	w.trigger(e, path+".from", win.From)
	w.trigger(e, path+".until", win.Until)
}

// trigger checks that a trigger's selector names what the scenario has.
func (w *world) trigger(e *errs, path string, t Trigger) {
	s := t.Event
	if s == nil {
		return
	}
	w.node(e, path, s.Node)
	w.node(e, path, s.Target)
	if s.Hook != "" && !w.hooks[s.Hook] {
		e.add(path, "no hook %q in the bundles", s.Hook)
	}
	if s.Executor != "" && !w.executors[s.Executor] {
		e.add(path, "no executor %s among %v", s.Executor, slices.Sorted(maps.Keys(w.executors)))
	}
	if s.Run != "" {
		if _, ok := w.runs[s.Run]; !ok {
			e.add(path, "no run %s", s.Run)
		}
	}
}

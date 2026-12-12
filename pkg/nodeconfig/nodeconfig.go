// Package nodeconfig applies the running image's config slot on the node: it writes the identity
// as /run/chalkos/node.json and sets the hostname, writes the documents for the units granted
// config kinds and, at boot, renders the image's outputs. A flavor derives its files from the
// documents as outputs, which render at boot and at every delivery.
package nodeconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/outputs"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/platform"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/uki"
)

// Loader applies config slots. It holds where it reads the slots, the running image's contract,
// and where it writes the identity, documents, credentials and outputs. Tests point the paths at
// temporary directories.
type Loader struct {
	// Slots is the directory of the node's config slots on STATE, one per image, and Cmdline the
	// running kernel's command line, whose usrhash= names the running image and so its slot.
	Slots, Cmdline string
	// RunDir receives node.json, config/, credentials/ and materials/.
	RunDir string
	// Materials is the directory of the node's materials on STATE, which the units the image
	// grants them to read below RunDir/materials.
	Materials string
	// Contract is the running image's: its schemas, which tell the secretRef fields of its
	// documents, the units it grants config kinds, its outputs, which Render renders below its
	// root, and its validators, whose programs Render runs too.
	Contract    *contract.Contract
	SetHostname func(string) error
	// Render runs the programs of the outputs and of the validators. NodeCertificate is the node
	// certificate on STATE, whose subject is the node's name, which renderers read.
	Render          outputs.Renderer
	NodeCertificate string
}

// LoaderUnder returns the Loader of a node whose file system is below root, with the outputs
// rendered below root too. It holds no contract, no way to set the hostname and no way to run
// the renderers: Default adds those of the running node, and tests their own.
func LoaderUnder(root string) Loader {
	at := func(path string) string { return filepath.Join(root, path) }
	return Loader{
		RunDir:          at("/run/chalkos"),
		Slots:           at(filepath.Join(storage.StateDir, installstate.ConfigDir)),
		Materials:       at(filepath.Join(storage.StateDir, "materials")),
		Cmdline:         at("/proc/cmdline"),
		Render:          outputs.Renderer{Root: at(outputs.DefaultRoot)},
		NodeCertificate: at(filepath.Join(storage.StateDir, installstate.Dir, installstate.NodeCertificateFile)),
	}
}

// Default returns the Loader of the running node: LoaderUnder("/"), setting the node's hostname and
// running the renderers in the outputs' sandboxes. On the container platform, whose kernel command
// line is its host's, it reads the image's store from platform.Cmdline. It holds no contract,
// which the caller loads from contract.DefaultDir.
func Default() Loader {
	l := LoaderUnder("/")
	if platform.Container() {
		l.Cmdline = platform.Cmdline
	}
	l.SetHostname = func(name string) error { return syscall.Sethostname([]byte(name)) }
	l.Render = outputs.Default()
	return l
}

// identityFields holds the fields of the identity the loader needs.
type identityFields struct {
	Hostname string `json:"hostname"`
}

// Slot is the running image's config slot: the one below Slots named by the root hash of the store
// the kernel command line's usrhash= boots.
func (l Loader) Slot() (string, error) {
	hash, err := uki.RunningHash(l.Cmdline)
	if err != nil {
		return "", err
	}
	return slot.Dir(l.Slots, hash), nil
}

// Load applies the running image's config slot, and nothing on a node without slots such as the
// installer. A node whose slots all belong to other images fails, so its health check fails and a
// counted boot falls back to an image that has config.
func (l Loader) Load() error {
	slots, err := slot.List(l.Slots)
	if err != nil {
		return fmt.Errorf("list the config slots: %w", err)
	}
	if len(slots) == 0 {
		return nil
	}
	stored, err := l.readSlot()
	if err != nil {
		return err
	}
	if err := l.Apply(stored.Identity); err != nil {
		return err
	}
	if err := l.writeConfig(stored); err != nil {
		return err
	}
	return l.renderAtBoot(stored.Documents)
}

// readSlot reads the running image's slot, which must exist.
func (l Loader) readSlot() (slot.Stored, error) {
	dir, err := l.Slot()
	if err != nil {
		return slot.Stored{}, err
	}
	stored, found, err := slot.Read(dir)
	if err != nil {
		return slot.Stored{}, fmt.Errorf("read the config slot %s: %w", dir, err)
	}
	if !found {
		return slot.Stored{}, fmt.Errorf("STATE holds no config for the running image %s: no install or upgrade wrote config for it", filepath.Base(dir))
	}
	return stored, nil
}

// LoadConfig writes the running image's slot for the units that read it: documents without
// Secrets below RunDir/config and each granted unit's secret values below
// RunDir/credentials/<unit>.
func (l Loader) LoadConfig() error {
	stored, err := l.readSlot()
	if err != nil {
		return err
	}
	return l.writeConfig(stored)
}

// writeConfig writes a slot's documents without checking them again: a slot is written only once
// they pass the image's schemas. A slot without documents gets empty directories, so its units
// still load their credentials.
func (l Loader) writeConfig(stored slot.Stored) error {
	// A unit of no kinds loads no credentials, so it gets no directory.
	kinds := map[string][]string{}
	for unit, c := range l.Contract.Services {
		if len(c.Kinds) > 0 {
			kinds[unit] = c.Kinds
		}
	}
	if err := slot.WriteRuntime(l.RunDir, stored.Documents, l.Contract.Schemas, kinds); err != nil {
		return err
	}
	// Units start after the config is written, so a changed grant restarts nothing here.
	_, err := l.GrantMaterials()
	return err
}

// GrantMaterials gives each unit the image grants materials to the files of those the node holds,
// and the node's own certificate and key to a unit granted materials.Node, below
// RunDir/materials/<unit>, as materials.Grant lays them out, and returns the units whose files
// changed.
func (l Loader) GrantMaterials() ([]string, error) {
	grants, err := l.grants()
	if err != nil {
		return nil, err
	}
	changed, err := materials.Grant(l.RunDir, grants, l.Materials, l.NodeFiles)
	if err != nil {
		return nil, fmt.Errorf("grant the materials: %w", err)
	}
	return changed, nil
}

// StaleGrants are the units whose granted files below RunDir/materials differ from those
// GrantMaterials gives them now, in name order.
func (l Loader) StaleGrants() ([]string, error) {
	grants, err := l.grants()
	if err != nil {
		return nil, err
	}
	return materials.Stale(l.RunDir, grants, l.Materials, l.NodeFiles)
}

// NodeFiles are the node's own certificate and key as the pseudo-material materials.Node.
func (l Loader) NodeFiles() (materials.Files, error) {
	data, err := os.ReadFile(l.NodeCertificate)
	if err != nil {
		return materials.Files{}, err
	}
	return materials.NodeFiles(data)
}

// GrantedUnits are the units the image grants materials to, in name order.
func (l Loader) GrantedUnits() ([]string, error) {
	grants, err := l.grants()
	return slices.Sorted(maps.Keys(grants)), err
}

// grants are the materials the image grants each unit, by unit.
func (l Loader) grants() (map[string][]string, error) {
	if l.Contract.Secrets == nil {
		return nil, nil
	}
	d, err := materials.Decode(l.Contract.Secrets)
	if err != nil {
		return nil, err
	}
	return d.GrantTo, nil
}

// Apply writes what the identity determines and sets the hostname.
func (l Loader) Apply(data []byte) error {
	var id identityFields
	if err := json.Unmarshal(data, &id); err != nil {
		return fmt.Errorf("parse the identity: %w", err)
	}
	if err := atomicfile.WriteFile(filepath.Join(l.RunDir, "node.json"), data, 0o644); err != nil {
		return err
	}
	if id.Hostname != "" {
		if err := l.SetHostname(id.Hostname); err != nil {
			return fmt.Errorf("set the hostname: %w", err)
		}
	}
	return nil
}

// RenderOutputs renders and checks every output of the image from docs, a config set with its
// defaults, for the node called name, and stages those that pass; schemas tell the secretRef
// fields of docs, the image's own when nil. It changes nothing a service reads.
func (l Loader) RenderOutputs(ctx context.Context, name string, docs config.Redacted, schemas *schema.Schemas) (*outputs.Staged, []outputs.Failure) {
	if schemas == nil {
		schemas = l.Contract.Schemas
	}
	return l.Render.Render(ctx, l.Contract.Outputs, outputs.Input{Node: name, Documents: docs, Schemas: schemas})
}

// OutputStates are the states of the outputs the node serves now, which docs, the config they
// were rendered from, references Secrets of; schemas are as for RenderOutputs.
func (l Loader) OutputStates(docs config.Redacted, schemas *schema.Schemas) (map[string]outputs.State, error) {
	if schemas == nil {
		schemas = l.Contract.Schemas
	}
	states := map[string]outputs.State{}
	for name, d := range l.Contract.Outputs {
		var err error
		if states[name], err = outputs.Live(d, outputs.Input{Documents: docs, Schemas: schemas}); err != nil {
			return nil, fmt.Errorf("output %s: %w", name, err)
		}
	}
	return states, nil
}

// renderAtBoot renders the slot's outputs into the empty /run and swaps in every one that passes.
// It runs no validators: a slot is written only once its own image's checker passes it. A failed
// output, or an unreadable node certificate, fails the boot's config and so its health check.
func (l Loader) renderAtBoot(docs []config.Document) error {
	if len(l.Contract.Outputs) == 0 {
		return nil
	}
	name, err := l.nodeName()
	if err != nil {
		return fmt.Errorf("the node's name for its outputs: %w", err)
	}
	staged, failures := l.RenderOutputs(context.Background(), name, config.Redact(docs), nil)
	defer staged.Discard()
	errs := []error{staged.Swap()}
	if len(failures) > 0 {
		errs = append(errs, outputs.RecordFailures(l.Render.Root, failures), outputs.Join(failures))
	}
	return errors.Join(errs...)
}

// nodeName is the subject of the node certificate, the name chalkd renders outputs for.
func (l Loader) nodeName() (string, error) {
	data, err := os.ReadFile(l.NodeCertificate)
	if err != nil {
		return "", err
	}
	cert, err := pki.FirstCertificate(data)
	if err != nil {
		return "", fmt.Errorf("%s: %w", l.NodeCertificate, err)
	}
	if cert.Subject.CommonName == "" {
		return "", fmt.Errorf("%s names no node", l.NodeCertificate)
	}
	return cert.Subject.CommonName, nil
}

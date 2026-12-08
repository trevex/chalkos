package deliver

import (
	"cmp"
	"errors"
	"io"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	"github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
)

// Image is an image an upgrade sends a node: what the engine sends, the contract the fleet
// documents' config is checked against, and how the materials preflight names it. Close releases
// what reading it opened.
type Image interface {
	engine.Image
	Contract() sdk.Contract
	Label() string
	Close() error
}

// Given is an image a caller names for nodes in place of their pool's, as chalkctl upgrade's
// --image and --pool name one. ImageName and Platform are the name and the platform it was built
// for, as its UKI names them.
type Given interface {
	Image
	ImageName() string
	Platform() string
}

// RegistryImage is an image of the fleet documents in a registry, which the node pulls: its
// header comes from its artifact's config and layers, its contract from its contract layer. It is
// a Given too, so a caller such as a controller can give an image in a registry for nodes in
// place of their pool's.
type RegistryImage struct {
	header         *nodev1.ImageHeader
	contract       sdk.Contract
	reference      string
	source         *nodev1.ImageSource
	name, platform string
}

var _ Given = (*RegistryImage)(nil)

// OpenRegistryImage reads the node's image in a registry, as nc names it, for an upgrade, or with
// bootLoader for an install, which sends the boot loader too.
func OpenRegistryImage(flavors flavor.Set, nc *fleet.NodeConfig, bootLoader bool) (*RegistryImage, error) {
	a, err := nc.Artifact()
	if err != nil {
		return nil, err
	}
	h, err := sdk.RegistryImageHeader(a, bootLoader)
	if err != nil {
		return nil, err
	}
	c, err := FleetContract(flavors, nc, a.Header.Platform)
	if err != nil {
		return nil, err
	}
	src := &nodev1.ImageSource{Source: &nodev1.ImageSource_Oci{Oci: &nodev1.RegistryImage{Reference: a.Reference}}}
	return &RegistryImage{
		header: h, contract: c, reference: a.Reference, source: src,
		name: a.Metadata.Name, platform: a.Header.Platform,
	}, nil
}

func (img *RegistryImage) Header() *nodev1.ImageHeader { return img.header }
func (img *RegistryImage) Source() *nodev1.ImageSource { return img.source }

// Size is how many bytes of the image follow its header.
func (img *RegistryImage) Size() uint64 {
	h := img.header
	return h.Store.GetSize() + h.HashTree.GetSize() + h.Uki.GetSize() + h.BootLoader.GetSize()
}

// Stream fails: the node pulls an image in a registry itself, and the engine streams none.
func (*RegistryImage) Stream() (io.Reader, func(), error) {
	return nil, nil, errors.New("the node pulls an image in a registry itself")
}

// Facts are the image's flavor facts, from its contract; nil without.
func (img *RegistryImage) Facts() []byte { return img.contract.Facts }

// Bundle is the image's orchestration descriptor and hook table, from its contract.
func (img *RegistryImage) Bundle() (*orchestration.Bundle, error) {
	return orchestration.Load(img.contract.Orchestration, img.contract.Hooks)
}

// Origin is the image's reference.
func (img *RegistryImage) Origin() string { return img.reference }

// Name names the image the node gets.
func (img *RegistryImage) Name() string {
	return statusview.ImageName(img.header.GetRootHash(), img.header.GetRevision(), img.header.GetTag())
}

// ImageName is the image's name, as its metadata names it.
func (img *RegistryImage) ImageName() string { return img.name }

// Platform is the platform the image was built for, as its header names it.
func (img *RegistryImage) Platform() string { return img.platform }

// Contract is what the image accepts as config.
func (img *RegistryImage) Contract() sdk.Contract { return img.contract }

// Label names the image in the materials preflight's messages, by its reference.
func (img *RegistryImage) Label() string {
	return ImageLabel(cmp.Or(img.reference, "the image"), img.header.GetRootHash())
}

// Close releases nothing: reading the image opened nothing.
func (*RegistryImage) Close() error { return nil }

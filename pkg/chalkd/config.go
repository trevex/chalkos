package chalkd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/anypb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/check"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/config/slot"
	"github.com/trevex/chalkos/pkg/contract"
	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/rules"
	"github.com/trevex/chalkos/pkg/schema"
)

// configure parses text, YAML config documents, and makes them the config slot of the image t
// describes for the node called name, as translateSlot does.
func configure(name, text string, schemas *schema.Schemas, t config.Target) (slot.Stored, error) {
	docs, err := config.Parse(strings.NewReader(text))
	if err != nil {
		return slot.Stored{}, rpc.Errorf(connect.CodeInvalidArgument, "parse the config: %w", err)
	}
	c, err := translateSlot(name, docs, schemas, t)
	if err != nil {
		return slot.Stored{}, refusal(err)
	}
	return c, nil
}

// translateSlot returns what the config slot of the image t keeps for docs, the documents as
// delivered: checked as a set against schemas, with defaults, translated into the identity of the
// node called name. Its version is the hash of docs before the defaults, as a client computes it.
func translateSlot(name string, docs []config.Document, schemas *schema.Schemas, t config.Target) (slot.Stored, error) {
	version, err := config.Hash(docs)
	if err != nil {
		return slot.Stored{}, rpc.Errorf(connect.CodeInvalidArgument, "hash the config: %w", err)
	}
	tr, err := check.Image{Schemas: schemas, Target: t}.Translate(name, docs)
	if err != nil {
		return slot.Stored{}, err
	}
	id, err := tr.IdentityJSON()
	if err != nil {
		return slot.Stored{}, rpc.Errorf(connect.CodeInvalidArgument, "encode the config's identity: %w", err)
	}
	return slot.Stored{Delivered: docs, Documents: tr.Documents, Version: version, Identity: id}, nil
}

// runningTarget is the running image, as config for it is translated, and its schemas.
func (s *Server) runningTarget() (config.Target, *schema.Schemas, error) {
	release := readOSRelease(s.Paths.OSRelease)
	t := config.Target{Platform: release["CHALKOS_PLATFORM"]}
	// The facts the image's flavor builds its config from at boot, so the config is checked
	// against exactly those; an image whose flavor has none carries none. They are the image's
	// own, so a fault in them is not the client's.
	facts, err := imageFacts(flavor.ActiveHooks[flavor.ImageFacts](s.Plugins), flavor.ImageFacts.RunningFacts)
	if err != nil {
		return config.Target{}, nil, fmt.Errorf("the image's flavor facts: %w", err)
	}
	if err := s.target(facts, &t); err != nil {
		return config.Target{}, nil, rpc.Errorf(connect.CodeInternal, "the image's flavor facts: %w", err)
	}
	return t, s.Loader.Contract.Schemas, nil
}

// runningImage is the running image as it checks config, whose programs the loader's renderer
// runs. It has no target: a check that translates config adds the one runningTarget gives.
func (s *Server) runningImage() (check.Image, error) {
	img, err := imageOf(s.Loader.Contract, s.Loader.Render)
	if err != nil {
		return check.Image{}, fmt.Errorf("the running image's rules: %w", err)
	}
	return img, nil
}

// imageOf is the image of the contract c as it checks config: its schemas, change rules,
// validators and outputs, whose programs render runs.
func imageOf(c *contract.Contract, render outputs.Renderer) (check.Image, error) {
	set, err := c.Rules()
	if err != nil {
		return check.Image{}, err
	}
	return check.Image{
		Schemas: c.Schemas, ChangeRules: set, Outputs: c.Outputs, Renderer: render,
		Validators: check.Programs{Defs: c.Validators, Render: render},
	}, nil
}

// refusal is err as chalkd answers with it when it is an image's refusal of config: a set the
// image does not accept as "the config does not suit the image: ...", whichever image refused it,
// and every other refusal as its stage says it. domainCodes gives each its code, and each carries
// to the client the reason check.Refusal.ErrorReason gives it, if any.
func refusal(err error) error {
	if r, ok := errors.AsType[*check.Refusal](err); ok && r.Stage == check.StageConfig {
		return fmt.Errorf("the config does not suit the image: %w", err)
	}
	return err
}

// refusalCode is the code of an image's refusal of config: a set the image does not accept is an
// invalid argument, and config its rules, validators or outputs refuse fails the precondition.
func refusalCode(err error) (connect.Code, bool) {
	r, ok := err.(*check.Refusal)
	switch {
	case !ok:
		return 0, false
	case r.Stage == check.StageConfig:
		return connect.CodeInvalidArgument, true
	}
	return connect.CodeFailedPrecondition, true
}

// recordRefused records in the status the outputs that refused a config, when err is their
// refusal, as a delivery that is not a dry run records them.
func (s *Server) recordRefused(err error) {
	r, ok := errors.AsType[*check.Refusal](err)
	if !ok || r.Stage != check.StageOutputs {
		return
	}
	if err := outputs.RecordFailures(s.Loader.Render.Root, r.Failed); err != nil {
		log.Printf("record the outputs' failures: %v", err)
	}
}

// installConfig translates the config an install header delivers for the node name and returns
// the config slot of the image installed. In place, that image is the running one, which checks
// the config with check.Run before anything changes, with no old config and every fact null, so
// a retried install reads nothing an earlier attempt left on STATE; it plans no effects. byImage
// says the image installed is another one, which the installer writes or an install in place
// pulls: the header and contract describe that image, and chalkd's own translation only gives the
// storage the install starts from; the image's checker checks the config once its store is
// written (installCheck).
func (s *Server) installConfig(ctx context.Context, h *nodev1.InstallHeader, name string, contract *nodev1.ImageContract, byImage bool) (slot.Stored, error) {
	var (
		t       config.Target
		schemas *schema.Schemas
		err     error
	)
	switch {
	case byImage:
		t, schemas, err = s.headerTarget(h, contract)
	case contract != nil:
		err = rpc.Errorf(connect.CodeInvalidArgument, "an install in place checks the config against the running image; the header must carry no schemas or flavor facts")
	default:
		t, schemas, err = s.runningTarget()
	}
	if err != nil {
		return slot.Stored{}, err
	}
	stored, err := configure(name, h.Config, schemas, t)
	if err != nil || byImage {
		return stored, err
	}
	img, err := s.runningImage()
	if err != nil {
		return slot.Stored{}, err
	}
	img.Target = t
	res, err := check.Run(ctx, img, check.Input{Node: name, Delivered: config.Redact(stored.Delivered), Facts: func(next, old config.Redacted) rules.Facts {
		f := s.factsFor(ctx, next, old, h.FallbackSecret)
		f.Install = true
		return f
	}})
	if err != nil {
		s.recordRefused(err)
		return slot.Stored{}, refusal(err)
	}
	// The node renders the outputs again at the boot that follows.
	if err := res.Staged.ClearFailures(); err != nil {
		log.Printf("clear the outputs' failures: %v", err)
	}
	res.Staged.Discard()
	return stored, nil
}

// headerName is the name of the node an install header installs: the subject of the node
// certificate it carries, the node certificate followed by the node CA's, which chalkctl issues
// to the node's name in the inventory. The node has no node certificate of its own yet, so this
// is the only name an install translates its config for; every header carries the certificate,
// as the install needs it to write the node's credentials.
func headerName(h *nodev1.InstallHeader) (string, error) {
	cert, err := pki.ParseCertificate(h.NodeCertificate)
	if err != nil {
		return "", rpc.Errorf(connect.CodeInvalidArgument, "the header's node certificate: %w", err)
	}
	if cert.Subject.CommonName == "" {
		return "", rpc.Errorf(connect.CodeInvalidArgument, "the header's node certificate names no node")
	}
	return cert.Subject.CommonName, nil
}

// headerTarget is the image an install writes that the node does not run, as its header and
// contract describe it, and the contract's schemas: what chalkd translates the config with before
// that image checks it, as the installer lays the target disk out by it.
func (s *Server) headerTarget(h *nodev1.InstallHeader, contract *nodev1.ImageContract) (config.Target, *schema.Schemas, error) {
	if len(contract.GetSchemas()) == 0 {
		return config.Target{}, nil, rpc.Errorf(connect.CodeInvalidArgument, "the header carries config but not the schemas of the image it installs")
	}
	schemas, err := schema.LoadFiles(contract.GetSchemas())
	if err != nil {
		return config.Target{}, nil, rpc.Errorf(connect.CodeInvalidArgument, "the image's schemas: %w", err)
	}
	t := config.Target{Platform: h.Image.GetPlatform()}
	if err := s.target(contract.GetFlavorFacts(), &t); err != nil {
		return config.Target{}, nil, err
	}
	return t, schemas, nil
}

// target adds to t the translators of the flavor whose facts these are, through the compiled
// plugin that claims them; facts no compiled plugin claims are refused, and nil facts add none.
func (s *Server) target(facts *anypb.Any, t *config.Target) error {
	if facts == nil {
		return nil
	}
	for _, h := range flavor.Compiled[flavor.ImageFacts](s.Plugins) {
		ok, err := h.Target(facts, t)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return rpc.Errorf(connect.CodeInvalidArgument, "the image's contract carries facts of type %s, which this chalkd does not know", facts.GetTypeUrl())
}

// imageFacts are the facts read reads of the first of hooks that gives some: an image carries one
// flavor, so at most one gives facts; nil for none. The facts are the image's own, so a plugin
// that fails to read them is a failure of the node, whatever code it gives.
func imageFacts(hooks []flavor.ImageFacts, read func(flavor.ImageFacts) (*anypb.Any, error)) (*anypb.Any, error) {
	var found *anypb.Any
	var first flavor.ImageFacts
	for _, h := range hooks {
		f, err := read(h)
		if err != nil {
			return nil, rpc.Errorf(connect.CodeInternal, "%w", err)
		}
		if f == nil {
			continue
		}
		if found != nil {
			return nil, rpc.Errorf(connect.CodeInternal, "the image carries facts of the %s and %s flavors", factsFlavor(first, found), factsFlavor(h, f))
		}
		found, first = f, h
	}
	return found, nil
}

// factsFlavor names the flavor whose hook h gave the facts f: the plugin's name, else the facts'
// type.
func factsFlavor(h flavor.ImageFacts, f *anypb.Any) string {
	if p, ok := h.(flavor.Plugin); ok {
		return p.Name()
	}
	return f.GetTypeUrl()
}

// runningVersion is the running image's config slot on STATE and the version of the config it
// holds; "" while it holds none.
func (s *Server) runningVersion() (dir, version string, err error) {
	if dir, err = s.Loader.Slot(); err != nil {
		return "", "", fmt.Errorf("find the running image's config slot: %w", err)
	}
	if version, err = slot.Version(dir); err != nil {
		return "", "", fmt.Errorf("read the config's version: %w", err)
	}
	return dir, version, nil
}

// runningSlot is the running image's config slot on STATE and what it holds; found is false while
// it holds nothing.
func (s *Server) runningSlot() (dir string, stored slot.Stored, found bool, err error) {
	if dir, err = s.Loader.Slot(); err != nil {
		return "", slot.Stored{}, false, fmt.Errorf("find the running image's config slot: %w", err)
	}
	if stored, found, err = slot.Read(dir); err != nil {
		return "", slot.Stored{}, false, fmt.Errorf("read the running image's config slot: %w", err)
	}
	return dir, stored, found, nil
}

// GetConfig returns the documents a config slot keeps as they were delivered, the running
// image's, its previous one, the staged image's or without one the pending config, with every
// secret value replaced by its hash, so chalkctl can show what a delivery changes. It needs the
// role ApplyConfig needs: names, addresses and the shape of the config tell an attacker as much as
// the values would.
func (s *Server) GetConfig(ctx context.Context, req *nodev1.GetConfigRequest) (*nodev1.GetConfigResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.Loader.Slot()
	if err != nil {
		return nil, fmt.Errorf("find the running image's config slot: %w", err)
	}
	read, pending := slot.Read, false
	switch {
	case req.Staged && req.Previous:
		return nil, rpc.Errorf(connect.CodeInvalidArgument, "ask for the staged image's config or the running image's previous one, not both")
	case req.Staged:
		staged, err := s.stagedImage()
		if err != nil {
			return nil, fmt.Errorf("find the staged image: %w", err)
		}
		// Without a staged image, the next image is the one the next upgrade installs, which
		// boots with the pending config when there is one.
		dir, pending = slot.Pending(s.Loader.Slots), staged == nil
		if staged != nil {
			dir = slot.Dir(s.Loader.Slots, staged)
		}
	case req.Previous:
		read = slot.ReadPrevious
	}
	stored, found, err := read(dir)
	if err != nil {
		return nil, fmt.Errorf("read the config slot: %w", err)
	}
	switch {
	case !found && req.Previous:
		return nil, rpc.Errorf(connect.CodeNotFound, "the node keeps no previous config of the running image")
	case !found && pending:
		return nil, rpc.Errorf(connect.CodeNotFound, "no image is staged, and the node holds no pending config")
	case !found:
		return nil, rpc.Errorf(connect.CodeNotFound, "STATE holds no config for the image")
	}
	e, err := config.Encode(config.Redact(stored.Delivered).Documents())
	if err != nil {
		return nil, fmt.Errorf("encode the config: %w", err)
	}
	return &nodev1.GetConfigResponse{Documents: e.Text, Version: stored.Version}, nil
}

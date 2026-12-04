package chalkd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/anypb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/contract"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/uki"
)

// Contract returns what the running image, or with staged the image staged in the inactive slot,
// was built for: its flavor, its schemas as files, its flavor's facts, and its orchestration
// descriptor, hook table and material declarations, so a client checks config against exactly what chalkd translates it
// for and plans a run with the image's own orchestration.
func (s *Server) Contract(ctx context.Context, req *nodev1.ContractRequest) (*nodev1.ContractResponse, error) {
	// The installer runs an image of its own: config is for the image it installs, which comes
	// with its contract.
	if s.Installer {
		return nil, rpc.Errorf(connect.CodeFailedPrecondition, "an installer has no image to configure; take the schemas from the image you install")
	}
	if req.GetStaged() {
		return s.stagedContract(ctx)
	}
	release := readOSRelease(s.Paths.OSRelease)
	resp := &nodev1.ContractResponse{
		Schemas:  s.Loader.Contract.Schemas.Files(),
		Image:    release["CHALKOS_IMAGE"],
		Platform: release["CHALKOS_PLATFORM"],
		Flavor:   s.Plugins.Flavor(),
	}
	var err error
	if resp.FlavorFacts, err = imageFacts(flavor.ActiveHooks[flavor.Plugin](s.Plugins), flavor.NodeFacts.RunningFacts); err != nil {
		return nil, err
	}
	dir := s.Loader.Contract.Dir
	if dir == "" {
		dir = contract.DefaultDir
	}
	if err := orchestrationOf(resp, func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, name)) }); err != nil {
		return nil, err
	}
	return resp, nil
}

// stagedContract is the contract of the image staged in the inactive slot, read from its store
// under the lock of upgrades, so the slot stays as it is meanwhile.
func (s *Server) stagedContract(ctx context.Context) (*nodev1.ContractResponse, error) {
	if !s.upgrading.TryLock() {
		return nil, rpc.Errorf(connect.CodeAborted, "an upgrade, an image rollback or the rollback at a trial's deadline is running; ask for the staged contract once it ended")
	}
	defer s.upgrading.Unlock()
	defer s.upgradingBy.hold("a staged contract")()
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := s.stagedImage()
	if err != nil {
		return nil, fmt.Errorf("find the staged image: %w", err)
	}
	if root == nil {
		return nil, rpc.Errorf(connect.CodeNotFound, "no image is staged in the inactive slot")
	}
	resp := &nodev1.ContractResponse{Schemas: map[string][]byte{}}
	err = s.imageSlots().Read(ctx, root, func(st imageStore, system string) error {
		read := func(name string) ([]byte, error) { return st.ReadFile(path.Join(system, name)) }
		etc := path.Join(contract.DefaultDir, contract.SchemasDir)
		dir, err := st.Resolve(path.Join(system, etc))
		if err != nil {
			return fmt.Errorf("find the image's schemas: %w", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("read the image's schemas: %w", err)
		}
		for _, e := range entries {
			if resp.Schemas[e.Name()], err = read(path.Join(etc, e.Name())); err != nil {
				return fmt.Errorf("read the image's schemas: %w", err)
			}
		}
		if data, err := read("etc/os-release"); err == nil {
			release := uki.ParseOSRelease(string(data))
			resp.Image, resp.Platform = release["CHALKOS_IMAGE"], release["CHALKOS_PLATFORM"]
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("read the image's os-release: %w", err)
		}
		switch data, err := read(strings.TrimPrefix(imageflavor.File, "/")); {
		case err == nil:
			resp.Flavor = strings.TrimSpace(string(data))
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("read the image's flavor: %w", err)
		}
		if resp.FlavorFacts, err = imageFacts(s.Plugins.All(), func(h flavor.NodeFacts) (*anypb.Any, error) {
			return h.SystemFacts(read)
		}); err != nil {
			return err
		}
		return orchestrationOf(resp, func(name string) ([]byte, error) { return read(path.Join(contract.DefaultDir, name)) })
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// orchestrationOf fills resp's descriptor, hook table, their digest and the material
// declarations from the contract directory read reads; an image without them leaves them empty.
func orchestrationOf(resp *nodev1.ContractResponse, read func(name string) ([]byte, error)) error {
	for name, to := range map[string]*[]byte{orchestration.File: &resp.Orchestration, hook.TableFile: &resp.Hooks, contract.SecretsFile: &resp.Secrets} {
		data, err := read(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("read the image's %s: %w", name, err)
		}
		*to = data
	}
	resp.DescriptorDigest = orchestration.Digest(resp.Orchestration, resp.Hooks)
	return nil
}

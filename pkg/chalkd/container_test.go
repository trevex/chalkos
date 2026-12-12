package chalkd

import (
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chalkos-dev/chalkos/pkg/platform"
)

// A container's paths differ from a node's in the kernel's command line and boot ID, which are
// container-init's, and in the firmware, TPM and security file system, which are out of reach.
func TestContainerPaths(t *testing.T) {
	root := t.TempDir()
	p, c := PathsUnder(root), containerPathsUnder(root)
	if c.Cmdline != filepath.Join(root, platform.Cmdline) || c.BootID != filepath.Join(root, platform.BootID) {
		t.Errorf("command line %s and boot ID %s", c.Cmdline, c.BootID)
	}
	for name, path := range map[string]string{"EFIVars": c.EFIVars, "TPM": c.TPM, "EventLog": c.EventLog, "SecurityFS": c.SecurityFS} {
		if !strings.HasPrefix(path, filepath.Join(root, "nonexistent")+"/") {
			t.Errorf("%s = %s, want a path below /nonexistent", name, path)
		}
	}
	c.Cmdline, c.BootID, c.EFIVars, c.TPM, c.EventLog, c.SecurityFS = p.Cmdline, p.BootID, p.EFIVars, p.TPM, p.EventLog, p.SecurityFS
	if c != p {
		t.Errorf("containerPathsUnder changes more paths:\n%+v\n%+v", c, p)
	}
}

// A container runs its one image, which counts as blessed; it has no ESP to read.
func TestContainerBootStatus(t *testing.T) {
	s, _ := newTestServer(t, normal, vda)
	s.Container = true
	write(t, s.Paths.BootID, "6d39973e-0000-4000-8000-000000000000\n")
	st := s.bootStatus()
	if st.Error != "" || !st.Blessed || st.Entry != "" || hex.EncodeToString(st.Running.GetRootHash()) != runningRoot || st.BootId != "6d39973e-0000-4000-8000-000000000000" {
		t.Errorf("bootStatus = %+v", st)
	}
}

package chalkd

import (
	"context"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/platform"
	"github.com/chalkos-dev/chalkos/pkg/reason"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
	"github.com/chalkos-dev/chalkos/pkg/storage"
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

// On the container platform chalkd refuses what needs a disk, firmware or a reboot, with
// FAILED_PRECONDITION and the reason UNSUPPORTED_ON_PLATFORM, before the mode and role checks, and
// serves the rest.
func TestContainerRefusals(t *testing.T) {
	c := newCreds(t)
	s, _ := newTestServer(t, normal, vda)
	s.Container = true
	writeIdentity(t, s, "{}")
	write(t, filepath.Join(s.Paths.StateDir, "storage", "storage.json"), "{}")
	addr := serve(t, s, c, c.pool)
	conn := dial(t, addr, c.clients[pki.RoleAdmin])
	refused := []string{"Install", "Upgrade", "ActivateImage", "DeactivateImage", "RollbackImage", "Reboot", "EnrollSecureBoot", "SecureBootDrivers", "ResetVolume", "Disks"}
	if len(refused) != len(containerRefusals) {
		t.Errorf("the test calls %d procedures, the table refuses %d", len(refused), len(containerRefusals))
	}
	for _, p := range refused {
		if err := callErr(conn, p); connect.CodeOf(err) != connect.CodeFailedPrecondition || !client.IsReason(err, reason.UnsupportedOnPlatform) {
			t.Errorf("%s = %v, want FAILED_PRECONDITION with UNSUPPORTED_ON_PLATFORM", p, err)
		}
	}
	for _, p := range []string{"Info", "Status", "Contract", "Shutdown"} {
		if got := call(conn, p); got != 0 {
			t.Errorf("%s: code %v, want it served", p, got)
		}
	}
	_, err := conn.Reboot(context.Background(), &nodev1.RebootRequest{})
	if !strings.Contains(err.Error(), "reboot is unsupported on the container platform: restart the container instead") {
		t.Errorf("Reboot = %v", err)
	}
	// The refusal comes before the role check: a reader, who may not reboot, learns why too.
	if err := callErr(dial(t, addr, c.clients[pki.RoleReader]), "Reboot"); !client.IsReason(err, reason.UnsupportedOnPlatform) {
		t.Errorf("Reboot as a reader = %v", err)
	}
}

// containerServed are the node API's procedures a container serves as a node does. Each procedure
// is here or in containerRefusals, so a new one fails TestContainerStance until someone decides
// whether a container can serve it.
var containerServed = []string{
	"Info", "Contract", "Status", "Logs", "Diagnostics", "RunDiagnostic", "Shutdown", "Fence",
	"ApplyConfig", "GetConfig", "RollbackConfig", "ConfirmConfig", "UpdateTrust", "IssueNodeCertificate",
}

// Each procedure of the node API is either refused or served on the container platform, never
// both, and each of the two lists names procedures of the node API alone.
func TestContainerStance(t *testing.T) {
	procedure := func(name string) string { return "/" + nodev1connect.NodeServiceName + "/" + name }
	served := map[string]bool{}
	for _, name := range containerServed {
		served[procedure(name)] = true
	}
	methods := nodev1.File_chalkos_node_v1_node_proto.Services().ByName("NodeService").Methods()
	procedures := map[string]bool{}
	for i := range methods.Len() {
		p := procedure(string(methods.Get(i).Name()))
		procedures[p] = true
		if _, refused := containerRefusals[p]; refused == served[p] {
			t.Errorf("%s is in both or neither of containerRefusals and containerServed", p)
		}
	}
	for p := range containerRefusals {
		if !procedures[p] {
			t.Errorf("containerRefusals names %s, no procedure of the node API", p)
		}
	}
	for p := range served {
		if !procedures[p] {
			t.Errorf("containerServed names %s, no procedure of the node API", p)
		}
	}
}

// A container reports the host's clock without asking chrony, no module policy of its own and no
// volumes, whatever STATE records; none of them is a problem.
func TestContainerStatus(t *testing.T) {
	s, _ := newTestServer(t, normal, vda)
	s.Container = true
	writeIdentity(t, s, "{}")
	write(t, filepath.Join(s.Paths.StateDir, "storage", "storage.json"), `{"volumes": {"var": {"disk": "system", "mountPoint": "/var"}}}`)
	ctx := context.Background()
	st, err := s.Status(ctx, &nodev1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	policy := s.modulePolicyStatus(ctx)
	if len(st.Volumes) != 0 || !st.Time.GetHostClock() || policy.GetState() != nodev1.ModulePolicyState_MODULE_POLICY_STATE_NOT_APPLICABLE {
		t.Errorf("volumes %v, time %v, module policy %v", st.Volumes, st.Time, policy)
	}
	for _, p := range statusview.Problems(st, statusview.Options{ModulePolicy: policy}) {
		for _, word := range []string{"volume", "clock", "module policy", "boot"} {
			if strings.Contains(p, word) {
				t.Errorf("problem %q", p)
			}
		}
	}
}

// A container's storage is the host's: a delivery changes none, whatever its section adds.
func TestContainerLeavesStorageAlone(t *testing.T) {
	s, _ := newTestServer(t, normal, vda)
	s.Container = true
	write(t, filepath.Join(s.Paths.StateDir, "storage", "storage.json"), "{}")
	mc, err := s.machineChanges(storage.Section{Volumes: map[string]storage.Volume{"data": {Disk: "system", MountPoint: "/data"}}})
	if err != nil || len(mc.changes) != 0 {
		t.Errorf("machineChanges = %+v, %v", mc, err)
	}
}

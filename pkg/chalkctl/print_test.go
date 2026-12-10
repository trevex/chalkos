package chalkctl

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	hookv1 "github.com/chalkos-dev/chalkos/pkg/api/hook/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/golden"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/hook/display"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
	"github.com/chalkos-dev/chalkos/test/fixtures/hooks/fixture"
)

// cannedNode answers Status and Disks with fixed responses, Info as the node s does, with the
// flavor it names, and the flavor's status hooks.
type cannedNode struct {
	nodev1connect.UnimplementedNodeServiceHandler
	hookv1connect.UnimplementedHookServiceHandler
	s *chalkd.Server
	// release is the chalkos release Info names; empty keeps the node's.
	release string
	// flavor is the flavor Info names; empty for a plain image, which carries none.
	flavor string
	// statusHooks gives the image the fixture's status hooks, which Run answers.
	statusHooks bool
}

// Run answers the status hooks: status with the fixture's blocks and a problem, status-admin with
// the fixture's.
func (cannedNode) Run(_ context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	var s display.Status
	switch req.Hook {
	case "status":
		s = fixture.Status("n1")
		s.Blocks = append(s.Blocks, display.Block{Line: "peer n2: unreachable", Problem: true})
	case "status-admin":
		s = display.Status{Blocks: []display.Block{{Line: "credentials: the fixture holds none"}}}
	default:
		return nil, connect.NewError(connect.CodeNotFound, "no hook "+req.Hook)
	}
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var facts structpb.Struct
	if err := protojson.Unmarshal(data, &facts); err != nil {
		return nil, err
	}
	return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Facts: &facts}, nil
}

// statusOrchestration is the orchestration.json of an image with the fixture's status hooks.
const statusOrchestration = `{"apiVersion": "orchestration.chalkos.dev/v1alpha1", "flavor": "chalktest", "status": {"hook": "status", "admin": "status-admin"}}`

func (n cannedNode) Info(ctx context.Context, req *nodev1.InfoRequest) (*nodev1.InfoResponse, error) {
	resp, err := n.s.Info(ctx, req)
	if err == nil {
		resp.Flavor = n.flavor
		resp.ModulePolicy = &nodev1.ModulePolicyStatus{State: nodev1.ModulePolicyState_MODULE_POLICY_STATE_ENFORCED, Version: "0.5.0"}
		resp.ChalkosVersion = cmp.Or(n.release, resp.ChalkosVersion)
		// What differs from one test node to the next.
		resp.Fingerprint, resp.Hostname, resp.BootDisk = strings.Repeat("f", 64), "n1", "/dev/vda"
	}
	return resp, err
}

func (cannedNode) Status(context.Context, *nodev1.StatusRequest) (*nodev1.StatusResponse, error) {
	return cannedStatus(), nil
}

func (cannedNode) Disks(context.Context, *nodev1.DisksRequest) (*nodev1.DisksResponse, error) {
	return &nodev1.DisksResponse{Disks: []*nodev1.Disk{
		{Device: "/dev/vda", Size: 16 << 30, Type: "hdd", Model: "QEMU HARDDISK", Serial: "chalk-sys", Usage: "boot", Partitions: []*nodev1.Partition{
			{Device: "/dev/vda1", Size: 512 << 20, Label: "esp", Content: "vfat"},
			{Device: "/dev/vda2", Size: 1536 << 20, Label: "chalkos-a", Content: "erofs"},
		}},
		{Device: "/dev/nvme0n1", Size: 1000204886016, Type: "ssd", Model: "Samsung SSD 980", Serial: "S64DNF0R", Wwn: "eui.002538b1", Usage: "volume data"},
	}}, nil
}

// cannedStatus is a node's status that reaches each line chalkctl status prints.
func cannedStatus() *nodev1.StatusResponse {
	running := &nodev1.BootImage{RootHash: bytes.Repeat([]byte{0x81, 0xbd}, 16), Generation: 7, Revision: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678", Tag: "v1.4.0"}
	return &nodev1.StatusResponse{
		ConfigVersion: "3fa9c1e2b7d04e5f",
		Trial: &nodev1.ConfigTrial{
			Version: "3fa9c1e2b7d04e5f", PreviousVersion: "77aa01bc23de45f6", Deadline: timestamppb.New(time.Date(2026, 11, 13, 15, 4, 0, 0, time.UTC)),
			IgnoreUnits: []string{"late.service"}, Error: "output demo failed",
		},
		TrialError:            "parse chalkd/trial: unexpected end of JSON input",
		PreviousConfigVersion: "77aa01bc23de45f6",
		StagedConfigVersion:   "77aa01bc23de45f6",
		PendingConfig:         &nodev1.PendingConfig{Version: "9c0ffee12345abcd", Since: timestamppb.New(time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC))},
		Platform:              "metal",
		Boot: &nodev1.BootStatus{
			Running: running, Entry: "chalkos_7+2-1.efi",
			Staged: &nodev1.BootImage{RootHash: bytes.Repeat([]byte{0x3f, 0xa9}, 16), Generation: 8, Tag: "v1.5.0"}, StagedState: nodev1.SlotState_SLOT_STATE_STAGED,
			Previous: &nodev1.BootImage{RootHash: bytes.Repeat([]byte{0x12, 0x34}, 16), Generation: 6, Revision: "0123456789abcdef0123-dirty"},
			Failed:   &nodev1.BootImage{RootHash: bytes.Repeat([]byte{0xde, 0xad}, 16), Generation: 9},
			Journal:  []string{"Nov 13 14:00:01 n1 chalkd[412]: health check failed", "Nov 13 14:00:02 n1 systemd[1]: Reached target Reboot."},
		},
		Volumes: []*nodev1.VolumeStatus{
			{Name: "var", Disk: "system", MountPoint: "/var", Present: true, Mounted: true},
			{Name: "data", Disk: "data", MountPoint: "/var/lib/data"},
		},
		Disks: []*nodev1.DiskStatus{
			{Name: "system", Device: "/dev/vda"},
			{Name: "data", Error: "no disk matches the selector serial=S64DNF0R"},
		},
		Outputs: []*nodev1.OutputStatus{
			{Name: "bird-conf", Hash: strings.Repeat("ab", 32)},
			{Name: "unbound-conf", Error: "its renderer failed (exit 2); see the node's journal"},
		},
		Certificates: []*nodev1.CertificateStatus{
			{Name: "node", NotAfter: timestamppb.New(time.Date(2027, 10, 8, 12, 0, 0, 0, time.UTC)), Problem: "expires in 20 days; renew it with chalkctl node renew <node>"},
			{Name: "chalktest share", Problem: "unreadable: parse the chalktest share"},
		},
		Trust: []*nodev1.TrustStatus{
			{Name: "cluster CA", Fingerprints: []string{strings.Repeat("a", 64)}, Issuing: strings.Repeat("a", 64)},
			{Name: "chalktest CA", Fingerprints: []string{strings.Repeat("c", 64), strings.Repeat("d", 64)}, Issuing: strings.Repeat("d", 64)},
		},
		Time:        &nodev1.TimeStatus{Synchronised: true, Source: "10.0.2.2", OffsetSeconds: -0.0000123},
		FailedUnits: []string{"kea-dhcp4@guest.service"},
	}
}

// cannedNodeAt serves n1 with the canned answers and returns its address.
func cannedNodeAt(t *testing.T, ta *testApp) string {
	t.Helper()
	return cannedAt(t, ta, cannedNode{flavor: secretstest.Flavor, statusHooks: true})
}

// cannedReleaseAt serves n1 with the canned answers, its chalkd of the release, and returns its
// address.
func cannedReleaseAt(t *testing.T, ta *testApp, release string) string {
	t.Helper()
	return cannedAt(t, ta, cannedNode{release: release, flavor: secretstest.Flavor})
}

// cannedAt serves n1 with the canned answers, its Info as n names it, and returns its address.
func cannedAt(t *testing.T, ta *testApp, n cannedNode) string {
	t.Helper()
	s, _ := installedNode(t, ta, nil)
	if n.statusHooks {
		sdktest.WriteContract(t, s, hook.TableFile, hookTableOf(t))
		sdktest.WriteContract(t, s, orchestration.File, statusOrchestration)
	}
	addr := ta.startNode(t, s)
	mux := http.NewServeMux()
	n.s = s
	server := connect.NewServer()
	nodev1connect.RegisterNodeServiceHandler(server, n)
	hookv1connect.RegisterHookServiceHandler(server, n)
	connecthttp.Mount(mux, server)

	canned := map[string]bool{
		nodev1connect.NodeServiceInfoProcedure:   true,
		nodev1connect.NodeServiceStatusProcedure: true,
		nodev1connect.NodeServiceDisksProcedure:  true,
		hookv1connect.HookServiceRunProcedure:    true,
	}
	ta.setWrap(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if canned[r.URL.Path] {
				mux.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	return addr
}

// TestStatusPrints holds what chalkctl status prints of a node, its flavor and the fleet
// documents' comparisons included.
func TestStatusPrints(t *testing.T) {
	ta := newTestApp(t)
	addr := cannedNodeAt(t, ta)
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/status.golden", ta.stdout.String())
}

// TestStatusPrintsPlain holds that chalkctl status prints no flavor's section of a node of a plain
// image, as text and in -o json.
func TestStatusPrintsPlain(t *testing.T) {
	ta := newTestApp(t)
	addr := cannedAt(t, ta, cannedNode{})
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/status-plain.golden", ta.stdout.String())
	ta.stdout.Reset()
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1", "-o", "json"}, addr)); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/status-plain.json.golden", ta.stdout.String())
}

// TestDisksPrints holds what chalkctl disks prints of a node's disks.
func TestDisksPrints(t *testing.T) {
	ta := newTestApp(t)
	addr := cannedNodeAt(t, ta)
	if err := ta.run(context.Background(), ta.args([]string{"disks", "n1"}, addr)); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/disks.golden", ta.stdout.String())
}

// TestStatusJSON holds what chalkctl status -o json prints of a node: the summary's problems, the
// cluster files' comparisons, and the node's and its flavor's answers in protojson.
func TestStatusJSON(t *testing.T) {
	ta := newTestApp(t)
	addr := cannedNodeAt(t, ta)
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1", "-o", "json"}, addr)); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/status.json.golden", ta.stdout.String())
}

// TestClusterStatus prints a line of each node of the cluster files, n2 unreachable among them,
// and with -o json each node's status.
func TestClusterStatus(t *testing.T) {
	ta := newTestApp(t)
	addr := cannedNodeAt(t, ta)
	writeFile(t, ta.fleetFile, testFleetYAML+"    n2: {address: 10.0.0.12, files: [nodes/n2.yaml]}\n")
	data, err := os.ReadFile(filepath.Join(ta.dir, "nodes", "n1.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ta.dir, "nodes", "n2.yaml"), string(data))
	// Nothing listens on port 1 of the loopback address.
	args := []string{"--file", ta.fleetFile, "--address", "n1=" + addr, "--address", "n2=127.0.0.1:1"}
	if err := ta.run(context.Background(), append([]string{"status"}, args...)); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/status-cluster.golden", ta.stdout.String())
	if !strings.HasPrefix(ta.stderr.String(), "chalkctl: n2 is unreachable: ") {
		t.Errorf("stderr = %q", ta.stderr)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), append([]string{"status", "-o", "json"}, args...)); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Nodes []statusJSON `json:"nodes"`
	}
	if err := json.Unmarshal(ta.stdout.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Nodes) != 2 || out.Nodes[0].Node != "n1" || out.Nodes[0].Cluster != "lab" || out.Nodes[1].Cluster != "lab" || len(out.Nodes[0].Problems) != 14 || out.Nodes[0].Status == nil ||
		out.Nodes[1].Node != "n2" || out.Nodes[1].Error == "" || out.Nodes[1].Healthy || out.Nodes[1].Status != nil {
		t.Errorf("status -o json =\n%s", ta.stdout)
	}
}

// TestDisksJSON holds what chalkctl disks -o json prints: the node's Disks answer in protojson.
func TestDisksJSON(t *testing.T) {
	ta := newTestApp(t)
	addr := cannedNodeAt(t, ta)
	if err := ta.run(context.Background(), ta.args([]string{"disks", "n1", "-o", "json"}, addr)); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "testdata/disks.json.golden", ta.stdout.String())
}

// A reader sees the section of status.hook alone: chalkctl calls status.admin with the admin role
// only.
func TestStatusOfAReader(t *testing.T) {
	ta := newTestApp(t)
	addr := cannedNodeAt(t, ta)
	reader := ta.writeConfig(t, "alice", pki.RoleReader, 24*time.Hour, time.Now())
	if err := ta.run(context.Background(), ta.args([]string{"status", "n1", "--client", reader}, addr)); err != nil {
		t.Fatal(err)
	}
	out := ta.stdout.String()
	if !strings.Contains(out, "fixture: answering on n1\nhooks:\n") || strings.Contains(out, "credentials:") {
		t.Errorf("status of a reader:\n%s", out)
	}
}

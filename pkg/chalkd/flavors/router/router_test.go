package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	routerv1 "github.com/trevex/chalkos/pkg/api/router/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	frrstatus "github.com/trevex/chalkos/pkg/frr/status"
	routing "github.com/trevex/chalkos/pkg/router"
	"github.com/trevex/chalkos/pkg/router/services"
	"github.com/trevex/chalkos/pkg/testwait"
	"github.com/trevex/chalkos/pkg/tool"
	"github.com/trevex/chalkos/pkg/tool/tooltest"
)

// runnerNode is the common chalkd as the router flavor uses it: the runner of its programs.
type runnerNode struct {
	flavor.Node
	run tool.Runner
}

func (n runnerNode) Runner() tool.Runner { return n.run }

// routerNode is the router flavor of a node whose FRR answers vtysh as the runner's rules say,
// whose kernel holds the routes given, and whose running config holds the VRF tenant of table
// 100.
func routerNode(t *testing.T, kernel ...*routing.KernelRoute) (*Plugin, *tooltest.Runner) {
	t.Helper()
	r := &tooltest.Runner{}
	vrfs, resolvers := t.TempDir(), t.TempDir()
	touch(t, filepath.Join(vrfs, "tenant.json"), `{"apiVersion": "router.chalkos.dev/v1alpha1", "kind": "VRF", "metadata": {"name": "tenant"}, "spec": {"table": 100, "interfaces": ["swp1"]}}`+"\n")
	return New(runnerNode{run: r}, Options{KernelRoutes: func(f routing.Filter, _ int) ([]*routing.KernelRoute, error) { return f.Kernel(kernel), nil }, FRRConfig: frrLink(t), ResolverConfig: filepath.Join(t.TempDir(), "unbound.conf"), NAT64Dir: t.TempDir(), VRFDir: vrfs, ResolverDir: resolvers, KeaDir: t.TempDir(), RelayDir: t.TempDir(), PDDir: t.TempDir(), RunDir: t.TempDir(), NetDir: t.TempDir()}), r
}

// frrLink is FRR's config link of an image with BGP, to a config FRR has not filled in, as
// /etc/frr/frr.conf is before FRR starts.
func frrLink(t *testing.T) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "frr.conf")
	if err := os.Symlink(filepath.Join(t.TempDir(), "frr.conf"), link); err != nil {
		t.Fatal(err)
	}
	return link
}

// bound records that the instance of the service svc of the VRF vrf is bound to the device of index
// record, and gives the VRF's device the index device, as sysfs shows it.
func bound(t *testing.T, p *Plugin, svc services.Service, vrf, record, device string) {
	t.Helper()
	touch(t, filepath.Join(p.RunDir, svc.IndexRecord(vrf)), record+"\n")
	touch(t, filepath.Join(p.NetDir, vrf, "ifindex"), device+"\n")
}

// routerStatus is the state of the router as the flavor serves it.
func routerStatus(t *testing.T, p *Plugin) *routerv1.StatusResponse {
	t.Helper()
	resp, err := p.Status(context.Background(), &routerv1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// routerRecording is a recording of FRR's JSON or jool's CSV from package router's tests.
func routerRecording(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("../../../router/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A router's status holds its BGP sessions, as vtysh prints them while FRR's config link exists,
// asked without its standard error reaching the console; when vtysh fails, the router's part says
// why and the rest of the status stands.
func TestRouterStatus(t *testing.T) {
	s, r := routerNode(t)
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "vtysh -c " + frrstatus.NeighborsCommand, Out: routerRecording(t, "neighbors.json"), Times: 1})
	st := routerStatus(t, s)
	if st == nil || st.BgpError != "" || len(st.Peers) != 4 || st.Peers[0].Name != "fabric" || st.Peers[0].State != "Established" || st.Peers[0].Vrf != "default" || st.Peers[3].Vrf != "tenant" {
		t.Fatalf("router status = %v", st)
	}
	if c, _ := r.Cmd("vtysh -c " + frrstatus.NeighborsCommand); !c.Quiet {
		t.Error("vtysh's standard error reaches the console")
	}
	// Without NAT64 documents, Jool is not asked.
	if st.Nat64Error != "" || slices.ContainsFunc(r.Calls, func(c string) bool { return strings.HasPrefix(c, "jool") }) {
		t.Errorf("a router without NAT64 asked jool: %q, %v", st.Nat64Error, r.Calls)
	}
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "vtysh -c " + frrstatus.NeighborsCommand, Err: &tool.Error{Command: "vtysh", Code: 1, Stderr: "Exiting: failed to connect to any daemons.\n"}})
	st = routerStatus(t, s)
	if st == nil || len(st.Peers) != 0 || !strings.Contains(st.BgpError, "failed to connect to any daemons") {
		t.Errorf("router status while FRR is down = %v", st)
	}
}

// A router whose image carries no FRR reports no BGP and asks vtysh nothing: its status says that
// BGP is absent, without an error, and its routes are the kernel's alone.
func TestRouterWithoutBGP(t *testing.T) {
	p, r := routerNode(t, &routing.KernelRoute{Destination: "2001:db8:2::/48", Type: "blackhole", Protocol: "boot", Table: 254, Metric: 1024})
	p.FRRConfig = filepath.Join(t.TempDir(), "frr.conf")
	st := routerStatus(t, p)
	if !st.BgpAbsent || st.BgpError != "" || len(st.Peers) != 0 {
		t.Errorf("router status without BGP = %v", st)
	}
	resp, err := p.Routes(context.Background(), &routerv1.RoutesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Kernel) != 1 || len(resp.Bgp) != 0 || resp.BgpError != "" {
		t.Errorf("routes without BGP = %v", resp)
	}
	if slices.ContainsFunc(r.Calls, func(c string) bool { return strings.HasPrefix(c, "vtysh") }) {
		t.Errorf("a router without BGP asked vtysh: %v", r.Calls)
	}
}

// hangingRunner is a vtysh that never answers before its context ends.
type hangingRunner struct{}

func (hangingRunner) Exec(ctx context.Context, _ tool.Cmd) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// Daemons that hang, systemd too, cost Status one timeout altogether, as chalkd asks them side by
// side, and the router's part says which hang. Asked one after another, the four would cost four
// timeouts.
func TestRouterStatusWhileDaemonsHang(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		s, _ := routerNode(t)
		s.run = hangingRunner{}
		for _, file := range []string{s.ResolverConfig, filepath.Join(s.NAT64Dir, "edge.json"), filepath.Join(s.ResolverDir, "unbound-guest.conf")} {
			touch(t, file, "\n")
		}
		start := time.Now()
		st := routerStatus(t, s)
		if took := time.Since(start); took != askTimeout {
			t.Errorf("Status took %v while the daemons hang, not %v", took, askTimeout)
		}
		if st == nil || len(st.Peers) != 0 || !strings.Contains(st.BgpError, "vtysh did not answer within 5s") {
			t.Fatalf("router status while FRR hangs = %v", st)
		}
		if len(st.Nat64) != 0 || !strings.Contains(st.Nat64Error, "jool did not answer within 5s") {
			t.Errorf("router status while Jool hangs = %v", st)
		}
		if st.Resolver == nil || st.Resolver.Running || !strings.Contains(st.Resolver.Error, "unbound-control did not answer within 5s") {
			t.Errorf("router status while Unbound hangs = %v", st)
		}
		if len(st.VrfResolvers) != 1 || st.VrfResolvers[0].Running || !strings.Contains(st.VrfResolvers[0].Error, "systemctl did not answer within 5s") {
			t.Errorf("router status while systemd hangs = %v", st.VrfResolvers)
		}
	})
}

// slowJool is a jool that lists one instance and its statistics at once and takes a while for each
// of its pools.
type slowJool struct {
	delay time.Duration
}

func (j slowJool) Exec(ctx context.Context, c tool.Cmd) ([]byte, error) {
	name, args := c.Name, c.Args
	if name == "jool" && args[0] == "instance" {
		return []byte("8fb43ac0,edge,netfilter\n"), nil
	}
	if name == "nsenter" && slices.Contains(args, "stats") {
		return []byte("JSTAT_BIB_ENTRIES,0\nJSTAT_SESSIONS,0\n"), nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(j.delay):
		return nil, nil
	}
}

// jool's questions share one timeout: pools that each answer in time but together take longer
// leave the NAT64 part unknown, and Status answers when the timeout ends.
func TestRouterStatusWhileJoolIsSlow(t *testing.T) {
	testwait.Bubble(t, func(t *testing.T) {
		s, _ := routerNode(t)
		// Each of the three pools answers in two fifths of the timeout.
		s.run = slowJool{2 * askTimeout / 5}
		touch(t, filepath.Join(s.NAT64Dir, "edge.json"), "{}\n")
		start := time.Now()
		st := routerStatus(t, s)
		if took := time.Since(start); took != askTimeout {
			t.Errorf("Status took %v while Jool is slow, not %v", took, askTimeout)
		}
		if st == nil || len(st.Nat64) != 0 || !strings.Contains(st.Nat64Error, "jool did not answer within 5s") {
			t.Errorf("router status while Jool is slow = %v", st)
		}
	})
}

// TestRouterNAT64Status lists the Jool instances of the node's NAT64 documents, recorded from Jool
// 4.1.15, and says why when jool fails while the rest of the status stands.
func TestRouterNAT64Status(t *testing.T) {
	s, r := routerNode(t)
	for _, name := range []string{"edge", "gone", "stale"} {
		touch(t, filepath.Join(s.NAT64Dir, name+".json"), "{}\n")
	}
	r.Rules = append(r.Rules,
		tooltest.Rule{Prefix: "jool instance display --csv --no-headers", Out: "8fb43ac0,edge,netfilter\n8fb43ac0,gone,netfilter\n8fb43ac0,stale,netfilter\n51c2d0e7,other,netfilter\n51c2d0e7,Other Box,netfilter\n", Times: 1},
		tooltest.Rule{Prefix: "nsenter --net=/run/netns/nat64-edge jool -i edge stats display --csv --no-headers --all", Out: routerRecording(t, "jool-stats.csv")},
		tooltest.Rule{Prefix: "nsenter --net=/run/netns/nat64-edge jool -i edge pool4 display --csv --no-headers --tcp", Out: routerRecording(t, "jool-pool4-tcp.csv")},
		tooltest.Rule{Prefix: "nsenter --net=/run/netns/nat64-gone ", Err: &tool.Error{Command: "nsenter", Code: 1, Stderr: "nsenter: cannot open /run/netns/nat64-gone: No such file or directory\n"}},
		tooltest.Rule{Prefix: "nsenter --net=/run/netns/nat64-stale ", Err: &tool.Error{Command: "nsenter", Code: 1, Stderr: "Error: The kernel module returned error 3: This namespace lacks an instance named 'stale'.\n"}},
	)
	st := routerStatus(t, s)
	if st == nil || st.Nat64Error != "" || len(st.Nat64) != 1 || st.Nat64[0].Name != "edge" || st.Nat64[0].Sessions != 3 || st.Nat64[0].Bindings != 2 {
		t.Fatalf("router status = %v", st)
	}
	var got []string
	for _, p := range st.Nat64[0].Pools {
		got = append(got, fmt.Sprintf("%s %d", p.Protocol, p.Size))
	}
	if want := []string{"tcp 41837", "udp 0", "icmp 0"}; !slices.Equal(got, want) {
		t.Errorf("pools = %v, want %v", got, want)
	}
	if c, _ := r.Cmd("jool instance display --csv --no-headers"); !c.Quiet {
		t.Error("jool's standard error reaches the console")
	}
	for _, call := range r.Calls {
		if strings.Contains(call, "nat64-other") || strings.Contains(call, "Other Box") || strings.HasPrefix(call, "jool -i") {
			t.Errorf("chalkd asked about an instance no NAT64 document of the node names: %s", call)
		}
	}
	r.Rules = append([]tooltest.Rule{{Prefix: "jool instance display", Err: &tool.Error{Command: "jool", Code: 1, Stderr: "Error: Jool's kernel module is not loaded.\n"}}}, r.Rules...)
	st = routerStatus(t, s)
	if st == nil || len(st.Nat64) != 0 || !strings.Contains(st.Nat64Error, "Jool's kernel module is not loaded") {
		t.Errorf("router status while Jool is down = %v", st)
	}
}

// A router without a rendered Unbound config reports no resolver; with one, unbound-control says
// whether it runs.
func TestRouterResolverStatus(t *testing.T) {
	s, r := routerNode(t)
	if st := routerStatus(t, s); st == nil || st.Resolver != nil {
		t.Fatalf("router status without a resolver = %v", st)
	}
	touch(t, s.ResolverConfig, "server:\n")
	if st := routerStatus(t, s); st.GetResolver() == nil || !st.Resolver.Running || st.Resolver.Error != "" {
		t.Errorf("router status of a running resolver = %v", st)
	}
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "unbound-control status", Err: &tool.Error{Command: "unbound-control", Code: 1, Stderr: "error: connect: No such file or directory for /run/unbound/unbound.ctl\n"}})
	if st := routerStatus(t, s); st.GetResolver() == nil || st.Resolver.Running || !strings.Contains(st.Resolver.Error, "No such file or directory") {
		t.Errorf("router status of a stopped resolver = %v", st)
	}
}

// A router's status holds the resolver of each VRF whose config the output unbound rendered,
// sorted by VRF, each the state of its unit unbound@<vrf>; a stopped one says its unit's state.
func TestRouterVRFResolverStatus(t *testing.T) {
	s, r := routerNode(t)
	for _, vrf := range []string{"tenant", "dmz-a"} {
		touch(t, filepath.Join(s.ResolverDir, "unbound-"+vrf+".conf"), "server:\n")
	}
	touch(t, filepath.Join(s.ResolverDir, "unbound.conf"), "server:\n")
	bound(t, s, services.Unbound, "dmz-a", "7", "7")
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "systemctl is-active unbound@tenant.service", Out: "failed\n", Err: &tool.Error{Command: "systemctl is-active unbound@tenant.service", Code: 3}})
	st := routerStatus(t, s)
	if st.GetResolver() != nil || len(st.VrfResolvers) != 2 {
		t.Fatalf("router status = %v", st)
	}
	dmz, tenant := st.VrfResolvers[0], st.VrfResolvers[1]
	if dmz.Vrf != "dmz-a" || !dmz.Running || dmz.Error != "" {
		t.Errorf("the resolver of dmz-a = %v", dmz)
	}
	if tenant.Vrf != "tenant" || tenant.Running || tenant.Error != `unbound@tenant.service is failed` {
		t.Errorf("the resolver of tenant = %v", tenant)
	}
	if c, _ := r.Cmd("systemctl is-active unbound@tenant.service"); !c.Quiet {
		t.Error("systemctl's standard error reaches the console")
	}
}

// An active resolver counts as running only while bound to its VRF's device: one bound to an
// index the VRF's device no longer has, one whose VRF has no device and one that recorded no
// device do not, and say so.
func TestRouterVRFResolverStale(t *testing.T) {
	s, _ := routerNode(t)
	for _, vrf := range []string{"current", "moved", "gone", "unrecorded"} {
		touch(t, filepath.Join(s.ResolverDir, "unbound-"+vrf+".conf"), "server:\n")
	}
	for vrf, index := range map[string]string{"current": "5", "moved": "6", "gone": "8"} {
		touch(t, filepath.Join(s.RunDir, services.Unbound.IndexRecord(vrf)), index+"\n")
	}
	for vrf, index := range map[string]string{"current": "5", "moved": "9", "unrecorded": "10"} {
		touch(t, filepath.Join(s.NetDir, vrf, "ifindex"), index+"\n")
	}
	want := map[string]string{
		"current":    "",
		"moved":      "unbound@moved.service is active, but it is bound to a removed device of the VRF",
		"gone":       "unbound@gone.service is active, but the VRF has no device",
		"unrecorded": "unbound@unrecorded.service is active, but it recorded no device",
	}
	st := routerStatus(t, s)
	if len(st.VrfResolvers) != len(want) {
		t.Fatalf("router status = %v", st)
	}
	for _, v := range st.VrfResolvers {
		if v.Error != want[v.Vrf] || v.Running != (want[v.Vrf] == "") {
			t.Errorf("the resolver of %s = %v, want the error %q", v.Vrf, v, want[v.Vrf])
		}
	}
}

// TestRoutesOfAVRF lists the routes of a VRF's table and instance, refusing bad requests before
// vtysh is asked.
func TestRoutesOfAVRF(t *testing.T) {
	p, r := routerNode(t,
		&routing.KernelRoute{Destination: "2001:db8:ffff::2/128", Type: "unicast", Protocol: "bgp", Table: 100, Metric: 20},
		&routing.KernelRoute{Destination: "2001:db8:ffff::2/128", Type: "unicast", Protocol: "bgp", Table: 254, Metric: 20},
	)
	// The recording is of a default instance that imports fabric; it stands for tenant's paths,
	// whose import of fabric has the same shape.
	r.Rules = append(r.Rules,
		tooltest.Rule{Prefix: "vtysh -c show bgp vrf tenant ipv4 unicast detail json", Out: "{}"},
		tooltest.Rule{Prefix: "vtysh -c show bgp vrf tenant ipv6 unicast detail json", Out: routerRecording(t, "ipv6-detail-imported.json")},
		tooltest.Rule{Prefix: "vtysh -c show bgp ipv4 unicast detail json", Out: "{}"},
		tooltest.Rule{Prefix: "vtysh -c show bgp ipv6 unicast detail json", Out: "{}"},
	)
	routes := func(req *routerv1.RoutesRequest) (*routerv1.RoutesResponse, error) {
		resp, err := p.Routes(context.Background(), req)
		if err != nil {
			return nil, err
		}
		return resp, nil
	}
	got, err := routes(&routerv1.RoutesRequest{Vrf: "tenant"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Vrf != "tenant" || len(got.Kernel) != 1 || got.Kernel[0].Table != 100 || len(got.Bgp) != 2 || got.Bgp[1].ImportedFrom != "fabric" || got.Bgp[1].AsPath != "64513" {
		t.Errorf("routes of tenant = %v", got)
	}
	calls := len(r.Calls)
	got, err = routes(&routerv1.RoutesRequest{Vrf: "default"})
	if err != nil || got.Vrf != "default" || len(got.Kernel) != 1 || got.Kernel[0].Table != 254 {
		t.Errorf("routes of default = %v, %v", got, err)
	}
	if asked := r.Calls[calls:]; !slices.Equal(asked, []string{"vtysh -c show bgp ipv4 unicast detail json", "vtysh -c show bgp ipv6 unicast detail json"}) {
		t.Errorf("routes of default asked %v, want the default instance's paths", asked)
	}
	if got, err := routes(&routerv1.RoutesRequest{}); err != nil || got.Vrf != "default" {
		t.Errorf("routes without a VRF = %v, %v, want those of default", got, err)
	}
	for name, doc := range map[string]string{"notable": `{"spec": {"interfaces": ["swp2"]}}`, "broken": "{"} {
		touch(t, filepath.Join(p.VRFDir, name+".json"), doc)
	}
	calls = len(r.Calls)
	for _, tc := range []struct {
		req  *routerv1.RoutesRequest
		code connect.Code
		want string
	}{
		{&routerv1.RoutesRequest{Vrf: "tenant", Table: "100"}, connect.CodeInvalidArgument, "give a VRF or a table, not both"},
		{&routerv1.RoutesRequest{Vrf: "lab"}, connect.CodeNotFound, "the node has no VRF lab"},
		{&routerv1.RoutesRequest{Vrf: "../tenant"}, connect.CodeInvalidArgument, `vrf "../tenant" is no VRF document's name`},
		{&routerv1.RoutesRequest{Vrf: "tenant summary json\nshow"}, connect.CodeInvalidArgument, "is no VRF document's name"},
		{&routerv1.RoutesRequest{Vrf: "notable"}, connect.CodeInternal, "read the VRF notable: its document holds no table"},
		{&routerv1.RoutesRequest{Vrf: "broken"}, connect.CodeInternal, "read the VRF broken: unexpected end of JSON input"},
	} {
		if _, err := routes(tc.req); rpc.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %v with %q", tc.req, err, tc.code, tc.want)
		}
	}
	if len(r.Calls) != calls {
		t.Errorf("refused requests asked %v", r.Calls[calls:])
	}
}

// fakeKea answers Kea's commands on the control socket socket with the answers given, by command,
// and with an unknown command's answer otherwise, until the test ends; with hang it reads the
// command and never answers.
func fakeKea(t *testing.T, socket string, hang bool, answers map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(socket), 0o750); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		l.Close()
	})
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				var c struct {
					Command string `json:"command"`
				}
				if err := json.NewDecoder(conn).Decode(&c); err != nil {
					return
				}
				if hang {
					<-done
					return
				}
				answer, ok := answers[c.Command]
				if !ok {
					answer = `{"result": 2, "text": "'` + c.Command + `' command not supported."}`
				}
				_, _ = conn.Write([]byte(answer))
			}()
		}
	}()
}

// keaConfig is a config of the output kea of the subnets given, each a name, a range and Kea's
// number for it.
func keaConfig(t *testing.T, path string, subnets ...[3]string) {
	t.Helper()
	var s []string
	for _, sub := range subnets {
		s = append(s, `{"id": `+sub[2]+`, "subnet": "`+sub[1]+`", "user-context": {"name": "`+sub[0]+`"}}`)
	}
	touch(t, path, `{"Dhcp4": {"subnet4": [`+strings.Join(s, ", ")+`]}}`+"\n")
}

// TestRouterDHCPStatus lists each rendered DHCP server, the default VRF's first, with Kea's
// counts of its subnets or why it has none.
func TestRouterDHCPStatus(t *testing.T) {
	s, r := routerNode(t)
	dir, run := s.KeaDir, filepath.Join(s.RunDir, "kea")
	keaConfig(t, filepath.Join(dir, "kea-dhcp4.json"), [3]string{"office", "192.0.2.0/24", "3221225984"}, [3]string{"lab", "203.0.113.0/26", "3405803776"})
	for _, vrf := range []string{"guest", "dmz-a", "silent", "refusing"} {
		keaConfig(t, filepath.Join(dir, "kea-dhcp4-"+vrf+".json"), [3]string{"guests", "198.51.100.0/24", "3325256704"})
	}
	stats := `{"result": 0, "arguments": {
		"subnet[3221225984].assigned-addresses": [[2, "2026-11-01 10:00:00.000000"], [1, "2026-11-01 09:00:00.000000"]],
		"subnet[3221225984].total-addresses": [[100, "2026-11-01 09:00:00.000000"]],
		"subnet[3405803776].assigned-addresses": [[0, "2026-11-01 09:00:00.000000"]],
		"subnet[3405803776].total-addresses": [[62, "2026-11-01 09:00:00.000000"]],
		"pkt4-received": [[7, "2026-11-01 10:00:00.000000"]]}}`
	fakeKea(t, filepath.Join(run, "dhcp4.sock"), false, map[string]string{"statistic-get-all": stats})
	fakeKea(t, filepath.Join(run, "dhcp4-dmz-a.sock"), false, map[string]string{"statistic-get-all": `{"result": 0, "arguments": {
		"subnet[3325256704].assigned-addresses": [[5, "2026-11-01 10:00:00.000000"]],
		"subnet[3325256704].total-addresses": [[241, "2026-11-01 09:00:00.000000"]]}}`})
	fakeKea(t, filepath.Join(run, "dhcp4-refusing.sock"), false, nil)
	for vrf, index := range map[string]string{"dmz-a": "7", "silent": "4", "refusing": "5"} {
		bound(t, s, services.Kea4, vrf, index, index)
	}
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "systemctl is-active kea-dhcp4@guest.service", Out: "failed\n", Err: &tool.Error{Command: "systemctl is-active kea-dhcp4@guest.service", Code: 3}})
	st := routerStatus(t, s)
	got := map[string]*routerv1.DHCPServerStatus{}
	var order []string
	for _, d := range st.Dhcp {
		got[d.Vrf] = d
		order = append(order, d.Vrf)
	}
	if !slices.Equal(order, []string{"default", "dmz-a", "guest", "refusing", "silent"}) {
		t.Fatalf("DHCP servers = %v", st.Dhcp)
	}
	def := got["default"]
	if !def.Running || def.Error != "" || def.Family != "ipv4" || len(def.Subnets) != 2 ||
		def.Subnets[0].Name != "office" || def.Subnets[0].Subnet != "192.0.2.0/24" || def.Subnets[0].Leased != 2 || def.Subnets[0].Pool != 100 ||
		def.Subnets[1].Name != "lab" || def.Subnets[1].Leased != 0 || def.Subnets[1].Pool != 62 {
		t.Errorf("the default VRF's server = %v", def)
	}
	if d := got["dmz-a"]; !d.Running || len(d.Subnets) != 1 || d.Subnets[0].Leased != 5 || d.Subnets[0].Pool != 241 {
		t.Errorf("dmz-a's server = %v", d)
	}
	for vrf, want := range map[string]string{
		"guest":    "kea-dhcp4@guest.service is failed",
		"silent":   "connect: no such file or directory",
		"refusing": "Kea answered statistic-get-all with result 2: 'statistic-get-all' command not supported.",
	} {
		if d := got[vrf]; d.Running || len(d.Subnets) != 0 || !strings.Contains(d.Error, want) {
			t.Errorf("%s's server = %v, want an error with %q", vrf, d, want)
		}
	}
}

// A DHCP server that hangs costs Status one timeout, and its part says so.
func TestRouterDHCPStatusWhileKeaHangs(t *testing.T) {
	s, _ := routerNode(t)
	keaConfig(t, filepath.Join(s.KeaDir, "kea-dhcp4.json"), [3]string{"office", "192.0.2.0/24", "3221225984"})
	fakeKea(t, filepath.Join(s.RunDir, "kea", "dhcp4.sock"), true, nil)
	start := time.Now()
	st := routerStatus(t, s)
	if took := time.Since(start); took < askTimeout || took >= 2*askTimeout {
		t.Errorf("Status took %v while Kea hangs, not about %v", took, askTimeout)
	}
	if len(st.Dhcp) != 1 || st.Dhcp[0].Running || st.Dhcp[0].Error != "Kea did not answer within 5s" {
		t.Errorf("DHCP servers while Kea hangs = %v", st.Dhcp)
	}
}

// A router whose image runs no Kea, or that serves no subnet, has no output kea's configs: its
// status holds no DHCP server and asks about none.
func TestRouterDHCPStatusWithoutKea(t *testing.T) {
	s, r := routerNode(t)
	s.KeaDir = filepath.Join(t.TempDir(), "missing")
	st := routerStatus(t, s)
	if len(st.Dhcp) != 0 {
		t.Errorf("DHCP servers without Kea = %v", st.Dhcp)
	}
	if slices.ContainsFunc(r.Calls, func(c string) bool { return strings.Contains(c, "kea") }) {
		t.Errorf("a router without Kea asked %q", r.Calls)
	}
}

// TestRouterDHCP6Status lists the DHCPv6 servers after each VRF's DHCPv4 server, with their
// delegated prefixes, and checks the device each records apart from the DHCPv4 server's.
func TestRouterDHCP6Status(t *testing.T) {
	s, r := routerNode(t)
	dir, run := s.KeaDir, filepath.Join(s.RunDir, "kea")
	keaConfig(t, filepath.Join(dir, "kea-dhcp4.json"), [3]string{"office", "192.0.2.0/24", "3221225984"})
	for _, f := range []string{"kea-dhcp6.json", "kea-dhcp6-access.json"} {
		touch(t, filepath.Join(dir, f), `{"Dhcp6": {"subnet6": [{"id": 2387838497, "subnet": "2001:db8:1::/64", "user-context": {"name": "office6"}}]}}`)
	}
	fakeKea(t, filepath.Join(run, "dhcp4.sock"), false, map[string]string{"statistic-get-all": `{"result": 0, "arguments": {}}`})
	fakeKea(t, filepath.Join(run, "dhcp6.sock"), false, map[string]string{"statistic-get-all": `{"result": 0, "arguments": {
		"subnet[2387838497].assigned-nas": [[1, "2026-11-01 10:00:00.000000"]],
		"subnet[2387838497].total-nas": [[18446744073709551616, "2026-11-01 09:00:00.000000"]],
		"subnet[2387838497].assigned-pds": [[2, "2026-11-01 10:00:00.000000"]],
		"subnet[2387838497].total-pds": [[256, "2026-11-01 09:00:00.000000"]]}}`})
	bound(t, s, services.Kea6, "access", "6", "9")
	st := routerStatus(t, s)
	var order []string
	for _, d := range st.Dhcp {
		order = append(order, d.Vrf+" "+d.Family)
	}
	if !slices.Equal(order, []string{"default ipv4", "default ipv6", "access ipv6"}) {
		t.Fatalf("DHCP servers = %v", st.Dhcp)
	}
	if d := st.Dhcp[1]; !d.Running || len(d.Subnets) != 1 || d.Subnets[0].Name != "office6" || d.Subnets[0].Leased != 1 || d.Subnets[0].Pool != math.MaxUint64 ||
		d.Subnets[0].Delegated != 2 || d.Subnets[0].Delegable != 256 {
		t.Errorf("the default VRF's DHCPv6 server = %v", d)
	}
	if d := st.Dhcp[2]; d.Running || d.Error != "kea-dhcp6@access.service is active, but it is bound to a removed device of the VRF" {
		t.Errorf("access's DHCPv6 server = %v", d)
	}
	if !slices.Contains(r.Calls, "systemctl is-active kea-dhcp6.service") {
		t.Errorf("the DHCPv6 server's unit was not asked: %q", r.Calls)
	}
}

// A router's status holds the DHCP relay of each VRF with a rendered config, the default VRF's
// first: whether its unit is active, or why not.
func TestRouterDHCPRelayStatus(t *testing.T) {
	s, r := routerNode(t)
	s.RelayDir = t.TempDir()
	for _, f := range []string{"dnsmasq-relay.conf", "dnsmasq-relay-guest.conf", "dnsmasq-relay-dmz-a.conf"} {
		touch(t, filepath.Join(s.RelayDir, f), "port=0\n")
	}
	bound(t, s, services.Relay, "dmz-a", "7", "7")
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "systemctl is-active dnsmasq-relay@guest.service", Out: "failed\n", Err: &tool.Error{Command: "systemctl is-active dnsmasq-relay@guest.service", Code: 3}})
	st := routerStatus(t, s)
	got := map[string]string{}
	var order []string
	for _, d := range st.DhcpRelays {
		order = append(order, d.Vrf)
		got[d.Vrf] = strconv.FormatBool(d.Running) + " " + d.Error
	}
	if !slices.Equal(order, []string{"default", "dmz-a", "guest"}) {
		t.Fatalf("DHCP relays = %v", st.DhcpRelays)
	}
	for vrf, want := range map[string]string{
		"default": "true ",
		"dmz-a":   "true ",
		"guest":   "false dnsmasq-relay@guest.service is failed",
	} {
		if got[vrf] != want {
			t.Errorf("%s's relay = %q, want %q", vrf, got[vrf], want)
		}
	}
}

// The VRFs of a service's rendered configs are the default VRF's first, then by name, and leave
// out the files of no VRF's name and those of other services.
func TestRenderedVRFs(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"dnsmasq-relay-a-b.conf", "dnsmasq-relay.conf", "dnsmasq-relay-a.conf", "dnsmasq-relay-Bad_Name.conf", "dnsmasq-relay-default.conf", "dnsmasq-relayx.conf", "unbound-c.conf"} {
		touch(t, filepath.Join(dir, f), "")
	}
	if got := renderedVRFs(dir, services.Relay); !slices.Equal(got, []string{"default", "a", "a-b"}) {
		t.Errorf("renderedVRFs = %q", got)
	}
}

// A question that failed names who's timeout once the budget ran out, the caller's end, which is
// none of who's, or its error; an answer counts even when the budget ends right after it.
func TestEnded(t *testing.T) {
	spent, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	<-spent.Done()
	ctx := context.Background()
	reset := errors.New("read: connection reset")
	timeout := fmt.Sprintf("Kea did not answer within %v", askTimeout)
	for _, c := range []struct {
		ctx, budget context.Context
		err         error
		want        string
	}{
		{ctx, spent, nil, ""},
		{ctx, ctx, nil, ""},
		{ctx, spent, reset, timeout},
		{ctx, ctx, os.ErrDeadlineExceeded, timeout},
		{ctx, ctx, reset, reset.Error()},
		{spent, spent, reset, context.DeadlineExceeded.Error()},
	} {
		got := ""
		if err := ended(c.ctx, c.budget, "Kea", c.err); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("ended(%v, %v, %v) = %q, want %q", c.ctx.Err(), c.budget.Err(), c.err, got, c.want)
		}
	}
}

// TestRoutesOfAPrefix asks vtysh for the paths within a VRF's prefix in its family alone.
func TestRoutesOfAPrefix(t *testing.T) {
	p, r := routerNode(t, &routing.KernelRoute{Destination: "2001:db8:ffff::2/128", Type: "unicast", Protocol: "bgp", Table: 100, Metric: 20})
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "vtysh -c show bgp vrf tenant ipv6 unicast 2001:db8::/32 longer-prefixes json detail", Out: routerRecording(t, "ipv6-prefix-detail.json")})
	got, err := p.Routes(context.Background(), &routerv1.RoutesRequest{Vrf: "tenant", Prefix: "2001:db8::1/32"})
	// Of FRR's paths, those within 2001:db8::/32: a network and a prefix's two equal paths.
	if err != nil || len(got.Kernel) != 1 || len(got.Bgp) != 3 || got.BgpError != "" || got.Truncated {
		t.Fatalf("routes within 2001:db8::/32 = %v, %v", got, err)
	}
	if want := []string{"vtysh -c show bgp vrf tenant ipv6 unicast 2001:db8::/32 longer-prefixes json detail"}; !slices.Equal(r.Calls, want) {
		t.Errorf("asked %v, want %v", r.Calls, want)
	}
}

// TestRoutesTruncated answers at most maxRoutes kernel routes and BGP paths, and says it cut them.
func TestRoutesTruncated(t *testing.T) {
	var kernel []*routing.KernelRoute
	paths := map[string]any{}
	for i := range maxRoutes + 1 {
		prefix := fmt.Sprintf("10.%d.%d.0/24", i/256, i%256)
		kernel = append(kernel, &routing.KernelRoute{Destination: prefix, Type: "unicast", Protocol: "bgp", Table: 254})
		paths[prefix] = map[string]any{"prefix": prefix, "paths": []any{map[string]any{"valid": true, "bestpath": map[string]any{"overall": true}}}}
	}
	table, err := json.Marshal(map[string]any{"routes": paths})
	if err != nil {
		t.Fatal(err)
	}
	p, r := routerNode(t, kernel...)
	r.Rules = append(r.Rules, tooltest.Rule{Prefix: "vtysh -c show bgp ipv4 unicast 10.0.0.0/8 longer-prefixes json detail", Out: string(table)})
	got, err := p.Routes(context.Background(), &routerv1.RoutesRequest{Prefix: "10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Kernel) != maxRoutes || len(got.Bgp) != maxRoutes || !got.Truncated || got.BgpError != "" {
		t.Errorf("%d kernel routes, %d BGP paths, truncated %v, %q; want %d each, truncated", len(got.Kernel), len(got.Bgp), got.Truncated, got.BgpError, maxRoutes)
	}
}

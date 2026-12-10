package chalkctl

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/ociimage/ocitest"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
)

// flavorNode is an installed n1 whose image carries the chalktest flavor's hooks, with
// HookService.Run and Logs answered by a hookNode; addr reaches it.
func flavorNode(t *testing.T, ta *testApp) (*hookNode, string, *chalkd.Server) {
	t.Helper()
	s, _ := installedNode(t, ta, nil)
	sdktest.WriteContract(t, s, hook.TableFile, hookTableOf(t))
	addr := ta.startNode(t, s)
	n := &hookNode{ran: make(chan struct{}, 8)}
	server := connect.NewServer()
	nodev1connect.RegisterNodeServiceHandler(server, n)
	hookv1connect.RegisterHookServiceHandler(server, n)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	ta.setWrap(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == hookv1connect.HookServiceRunProcedure {
				mux.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	return n, addr, s
}

// TestFlavorCommandByName runs greet by the flavor's name, its alias and through run: echo is
// called on n1 with the greeting, and its message is the output.
func TestFlavorCommandByName(t *testing.T) {
	ta := newTestApp(t)
	withDescriptor(t, ta)
	n, addr, _ := flavorNode(t, ta)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for i, line := range [][]string{{"chalktest", "greet", "--text", "hi"}, {"ct", "greet", "--text", "hi"}, {"run", "chalktest", "greet", "--text", "hi"}} {
		ta.stdout.Reset()
		if err := ta.run(ctx, ta.args(line, addr)); err != nil {
			t.Fatalf("chalkctl %v: %v\n%s", line, err, ta.stderr)
		}
		if got := ta.stdout.String(); got != `echoed "hi"`+"\n" {
			t.Errorf("chalkctl %v prints %q", line, got)
		}
		r := n.runs[i]
		if r.Hook != "echo" || r.Args.AsMap()["message"] != "hi" || r.Step != "greet/echo" || !strings.HasPrefix(r.Run, "op-") || r.Target != "n1" {
			t.Errorf("chalkctl %v calls %v", line, r)
		}
	}
	// The trail on stderr names the step once, and leaves out the message stdout prints.
	if !strings.Contains(ta.stderr.String(), "hook    echo on n1 ") || strings.Contains(ta.stderr.String(), "echoed") {
		t.Errorf("the trail on stderr:\n%s", ta.stderr)
	}
	if got := len(ta.remotes("Status")); got != 0 {
		t.Errorf("a read hook's operation read the fence %d times", got)
	}
}

// greet's flags are its arguments: --text, with the schema's description and default.
func TestFlavorCommandFlagsFromArgs(t *testing.T) {
	ta := newTestApp(t)
	withDescriptor(t, ta)
	if got := ta.execute(context.Background(), "chalktest", "greet", "--help", "--file", ta.fleetFile); got != 0 {
		t.Fatalf("greet --help exits with %d:\n%s", got, ta.stderr)
	}
	out := ta.stdout.String()
	for _, want := range []string{"Echo a greeting on a node", "--text string", `the greeting (default "hello")`, "--greeting string", "--cluster string", "--timeout duration", "The command needs a reader client file or the secrets file."} {
		if !strings.Contains(out, want) {
			t.Errorf("greet --help lacks %q:\n%s", want, out)
		}
	}
}

// A core command wins over a flavor's command of its name.
func TestCoreCommandWins(t *testing.T) {
	ta := newTestApp(t)
	withDescriptor(t, ta)
	dir := filepath.Join(ta.dir, "images", "test-metal")
	writeFile(t, filepath.Join(dir, orchestration.File), strings.Replace(chalktestDescriptor, `"names": ["chalktest", "ct"]`, `"names": ["status", "ct"]`, 1))
	ta.app.args = []string{"status", "--file", ta.fleetFile}
	root := newCommand(ta.app)
	status, _, err := root.Find([]string{"status"})
	if err != nil || status.Short != "Show an installed node's status, or a line for each node of the cluster" {
		t.Errorf("status is %q, %v", status.Short, err)
	}
	ct, _, err := root.Find([]string{"ct", "greet"})
	if err != nil || ct.Name() != "greet" || ct.Parent().Name() != "ct" {
		t.Errorf("ct greet: %v, %v", ct, err)
	}
}

// descriptorImage writes an image directory of a flavor whose descriptor names the commands
// given, and the fixture's hooks as that flavor's.
func descriptorImage(t *testing.T, dir, flavorName string, names ...string) {
	t.Helper()
	writeImageDir(t, dir, filepath.Base(dir), "metal", testRootHash, false)
	desc := strings.Replace(chalktestDescriptor, `"names": ["chalktest", "ct"]`, `"names": ["`+strings.Join(names, `", "`)+`"]`, 1)
	writeFile(t, filepath.Join(dir, orchestration.File), strings.Replace(desc, `"flavor": "chalktest"`, `"flavor": "`+flavorName+`"`, 1))
	writeFile(t, filepath.Join(dir, hook.TableFile), strings.Replace(hookTableOf(t), `"flavor":"chalktest"`, `"flavor":"`+flavorName+`"`, 1))
}

// twoFlavors writes a fleet of the clusters a and b, whose images carry the flavors a and b,
// both of which name the alias x.
func twoFlavors(t *testing.T, ta *testApp) string {
	t.Helper()
	descriptorImage(t, filepath.Join(ta.dir, "images", "a-metal"), "a", "a", "x")
	descriptorImage(t, filepath.Join(ta.dir, "images", "b-metal"), "b", "b", "x")
	path := filepath.Join(ta.dir, "two.yaml")
	writeFile(t, path, `apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: a}
spec: {images: {a-metal: {source: {directory: images/a-metal}}}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: Cluster
metadata: {name: b}
spec: {images: {b-metal: {source: {directory: images/b-metal}}}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: a}
spec: {clusterRef: {name: a}, imageName: a-metal, machines: {a1: {address: 10.0.0.21}}}
---
apiVersion: fleet.chalkos.dev/v1alpha1
kind: MachinePool
metadata: {name: b}
spec: {clusterRef: {name: b}, imageName: b-metal, machines: {b1: {address: 10.0.0.22}}}
`)
	return path
}

func TestAliasClaimedTwiceIsDropped(t *testing.T) {
	ta := newTestApp(t)
	path := twoFlavors(t, ta)
	// The root takes no --file: an unknown command finds the fleet by the context.
	ta.setContext(t, "lab", contexts.Context{File: path})
	if got := ta.execute(context.Background(), "x", "greet"); got != 2 {
		t.Fatalf("chalkctl x exits with %d", got)
	}
	errOut := ta.stderr.String()
	if !strings.HasPrefix(errOut, "chalkctl: warning: the alias x of flavors a and b is ambiguous; use their names\n") ||
		!strings.Contains(errOut, `unknown command "x" for "chalkctl" (flavors of the cluster files: a, b)`) {
		t.Errorf("stderr:\n%s", errOut)
	}
	ta.stderr.Reset()
	if got := ta.execute(context.Background(), "a", "greet", "--help"); got != 0 {
		t.Errorf("chalkctl a greet --help exits with %d:\n%s", got, ta.stderr)
	}
}

func TestUnknownCommandNamesTheFlavors(t *testing.T) {
	ta := newTestApp(t)
	withDescriptor(t, ta)
	ta.setContext(t, "lab", contexts.Context{File: ta.fleetFile})
	if got := ta.execute(context.Background(), "nope"); got != 2 {
		t.Fatalf("chalkctl nope exits with %d", got)
	}
	if want := `chalkctl: usage: unknown command "nope" for "chalkctl" (flavors of the cluster files: chalktest)`; !strings.HasPrefix(ta.stderr.String(), want) {
		t.Errorf("stderr %q, want it to start with %q", ta.stderr.String(), want)
	}
}

// The help lists the fleet's flavors, from the cache once their image directory is gone.
func TestHelpListsFlavorsOffline(t *testing.T) {
	ta := newTestApp(t)
	ta.cacheHome = t.TempDir()
	withDescriptor(t, ta)
	ta.setContext(t, "lab", contexts.Context{File: ta.fleetFile})
	want := "Flavors (from the cluster's images):\n  chalktest    greet (also ct)\n"
	for _, gone := range []bool{false, true} {
		if gone {
			if err := os.RemoveAll(filepath.Join(ta.dir, "images")); err != nil {
				t.Fatal(err)
			}
		}
		ta.stdout.Reset()
		if got := ta.execute(context.Background(), "--help"); got != 0 {
			t.Fatalf("--help exits with %d:\n%s", got, ta.stderr)
		}
		if !strings.Contains(ta.stdout.String(), want) {
			t.Errorf("--help, the image gone: %v:\n%s", gone, ta.stdout)
		}
	}
}

// Without cluster files, the descriptor of the node --address names gives the command.
func TestFlavorCommandFromAddress(t *testing.T) {
	ta := newTestApp(t)
	n, addr, s := flavorNode(t, ta)
	sdktest.WriteContract(t, s, orchestration.File, chalktestDescriptor)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	secrets := filepath.Join(ta.dir, "secrets.json")
	if err := ta.run(ctx, []string{"chalktest", "greet", "--text", "hi", "--address", "n1=" + addr, "--secrets", secrets}); err != nil {
		t.Fatalf("chalktest greet: %v\n%s", err, ta.stderr)
	}
	if got := ta.stdout.String(); got != `echoed "hi"`+"\n" || len(n.runs) != 1 {
		t.Errorf("stdout %q after %d calls", got, len(n.runs))
	}

	// The secrets file on standard input, which the node's descriptor was read with, serves the
	// operation too.
	data, err := os.ReadFile(secrets)
	if err != nil {
		t.Fatal(err)
	}
	ta.stdout.Reset()
	ta.app.stdin = strings.NewReader(string(data))
	if err := ta.run(ctx, []string{"chalktest", "greet", "--text", "hi", "--address", "n1=" + addr, "--secrets", "-"}); err != nil {
		t.Fatalf("chalktest greet --secrets -: %v\n%s", err, ta.stderr)
	}
	if got := ta.stdout.String(); got != `echoed "hi"`+"\n" {
		t.Errorf("stdout %q with the secrets file on standard input", got)
	}

	// Without --secrets and --client, the node's descriptor is read with the context's
	// credentials; --secrets given beats them.
	ta.stdout.Reset()
	ta.setContext(t, "lab", contexts.Context{Secrets: secrets})
	if err := ta.run(ctx, []string{"chalktest", "greet", "--text", "hi", "--address", "n1=" + addr}); err != nil {
		t.Fatalf("chalktest greet in context lab: %v\n%s", err, ta.stderr)
	}
	if got := ta.stdout.String(); got != `echoed "hi"`+"\n" {
		t.Errorf("stdout %q in context lab", got)
	}
	ta.stdout.Reset()
	ta.setContext(t, "lab", contexts.Context{Secrets: filepath.Join(ta.dir, "missing.json")})
	if err := ta.run(ctx, []string{"chalktest", "greet", "--text", "hi", "--address", "n1=" + addr, "--secrets", secrets}); err != nil {
		t.Fatalf("chalktest greet --secrets in context lab: %v\n%s", err, ta.stderr)
	}
	if got := ta.stdout.String(); got != `echoed "hi"`+"\n" {
		t.Errorf("stdout %q with --secrets in context lab", got)
	}

	// An operation that issues from the cluster's CA is never a node's to name.
	sdktest.WriteContract(t, s, orchestration.File, strings.Replace(chalktestDescriptor, `"operations": {`,
		`"operations": {"cert": {"help": "Issue", "steps": [{"name": "leaf", "engine": "issue", "issue": {"from": "ca", "usages": ["client"], "subject": {"commonName": "'a'"}, "validity": "'1h'"}, "output": {"name": "cert", "type": "credential", "file": {"default": "cert.pem"}}}]}, `, 1))
	err = ta.run(ctx, []string{"chalktest", "cert", "--address", "n1=" + addr, "--secrets", secrets})
	if err == nil || !strings.Contains(err.Error(), "the operation cert issues from or reads the cluster's materials, and chalktest's descriptor came from the node --address names") {
		t.Errorf("an issuing operation of a node's descriptor: %v", err)
	}
}

// help and completion stay chalkctl's own, whatever a descriptor names.
func TestHelpStaysCore(t *testing.T) {
	ta := newTestApp(t)
	withDescriptor(t, ta)
	writeFile(t, filepath.Join(ta.dir, "images", "test-metal", orchestration.File), strings.Replace(chalktestDescriptor, `"names": ["chalktest", "ct"]`, `"names": ["help", "completion", "ct"]`, 1))
	ta.app.args = []string{"help", "--file", ta.fleetFile}
	root := newCommand(ta.app)
	for _, name := range []string{"help", "completion"} {
		c, _, err := root.Find([]string{name})
		if err != nil || c.GroupID == flavorsGroup {
			t.Errorf("%s is the flavor's: %v", name, err)
		}
	}
}

// An operation's help reads no registry; running it reads an image a tag names afresh, and
// records an image without a descriptor as such.
func TestOperationHelpReadsNoRegistry(t *testing.T) {
	ta := newTestApp(t)
	ta.cacheHome = t.TempDir()
	withDescriptor(t, ta)
	var reads atomic.Int64
	host := ocitest.RegistryWith(t, func(http.ResponseWriter, *http.Request) bool { reads.Add(1); return false })
	dir := filepath.Join(ta.dir, "images", "test-metal")
	ref := host + "/lab/test-metal:v1"
	pushTo(t, dir, ref)
	useOCIImage(t, ta, ref)
	reads.Store(0)
	if got := ta.execute(context.Background(), "chalktest", "greet", "--help", "--file", ta.fleetFile); got != 2 || reads.Load() != 0 {
		t.Errorf("greet --help, nothing cached, exits %d after %d registry reads", got, reads.Load())
	}
	if got := ta.execute(context.Background(), "run", "--file", ta.fleetFile); reads.Load() == 0 {
		t.Errorf("run read no registry (exit %d)", got)
	}
	reads.Store(0)
	if got := ta.execute(context.Background(), "chalktest", "greet", "--help", "--file", ta.fleetFile); got != 0 || reads.Load() != 0 {
		t.Errorf("greet --help, cached, exits %d after %d registry reads:\n%s", got, reads.Load(), ta.stderr)
	}

	// The tag now names an image without a descriptor.
	plain := t.TempDir()
	writeImageDir(t, plain, "test-metal", "metal", testRootHash, false)
	pushTo(t, plain, ref)
	ta.execute(context.Background(), "run", "--file", ta.fleetFile)
	if d, ok := ta.descriptorCache().image(imageKey(fleet.ImageSource{OCI: ref})); !ok || d != noDescriptor {
		t.Errorf("the cache maps the tag to %q", d)
	}
}

// An operation that calls a write hook raises the cluster's fence before its first call.
func TestOperationWriteHookTakesAFence(t *testing.T) {
	ta := newTestApp(t)
	withDescriptor(t, ta)
	dir := filepath.Join(ta.dir, "images", "test-metal")
	writeFile(t, filepath.Join(dir, orchestration.File), strings.Replace(chalktestDescriptor, `"operations": {`,
		`"operations": {"settle": {"help": "Settle", "steps": [{"hook": "settle", "on": {"each": "true"}}]}, `, 1))
	n, addr, _ := flavorNode(t, ta)
	var fence string
	ta.setWrap(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == hookv1connect.HookServiceRunProcedure {
				fence = r.Header.Get(client.FenceHeader)
				server := connect.NewServer()
				hookv1connect.RegisterHookServiceHandler(server, n)
				mux := http.NewServeMux()
				connecthttp.Mount(mux, server)
				mux.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := ta.run(ctx, ta.args([]string{"chalktest", "settle"}, addr)); err != nil {
		t.Fatalf("chalktest settle: %v\n%s", err, ta.stderr)
	}
	if got := len(ta.remotes("Status")); got == 0 || fence == "" {
		t.Errorf("settle read the fence %d times and called the hook with the token %q", got, fence)
	}
}

// Every root command of chalkctl's own, flavors' compiled commands aside, is one of the names
// no flavor command may take, and each of those is one; an operation's command takes no flag
// besides orchestration.ReservedFlags and those of its arguments and outputs.
func TestCoreCommandsKnownToTheChecker(t *testing.T) {
	root := newCommand(&app{})
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	var names []string
	for _, c := range root.Commands() {
		if c.GroupID == "" || c.GroupID == setUpGroup || c.GroupID == operateGroup {
			names = append(names, c.Name())
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, orchestration.CoreCommands) {
		t.Errorf("chalkctl's commands are %q, orchestration.CoreCommands %q", names, orchestration.CoreCommands)
	}

	ta := newTestApp(t)
	withDescriptor(t, ta)
	ta.app.args = []string{"chalktest", "greet", "--file", ta.fleetFile}
	greet, _, err := newCommand(ta.app).Find([]string{"chalktest", "greet"})
	if err != nil {
		t.Fatal(err)
	}
	own := []string{"text", "greeting"}
	greet.InitDefaultHelpFlag()
	for _, c := range []*cobra.Command{greet, greet.Parent()} {
		for _, fs := range []*pflag.FlagSet{c.LocalNonPersistentFlags(), c.PersistentFlags()} {
			fs.VisitAll(func(f *pflag.Flag) {
				if !slices.Contains(orchestration.ReservedFlags, f.Name) && !slices.Contains(own, f.Name) {
					t.Errorf("%s takes --%s, which orchestration.ReservedFlags lacks", c.CommandPath(), f.Name)
				}
			})
		}
	}
}

// A flavor whose two clusters carry different descriptors takes its operation's flags from the
// cluster -c/--cluster names, else the context's, and a flag not given is no argument: the chosen descriptor's default
// applies.
func TestFlavorCommandFromTheClusterNamed(t *testing.T) {
	ta := newTestApp(t)
	path := twoFlavors(t, ta)
	b := filepath.Join(ta.dir, "images", "b-metal")
	desc := strings.Replace(chalktestDescriptor, `"flavor": "chalktest"`, `"flavor": "a"`, 1)
	desc = strings.Replace(desc, `"names": ["chalktest", "ct"]`, `"names": ["a"]`, 1)
	desc = strings.Replace(desc, `"default": "hello"}`, `"default": "bye"}, "loud": {"type": "boolean", "description": "shout"}`, 1)
	writeFile(t, filepath.Join(b, orchestration.File), desc)
	writeFile(t, filepath.Join(b, hook.TableFile), strings.Replace(hookTableOf(t), `"flavor":"chalktest"`, `"flavor":"a"`, 1))
	for _, tc := range []struct {
		args []string
		env  string
		loud bool
	}{
		{args: []string{"--cluster", "a"}},
		{args: []string{"--cluster", "b"}, loud: true},
		{args: []string{"-c", "b"}, loud: true},
		{args: []string{"-cb"}, loud: true},
		{env: "b", loud: true},
		{args: []string{"-c", "a"}, env: "b"},
	} {
		ta.setContext(t, "lab", contexts.Context{File: path, Cluster: tc.env})
		ta.stdout.Reset()
		if got := ta.execute(context.Background(), append([]string{"a", "greet", "--help"}, tc.args...)...); got != 0 {
			t.Fatalf("a greet --help %q with the context's cluster %q exits with %d:\n%s", tc.args, tc.env, got, ta.stderr)
		}
		if got := strings.Contains(ta.stdout.String(), "--loud"); got != tc.loud {
			t.Errorf("%q with the context's cluster %q: greet takes --loud: %v, want %v\n%s", tc.args, tc.env, got, tc.loud, ta.stdout)
		}
	}
	ta.setContext(t, "lab", contexts.Context{File: path})
	// Only flags given are arguments.
	ta.app.args = []string{"a", "greet", "--cluster", "b"}
	greet, _, err := newCommand(ta.app).Find([]string{"a", "greet"})
	if err != nil {
		t.Fatal(err)
	}
	if err := greet.ParseFlags([]string{"--cluster", "b"}); err != nil || greet.Flags().Changed("text") {
		t.Errorf("--text is changed without being given: %v", err)
	}
}

// run lists a flavor by a name of one of chalkctl's own commands.
func TestRunTakesACoreName(t *testing.T) {
	ta := newTestApp(t)
	withDescriptor(t, ta)
	writeFile(t, filepath.Join(ta.dir, "images", "test-metal", orchestration.File), strings.Replace(chalktestDescriptor, `"names": ["chalktest", "ct"]`, `"names": ["status"]`, 1))
	ta.app.args = []string{"run", "status", "greet", "--file", ta.fleetFile}
	greet, _, err := newCommand(ta.app).Find([]string{"run", "status", "greet"})
	if err != nil || greet.Name() != "greet" {
		t.Errorf("run status greet: %v, %v", greet, err)
	}
}

// An operation's help names the highest role its hooks need.
func TestOperationCredentials(t *testing.T) {
	b, err := orchestration.Load([]byte(chalktestDescriptor), []byte(hookTableOf(t)))
	if err != nil {
		t.Fatal(err)
	}
	op := b.Descriptor.Operations["greet"]
	if got := operationCredentials(b, op, false); got != flavor.Reader {
		t.Errorf("greet needs %s", got)
	}
	for role, want := range map[string]flavor.Credentials{"operator": flavor.Operator, "admin": flavor.Admin} {
		e := b.Hooks.Hooks["echo"]
		e.Role = role
		b.Hooks.Hooks["echo"] = e
		if got := operationCredentials(b, op, false); got != want {
			t.Errorf("greet over an %s hook needs %s", role, got)
		}
	}
	if got := operationCredentials(b, op, true); got != flavor.SecretsFile {
		t.Errorf("an issuing operation needs %s", got)
	}
}

// An image a tag names is read from the registry first when the line names a flavor, and from
// the cache when the registry fails; help reads the cache alone. An image a digest pins without
// a descriptor is recorded as such and not read again.
func TestImageBundleOfRegistries(t *testing.T) {
	ta := newTestApp(t)
	ta.cacheHome = t.TempDir()
	digest := withDescriptor(t, ta)
	ref, _ := pushTestImage(t, filepath.Join(ta.dir, "images", "test-metal"))
	useOCIImage(t, ta, ref)
	c, err := ta.loadAt(context.Background(), ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	cache := ta.descriptorCache()
	tag := fleet.ImageSource{OCI: ref}
	// A stale entry for the tag: the registry's descriptor wins over it.
	if err := cache.putImage(imageKey(tag), "sha256:0000"); err != nil {
		t.Fatal(err)
	}
	if b, err := imageBundle(c.Fleet(), tag, cache, false); b != nil || err != nil {
		t.Errorf("help read the registry: %v, %v", b, err)
	}
	if b, err := imageBundle(c.Fleet(), tag, cache, true); err != nil || b == nil || b.Digest != digest {
		t.Fatalf("a tag's descriptor: %v, %v", b, err)
	}
	gone := fleet.ImageSource{OCI: "127.0.0.1:1/lab/test-metal:v1"}
	if err := cache.putImage(imageKey(gone), digest); err != nil {
		t.Fatal(err)
	}
	if b, err := imageBundle(c.Fleet(), gone, cache, true); err != nil || b == nil {
		t.Errorf("a registry that fails does not fall back to the cache: %v, %v", b, err)
	}
	if b, err := imageBundle(c.Fleet(), fleet.ImageSource{OCI: "127.0.0.1:1/lab/other:v1"}, cache, true); b != nil || err == nil {
		t.Errorf("a registry that fails without a cache: %v, %v", b, err)
	}

	// A pinned image without a descriptor.
	plain := t.TempDir()
	writeImageDir(t, plain, "plain-metal", "metal", testRootHash, false)
	_, plainPinned := pushTestImage(t, plain)
	useOCIImage(t, ta, plainPinned)
	if c, err = ta.loadAt(context.Background(), ta.fleetFile); err != nil {
		t.Fatal(err)
	}
	src := fleet.ImageSource{OCI: plainPinned}
	if b, err := imageBundle(c.Fleet(), src, cache, true); b != nil || err != nil {
		t.Fatalf("an image without a descriptor: %v, %v", b, err)
	}
	if d, ok := cache.image(imageKey(src)); !ok || d != noDescriptor {
		t.Errorf("the cache records %q for an image without a descriptor", d)
	}
}

// When the line names a flavor, an image chalkctl cannot read is a warning.
func TestUnreadableImageWarns(t *testing.T) {
	ta := newTestApp(t)
	writeFile(t, ta.fleetFile, strings.Replace(testFleetYAML, "{source: {directory: images/test-metal}}", `{source: {oci: "127.0.0.1:1/lab/test-metal:v1"}}`, 1))
	ta.setContext(t, "lab", contexts.Context{File: ta.fleetFile})
	if got := ta.execute(context.Background(), "chalktest", "greet"); got != 2 {
		t.Fatalf("chalktest greet exits with %d", got)
	}
	if want := "chalkctl: warning: the image test-metal of cluster lab: "; !strings.HasPrefix(ta.stderr.String(), want) {
		t.Errorf("stderr %q, want it to start with %q", ta.stderr.String(), want)
	}
}

// pushTo pushes the image directory dir, as pushTestImage does, to ref.
func pushTo(t *testing.T, dir, ref string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "repart.d", "00-esp.conf"), "[Partition]\nType=esp\n")
	c, err := ociimage.ReadContractDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	md, err := schema.ParseMetadata(c.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	ocitest.Push(t, ocitest.Image(t, ociimage.Header{ImageID: "chalkos", RootHash: md.RootHash, Architecture: "x86-64", Platform: md.Platform}, c), ref)
}

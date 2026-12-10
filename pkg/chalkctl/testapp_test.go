package chalkctl

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/agefile"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/chalkdtest"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	imagecontract "github.com/chalkos-dev/chalkos/pkg/contract"
	imageflavor "github.com/chalkos-dev/chalkos/pkg/flavor"
	"github.com/chalkos-dev/chalkos/pkg/identity"
	"github.com/chalkos-dev/chalkos/pkg/nodeconfig"
	"github.com/chalkos-dev/chalkos/pkg/outputs"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/sdktest"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/tool"
	"github.com/chalkos-dev/chalkos/pkg/uki/ukitest"
)

// testApp is chalkctl with the test cluster's cluster files and a plaintext secrets file in a
// temporary directory.
type testApp struct {
	*app
	dir string
	// fleetFile is the test cluster's cluster files in dir.
	fleetFile string
	secrets   clustersecrets.Secrets
	stdout    *bytes.Buffer
	stderr    *bytes.Buffer
	// prompts records what chalkctl asked on the terminal; answers are given in order.
	prompts []string
	answers []string
	// wrap, when set, wraps the handler of the nodes startNode serves for each request, as a
	// network between chalkctl and the node would change the answers. requests are the addresses
	// the requests came from, by their procedure. mu guards both.
	mu       sync.Mutex
	wrap     func(http.Handler) http.Handler
	requests map[string][]string
	// served holds the certificate each node startNode serves presents, by its address; mu guards
	// it. renewMaintenanceCertificate replaces one, as a reboot in maintenance mode does.
	served map[string]*atomic.Pointer[tls.Certificate]
}

// setWrap has the nodes startNode serves wrap their handler with wrap from now on.
func (ta *testApp) setWrap(wrap func(http.Handler) http.Handler) {
	ta.mu.Lock()
	defer ta.mu.Unlock()
	ta.wrap = wrap
}

// remotes are the addresses the requests for the procedure came from, one per request, in order.
func (ta *testApp) remotes(procedure string) []string {
	ta.mu.Lock()
	defer ta.mu.Unlock()
	return slices.Clone(ta.requests[procedure])
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	return newTestAppAt(t, time.Now())
}

// newTestAppAt is newTestApp with secrets generated at now.
func newTestAppAt(t *testing.T, now time.Time) *testApp {
	t.Helper()
	// A developer's $CHALKOSCONTEXT would pick the tests' cluster.
	t.Setenv(contexts.Env, "")
	dir := t.TempDir()
	// Age identities are found in the test's home and config directories only.
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	for _, env := range []string{agefile.KeyEnv, agefile.KeyCmdEnv, agefile.KeyFileEnv, agefile.SSHKeyFileEnv, agefile.SSHKeyCmdEnv} {
		t.Setenv(env, "")
	}
	secrets := secretstest.Cluster(t, "lab", now)
	data, _ := secrets.Encode()
	writeFile(t, filepath.Join(dir, "secrets.json"), string(data))
	ta := &testApp{dir: dir, fleetFile: writeFleet(t, dir), secrets: secrets, stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	ta.app = &app{
		stdin:  strings.NewReader(""),
		stdout: ta.stdout,
		stderr: ta.stderr,
		home:   dir,
		// The contexts are the test's own, in an empty config directory.
		configDir: filepath.Join(dir, "xdg", "chalkos"),
		// A node admits a token equal to its own only from the executor that sent it.
		executor: "chalkctl/test@host#0000",
	}
	ta.readSecret = func(_ context.Context, prompt string) ([]byte, error) {
		ta.prompts = append(ta.prompts, prompt)
		if len(ta.answers) == 0 {
			return nil, errNoTerminal
		}
		answer := ta.answers[0]
		ta.answers = ta.answers[1:]
		return []byte(answer), nil
	}
	return ta
}

// setContext writes the context of the name to the test app's config file and makes it the
// current one.
func (ta *testApp) setContext(t *testing.T, name string, x contexts.Context) {
	t.Helper()
	cfg, err := contexts.Load(ta.configDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Set(name, x); err != nil {
		t.Fatal(err)
	}
	cfg.Current = name
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// readSecrets reads the test cluster's secrets file.
func (ta *testApp) readSecrets(t *testing.T) clustersecrets.Secrets {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(ta.dir, "secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := clustersecrets.Read(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// saveSecrets writes ta.secrets to the test cluster's secrets file.
func (ta *testApp) saveSecrets(t *testing.T) {
	t.Helper()
	data, err := ta.secrets.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ta.dir, "secrets.json"), string(data))
}

// readOnlySecrets copies the test cluster's secrets file into a directory chalkctl can't write, as
// the Nix store is, so neither the file nor its lock can be created there, and returns its path.
func readOnlySecrets(t *testing.T, ta *testApp) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(ta.dir, "secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.json")
	writeFile(t, path, string(data))
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	return path
}

// changeSecrets changes the test cluster's secrets file with change, as another command would.
func (ta *testApp) changeSecrets(t *testing.T, change func(s *clustersecrets.Secrets) error) {
	t.Helper()
	changeSecretsAt(t, filepath.Join(ta.dir, "secrets.json"), change)
}

// changeSecretsAt has change edit the plaintext secrets file at path.
func changeSecretsAt(t *testing.T, path string, change func(s *clustersecrets.Secrets) error) {
	t.Helper()
	s := readSecretsAt(t, path)
	if err := change(&s); err != nil {
		t.Fatal(err)
	}
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data))
}

// args appends the flags that point chalkctl at the test cluster and the node's address.
func (ta *testApp) args(cmd []string, addr string) []string {
	return append(cmd, "--file", ta.fleetFile, "--address", addr)
}

// writeNode replaces n1's file with the documents given.
func (ta *testApp) writeNode(t *testing.T, docs ...string) {
	t.Helper()
	writeFile(t, filepath.Join(ta.dir, "nodes", "n1.yaml"), strings.Join(docs, "---\n"))
}

// configVersion is the version of n1's config as the cluster files give it.
func (ta *testApp) configVersion(t *testing.T) string {
	t.Helper()
	return fleetVersion(t, ta.fleetFile)
}

// identity is n1's identity as its config translates on its image in the cluster files.
func (ta *testApp) identity(t *testing.T) identity.Identity {
	t.Helper()
	c, err := ta.loadAt(context.Background(), ta.fleetFile)
	if err != nil {
		t.Fatal(err)
	}
	nc, err := c.config("n1")
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c.imageContractOf("n1")
	if err != nil {
		t.Fatal(err)
	}
	d, err := sdk.Check(context.Background(), ct, nc.Name, nc.Documents)
	if err != nil {
		t.Fatal(err)
	}
	return d.Identity
}

// startNode serves a chalkd in the mode with the test cluster's cluster CA. In normal mode it
// serves a node certificate for n1, which names the node to chalkd too.
func (ta *testApp) startNode(t *testing.T, s *chalkd.Server) string {
	t.Helper()
	node := sdktest.Serve(t, s, ta.secrets.CA.Current.CertKey(), secretstest.NodeIssuer(t, ta.secrets), "n1", ta.recordingWrap())
	ta.mu.Lock()
	defer ta.mu.Unlock()
	if ta.served == nil {
		ta.served = map[string]*atomic.Pointer[tls.Certificate]{}
	}
	ta.served[node.Addr] = node.Served
	return node.Addr
}

// recordingWrap wraps the node's handler with one that records the remote address of each
// request against the procedure it called, which remotes returns, and applies ta.wrap, read anew
// for each request so a test that calls setWrap after the node started still takes effect.
func (ta *testApp) recordingWrap() func(http.Handler) http.Handler {
	return func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			procedure := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			ta.mu.Lock()
			if ta.requests == nil {
				ta.requests = map[string][]string{}
			}
			ta.requests[procedure] = append(ta.requests[procedure], r.RemoteAddr)
			wrap := ta.wrap
			ta.mu.Unlock()
			if wrap != nil {
				wrap(h).ServeHTTP(w, r)
				return
			}
			h.ServeHTTP(w, r)
		})
	}
}

// renewMaintenanceCertificate has the node at addr present a new self-signed certificate, as
// chalkd makes one when it boots in maintenance mode, and returns its fingerprint.
func (ta *testApp) renewMaintenanceCertificate(t *testing.T, addr string) string {
	t.Helper()
	cert, err := pki.SelfSigned("chalkd", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair([]byte(cert.Certificate), []byte(cert.Key))
	if err != nil {
		t.Fatal(err)
	}
	ta.mu.Lock()
	defer ta.mu.Unlock()
	ta.served[addr].Store(&pair)
	return pki.Fingerprint(pair.Certificate[0])
}

// installedNode is a normal-mode chalkd whose STATE holds the identity recorded, nil for the test
// node's current one.
func installedNode(t *testing.T, ta *testApp, recorded []byte) (*chalkd.Server, *fakeRunner) {
	t.Helper()
	if recorded == nil {
		recorded, _ = json.Marshal(ta.identity(t))
	}
	root := t.TempDir()
	r := &fakeRunner{}
	s := &chalkd.Server{
		Mode:  nodev1.Mode_MODE_NORMAL,
		Paths: chalkd.PathsUnder(root),
		Run:   r,
		Host:  storage.Host{SysRoot: filepath.Join(root, "sys"), UdevRoot: filepath.Join(root, "udev"), DevRoot: filepath.Join(root, "dev")},
	}
	// The node names its boot, and a reboot starts a new one, though the node stays up: the
	// error keeps chalkd's change lock freed, as when the node fails to go down.
	s.Paths.BootID = filepath.Join(root, "boot_id")
	var boots atomic.Int64
	writeFile(t, s.Paths.BootID, "boot-0\n")
	s.RebootNode = func() error {
		if err := os.WriteFile(s.Paths.BootID, fmt.Appendf(nil, "boot-%d\n", boots.Add(1)), 0o600); err != nil {
			return err
		}
		return sdktest.StayUp()
	}
	s.Loader = nodeconfig.LoaderUnder(root)
	s.Loader.Render.Run = outputs.Direct{}
	s.Loader.SetHostname = func(string) error { return nil }
	writeFile(t, s.Paths.OSRelease, "IMAGE_ID=chalkos\nIMAGE_VERSION=\"\"\nCHALKOS_IMAGE=test-metal\nCHALKOS_PLATFORM=metal\n")
	// The node runs the image of the root hash abab…, whose slot holds the identity alone.
	writeFile(t, s.Paths.Cmdline, "init=/x usrhash="+strings.Repeat("ab", 32)+"\n")
	// The ESP holds the UKI the node booted the image from, uncounted, so its boot is found
	// healthy, as after an install.
	writeFile(t, filepath.Join(s.Paths.ESP, "EFI", "Linux", "chalkos_1.efi"), string(ukitest.UKI(map[string]string{"IMAGE_ID": "chalkos", "IMAGE_VERSION": ""}, "init=/x usrhash="+strings.Repeat("ab", 32))))
	if err := slot.Write(slotOf(t, s), slot.Stored{Identity: recorded}); err != nil {
		t.Fatal(err)
	}
	section, _ := json.Marshal(ta.identity(t).Storage)
	writeFile(t, filepath.Join(s.Paths.StateDir, "storage", "storage.json"), string(section))
	// The storage rules compare the config with the section STATE records.
	sdktest.WriteContract(t, s, imagecontract.FactsFile, `{"recorded": {"file": "`+filepath.Join(s.Paths.StateDir, "storage", "storage.json")+`"}}`)
	writeFile(t, s.Paths.MountInfo, "41 30 253:1 / /var rw - ext4 /dev/mapper/var rw\n")
	s.Flavor = imageflavor.None
	writeEffects(t, s)
	return s, r
}

// writeEffects declares the effects of the test image, which the node carries out, as
// chalkdtest.Effects gives them for the flavor of s's image.
func writeEffects(t *testing.T, s *chalkd.Server) {
	t.Helper()
	data, err := json.Marshal(chalkdtest.Effects(t))
	if err != nil {
		t.Fatal(err)
	}
	sdktest.WriteContract(t, s, imagecontract.EffectsFile, string(data))
}

// slotOf is the running image's config slot of a node installedNode made.
func slotOf(t *testing.T, s *chalkd.Server) string {
	t.Helper()
	dir, err := s.Loader.Slot()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// fakeRunner records the commands run and answers each with nothing, but systemctl's list of
// failed units with failedUnits, which a test sets before the node serves, and a command with the
// argument fail with an error. A trial's deadline runs commands besides the requests, so it locks.
type fakeRunner struct {
	mu          sync.Mutex
	calls       []string
	failedUnits string
	fail        string
}

// setFail has the commands with the argument given fail from now on; "" has none fail.
func (f *fakeRunner) setFail(arg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = arg
}

func (f *fakeRunner) Exec(_ context.Context, c tool.Cmd) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cmd := c.String()
	f.calls = append(f.calls, cmd)
	switch {
	case f.fail != "" && slices.Contains(c.Args, f.fail):
		return nil, errors.New(cmd + " failed")
	case strings.HasPrefix(cmd, "systemctl list-units --state=failed"):
		return []byte(f.failedUnits), nil
	}
	return nil, nil
}

// changes are the commands the node ran but those of a Status, which reads the failed units and
// the clock: what a command that takes a fencing token reads, which changes nothing.
func (f *fakeRunner) changes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.calls), func(c string) bool {
		return strings.HasPrefix(c, "systemctl list-units --state=failed") || c == "chronyc -n -c tracking"
	})
}

// run runs chalkctl's command tree with args, with the test's streams, and returns the error of
// the command that ran.
func (a *app) run(ctx context.Context, args []string) error {
	a.args = args
	root := newCommand(a)
	root.SetArgs(args)
	root.SetIn(a.stdin)
	root.SetOut(a.stdout)
	root.SetErr(a.stderr)
	return root.ExecuteContext(ctx)
}

// run runs chalkctl's command tree as a.run does, naming the test cluster's secrets file with
// --secrets, as an operator does, when the command takes one, args name neither a secrets file nor
// a client file, and the file exists.
func (ta *testApp) run(ctx context.Context, args []string) error {
	return ta.app.run(ctx, ta.withSecrets(args))
}

// withSecrets is args with the test cluster's secrets file named, where run names it.
func (ta *testApp) withSecrets(args []string) []string {
	path := filepath.Join(ta.dir, "secrets.json")
	if _, err := os.Stat(path); err != nil {
		return args
	}
	ta.app.args = args
	cmd, _, err := newCommand(ta.app).Find(args)
	if err != nil || cmd.Flags().Lookup("secrets") == nil || cmd.Annotations[ownContextAnnotation] != "" {
		return args
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		for _, flag := range []string{"--secrets", "--client"} {
			if arg == flag || strings.HasPrefix(arg, flag+"=") {
				return args
			}
		}
	}
	return append(slices.Clone(args), "--secrets", path)
}

// anyRotation is the rotation the secrets record.
func anyRotation(s clustersecrets.Secrets) *clustersecrets.Rotation { return s.Rotation }

// chalktest is chalkctl's plugin of the test images' chalktest flavor, for the tests whose
// cluster has nodes that act for the others: a node whose name begins with cp is a coordinator,
// which holds the node issuer, and every node the flavor's Info names is a member.
type chalktest struct{}

func (chalktest) Flavor() sdkflavor.Flavor { return chalktestFlavor{} }

// chalktestFlavor is the SDK flavor of the chalktest plugin.
type chalktestFlavor struct{}

var (
	_ sdkflavor.Roles             = chalktestFlavor{}
	_ sdkflavor.NodeIssuerHolders = chalktestFlavor{}
)

func (chalktestFlavor) Name() string { return secretstest.Flavor }

// chalktestRole is the role of the node of the name.
func chalktestRole(node string) sdkflavor.Role {
	if strings.HasPrefix(node, "cp") {
		return sdkflavor.Role{Names: []string{"coordinator"}, Coordinator: true}
	}
	return sdkflavor.Role{Names: []string{"member"}}
}

func (chalktestFlavor) DeclaredRole(_ sdkflavor.Cluster, node string) (sdkflavor.Role, error) {
	return chalktestRole(node), nil
}

func (chalktestFlavor) ObservedRole(ctx context.Context, conn *client.Conn) (sdkflavor.Role, error) {
	info, err := conn.Info(ctx, &nodev1.InfoRequest{})
	if err != nil {
		return sdkflavor.Role{}, err
	}
	r := chalktestRole(info.GetNodeName())
	r.Member = true
	return r, nil
}

func (chalktestFlavor) NodeIssuerHolders(c sdkflavor.Cluster) []string {
	return slices.DeleteFunc(slices.Clone(c.NodeNames()), func(name string) bool { return !strings.HasPrefix(name, "cp") })
}

// Package daemon is chalkd: the node agent that serves the node API on port 50000 and applies the
// node's config at boot. Main runs it with the flavors a program builds it with; cmd/chalkd
// passes chalkos's own.
package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/atomicfile"
	"github.com/trevex/chalkos/pkg/chalkd"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/units"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/contract"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/install"
	"github.com/trevex/chalkos/pkg/nodeconfig"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/storage"
	"github.com/trevex/chalkos/pkg/tool"
)

// Options are what Main builds chalkd from.
type Options struct {
	// Flavors bind the plugins of the flavors this chalkd serves to its node, those a flavor's
	// program passes; cmd/chalkd passes none. Two flavors of one name are an error of the program
	// that builds chalkd: Main exits through log.Fatal, as chalkctl.New panics.
	Flavors []flavor.Factory
}

// Main runs chalkd with the flavors of opts and exits with its status.
func Main(opts Options) {
	log.SetFlags(0)
	log.SetPrefix("chalkd: ")
	d := daemon{flavors: opts.Flavors}
	root, err := d.newCommand()
	if err != nil {
		log.Fatal(err)
	}
	if args, ok := linkedCommand(os.Args); ok {
		root.SetArgs(args)
	}
	os.Exit(chalkd.Execute(root))
}

// daemon is chalkd built with its flavors.
type daemon struct {
	flavors []flavor.Factory
}

// plugins are the flavors' plugins, bound to node.
func (d daemon) plugins(node flavor.Node) []flavor.Plugin {
	list := make([]flavor.Plugin, 0, len(d.flavors))
	for _, f := range d.flavors {
		list = append(list, f(node))
	}
	return list
}

// registry is the registry of the flavors this chalkd serves, bound to node, for an image of the
// flavor its flavor file names; an image with a hook table may carry a flavor of hook programs
// alone.
func (d daemon) registry(node flavor.Node) (*flavor.Registry, error) {
	f, err := imageflavor.Read(imageflavor.File)
	if err != nil {
		return nil, err
	}
	_, err = os.Stat(filepath.Join(contract.DefaultDir, hook.TableFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return flavor.NewRegistry(f, err == nil, d.plugins(node)...)
}

// linkedCommand is the command line of chalkd run through a link named chalkd-<flavor>-<command>,
// for a program that runs a path with arguments of its own alone, such as Kea's run_script hook:
// chalkd <flavor> <command> and the link's arguments.
func linkedCommand(argv []string) ([]string, bool) {
	rest, ok := strings.CutPrefix(filepath.Base(argv[0]), "chalkd-")
	if !ok {
		return nil, false
	}
	flavor, command, ok := strings.Cut(rest, "-")
	if !ok {
		return nil, false
	}
	return append([]string{flavor, command}, argv[1:]...), true
}

// newCommand is chalkd's command tree: its own commands, and those of each flavor below the
// flavor's name, as the units of the flavor's own module run them. A flavor may not be named like
// one of chalkd's own commands.
func (d daemon) newCommand() (*cobra.Command, error) {
	node := chalkd.Offline(chalkd.DefaultPaths())
	reg, err := flavor.NewRegistry(imageflavor.None, false, d.plugins(node)...)
	if err != nil {
		return nil, err
	}
	cmds := []*cobra.Command{
		{
			Use:   "serve",
			Short: "Serve the node API",
			Args:  cli.NoArgs,
			RunE:  func(*cobra.Command, []string) error { return d.serve() },
		},
		{
			Use:   "load-config",
			Short: "Apply the config recorded on STATE",
			Long: "Apply the config recorded on STATE: its identity and documents, after ending a config's trial\n" +
				"that is still open.",
			Args: cli.NoArgs,
			RunE: func(*cobra.Command, []string) error { return d.loadConfig() },
		},
		healthCommand(d.health),
		d.checkCommand(),
		d.hooksCommand(),
		orchestrationCommand(),
	}
	return chalkd.NewCommand(reg, append(cmds, units.Commands(tool.ExecRunner{})...)...)
}

// checkCommand is chalkd check --system <system> --facts <socket>.
func (d daemon) checkCommand() *cobra.Command {
	var system, socket string
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Check the config on standard input as an image checks it",
		Long: "Check the config on standard input as the image whose NixOS system is --system checks it, with\n" +
			"the facts the socket --facts serves, and write the result to standard output.",
		Args: cli.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if system == "" || socket == "" {
				return cli.Usagef("%s takes --system and --facts", cmd.CommandPath())
			}
			return d.checkConfig(system, socket, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&system, "system", "", "NixOS system of the image whose check runs")
	cmd.Flags().StringVar(&socket, "facts", "", "socket that serves the facts of the node")
	_ = cmd.MarkFlagRequired("system")
	_ = cmd.MarkFlagRequired("facts")
	return cmd
}

// checkConfig is chalkd check: the image whose NixOS system is system checks the config on stdin
// for itself, as the chalkd of another image runs it in a sandbox before the image boots, and
// writes the result to stdout. Only the flavors chalkd is built with are asked, for what the
// image's flavor facts give config's translation: the sandbox's /etc is the running system's, not
// this image's.
func (d daemon) checkConfig(system, socket string, stdin io.Reader, stdout io.Writer) error {
	dir, err := os.MkdirTemp("", "chalkos-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	node := chalkd.Offline(chalkd.DefaultPaths())
	if node.Plugins, err = flavor.NewRegistry(imageflavor.None, false, d.plugins(node)...); err != nil {
		return err
	}
	return node.Check(context.Background(), system, socket, dir, stdin, stdout)
}

// healthArgs are what chalkd health takes: how long to wait for the boot to become healthy, or
// whether systemd stopped such a wait, and the units whose failure does not count.
type healthArgs struct {
	wait    time.Duration
	stopped bool
	ignore  []string
	require []string
}

// healthCommand is chalkd health [--wait SECONDS | --stopped] [--ignore-unit UNIT]... [--require-unit UNIT]..., which runs
// run with what it takes.
func healthCommand(run func(healthArgs) error) *cobra.Command {
	var a healthArgs
	cmd := &cobra.Command{
		Use:   "health",
		Short: "Check whether this boot is healthy",
		Long: "Check whether this boot is healthy. With --wait, check until it is, and reboot after an\n" +
			"unhealthy boot of an image the boot loader counts. With --stopped, after a wait ended before it\n" +
			"decided, do as it would have: record the boot, and reboot when that leads on. The failure of a\n" +
			"unit --ignore-unit names does not count. A unit --require-unit names must be active.",
		Args: cli.NoArgs,
		RunE: func(*cobra.Command, []string) error { return run(a) },
	}
	cmd.Flags().Var((*seconds)(&a.wait), "wait", "check until the boot is healthy, for this many seconds at most")
	cmd.Flags().BoolVar(&a.stopped, "stopped", false, "end a wait that systemd stopped before it decided")
	cmd.Flags().StringArrayVar(&a.ignore, "ignore-unit", nil, "unit whose failure does not count; repeat it for more units")
	cmd.Flags().StringArrayVar(&a.require, "require-unit", nil, "unit that must be active; repeat it for more units")
	cmd.MarkFlagsMutuallyExclusive("wait", "stopped")
	return cmd
}

// seconds is the value of a flag that takes a positive number of seconds.
type seconds time.Duration

func (s *seconds) String() string { return strconv.Itoa(int(time.Duration(*s) / time.Second)) }
func (s *seconds) Type() string   { return "seconds" }

func (s *seconds) Set(v string) error {
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fmt.Errorf("takes a number of seconds, not %q", v)
	}
	*s = seconds(time.Duration(n) * time.Second)
	return nil
}

// loadConfig applies the config recorded on STATE and renders the image's outputs from it. A
// config's trial that is still open ends first: the slot runs the config from before it again. A
// trial that cannot be ended is logged, and its record takes a deadline that passed, so chalkd
// rolls it back at once as it starts.
func (d daemon) loadConfig() error {
	loader := nodeconfig.Default()
	if err := chalkd.RestoreTrialAtBoot(chalkd.DefaultPaths().StateDir, loader.Slots); err != nil {
		log.Printf("end the open trial of a config: %v", err)
	}
	var err error
	if loader.Contract, err = contract.Load(contract.DefaultDir, contract.RenderRoot(loader.Render.Root)); err != nil {
		return err
	}
	return loader.Load()
}

// health checks this boot once, or with a.wait until it is healthy or the time passed. With
// a.stopped it handles the end of a wait that did not decide, which systemd describes in
// $SERVICE_RESULT and $EXIT_STATUS.
func (d daemon) health(a healthArgs) error {
	// Only the health hooks of the image's flavor are asked.
	node := chalkd.Offline(chalkd.DefaultPaths())
	reg, err := d.registry(node)
	if err != nil {
		return err
	}
	f, _ := flavor.Active[flavor.Health](reg)
	h := chalkd.DefaultHealth(f)
	h.IgnoreUnits, h.RequireUnits = a.ignore, a.require
	// The flavor's node health hooks run in this process, as chalkd runs them for a caller:
	// built-in hooks through the image's plugin, programs as transient units. They are set up in
	// the checks, so an error doing so is waited out and then recorded as the boot's failure.
	node.Plugins = reg
	h.NodeHooksAtCheck(node, func() (*orchestration.Bundle, error) {
		b, err := loadBundle(contract.DefaultDir)
		node.HookTable = hookTable(b)
		return b, err
	})
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	switch {
	case a.stopped:
		return h.Stopped(ctx, os.Getenv("SERVICE_RESULT"), os.Getenv("EXIT_STATUS"))
	case a.wait > 0:
		return h.Wait(ctx, a.wait)
	}
	if err := h.Check(ctx); err != nil {
		return fmt.Errorf("not healthy: %w", err)
	}
	log.Print("healthy")
	return nil
}

// credentials are what chalkd serves with in its mode.
type credentials struct {
	mode nodev1.Mode
	// node is the node certificate of normal mode, maintenance the self-signed certificate of
	// maintenance mode.
	node        *chalkd.NodeCertificate
	maintenance *tls.Certificate
	// clientCAs returns the CAs that issue the client certificates chalkd requires; nil accepts
	// any client.
	clientCAs func() *x509.CertPool
}

// getCertificate serves the certificate of the mode.
func (c credentials) getCertificate() func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	if c.node != nil {
		return c.node.GetCertificate
	}
	return chalkd.StaticCertificate(c.maintenance)
}

// fingerprint is the SHA-256 of the certificate served now.
func (c credentials) fingerprint() (string, error) {
	if c.node != nil {
		return c.node.Fingerprint(), nil
	}
	leaf, err := x509.ParseCertificate(c.maintenance.Certificate[0])
	if err != nil {
		return "", err
	}
	return pki.Fingerprint(leaf.Raw), nil
}

// loadCredentials picks the mode: an installed node serves its node certificate and requires
// clients of the OS CA on STATE; otherwise chalkd serves a new self-signed certificate and
// requires clients of the OS CA the image carries, if it carries one. A node chalkd cannot tell
// is installed or not fails closed rather than falling back to maintenance mode.
func loadCredentials(stateDir, imageCA, runDir string, now time.Time) (credentials, error) {
	installed, err := install.Installed(stateDir)
	if err != nil {
		return credentials{}, fmt.Errorf("tell whether the node is installed: %w", err)
	}
	if installed {
		dir := filepath.Join(stateDir, "chalkd")
		node, err := chalkd.LoadNodeCertificate(dir)
		if err != nil {
			return credentials{}, err
		}
		return credentials{mode: nodev1.Mode_MODE_NORMAL, node: node, clientCAs: node.ClientCAs}, nil
	}

	cert, err := maintenanceCertificate(runDir, now)
	if err != nil {
		return credentials{}, err
	}
	c := credentials{mode: nodev1.Mode_MODE_MAINTENANCE, maintenance: &cert}
	if bundle, err := os.ReadFile(imageCA); err == nil {
		pool, err := chalkd.OSCAPool(string(bundle))
		if err != nil {
			return credentials{}, fmt.Errorf("%s: %w", imageCA, err)
		}
		c.clientCAs = chalkd.StaticCAs(pool)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return credentials{}, err
	}
	return c, nil
}

// maintenanceCertificate returns the self-signed certificate of maintenance mode. A restarted
// chalkd keeps the one it had, so the fingerprint an operator pinned stays valid; runDir is on
// tmpfs, so a reboot makes a new one. A pair that is missing, damaged or expired is replaced.
func maintenanceCertificate(runDir string, now time.Time) (tls.Certificate, error) {
	certPath := filepath.Join(runDir, "maintenance.crt")
	keyPath := filepath.Join(runDir, "maintenance.key")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return tls.Certificate{}, err
	}
	if err := os.Chmod(runDir, 0o700); err != nil {
		return tls.Certificate{}, err
	}
	if cert, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil && cert.Leaf != nil &&
		now.After(cert.Leaf.NotBefore) && now.Before(cert.Leaf.NotAfter) {
		return cert, nil
	}

	hostname, _ := os.Hostname()
	self, err := pki.SelfSigned(hostname, now)
	if err != nil {
		return tls.Certificate{}, err
	}
	cert, err := tls.X509KeyPair([]byte(self.Certificate), []byte(self.Key))
	if err != nil {
		return tls.Certificate{}, err
	}
	// A crash between the two writes leaves a pair that does not match, which the next start
	// replaces.
	if err := atomicfile.WriteFile(keyPath, []byte(self.Key), 0o600); err != nil {
		return tls.Certificate{}, err
	}
	if err := atomicfile.WriteFile(certPath, []byte(self.Certificate), 0o644); err != nil {
		return tls.Certificate{}, err
	}
	return cert, nil
}

// renewOnApplyConfig reports whether the renewal hook is on, which the chalklab test image
// alone sets; chalkd says so in its log, so a node that runs it by mistake shows it.
func renewOnApplyConfig(getenv func(string) string) bool {
	if getenv("CHALKD_TEST_RENEW_ON_APPLY_CONFIG") != "1" {
		return false
	}
	log.Print("test image: renewing the certificates after each ApplyConfig")
	return true
}

// healthTimeout is the time a counted boot of the image has to become healthy, which chalkd's
// unit passes in CHALKD_HEALTH_TIMEOUT in seconds, as the boot's health check waits; zero without
// it.
func healthTimeout(getenv func(string) string) (time.Duration, error) {
	v := getenv("CHALKD_HEALTH_TIMEOUT")
	if v == "" {
		return 0, nil
	}
	seconds, err := strconv.Atoi(v)
	if err != nil || seconds < 0 {
		return 0, fmt.Errorf("CHALKD_HEALTH_TIMEOUT takes a number of seconds, not %q", v)
	}
	return time.Duration(seconds) * time.Second, nil
}

func (d daemon) serve() error {
	paths := chalkd.DefaultPaths()
	creds, err := loadCredentials(paths.StateDir, "/etc/chalkos/os-ca.crt", paths.RunDir, time.Now())
	if err != nil {
		return err
	}
	fingerprint, err := creds.fingerprint()
	if err != nil {
		return err
	}
	inPlace := install.ForNode(paths.StateDir, paths.RunDir)
	srv := &chalkd.Server{
		Mode:        creds.mode,
		Installer:   os.Getenv("CHALKD_INSTALLER") == "1",
		AnyClient:   creds.clientCAs == nil,
		ClientCAs:   creds.clientCAs,
		Fingerprint: fingerprint,
		Certificate: creds.node,
		Paths:       paths,
		Run:         tool.ExecRunner{},
		Host:        storage.DefaultHost(),
		Loader:      nodeconfig.Default(),
		InPlace:     inPlace.InPlace,
		RemoveState: inPlace.RemoveState,
		FromParts:   install.ForInstaller(paths.RunDir).FromParts,
		Journal:     chalkd.Journal,
	}
	// systemctl starts a verb of systemd that ends the boot, once a response has been sent.
	systemctl := func(verb string) func() error {
		return func() error {
			_, err := tool.Run(context.Background(), srv.Run, "systemctl", verb)
			return err
		}
	}
	srv.RebootNode = systemctl("reboot")
	srv.PowerOffNode = systemctl("poweroff")

	// The running image's contract does not change while it runs.
	if srv.Loader.Contract, err = contract.Load(contract.DefaultDir, contract.RenderRoot(srv.Loader.Render.Root)); err != nil {
		return err
	}
	// The image's hooks and descriptor, which its build checked: files that do not parse are a
	// defect of chalkd or of the image, and chalkd does not start with them. Maintenance mode runs
	// no hooks.
	var bundle *orchestration.Bundle
	if creds.mode == nodev1.Mode_MODE_NORMAL {
		if bundle, err = loadBundle(contract.DefaultDir); err != nil {
			return err
		}
		srv.HookTable = hookTable(bundle)
	}
	srv.RenewOnApplyConfig = renewOnApplyConfig(os.Getenv)
	// The image's chalkos.console options: serve the console on its socket, and let it act.
	serveConsole := os.Getenv("CHALKD_CONSOLE") == "1"
	srv.ConsoleActions = os.Getenv("CHALKD_CONSOLE_ACTIONS") == "1"
	if srv.Plugins, err = d.registry(srv); err != nil {
		return err
	}

	switch {
	case creds.mode == nodev1.Mode_MODE_NORMAL:
		log.Printf("normal mode; certificate fingerprint %s", srv.Fingerprint)
	case srv.AnyClient:
		log.Printf("maintenance mode, accepting any client; certificate fingerprint %s", srv.Fingerprint)
	default:
		log.Printf("maintenance mode, accepting clients of the OS CA; certificate fingerprint %s", srv.Fingerprint)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	// The active flavor's loops run until chalkd stops. On every way out, a signal or a server that
	// failed, ctx ends and chalkd waits for them, so the node releases the VIPs first.
	var loops sync.WaitGroup
	defer func() {
		stop()
		loops.Wait()
	}()
	ln, err := net.Listen("tcp", ":50000")
	if err != nil {
		return err
	}
	if creds.mode == nodev1.Mode_MODE_NORMAL {
		// A config's trial is confirmed only on a node the boot's health check would find
		// healthy, ignoring the units it ignores (CHALKD_HEALTH_IGNORE_UNITS, separated by spaces).
		f, _ := flavor.Active[flavor.Health](srv.Plugins)
		h := chalkd.DefaultHealth(f)
		h.IgnoreUnits = strings.Fields(os.Getenv("CHALKD_HEALTH_IGNORE_UNITS"))
		h.RequireUnits = strings.Fields(os.Getenv("CHALKD_HEALTH_REQUIRE_UNITS"))
		// An error setting up the node health hooks leaves chalkd serving; the health checks
		// try again and report it.
		if err := h.UseNodeHooks(srv, bundle, srv.NodeName()); err != nil {
			log.Printf("set up the node health hooks: %v", err)
			h.NodeHooksAtCheck(srv, func() (*orchestration.Bundle, error) { return bundle, nil })
		}
		srv.Healthy, srv.StatusHealthy = h.CheckIgnoring, h.CheckRecent
		// The flavor's services read the node's trust and certificate from /run/chalkos/node; a
		// failure to write them leaves chalkd serving, and the next change writes them again.
		if err := srv.PublishNode(); err != nil {
			log.Printf("publish the node's trust: %v", err)
		}
		if srv.HealthTimeout, err = healthTimeout(os.Getenv); err != nil {
			return err
		}
		if p := srv.Plugins.Active(); p != nil {
			loops.Go(func() {
				if err := p.Start(ctx); err != nil {
					log.Printf("%s: %v", p.Flavor().Name(), err)
				}
			})
		}
		// A node renews its certificate from the node CA it holds, or through the node its image
		// names. An image that does neither leaves the renewal to log once it is due, and Status
		// names chalkctl node renew.
		renews, err := srv.Renews()
		if err != nil {
			return fmt.Errorf("the image's declarations of materials: %w", err)
		}
		var issue func(context.Context, []byte) (string, error)
		if renews {
			issue = srv.IssueOwn
		}
		srv.Renewal = chalkd.NewNodeRenewal(creds.node, issue)
		go srv.Renewal.Run(ctx)
		// A trial recorded before chalkd started reads srv.Renewal and the image's flavor, so it
		// resumes once they run and once chalkd listens, which keeps the node reachable meanwhile.
		// It ends with ctx, and chalkd waits for it as for the loops.
		loops.Go(func() { srv.ResumeTrial(ctx) })
		loops.Go(func() { srv.PruneHookResults(ctx) })
	}
	go announceAddresses(ctx, srv.CurrentFingerprint)
	// The Logs streams end once chalkd stops, as nothing they hold needs to finish.
	srv.Stopping = ctx
	api := apiServer(srv, chalkd.TLSConfig(creds.getCertificate(), creds.clientCAs))
	servers := []*http.Server{api}
	served := make(chan error, 1)
	go func() { served <- api.ServeTLS(ln, "", "") }()
	// The console is a convenience at the machine: chalkd serves the network without it.
	if serveConsole {
		if cln, err := chalkd.ListenConsole(paths.RunDir); err != nil {
			log.Printf("listen for the console: %v", err)
		} else {
			console := httpServer(srv.ConsoleHandler(), nil)
			servers = append(servers, console)
			go func() {
				if err := console.Serve(cln); !errors.Is(err, http.ErrServerClosed) {
					log.Printf("serve the console: %v", err)
				}
			}()
		}
	}
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	stopServing(srv, servers)
	return nil
}

// drainTimeout bounds how long chalkd waits, once it is to stop, for the calls and changes of the
// node that run. It stays below chalkd.service's TimeoutStopSec of 90 seconds, after which systemd
// kills chalkd.
const drainTimeout = 60 * time.Second

// stopServing lets the calls of the servers end and then waits for the changes of the node that
// run outside a call, such as the rollback at a trial's deadline, within drainTimeout. A call
// still running then is cut off.
func stopServing(srv *chalkd.Server, servers []*http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for _, hs := range servers {
		wg.Go(func() {
			if err := hs.Shutdown(ctx); err != nil {
				log.Printf("stop: calls still run after %v; cutting them off", drainTimeout)
				hs.Close()
			}
		})
	}
	wg.Wait()
	if err := srv.Drain(ctx); err != nil {
		log.Printf("stop: %v after %v; stopping anyway", err, drainTimeout)
	}
}

// httpServer bounds what a client can hold without sending requests: the time to send headers,
// their size, and idle connections. It sets no read or write timeout, which would cut off
// Install while it streams an image and Logs while it follows the journal.
func httpServer(h http.Handler, cfg *tls.Config) *http.Server {
	return &http.Server{
		Handler:           h,
		TLSConfig:         cfg,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
}

// apiServer serves srv's API on the network, tracking its connections so a trust that refuses a
// peer closes the peer's connections.
func apiServer(srv *chalkd.Server, cfg *tls.Config) *http.Server {
	open := &conns{}
	srv.CloseRefused = open.closeRefused
	hs := httpServer(srv.Handler(), cfg)
	hs.ConnState = open.state
	return hs
}

// announceAddresses prints the node's addresses with the fingerprint whenever either changes, so
// an operator at the console can reach and verify the node. It looks every 5 seconds until ctx
// ends.
func announceAddresses(ctx context.Context, fingerprint func() string) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	var last string
	for {
		if line := "addresses " + addresses() + "; certificate fingerprint " + fingerprint(); line != last {
			last = line
			log.Print(line)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func addresses() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "unknown"
	}
	var ips []string
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			ips = append(ips, n.IP.String())
		}
	}
	slices.Sort(ips)
	if len(ips) == 0 {
		return "none yet"
	}
	return strings.Join(ips, " ")
}

// loadBundle reads the image's hook table and orchestration descriptor in dir; nil for an image
// with neither.
func loadBundle(dir string) (*orchestration.Bundle, error) {
	var files [2][]byte
	for i, name := range []string{orchestration.File, hook.TableFile} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		files[i] = data
	}
	b, err := orchestration.Load(files[0], files[1])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	return b, nil
}

// hookTable is the hook table of the image's bundle b; nil without one.
func hookTable(b *orchestration.Bundle) *hook.Table {
	if b == nil {
		return nil
	}
	return b.Hooks
}

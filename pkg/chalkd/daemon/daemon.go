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

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/chalkd"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/units"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/containerinit"
	"github.com/chalkos-dev/chalkos/pkg/contract"
	imageflavor "github.com/chalkos-dev/chalkos/pkg/flavor"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/install"
	"github.com/chalkos-dev/chalkos/pkg/installstate"
	"github.com/chalkos-dev/chalkos/pkg/nodeconfig"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/platform"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/tool"
)

// Main runs chalkd and exits with its status.
func Main() {
	log.SetFlags(0)
	log.SetPrefix("chalkd: ")
	os.Exit(chalkd.Execute(daemon{}.newCommand()))
}

// daemon is chalkd.
type daemon struct{}

// imageFlavor is the flavor the image's flavor file names, imageflavor.None for an image of the
// base alone.
func imageFlavor() (string, error) {
	return imageflavor.Read(imageflavor.File)
}

// newCommand is chalkd's command tree: its own commands alone.
func (d daemon) newCommand() *cobra.Command {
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
		orchestrationCommand(),
		bootstrapCACommand(),
		containerInitCommand(),
	}
	return chalkd.NewCommand(append(cmds, units.Commands(tool.ExecRunner{})...)...)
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
	var err error
	if node.Flavor, err = imageFlavor(); err != nil {
		return err
	}
	h := chalkd.DefaultHealth()
	h.IgnoreUnits, h.RequireUnits = a.ignore, a.require
	// The flavor's node health hooks run as transient units, as chalkd runs them for a caller.
	// They are set up in the checks, so an error doing so is waited out and then recorded as the
	// boot's failure.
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
	// bootstrapCAs are the image's bootstrap CAs, whose clients alone maintenance mode accepts;
	// empty accepts any client.
	bootstrapCAs []*x509.Certificate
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
// clients of the cluster CA on STATE; otherwise chalkd serves a new self-signed certificate and
// requires clients of the bootstrap CAs the image carries at bootstrapCA, if it carries any. A
// node chalkd cannot tell is installed or not fails closed rather than falling back to
// maintenance mode.
func loadCredentials(stateDir, bootstrapCA, runDir string, now time.Time) (credentials, error) {
	installed, err := installstate.Installed(stateDir)
	if err != nil {
		return credentials{}, fmt.Errorf("tell whether the node is installed: %w", err)
	}
	if installed {
		dir := filepath.Join(stateDir, installstate.Dir)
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
	if bundle, err := os.ReadFile(bootstrapCA); err == nil {
		if c.bootstrapCAs, err = readBootstrapCAs(bootstrapCA, bundle); err != nil {
			return credentials{}, err
		}
		pool := x509.NewCertPool()
		for _, ca := range c.bootstrapCAs {
			pool.AddCert(ca)
		}
		c.clientCAs = chalkd.StaticCAs(pool)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return credentials{}, err
	}
	return c, nil
}

// readBootstrapCAs decodes the Bootstrap CAs of the file at path, which holds bundle: CA
// certificates alone, as both chalkd and the image's build read them.
func readBootstrapCAs(path string, bundle []byte) ([]*x509.Certificate, error) {
	cas, err := pki.ParseCABundle(string(bundle))
	if err != nil {
		return nil, fmt.Errorf("the Bootstrap CA %s: %w", path, err)
	}
	return cas, nil
}

// containerInitCommand is chalkd container-init, the entry point of an image of the container
// platform.
func containerInitCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "container-init",
		Short: "Set up a container of the container platform and run systemd in it, as its PID 1",
		Args:  cli.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return containerinit.Run() },
	}
}

// bootstrapCACommand is chalkd bootstrap-ca check FILE, which an image's build runs on the file
// bootstrapCA names, so a file chalkd would refuse at every boot fails the build instead.
func bootstrapCACommand() *cobra.Command {
	group := cli.Group(&cobra.Command{Use: "bootstrap-ca", Short: "Check the Bootstrap CA an image carries"})
	group.AddCommand(&cobra.Command{
		Use:   "check FILE",
		Short: "Check that a file holds CA certificates alone, as chalkd reads the image's Bootstrap CA",
		Args:  cli.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			bundle, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			if _, err := readBootstrapCAs(args[0], bundle); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), err)
				return cli.Status(1)
			}
			return nil
		},
	})
	return group
}

// modeLine is the line chalkd logs at start: its mode, whom maintenance mode accepts, and the
// fingerprint of its certificate, which chalklab reads from the console.
func modeLine(c credentials, fingerprint string) string {
	if c.mode == nodev1.Mode_MODE_NORMAL {
		return "normal mode; certificate fingerprint " + fingerprint
	}
	if len(c.bootstrapCAs) == 0 {
		return "maintenance mode, accepting any client; certificate fingerprint " + fingerprint
	}
	names := make([]string, len(c.bootstrapCAs))
	for i, ca := range c.bootstrapCAs {
		names[i] = fmt.Sprintf("%s (%s)", ca.Subject.CommonName, pki.Fingerprint(ca.Raw)[:8])
	}
	what := "the Bootstrap CA"
	if len(names) > 1 {
		what = "the Bootstrap CAs"
	}
	return fmt.Sprintf("maintenance mode, accepting installers of %s %s; certificate fingerprint %s", what, strings.Join(names, ", "), fingerprint)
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
	creds, err := loadCredentials(paths.StateDir, "/etc/chalkos/bootstrap-ca.pem", paths.RunDir, time.Now())
	if err != nil {
		return err
	}
	fingerprint, err := creds.fingerprint()
	if err != nil {
		return err
	}
	inPlace := install.ForNode(paths.StateDir, paths.RunDir)
	srv := &chalkd.Server{
		Mode:         creds.mode,
		Installer:    os.Getenv("CHALKD_INSTALLER") == "1",
		Container:    platform.Container(),
		AnyClient:    creds.clientCAs == nil,
		ClientCAs:    creds.clientCAs,
		BootstrapCAs: creds.bootstrapCAs,
		Fingerprint:  fingerprint,
		Certificate:  creds.node,
		Paths:        paths,
		Run:          tool.ExecRunner{},
		Host:         storage.DefaultHost(),
		Loader:       nodeconfig.Default(),
		InPlace:      inPlace.InPlace,
		RemoveState:  inPlace.RemoveState,
		FromParts:    install.ForInstaller(paths.RunDir).FromParts,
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
	if srv.Flavor, err = imageFlavor(); err != nil {
		return err
	}

	log.Print(modeLine(creds, srv.Fingerprint))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	// The trial's resumption and the pruning of hook results run until chalkd stops. On every way
	// out, a signal or a server that failed, ctx ends and chalkd waits for them.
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
		h := chalkd.DefaultHealth()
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
		// A node renews its certificate from the node issuer it holds, or through the node its
		// image names. An image that does neither leaves the renewal to log once it is due, and
		// Status names chalkctl node renew.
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
		// It ends with ctx, and chalkd waits for it.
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

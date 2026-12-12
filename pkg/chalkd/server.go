// Package chalkd is the node agent's API server. In maintenance mode, before the node is
// installed, it serves a self-signed certificate and installs the node; in normal mode it serves
// the node certificate, requires client certificates from the cluster CA, and applies identities.
package chalkd

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	"github.com/chalkos-dev/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/api/node/v1/nodev1connect"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/renewal"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/diagnostics"
	"github.com/chalkos-dev/chalkos/pkg/facts"
	"github.com/chalkos-dev/chalkos/pkg/fencefile"
	imageflavor "github.com/chalkos-dev/chalkos/pkg/flavor"
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/pkg/hook/runner"
	"github.com/chalkos-dev/chalkos/pkg/imagecheck"
	"github.com/chalkos-dev/chalkos/pkg/install"
	"github.com/chalkos-dev/chalkos/pkg/modulepolicy"
	"github.com/chalkos-dev/chalkos/pkg/nodeconfig"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/platform"
	"github.com/chalkos-dev/chalkos/pkg/secureboot"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/storage/hostops"
	"github.com/chalkos-dev/chalkos/pkg/storage/node"
	"github.com/chalkos-dev/chalkos/pkg/tool"
	"github.com/chalkos-dev/chalkos/pkg/upgrade"
)

const (
	maintenance = nodev1.Mode_MODE_MAINTENANCE
	normal      = nodev1.Mode_MODE_NORMAL
)

const (
	// maxMessageBytes limits each request message, as received and after decompression. The
	// largest is an install message: a header carries the identity or config, certificates,
	// repart definitions and, from the installer, the target image's schemas, under 1 MiB
	// together; an image chunk from chalkctl is 1 MiB.
	maxMessageBytes = 4 << 20
	// maxLogStreams limits concurrent Logs calls of the network's clients, each of which holds a
	// journalctl process until the client goes away; logLimits has the others.
	maxLogStreams = 8
	// maxDiagnosticRuns limits concurrent RunDiagnostic calls of the network's clients, each of
	// which holds a transient unit until its command ends; diagnosticLimits has the others.
	maxDiagnosticRuns = 4
)

// Paths are the files chalkd reads and writes; tests take those PathsUnder a temporary directory.
type Paths struct {
	// StateDir is where STATE is mounted.
	StateDir string
	// BootDisk and BootPartitions are udev's links to the boot disk and its partitions.
	BootDisk       string
	BootPartitions string
	OSRelease      string
	EFIVars        string
	// TPM lists the node's TPMs, and EventLog is the event log of the firmware's measurements into
	// the TPM.
	TPM           string
	EventLog      string
	StorageStatus string
	MountInfo     string
	// SecurityFS is where securityfs is mounted, and ModulePolicy the initrd's record of the
	// module policy's load.
	SecurityFS   string
	ModulePolicy string
	// ESP is where the ESP is mounted, Cmdline the kernel's command line, and BootID the ID the
	// kernel gives the boot.
	ESP     string
	Cmdline string
	BootID  string
	// FailedBoot, on VAR, keeps what chalkd and the health check logged during the last boot that
	// was not found healthy.
	FailedBoot string
	// RunDir is chalkd's directory on /run, where it mounts what it checks and installs.
	RunDir string
	// EffectsBaseline, in RunDir, is what the effects of a delivery that failed part way
	// compare with until a delivery is applied whole: the config, the facts and the outputs as they
	// were before the first delivery that failed.
	EffectsBaseline string
}

// DefaultPaths are the paths on a node, or in a container of the container platform.
func DefaultPaths() Paths {
	if platform.Container() {
		return containerPathsUnder("/")
	}
	return PathsUnder("/")
}

// PathsUnder are the paths of a node whose file system is below root. BootDisk and BootPartitions
// name devices, which storage.Host resolves below its own roots, so they are a node's under any
// root.
func PathsUnder(root string) Paths {
	at := func(path string) string { return filepath.Join(root, path) }
	runDir := at("/run/chalkd")
	return Paths{
		StateDir:        at(storage.StateDir),
		BootDisk:        node.DefaultBootDisk,
		BootPartitions:  node.DefaultBootPartitions,
		OSRelease:       at("/etc/os-release"),
		EFIVars:         at("/sys/firmware/efi/efivars"),
		TPM:             at("/sys/class/tpm"),
		EventLog:        at(secureboot.EventLog),
		StorageStatus:   at("/run/chalkos/storage-status.json"),
		MountInfo:       at("/proc/self/mountinfo"),
		SecurityFS:      at("/sys/kernel/security"),
		ModulePolicy:    at(filepath.Join("/run", modulepolicy.RecordFile)),
		ESP:             at("/efi"),
		Cmdline:         at("/proc/cmdline"),
		BootID:          at("/proc/sys/kernel/random/boot_id"),
		FailedBoot:      at("/var/lib/chalkd/failed-boot"),
		RunDir:          runDir,
		EffectsBaseline: filepath.Join(runDir, "effects-baseline.json"),
	}
}

// Server implements the node API.
type Server struct {
	Mode nodev1.Mode
	// Installer is set on the installer image, which installs nodes onto other disks.
	Installer bool
	// Container is set on the container platform, which runs on its host's kernel and has no disk,
	// firmware or boot loader of its own; chalkd's branches on it do otherwise there.
	Container bool
	// BootstrapCAs are the image's Bootstrap CAs, whose clients alone maintenance mode accepts, as
	// Info reports; empty in normal mode and on an image without one.
	BootstrapCAs []*x509.Certificate
	// AnyClient accepts clients without certificates, as admins. Only maintenance mode on an
	// image without a bootstrap CA does.
	AnyClient bool
	// Fingerprint is the SHA-256 of the certificate chalkd served when it started, in either
	// mode; CurrentFingerprint follows renewals of the node certificate.
	Fingerprint string
	// ClientCAs returns the CAs every call is verified by, as TLSConfig is given: the cluster CAs
	// in normal mode, the image's bootstrap CAs in maintenance mode; nil uses those of Certificate.
	ClientCAs func() *x509.CertPool
	// Certificate is the node certificate chalkd serves in normal mode.
	Certificate *NodeCertificate
	Paths       Paths
	Run         tool.Runner
	Host        storage.Host
	// Loader applies the node's stored config, as chalkos-config.service does at boot.
	Loader nodeconfig.Loader
	// InPlace and FromParts install the node; tests replace them.
	InPlace   func(ctx context.Context, req install.Request, rootHash []byte) error
	FromParts func(context.Context, install.PartsRequest) error
	// RemoveState deletes the STATE a node in maintenance mode booted with from its own disk, so
	// its next boot creates STATE again; tests replace it.
	RemoveState func(ctx context.Context) error
	// WriteEFIVariable writes the attributes and payload of an EFI variable to its file in
	// efivarfs, path; nil writes through efivarfs. Tests replace it.
	WriteEFIVariable func(path string, attrs uint32, payload []byte) error
	// CheckImage runs the checker of an image that does not run; nil runs it in the sandbox of
	// imagecheck. Tests run it in their own process.
	CheckImage imagecheck.Runner
	// Healthy checks the node as the health check of a boot does, the image's flavor included,
	// which ConfirmConfig waits for before it ends a config's trial. ignore names the units the
	// trial leaves out besides those the image ignores. nil finds the node healthy. Tests replace
	// it.
	Healthy func(ctx context.Context, ignore []string) error
	// StatusHealthy is the same check as Status reports it of the boot when asked, which may reuse
	// an answer of the node health hooks a few seconds old. nil finds the node healthy. Tests
	// replace it.
	StatusHealthy func(ctx context.Context) error
	// HealthTimeout is the time a counted boot of the image has to become healthy. Status reports
	// a boot settled once it passed after systemd finished starting the boot.
	HealthTimeout time.Duration
	// Monotonic reads CLOCK_MONOTONIC, which systemd's timestamps of the boot count in; nil reads
	// the kernel's. Tests replace it.
	Monotonic func() (time.Duration, error)
	// Statfs reads the size of the file system mounted at path and the bytes it uses; nil asks
	// the kernel. Tests replace it.
	Statfs func(path string) (size, used uint64, err error)
	// Journal streams the journal of the boot as the request of Logs asks: of one unit or one
	// hook call, from its last lines entries when lines is not zero; nil runs journalctl. Tests
	// replace it.
	Journal func(ctx context.Context, req *nodev1.LogsRequest) (io.ReadCloser, error)
	// RebootNode starts the reboot of the node; it is called once the response has been sent.
	RebootNode func() error
	// PowerOffNode starts the power-off of the node; it is called once the response has been sent.
	PowerOffNode func() error
	// AfterResponse runs f once the response has had time to reach the client, as before a
	// reboot or power-off; nil waits a second. Tests replace it to run f when they choose.
	AfterResponse func(f func())
	// Facts runs the commands of facts; nil runs them with systemd-run. Tests replace it.
	Facts facts.Runner
	// Diagnose runs the diagnostics' commands; nil runs them as transient systemd units. Tests
	// replace it.
	Diagnose diagnostics.Runner
	// HookTable is the image's hook table, /etc/chalkos/hooks.json; nil on an image without
	// hooks, which HookService.Run then refuses every call of.
	HookTable *hook.Table
	// HookRunner runs hook programs; nil runs them as transient systemd units. Tests replace it.
	HookRunner runner.Runner
	// HookJournal emits a hook's log lines; nil sends them to the journal. Tests replace it.
	HookJournal func(fields map[string]string) func(runner.Line)
	// Flavor is the flavor the image carries, as its flavor file names it; imageflavor.None for
	// an image of the base alone.
	Flavor string
	// Renewal renews the node certificate in normal mode, through the image's issuer when it has
	// one; nil in maintenance mode.
	Renewal *renewal.Renewal
	// RenewOnApplyConfig renews the node certificate and the flavor's certificates after each
	// ApplyConfig that delivers config, due or not. Only test images set it, to renew within a
	// test's time.
	RenewOnApplyConfig bool
	// ConsoleActions lets the console reboot and shut down the node, roll back its image and
	// config, clear its fence, and run the diagnostics of operators, as the image's
	// chalkos.console.actions.enable says.
	ConsoleActions bool
	// Stopping ends once chalkd stops, and the Logs streams with it; nil never ends.
	Stopping context.Context
	// CloseRefused closes the open connections whose peer certificate check refuses and names
	// their peers with how many each lost, as "cp2 (2 connections)"; nil closes none. A trust whose
	// lists refuse a peer cuts what the per-request check never sees again: streams already
	// admitted and idle connections.
	CloseRefused func(check func(*x509.Certificate) error) []string

	// clock is the time client certificates are verified at; nil is the system clock.
	clock func() time.Time
	// slots are the image slots upgrades, activations and image rollbacks change; nil is the boot
	// disk's. Tests supply their own.
	slots imageSlots

	// mu serialises calls that change the node.
	mu        sync.Mutex
	installed bool
	// fenceMu serialises the reads and writes of the fence file, and guards fence.
	fenceMu sync.Mutex
	// fence is the fence file's token as the last admission read or stored it, which
	// rpc.FenceStill checks the calls it admitted against; nil without one.
	fence *fencefile.Record
	// activating identifies the live delivery whose durable record Status reads without mu.
	activating liveActivation
	// upgrading is held while an upgrade runs, which changes only the inactive slot and the ESP.
	upgrading sync.Mutex
	// upgradingBy and muBy name the changes that hold s.upgrading and s.mu.
	upgradingBy, muBy changeHolder
	// goingDown is set once a reboot or shutdown that holds s.upgrading and s.mu started, which
	// keeps them until the node went down.
	goingDown atomic.Bool
	// trial rolls the config on trial back at its deadline; s.mu guards it.
	trial trialDeadline
	// logStreams counts the Logs calls running.
	logStreams quota
	// diagnosticRuns counts the RunDiagnostic calls running.
	diagnosticRuns quota
	// hookSchemas are the compiled JSON Schemas of HookTable's hooks, by compiledKey.
	hookSchemas sync.Map
	// hookSteps reserves a write hook's run and step for one call at a time.
	hookSteps stepReservations
	// hookGrants serialises the grants of hook materials, which concurrent calls make.
	hookGrants sync.Mutex
	// hookResultsMu is held for reading while a write hook's result is written, and for writing
	// while pruning removes a run's directory.
	hookResultsMu sync.RWMutex
	// streamIdle bounds how long the client of an install or an upgrade may send nothing; zero is
	// idleStream. Tests shorten it.
	streamIdle time.Duration
}

// Offline is the Server of chalkd's commands that do not serve, such as check, health and the
// flavors' own: their plugins are bound to it, and it runs commands on the node and reads its files
// at paths, but serves nothing.
func Offline(paths Paths) *Server {
	return &Server{Paths: paths, Run: tool.ExecRunner{}}
}

// permissions are the modes, least role, console access and fencing of each procedure of the node
// API. The authorizer refuses a procedure without an entry.
var permissions = map[string]rpc.Permission{
	nodev1connect.NodeServiceInfoProcedure:              {Modes: rpc.AnyMode, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
	nodev1connect.NodeServiceDisksProcedure:             {Modes: rpc.AnyMode, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
	nodev1connect.NodeServiceContractProcedure:          {Modes: rpc.AnyMode, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
	nodev1connect.NodeServiceInstallProcedure:           {Modes: rpc.MaintenanceOnly, Role: pki.RoleAdmin},
	nodev1connect.NodeServiceEnrollSecureBootProcedure:  {Modes: rpc.MaintenanceOnly, Role: pki.RoleAdmin},
	nodev1connect.NodeServiceSecureBootDriversProcedure: {Modes: rpc.MaintenanceOnly, Role: pki.RoleReader},
	nodev1connect.NodeServiceApplyConfigProcedure:       {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true, Unfenced: dryRunRequest},
	nodev1connect.NodeServiceGetConfigProcedure:         {Modes: rpc.NormalOnly, Role: pki.RoleAdmin},
	nodev1connect.NodeServiceResetVolumeProcedure:       {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true},
	nodev1connect.NodeServiceRollbackConfigProcedure:    {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Console: rpc.ConsoleAction, Fenced: true},
	nodev1connect.NodeServiceConfirmConfigProcedure:     {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true},
	nodev1connect.NodeServiceStatusProcedure:            {Modes: rpc.NormalOnly, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
	nodev1connect.NodeServiceLogsProcedure:              {Modes: rpc.AnyMode, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
	nodev1connect.NodeServiceRebootProcedure:            {Modes: rpc.AnyMode, Role: pki.RoleOperator, Console: rpc.ConsoleAction, Fenced: true},
	nodev1connect.NodeServiceShutdownProcedure:          {Modes: rpc.AnyMode, Role: pki.RoleOperator, Console: rpc.ConsoleAction, Fenced: true},
	nodev1connect.NodeServiceDiagnosticsProcedure:       {Modes: rpc.AnyMode, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
	// RunDiagnostic also needs the diagnostic's own role, which it checks itself, as the table
	// cannot see the request.
	nodev1connect.NodeServiceRunDiagnosticProcedure: {Modes: rpc.AnyMode, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
	// Upgrade needs the admin role when its header carries config or a fallback secret, as
	// ApplyConfig does; Upgrade checks that itself, as the table cannot see the header.
	nodev1connect.NodeServiceUpgradeProcedure:         {Modes: rpc.NormalOnly, Role: pki.RoleOperator, Fenced: true},
	nodev1connect.NodeServiceActivateImageProcedure:   {Modes: rpc.NormalOnly, Role: pki.RoleOperator, Fenced: true},
	nodev1connect.NodeServiceDeactivateImageProcedure: {Modes: rpc.NormalOnly, Role: pki.RoleOperator, Fenced: true},
	nodev1connect.NodeServiceRollbackImageProcedure:   {Modes: rpc.NormalOnly, Role: pki.RoleOperator, Console: rpc.ConsoleAction, Fenced: true},
	// Fence raises the node's fence; the authorizer stores the token before the handler runs. The
	// console clears it with Fence, as only the console may.
	nodev1connect.NodeServiceFenceProcedure:       {Modes: rpc.NormalOnly, Role: pki.RoleOperator, Console: rpc.ConsoleAction, Fenced: true},
	nodev1connect.NodeServiceUpdateTrustProcedure: {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true, Console: rpc.ConsoleDenied},
	// IssueNodeCertificate changes nothing on the issuer, so it takes no fence.
	nodev1connect.NodeServiceIssueNodeCertificateProcedure: {Modes: rpc.NormalOnly, Role: pki.RoleNode, Console: rpc.ConsoleDenied},
}

// dryRunRequest reports whether req is an ApplyConfig dry run, which changes nothing.
func dryRunRequest(req any) bool {
	r, ok := req.(*nodev1.ApplyConfigRequest)
	return ok && r.DryRun
}

// Permissions are the permissions of the node API's procedures, for the tests of its clients.
func Permissions() map[string]rpc.Permission { return maps.Clone(permissions) }

// gate is where a procedure may be called: its permission and its flavor, imageflavor.None for the
// node API.
type gate struct {
	rpc.Permission
	flavor string
	// authorize, for a procedure with Permission.Unfenced, refuses a request its caller may not
	// make before the authorizer admits the request's token, so the caller cannot raise the fence.
	authorize func(ctx context.Context, req any) error
	// nodePeers admits a node peer too, whatever Permission.Role: the handler checks what it
	// may call, as HookService.Run admits it to hooks of the node role alone.
	nodePeers bool
}

// gates are the permissions of the node API and of every plugin's API. The authorizer
// refuses a procedure of a flavor the image lacks as unimplemented, so the handlers of a flavor's
// procedures run only on images with it.
func (s *Server) gates() map[string]gate {
	g := map[string]gate{}
	for procedure, p := range permissions {
		g[procedure] = gate{Permission: p, flavor: imageflavor.None}
	}
	g[hookv1connect.HookServiceRunProcedure] = gate{rpc.Permission{
		Modes: rpc.NormalOnly, Role: pki.RoleReader, Console: rpc.ConsoleAllowed,
		// A write hook is admitted by its fence once the request names it, and once its caller
		// has the hook's role; a read hook unfenced. Run checks each hook's own role again.
		Fenced: true, Unfenced: s.readHook,
	}, imageflavor.None, s.hookFenceRole, true}
	return g
}

type roleKey struct{}

// consoleKey marks a call on the console's socket, which has no role: each procedure's
// Permission.Console decides it instead.
type consoleKey struct{}

// onConsole reports whether the call came through the console's socket.
func onConsole(ctx context.Context) bool {
	console, _ := ctx.Value(consoleKey{}).(bool)
	return console
}

// unverifiedKey holds why a client certificate no longer verifies.
type unverifiedKey struct{}

// refusedPeerKey holds why a verified peer is refused: a node of another cluster, or one the
// node's lists refuse.
type refusedPeerKey struct{}

// Handler serves the node API and every plugin's API. Roles come from the client certificate's
// chains, verified for every request against the cluster CAs the node trusts then: see
// pki.ClientRole. The chains TLS verified when the connection was made would keep a client of a
// root the node stopped trusting, or one whose certificate expired, authorised for as long as it
// keeps the connection open.
func (s *Server) Handler() http.Handler {
	mux := s.mux()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var role pki.Role
		ctx := r.Context()
		switch {
		case r.TLS != nil && len(r.TLS.PeerCertificates) > 0:
			chains, err := s.verifyClient(r.TLS.PeerCertificates)
			if err != nil {
				// The certificate will not verify again on this connection; the client is to
				// make a new one, whose handshake the current cluster CAs decide.
				w.Header().Set("Connection", "close")
				ctx = context.WithValue(ctx, unverifiedKey{}, err)
				break
			}
			role, _ = pki.ClientRole(chains)
			if err := s.checkPeer(role, chains[0]); err != nil {
				issuer := ""
				if len(chains[0]) > 1 {
					issuer = chains[0][1].Subject.CommonName
				}
				log.Printf("rejected peer %s (issuer %s): %v", chains[0][0].Subject.CommonName, issuer, err)
				w.Header().Set("Connection", "close")
				ctx = context.WithValue(ctx, refusedPeerKey{}, err)
				role = ""
				break
			}
			ctx = rpc.WithPeer(ctx, chains[0][0])
		case s.AnyClient:
			role = pki.RoleAdmin
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(ctx, roleKey{}, role)))
	})
}

// checkPeer refuses a verified client the node's trust refuses besides: a node peer whose
// certificate is not from a node issuer of the node's cluster, and any peer the revocation list or
// the retired names refuse. A server without a node certificate, in maintenance mode, checks
// neither.
func (s *Server) checkPeer(role pki.Role, chain []*x509.Certificate) error {
	if s.Certificate == nil {
		return nil
	}
	if role == pki.RoleNode {
		if err := s.Certificate.CheckNodePeer(chain); err != nil {
			return err
		}
	}
	return s.Certificate.CheckRevoked(chain[0])
}

// ConsoleHandler serves the node API and every plugin's API to the console, on chalkd's
// local socket: its calls have no role, and each procedure's Permission.Console grants or refuses
// them.
func (s *Server) ConsoleHandler() http.Handler {
	mux := s.mux()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), consoleKey{}, true)))
	})
}

// responseKey holds the http.ResponseController of a call, through which a handler bounds its
// reads.
type responseKey struct{}

// mux serves the node API and every plugin's API behind the authorizer.
func (s *Server) mux() http.Handler {
	server := connect.NewServer(authorizer{s: s, gates: s.gates()}.intercept, errorCodes)
	nodev1connect.RegisterNodeServiceHandler(server, s)
	hookv1connect.RegisterHookServiceHandler(server, hookService{s})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server,
		connecthttp.WithReadMaxBytes(maxMessageBytes),
		// chalkd's clients compress no request; refusing compression keeps the cost of
		// decompressing one up to the limit off chalkd.
		connecthttp.WithCompressors(),
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), responseKey{}, http.NewResponseController(w))))
	})
}

// verifyClient verifies a client's certificate with pki.VerifyClient against the cluster CAs the
// node trusts now.
func (s *Server) verifyClient(presented []*x509.Certificate) ([][]*x509.Certificate, error) {
	var roots *x509.CertPool
	switch {
	case s.ClientCAs != nil:
		roots = s.ClientCAs()
	case s.Certificate != nil:
		roots = s.Certificate.ClientCAs()
	}
	if roots == nil {
		return nil, errors.New("the node trusts no cluster CA")
	}
	now := time.Now()
	if s.clock != nil {
		now = s.clock()
	}
	return pki.VerifyClient(presented, roots, now)
}

// authorizer refuses calls of a flavor the image lacks, of a client whose certificate does not
// verify or whose node is refused, of what the node's platform cannot do (refuseOnContainer), in
// the wrong mode, with too little a role or, on the console's socket, what the console may not
// call, in that order, and admits a fenced call by its token.
type authorizer struct {
	s     *Server
	gates map[string]gate
}

func (a authorizer) check(ctx context.Context, procedure string) error {
	r, ok := a.gates[procedure]
	if !ok {
		return connect.Errorf(connect.CodeUnimplemented, "%s is not served", procedure)
	}
	if err, ok := ctx.Value(unverifiedKey{}).(error); ok {
		return connect.Errorf(connect.CodeUnauthenticated, "the client certificate does not verify against the cluster CAs the node trusts: %v", err).WithCause(err)
	}
	if err, ok := ctx.Value(refusedPeerKey{}).(error); ok {
		return connect.Errorf(connect.CodeUnauthenticated, "%v", err).WithCause(err)
	}
	// A container refuses what it cannot do in any mode and to any role, so the procedures of
	// maintenance mode too say why.
	if err := a.s.refuseOnContainer(procedure); err != nil {
		return domainCodes.Error(err)
	}
	if !slices.Contains(r.Modes, a.s.Mode) {
		if a.s.Mode == maintenance {
			return connect.NewError(connect.CodeFailedPrecondition, "the node is in maintenance mode; install it first")
		}
		return connect.NewError(connect.CodeFailedPrecondition, "the node is installed")
	}
	if onConsole(ctx) {
		return a.checkConsole(procedure, r.Console)
	}
	role, _ := ctx.Value(roleKey{}).(pki.Role)
	if !role.Allows(r.Role) && (!r.nodePeers || role != pki.RoleNode) {
		return connect.Errorf(connect.CodePermissionDenied, "%s needs the %s role", procedure, r.Role)
	}
	return nil
}

// checkConsole refuses the console a procedure its permission does not grant it, and its actions
// while the image turns them off.
func (a authorizer) checkConsole(procedure string, c rpc.Console) error {
	switch {
	case c == rpc.ConsoleAllowed, c == rpc.ConsoleAction && a.s.ConsoleActions:
		return nil
	case c == rpc.ConsoleAction:
		return connect.NewError(connect.CodePermissionDenied, "the image turns the console's actions off")
	}
	return connect.Errorf(connect.CodePermissionDenied, "the console may not call %s", procedure)
}

// intercept checks a call before it reads the request: its gate, which refuses what a container
// cannot do before the mode and role checks, then, for a procedure that changes the node, its
// fence.
func (a authorizer) intercept(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		if err := a.check(ctx, spec.Procedure); err != nil {
			return err
		}
		// Maintenance mode keeps no fence, as it has no STATE to keep it on, and the console's
		// calls are break-glass, so neither is fenced.
		g := a.gates[spec.Procedure]
		if !g.Fenced || a.s.Mode != normal || onConsole(ctx) {
			return next(ctx, spec, stream)
		}
		if g.Unfenced != nil {
			// Admitted once the request is read, which says whether it changes anything.
			r := &admitOnReceive{ServerStream: stream, a: a, ctx: ctx, unfenced: g.Unfenced, authorize: g.authorize}
			return next(rpc.WithFenceCheck(ctx, r.still), spec, r)
		}
		still, err := a.fence(ctx)
		if err != nil {
			return domainCodes.Error(err)
		}
		return next(rpc.WithFenceCheck(ctx, still), spec, stream)
	}
}

// fence admits a call of a fenced procedure by its token, and returns the check rpc.FenceStill
// makes of it.
func (a authorizer) fence(ctx context.Context) (still func() error, err error) {
	admitted, err := a.s.admitFence(callFence(ctx))
	if err != nil {
		return nil, err
	}
	return func() error { return a.s.fenceStill(admitted) }, nil
}

// admitOnReceive admits a call of a procedure with Permission.Unfenced by its token once the
// call's first request is read: one that changes nothing passes unfenced.
type admitOnReceive struct {
	connect.ServerStream
	a        authorizer
	ctx      context.Context
	unfenced func(req any) bool
	// authorize, when set, refuses a request before its token is admitted.
	authorize func(ctx context.Context, req any) error
	received  bool
	// check is the fence check of the admitted call; nil for one that passed unfenced.
	check func() error
}

func (r *admitOnReceive) Receive(msg any) error {
	if err := r.ServerStream.Receive(msg); err != nil || r.received {
		return err
	}
	r.received = true
	if r.unfenced(msg) {
		return nil
	}
	if r.authorize != nil {
		if err := r.authorize(r.ctx, msg); err != nil {
			return domainCodes.Error(err)
		}
	}
	check, err := r.a.fence(r.ctx)
	if err != nil {
		return domainCodes.Error(err)
	}
	r.check = check
	return nil
}

// still is rpc.FenceStill of the call: its check once it was admitted by its token.
func (r *admitOnReceive) still() error {
	if r.check == nil {
		return nil
	}
	return r.check()
}

// domainCodes are the codes of the domain errors chalkd's handlers return without one of their own:
// the refusals of an image or of its activation fail the precondition, those of config by an
// image's check as refusalCode says, and cluster CAs the node refuses to trust are the client's to
// fix.
var domainCodes = rpc.Codes{
	rpc.CodeFor[*upgrade.RefusalError](connect.CodeFailedPrecondition),
	rpc.CodeFor[*upgrade.CheckError](connect.CodeFailedPrecondition),
	rpc.CodeFor[*upgrade.StagedRetiredError](connect.CodeFailedPrecondition),
	rpc.CodeFor[refusedTrust](connect.CodeInvalidArgument),
	refusalCode,
}

// errorCodes turns the error of a handler, chalkd's or a plugin's, into the *connect.Error it
// answers with: its whole text, with the code it carries or the code of a domain error it wraps,
// or else CodeInternal. Handlers decide a code with rpc.Errorf and wrap everything else with
// fmt.Errorf, which keeps the error chain.
func errorCodes(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		if err := next(ctx, spec, stream); err != nil {
			return domainCodes.Error(err)
		}
		return nil
	}
}

// TLSConfig serves the certificate getCertificate returns for each connection and, with
// clientCAs, requires client certificates that verify against the pool it returns for each
// connection, so the cluster CAs a node trusts change without a restart.
func TLSConfig(getCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error), clientCAs func() *x509.CertPool) *tls.Config {
	cfg := &tls.Config{GetCertificate: getCertificate, MinVersion: tls.VersionTLS13}
	if clientCAs != nil {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
			c := cfg.Clone()
			c.GetConfigForClient = nil
			c.ClientCAs = clientCAs()
			return c, nil
		}
	}
	return cfg
}

// StaticCAs verifies clients by one pool, as chalkd does in maintenance mode.
func StaticCAs(pool *x509.CertPool) func() *x509.CertPool {
	if pool == nil {
		return nil
	}
	return func() *x509.CertPool { return pool }
}

// hostOps mounts and opens volumes on the booted system with s.Run, against chalkd's mount table
// and the host's /dev.
func (s *Server) hostOps() hostops.Tools {
	return hostops.Tools{Run: s.Run, MountInfo: s.Paths.MountInfo, DevRoot: s.Host.DevRoot}
}

// storage is the node's storage setup, as the booted system sees it.
func (s *Server) storage() *node.Storage {
	return &node.Storage{
		Run:            s.Run,
		Host:           s.Host,
		Ops:            s.hostOps(),
		StateDir:       s.Paths.StateDir,
		BootDisk:       s.Paths.BootDisk,
		BootPartitions: s.Paths.BootPartitions,
		StatusFile:     s.Paths.StorageStatus,
	}
}

// recorded reads the storage section and pins STATE holds.
func (s *Server) recorded() (storage.Section, storage.Pins, error) {
	st := s.storage()
	section, err := storage.ReadSection(st.SectionFile())
	if err != nil {
		return storage.Section{}, storage.Pins{}, fmt.Errorf("read the recorded storage section: %w", err)
	}
	pins, err := storage.ReadPins(st.PinsFile())
	if err != nil {
		return storage.Section{}, storage.Pins{}, err
	}
	return section, pins, nil
}

func (s *Server) Reboot(ctx context.Context, req *nodev1.RebootRequest) (*nodev1.RebootResponse, error) {
	if err := s.afterChanges(ctx, req.Force, "reboot", s.RebootNode); err != nil {
		return nil, err
	}
	return &nodev1.RebootResponse{}, nil
}

func (s *Server) Shutdown(ctx context.Context, req *nodev1.ShutdownRequest) (*nodev1.ShutdownResponse, error) {
	if err := s.afterChanges(ctx, req.Force, "shut down", s.PowerOffNode); err != nil {
		return nil, err
	}
	return &nodev1.ShutdownResponse{}, nil
}

// rebootSoon reboots once the response has had time to reach the client.
func (s *Server) rebootSoon() { s.afterResponse(func() { goDown("reboot", s.RebootNode) }) }

// afterResponse calls f once the response has had time to reach the client.
func (s *Server) afterResponse(f func()) {
	if s.AfterResponse != nil {
		s.AfterResponse(f)
		return
	}
	time.AfterFunc(time.Second, f)
}

// name is the node's name: the subject of its node certificate, which chalkctl issues for the
// node's name. chalkd keeps the name nowhere else.
//   - In normal mode chalkd always serves its node certificate; a node without one, or with one
//     that names no node, is broken, and no name stands in for it.
//   - An install takes the name from the certificate in its header instead.
func (s *Server) name() (string, error) {
	if s.Certificate == nil {
		return "", errors.New("the node serves no node certificate, which names the node")
	}
	if leaf := s.Certificate.Current().Leaf; leaf != nil && leaf.Subject.CommonName != "" {
		return leaf.Subject.CommonName, nil
	}
	return "", errors.New("the node's node certificate names no node")
}

// nodeName is the node's name for the commands its messages advise, as name has it. A node
// without one says <node>, which chalkctl replaces with the name it was called with.
func (s *Server) nodeName() string {
	if name, err := s.name(); err == nil {
		return name
	}
	return "<node>"
}

func (s *Server) NodeName() string { return s.nodeName() }

func (s *Server) NodeCertificate() *NodeCertificate {
	if s.Certificate == nil {
		return nil
	}
	return s.Certificate
}

func (s *Server) Changes() sync.Locker { return &s.mu }

func (s *Server) Runner() tool.Runner { return s.Run }

func (s *Server) Slot() (string, error) { return s.Loader.Slot() }

// flavorName is the image's flavor, imageflavor.None without one.
func (s *Server) flavorName() string {
	if s.Flavor == "" {
		return imageflavor.None
	}
	return s.Flavor
}

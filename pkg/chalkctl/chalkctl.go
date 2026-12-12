// Package chalkctl is the chalkctl command, which installs and operates chalkos clusters.
// New returns its command tree with the flavors a program passes, which programs can run or add
// to their own.
package chalkctl

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"filippo.io/age"
	"github.com/spf13/cobra"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/fleet/kube"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/statusview"
	"github.com/chalkos-dev/chalkos/pkg/version"
)

// app is chalkctl's environment, which every command shares. Its streams are those of the
// command that runs, so tests and programs embedding chalkctl capture them.
type app struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	// home is the user's home directory, where age and SSH keys are looked up.
	home string
	// configDir is the directory of the config file of contexts, $XDG_CONFIG_HOME/chalkos; empty
	// reads no contexts.
	configDir string
	// clientContext is the context whose client file the command that runs authenticates with,
	// which the messages on that file name; empty for one --client names.
	clientContext string
	// clientContextSecrets is the secrets file of that context, which a command that authenticates
	// with its client reads only for the materials check of an upgrade; empty for none.
	clientContextSecrets string
	// readSecret asks for a secret on the terminal without echoing it.
	readSecret func(ctx context.Context, prompt string) ([]byte, error)
	// pollInterval is the time between two looks at a node waited for; zero is three seconds.
	// Tests set it.
	pollInterval time.Duration
	// unhealthyGrace is how long a node's boot may be found unhealthy after it settled before a
	// reboot's wait for it stops; zero is a minute. Tests set it.
	unhealthyGrace time.Duration
	// ask asks for a line on the terminal, which confirm reads; nil asks on standard input when it
	// is a terminal. Tests set it.
	ask func(ctx context.Context, prompt string) (string, error)
	// yes is the --yes of the command that runs, which goes ahead without confirm asking.
	yes bool
	// release is chalkctl's release, which nodes are compared with; empty is version.Version. Tests
	// set it.
	release string
	// releases warns of the nodes of another release the command that runs meets.
	releases *releaseCheck
	// warnedFiles are the files of private keys the command that runs warned of.
	warnedFiles *warnedOnce
	// flavors are the flavors chalkctl knows, in the order given, and sdk their SDK flavors;
	// setFlavors sets both.
	flavors []flavor.Plugin
	sdk     sdkflavor.Set
	// executor names chalkctl's runs on the nodes, as "chalkctl/alice@x1#3f9a"; stateHome is
	// $XDG_STATE_HOME, empty for ~/.local/state. New sets both.
	executor, stateHome string
	// cacheHome is $XDG_CACHE_HOME, else ~/.cache, which the descriptors chalkctl reads are kept
	// under; empty keeps none. New sets it.
	cacheHome string
	// args are the command line New was given, which names the flavor commands chalkctl adds:
	// those of the fleet's images, or of the node --address names, fromNode.
	args     []string
	fromNode *flavorCommands
	// sources are the secret sources a flavor command read from a node runs again with, as
	// standard input is read once; nil for a command's own.
	sources *secretSources
	// documents are the cluster files the command that runs read, by their absolute path, so a
	// command parses them once; nil reads them at each call.
	documents map[string]*fleet.Documents
	// identityParses are the age identities the command that runs parsed, by the files named, so
	// it parses them, and asks for a passphrase, once; nil parses them at each call.
	identityParses *identityCache
	// declaredWarned are the warnings of the declared-materials preflight the command that runs
	// gave, so each is given once.
	declaredWarned *warnedOnce
	// kube makes the client of a location's Kubernetes cluster; nil reads the kubeconfig. Tests
	// set it.
	kube func(kube.Location) (ctrlclient.Client, error)
	// registry is who the command that runs reads images in registries as, which fleet calls at
	// the first read; nil reads with the default keychain alone.
	registry func() (ociimage.Reader, error)
}

// Options are what New builds chalkctl from.
type Options struct {
	// Flavors are the flavors chalkctl knows, those a flavor's program passes; cmd/chalkctl
	// passes none.
	Flavors []flavor.Plugin
	// Args is the command line the command tree will run, without the program's name, from
	// which chalkctl adds the commands of the flavors of the cluster files' images; nil adds
	// none, as for generated reference pages.
	Args []string
}

// New returns chalkctl's root command with the flavors of opts, age and SSH keys from the user's
// home directory, and secrets asked for on the terminal. It panics when two flavors share a name,
// an error of the program that builds it.
func New(opts Options) *cobra.Command {
	home, _ := os.UserHomeDir()
	a := &app{home: home, configDir: contexts.Dir(), readSecret: ttySecret}
	a.executor, a.stateHome = executorName(), os.Getenv("XDG_STATE_HOME")
	a.cacheHome, a.args = os.Getenv("XDG_CACHE_HOME"), opts.Args
	if a.cacheHome == "" && home != "" {
		a.cacheHome = filepath.Join(home, ".cache")
	}
	a.setFlavors(opts.Flavors)
	if err := a.sdk.Check(); err != nil {
		panic(err)
	}
	return newCommand(a)
}

// with returns the environment with the streams of cmd.
func (a *app) with(cmd *cobra.Command) *app {
	c := *a
	c.stdin, c.stdout, c.stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	return &c
}

func newCommand(a *app) *cobra.Command {
	root := cli.Root(&cobra.Command{
		Use:     "chalkctl",
		Short:   "Install and operate chalkos clusters",
		Long:    rootLong,
		Example: rootExample,
		// A flag before a subcommand's name is parsed as the flag of the command before it, which
		// has none: a usage error.
		TraverseChildren: true,
		// The context in effect fills the flags a command was not given before it runs.
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error { return a.with(cmd).selectContext(cmd) },
	})
	root.PersistentFlags().String(contextFlag, "", "context to run the command with, of those chalkctl context list shows (default $"+contexts.Env+", else ./chalkos.yaml when it exists and is not the current context's, else the current context)")

	gen := cli.Group(&cobra.Command{Use: "gen", Short: "Generate files of a cluster", Long: genLong, Example: genExample})
	gen.AddCommand(a.genSecretsCommand())
	node := cli.Group(&cobra.Command{Use: "node", Short: "Manage one node: access, image, reboot and diagnostics", Long: nodeLong, Example: nodeExample})
	node.AddCommand(a.nodeRenewCommand(), a.nodeCertificateCommand(), a.nodeDiagCommand(), a.nodeActivateCommand(), a.nodeRebootCommand(), a.nodeStateCommand(), a.nodeHookCommand(),
		a.nodeRemoveCommand(), a.nodeRevokeCommand(), a.nodeUnrevokeCommand(), a.pruneRevocationsCommand())
	config := cli.Group(&cobra.Command{Use: "config", Short: "Deliver a node's config and act on its trial or pending config", Long: configLong, Example: configExample})
	config.AddCommand(a.applyConfigCommand(false), a.confirmConfigCommand(), a.rollbackConfigCommand(), a.discardPendingCommand())
	client := cli.Group(&cobra.Command{Use: "client", Short: "Manage client files", Long: clientLong, Example: clientExample})
	clientNew := a.clientNewCommand()
	client.AddCommand(clientNew)
	storage := cli.Group(&cobra.Command{Use: "storage", Short: "Manage a node's volumes", Long: storageLong, Example: storageExample})
	storage.AddCommand(a.resetVolumeCommand())
	secureboot := cli.Group(&cobra.Command{Use: "secureboot", Short: "Create Secure Boot keys and enrol them in a node's firmware", Long: securebootLong, Example: securebootExample})
	secureboot.AddCommand(a.securebootNewCommand(), a.securebootEnrollCommand())
	root.AddGroup(&cobra.Group{ID: setUpGroup, Title: "Set up:"}, &cobra.Group{ID: operateGroup, Title: "Operate:"})
	inGroup(root, setUpGroup, gen, a.secretsCommand(), a.installCommand(), client, a.contextGroup(), secureboot)
	clusterGroup := cli.Group(&cobra.Command{Use: "cluster", Short: "Move a cluster between chalkctl and the chalkos controller", Long: clusterLong, Example: clusterExample})
	clusterGroup.AddCommand(a.clusterImportCommand(), a.clusterExportCommand())
	run := cli.Group(&cobra.Command{Use: "run <flavor> <operation>", Short: "Run an operation of a flavor of the cluster's images", Long: runLong, Example: runExample, Annotations: map[string]string{groupAnnotation: "true"}})
	inGroup(root, operateGroup,
		a.statusCommand(), a.logsCommand(), a.disksCommand(), a.applyConfigCommand(true), config,
		a.upgradeCommand(), node, storage, a.rotateCommand(), run, a.runsCommand(), clusterGroup, a.validateCommand(), a.recoveryKeyCommand(),
	)
	root.AddCommand(versionCommand())
	groups := map[string]*cobra.Command{"": root, "node": node}
	for _, p := range a.flavors {
		c, ok := p.(flavor.Commands)
		if !ok {
			continue
		}
		for group, cmds := range c.Commands(host{a}) {
			if group == "" {
				// A flavor's commands at the root form a group of their own, titled by the flavor.
				root.AddGroup(&cobra.Group{ID: p.Flavor().Name(), Title: c.Title() + ":"})
				inGroup(root, p.Flavor().Name(), cmds...)
				continue
			}
			groups[group].AddCommand(cmds...)
		}
	}
	declare(root, clientNew)
	a.addFlavorCommands(root, run)
	return root
}

// The groups of the root's commands in its help, besides one per flavor.
const (
	setUpGroup   = "setup"
	operateGroup = "operate"
)

// inGroup adds cmds to parent in the group of the ID.
func inGroup(parent *cobra.Command, id string, cmds ...*cobra.Command) {
	for _, c := range cmds {
		c.GroupID = id
	}
	parent.AddCommand(cmds...)
}

// command makes cmd run run with the environment and streams of the command that runs.
func (a *app) command(cmd *cobra.Command, run func(a *app, ctx context.Context, args []string) error) *cobra.Command {
	cmd.RunE = func(c *cobra.Command, args []string) error {
		commandApp, ctx := a.with(c), c.Context()
		var identities []string
		if c.Flags().Lookup("identity") != nil {
			identities, _ = c.Flags().GetStringArray("identity")
		}
		if c.Flags().Lookup("yes") != nil {
			commandApp.yes, _ = c.Flags().GetBool("yes")
		}
		commandApp.warnedFiles, commandApp.declaredWarned = &warnedOnce{}, &warnedOnce{}
		commandApp.documents = map[string]*fleet.Documents{}
		commandApp.identityParses = &identityCache{parsed: map[string]func() ([]age.Identity, error){}}
		// The reader loads the command's credentials at the first image read, which comes after
		// clusterSecrets chose the secrets file, under the context the command runs with.
		runCtx := ctx
		commandApp.registry = func() (ociimage.Reader, error) { return commandApp.registryReader(runCtx, c) }
		if err := commandApp.chooseCredentials(ctx, c); err != nil {
			return err
		}
		commandApp.releases = &releaseCheck{ours: cmp.Or(a.release, version.Version), stderr: commandApp.stderr}
		sources := a.sources
		if sources == nil {
			sources = &secretSources{ctx: ctx, app: commandApp, identities: identities}
		}
		runCtx = context.WithValue(ctx, secretSourcesKey{}, sources)
		return fencedOut(run(commandApp, runCtx, args))
	}
	return cmd
}

// Execute runs chalkctl's command tree with ctx, prints its error and returns the exit status:
// 2 and the command's usage after a usage error, 130 as after SIGINT when ctx ended, 75 when
// another run took over the cluster, 1 after another error.
func Execute(ctx context.Context, root *cobra.Command) int {
	for _, w := range warnings(root) {
		fmt.Fprintln(root.ErrOrStderr(), w)
	}
	return cli.Execute(ctx, root, cli.Options{Interruptible: true})
}

// poll is the time between two looks at the nodes' status.
func (a *app) poll() time.Duration {
	if a.pollInterval > 0 {
		return a.pollInterval
	}
	return 3 * time.Second
}

// table writes aligned columns, separated by tabs, to standard output once flushed.
func (a *app) table() *tabwriter.Writer {
	return statusview.Table(a.stdout)
}

// versionCommand is chalkctl version, which needs no credentials.
func versionCommand() *cobra.Command {
	cmd := version.Command("chalkctl")
	cmd.Annotations = flavor.Meta{Credentials: flavor.NoCredentials}.Annotations()
	return cmd
}

package chalkctl

import (
	"cmp"
	"context"
	"crypto/x509"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clientfile"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// contextFlag is --context, chalkctl's one global flag, which names the context of a command.
const contextFlag = "context"

// ownContextAnnotation marks the commands that read --context themselves, as the context group's
// do, whose --file, --cluster, --client and --secrets set a context's fields: chalkctl fills no
// flag of theirs from the context in effect.
const ownContextAnnotation = "chalkctl.ownContext"

// newContextAnnotation marks client new, whose --context may name a context to create: a context
// --context names that does not exist yet selects none.
const newContextAnnotation = "chalkctl.newContext"

// selection is the context in effect for a command.
type selection struct {
	cfg *contexts.Config
	// named is the context --context names, which client new writes into.
	named string
	// name is the context in effect, and ctx it; empty and nil for none.
	name string
	ctx  *contexts.Context
	// by says what chose it: --context, $CHALKOSCONTEXT or current.
	by string
	// overridden is the current context that ./chalkos.yaml in the working directory overrides,
	// being other cluster files than the context's.
	overridden string
}

// The values of selection.by.
const (
	byFlag    = "--context"
	byEnv     = "$" + contexts.Env
	byCurrent = "current"
)

// selectionKey keys the selection of the command that runs in its context.
type selectionKey struct{}

// loadContexts reads the config file of contexts. A file that others may write draws a warning, as
// it may point chalkctl at other cluster files; it holds no key, so its mode refuses nothing.
// Before the command's streams are bound, as New adds the flavor commands and as completion runs,
// it warns of nothing: the command warns as it runs.
func (a *app) loadContexts() (*contexts.Config, error) {
	cfg, err := contexts.Load(a.configDir)
	if err != nil {
		return nil, err
	}
	if a.stderr == nil {
		return cfg, nil
	}
	if fi, err := os.Stat(cfg.Path()); err == nil && fi.Mode().Perm()&0o022 != 0 && ownFile(cfg.Path(), fi) && a.warnedFiles.first(cfg.Path()) {
		fmt.Fprintf(a.stderr, "chalkctl: warning: %s names the cluster files chalkctl reads and is writable by others (mode %04o); chmod 600 it\n", cfg.Path(), fi.Mode().Perm())
	}
	return cfg, nil
}

// inEffect is the context in effect: the one --context names, else the one $CHALKOSCONTEXT
// names, else the current one, unless ./chalkos.yaml exists and is no file of the current
// context's: the cluster files of the working directory beat the current context. A context named
// that the file does not hold is an error.
func inEffect(cfg *contexts.Config, flag string) (selection, error) {
	s := selection{cfg: cfg}
	switch env := os.Getenv(contexts.Env); {
	case flag != "":
		s.name, s.by = flag, byFlag
	case env != "":
		s.name, s.by = env, byEnv
	case cfg.Current != "":
		if x := cfg.Contexts[cfg.Current]; x.File != "" && workingFilesElsewhere(x.File) {
			s.overridden = cfg.Current
			return s, nil
		}
		s.name, s.by = cfg.Current, byCurrent
	default:
		return s, nil
	}
	x, err := cfg.Get(s.name)
	if err != nil {
		return selection{}, err
	}
	s.ctx = x
	return s, nil
}

// workingFilesElsewhere reports whether ./chalkos.yaml exists and is no file of the cluster files
// file names.
func workingFilesElsewhere(file string) bool {
	if _, err := os.Stat(fleet.DefaultFile); err != nil {
		return false
	}
	return !sameFiles(file, fleet.DefaultFile)
}

// sameFiles reports whether the cluster files a and b name are the same, compared as absolute
// paths with symlinks resolved: the same file or folder, or a file of the other, a folder.
func sameFiles(a, b string) bool {
	ra, rb := realPath(a), realPath(b)
	return ra == rb || isDir(ra) && filepath.Dir(rb) == ra || isDir(rb) && filepath.Dir(ra) == rb
}

func realPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// clientCluster is the cluster of a context's client file; empty when it has none or it does not
// read.
func clientCluster(cfg *contexts.Config, x *contexts.Context) string {
	if x.Client == "" {
		return ""
	}
	c, err := clientfile.Read(cfg.ClientPath(x.Client))
	if err != nil {
		return ""
	}
	return c.Cluster
}

// clusterOfContext is the cluster a context selects: its cluster, else its client file's.
func clusterOfContext(cfg *contexts.Config, x *contexts.Context) string {
	if x.Cluster != "" {
		return x.Cluster
	}
	return clientCluster(cfg, x)
}

// lookupValue is the value of the flag, empty for a command without it.
func lookupValue(f *pflag.Flag) string {
	if f == nil {
		return ""
	}
	return f.Value.String()
}

// selectContext fills the command's --file and --cluster from the context in effect, before the
// command runs, and keeps the selection for the credentials. --file given drops the context's
// cluster with its files; --cluster alone keeps the context's files. The config file is read only
// when a flag is left to fill, or --context names a context.
func (a *app) selectContext(cmd *cobra.Command) error {
	if cmd.Annotations[ownContextAnnotation] != "" {
		return nil
	}
	fs := cmd.Flags()
	file, cluster := fs.Lookup("file"), fs.Lookup("cluster")
	secrets, client := fs.Lookup("secrets"), fs.Lookup("client")
	named := lookupValue(fs.Lookup(contextFlag))
	fileGiven := file != nil && file.Value.String() != ""
	fill := file != nil && !fileGiven ||
		cluster != nil && cluster.Value.String() == "" && !fileGiven ||
		(secrets != nil || client != nil) && lookupValue(secrets) == "" && lookupValue(client) == ""
	if !fill && named == "" {
		return nil
	}
	cfg, err := a.loadContexts()
	if err != nil {
		return err
	}
	effective := named
	if cmd.Annotations[newContextAnnotation] != "" && cfg.Contexts[named] == nil {
		effective = ""
	}
	s, err := inEffect(cfg, effective)
	if err != nil {
		return err
	}
	s.named = named
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	cmd.SetContext(context.WithValue(ctx, selectionKey{}, &s))
	if s.ctx == nil {
		return nil
	}
	if file != nil && !fileGiven && s.ctx.File != "" {
		if err := file.Value.Set(s.ctx.File); err != nil {
			return err
		}
	}
	if cluster == nil || cluster.Value.String() != "" || fileGiven {
		return nil
	}
	// A cluster names one of cluster files: a context's cluster without any is left to the
	// credentials.
	if file != nil && lookupValue(file) == "" {
		if _, err := os.Stat(fleet.DefaultFile); err != nil {
			return nil
		}
	}
	if name := clusterOfContext(cfg, s.ctx); name != "" {
		return cluster.Value.Set(name)
	}
	return nil
}

// applyContext fills the flags of fs, which a command parsed apart from cobra, as chalkctl fills a
// command's before it runs: the cluster files and cluster of the context named, else of the one in
// effect, and, when fs was given neither --client nor --secrets, the credentials chooseCredentials
// picks.
func (a *app) applyContext(ctx context.Context, fs *pflag.FlagSet, named string) error {
	cmd := &cobra.Command{}
	cmd.Flags().AddFlagSet(fs)
	cmd.Flags().String(contextFlag, named, "")
	cmd.SetContext(ctx)
	if err := a.selectContext(cmd); err != nil {
		return err
	}
	return a.chooseCredentials(cmd.Context(), cmd)
}

// completeInContext is complete run after the context in effect filled cmd's flags, as
// selectContext fills them before a command runs: completion runs no pre-run hooks. A context that
// does not select completes nothing.
func (a *app) completeInContext(complete cobra.CompletionFunc) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if err := a.selectContext(cmd); err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return complete(cmd, args, toComplete)
	}
}

// selectionOf is the selection selectContext kept for the command, else the one in effect now,
// for a command whose flags needed none filled.
func (a *app) selectionOf(ctx context.Context, cmd *cobra.Command) (selection, error) {
	if s, ok := ctx.Value(selectionKey{}).(*selection); ok {
		return *s, nil
	}
	cfg, err := a.loadContexts()
	if err != nil {
		return selection{}, err
	}
	return inEffect(cfg, lookupValue(cmd.Flags().Lookup(contextFlag)))
}

// contextNamed is the context --context names for the command that runs; empty for none.
func contextNamed(ctx context.Context) string {
	if s, ok := ctx.Value(selectionKey{}).(*selection); ok {
		return s.named
	}
	return ""
}

// credentialKind is what credentials a command takes from a context.
type credentialKind int

const (
	// secretsOnly is a command that needs the secrets file.
	secretsOnly credentialKind = iota
	// clientOrSecrets is a command that a client file may run.
	clientOrSecrets
	// clientOnly reads registries with a client file and never reads a secrets file for it.
	clientOnly
)

// contextCredentials are the credentials a command takes from the contexts, as a path for
// --secrets, or for --client when client is true; empty for none. The command runs on the
// cluster chosen of the cluster files f names; chosen is empty without cluster files.
//
//  1. The context in effect, when its cluster is the command's: for a command a client may run,
//     its client, else its secrets; for a command that needs the secrets file, its secrets.
//  2. For a command a client may run, else the one context whose files and cluster are the
//     command's; two are ambiguous.
//
// A command a client may run prefers the client, so it decrypts no secrets file it can do
// without.
func (a *app) contextCredentials(s selection, f flavor.ClusterFlags, chosen string, kind credentialKind) (name, path string, client bool, err error) {
	of := func(x *contexts.Context) (string, bool) {
		switch {
		case x.Client != "" && kind != secretsOnly:
			return s.cfg.ClientPath(x.Client), true
		case x.Secrets != "" && kind != clientOnly:
			return x.Secrets, false
		}
		return "", false
	}
	if s.ctx != nil {
		if c := clusterOfContext(s.cfg, s.ctx); chosen == "" || c == "" || c == chosen {
			if path, client := of(s.ctx); path != "" {
				return s.name, path, client, nil
			}
		}
	}
	files := f.File
	if files == "" {
		if _, err := os.Stat(fleet.DefaultFile); err == nil {
			files = fleet.DefaultFile
		}
	}
	if kind == secretsOnly || chosen == "" || files == "" || s.cfg == nil {
		return "", "", false, nil
	}
	var found []string
	for _, name := range s.cfg.Names() {
		x := s.cfg.Contexts[name]
		file := x.File
		if file == "" {
			file = fleet.DefaultFile
		}
		if p, _ := of(x); p == "" || clusterOfContext(s.cfg, x) != chosen || !sameFiles(file, files) {
			continue
		}
		found = append(found, name)
	}
	switch len(found) {
	case 0:
		return "", "", false, nil
	case 1:
		path, client := of(s.cfg.Contexts[found[0]])
		return found[0], path, client, nil
	}
	return "", "", false, fmt.Errorf("contexts %s all hold credentials of cluster %s; pass --context", strs.And(found), chosen)
}

// clusterFlagsOf are the cluster files and cluster cmd's flags name, as selectContext filled them.
func clusterFlagsOf(cmd *cobra.Command) flavor.ClusterFlags {
	fs := cmd.Flags()
	return flavor.ClusterFlags{File: lookupValue(fs.Lookup("file")), Cluster: lookupValue(fs.Lookup("cluster"))}
}

// chooseCredentials decides once, before cmd runs, the credentials of a command that takes the
// secrets file or a client file and was given neither: those of the contexts, as
// contextCredentials picks them, else the secrets file the Cluster it runs on names. It sets
// --client or --secrets to them, so every part of the command reads the same credentials. The
// secrets file grants every key of the cluster, so the Cluster's comes last. A Cluster whose
// secrets chalkctl does not read is refused then.
func (a *app) chooseCredentials(ctx context.Context, cmd *cobra.Command) error {
	secrets, client := cmd.Flags().Lookup("secrets"), cmd.Flags().Lookup("client")
	if secrets == nil && client == nil || lookupValue(secrets) != "" || lookupValue(client) != "" {
		return nil
	}
	f := clusterFlagsOf(cmd)
	// A command reports cluster files it cannot read, and a cluster it cannot choose, itself, as
	// it reads and chooses them too.
	var c *fleet.Cluster
	if cmd.Flags().Lookup("file") != nil {
		c, _ = a.chosenCluster(ctx, f)
	}
	chosen := f.Cluster
	if c != nil {
		chosen = c.Name()
	}
	s, err := a.selectionOf(ctx, cmd)
	if err != nil {
		return err
	}
	kind := secretsOnly
	if client != nil {
		kind = clientOrSecrets
	}
	name, path, isClient, err := a.contextCredentials(s, f, chosen, kind)
	switch {
	case err != nil:
		return err
	case path != "" && isClient:
		a.clientContext = name
		if x := s.cfg.Contexts[name]; x != nil {
			a.clientContextSecrets = x.Secrets
		}
		return client.Value.Set(path)
	case path != "" && secrets != nil:
		return secrets.Value.Set(path)
	case secrets == nil || c == nil:
		return nil
	}
	path, err = clusterSecretsPath(c)
	if err != nil || path == "" {
		return err
	}
	return secrets.Value.Set(path)
}

// scanContext fills the cluster files and cluster of a scanned command line from the context in
// effect, as selectContext fills the command's flags, for the flavor commands chalkctl adds before
// it runs. A config file that does not read adds none: the command reports it as it runs.
func (a *app) scanContext(s *scanned) {
	cfg, err := a.loadContexts()
	if err != nil {
		return
	}
	sel, err := inEffect(cfg, s.context)
	if err != nil || sel.ctx == nil || s.file != "" {
		return
	}
	s.file = sel.ctx.File
	if s.cluster == "" {
		s.cluster = clusterOfContext(cfg, sel.ctx)
	}
}

// clientDestination is the context client new writes a client into.
type clientDestination struct {
	cfg  *contexts.Config
	name string
	// ctx is the context, nil for a new one, whose cluster files are files and cluster cluster.
	ctx            *contexts.Context
	files, cluster string
	// held is the client the context holds, which a reissue replaces; nil for none.
	held *clientfile.Config
}

// clientDestination is the context client new writes a client of the cluster into: the one
// --context names, else the context in effect when its cluster is the cluster, else the context
// named after the cluster. A context of another cluster is refused. A new context takes the
// command's cluster files.
func (a *app) clientDestination(ctx context.Context, named, cluster string, f flavor.ClusterFlags) (*clientDestination, error) {
	s, ok := ctx.Value(selectionKey{}).(*selection)
	if !ok {
		cfg, err := a.loadContexts()
		if err != nil {
			return nil, err
		}
		sel, err := inEffect(cfg, "")
		if err != nil {
			return nil, err
		}
		s = &sel
	}
	d := &clientDestination{cfg: s.cfg, cluster: cluster}
	switch {
	case named != "":
		d.name = named
	case s.ctx != nil && clusterOfContext(s.cfg, s.ctx) == cluster:
		d.name = s.name
	default:
		d.name = cluster
	}
	if err := contexts.ValidName(d.name); err != nil {
		return nil, cli.Usagef("%v; name the context with --context", err)
	}
	if x := s.cfg.Contexts[d.name]; x != nil {
		if c := clusterOfContext(s.cfg, x); c != "" && c != cluster {
			return nil, fmt.Errorf("context %s is of cluster %s, not %s; pass --context with another name", d.name, c, cluster)
		}
		d.ctx = x
		if x.Client != "" {
			if held, err := clientfile.Read(s.cfg.ClientPath(x.Client)); err == nil {
				d.held = &held
			}
		}
		return d, nil
	}
	files := f.File
	if files == "" {
		if _, err := os.Stat(fleet.DefaultFile); err == nil {
			files = fleet.DefaultFile
		}
	}
	if files != "" {
		abs, err := filepath.Abs(files)
		if err != nil {
			return nil, err
		}
		d.files = abs
	}
	return d, nil
}

// writeContextClient keeps the client in the context of d, replacing the one it holds in one step,
// and creates the context when it is new.
func (a *app) writeContextClient(d *clientDestination, config clientfile.Config, leaf *x509.Certificate) error {
	data, err := config.Encode()
	if err != nil {
		return err
	}
	first := len(d.cfg.Contexts) == 0
	rel, err := d.cfg.WriteClient(d.name, data)
	if err != nil {
		return err
	}
	x := contexts.Context{File: d.files, Cluster: d.cluster}
	if d.ctx != nil {
		x = *d.ctx
		x.Cluster = cmp.Or(x.Cluster, d.cluster)
	}
	x.Client = rel
	if err := d.cfg.Set(d.name, x); err != nil {
		return err
	}
	if err := d.cfg.Save(); err != nil {
		return err
	}
	msg := fmt.Sprintf("context %s: client %s with the %s role, expires on %s", d.name, config.Name, config.Role, leaf.NotAfter.UTC().Format(time.DateOnly))
	if d.held != nil {
		if old, err := d.held.Leaf(); err == nil {
			verb := "expires"
			if !time.Now().Before(old.NotAfter) {
				verb = "expired"
			}
			msg += fmt.Sprintf(" (replaced one that %s on %s)", verb, old.NotAfter.UTC().Format(time.DateOnly))
		}
	}
	if first {
		msg += "; " + d.name + " is the current context"
	}
	fmt.Fprintln(a.stdout, msg)
	return nil
}

// contextReissues are the client new command lines that reissue the clients of the contexts of the
// cluster that the cluster CA ca, PEM, did not issue, as a CA rotation's finish leaves them.
func (a *app) contextReissues(cluster, ca string) []string {
	cfg, err := contexts.Load(a.configDir)
	if err != nil {
		return nil
	}
	roots, err := pki.BundlePool(ca)
	if err != nil {
		return nil
	}
	var lines []string
	for _, name := range cfg.Names() {
		x := cfg.Contexts[name]
		if x.Client == "" || clusterOfContext(cfg, x) != cluster {
			continue
		}
		c, err := clientfile.Read(cfg.ClientPath(x.Client))
		if err != nil {
			continue
		}
		leaf, err := c.Leaf()
		if err != nil {
			continue
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, CurrentTime: leaf.NotBefore}); err != nil {
			lines = append(lines, "chalkctl client new --context "+name)
		}
	}
	return lines
}

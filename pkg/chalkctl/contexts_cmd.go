package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/contexts"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clientfile"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// contextGroup is chalkctl context, whose commands list, switch and edit the contexts.
func (a *app) contextGroup() *cobra.Command {
	g := cli.Group(&cobra.Command{Use: "context", Short: "Select the cluster files, cluster and credentials commands use", Long: contextLong, Example: contextExample})
	g.AddCommand(a.contextListCommand(), a.contextUseCommand(), a.contextCurrentCommand(), a.contextShowCommand(), a.contextSetCommand(), a.contextDeleteCommand())
	return g
}

// contextCommand makes cmd, a command of the context group, run run with the environment and
// streams of the command that runs, and the contexts loaded.
func (a *app) contextCommand(cmd *cobra.Command, run func(a *app, cfg *contexts.Config, named string, args []string) error) *cobra.Command {
	cmd.Annotations = flavor.Meta{Credentials: flavor.NoCredentials}.Annotations()
	cmd.Annotations[ownContextAnnotation] = "true"
	cmd.RunE = func(c *cobra.Command, args []string) error {
		ca := a.with(c)
		ca.warnedFiles = &warnedOnce{}
		cfg, err := ca.loadContexts()
		if err != nil {
			return err
		}
		return run(ca, cfg, lookupValue(c.Flags().Lookup(contextFlag)), args)
	}
	return cmd
}

// contextNames completes the names of the contexts.
func (a *app) contextNames(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
	cfg, err := contexts.Load(a.configDir)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return cfg.Names(), cobra.ShellCompDirectiveNoFileComp
}

// contextView is a context as context list and show print it; its JSON is their -o json.
type contextView struct {
	Name string `json:"name"`
	// InEffect marks the context in effect.
	InEffect bool `json:"inEffect"`
	contexts.Context
	// Cluster is the context's cluster, else its client file's.
	Cluster string `json:"cluster,omitempty"`
	// ClientPath is the client file's absolute path.
	ClientPath string `json:"clientPath,omitempty"`
	// User, Role and Expires describe the client file's certificate; ClientCA names its
	// cluster CAs.
	User     string    `json:"user,omitempty"`
	Role     pki.Role  `json:"role,omitempty"`
	Expires  time.Time `json:"expires,omitzero"`
	ClientCA []string  `json:"clientCA,omitempty"`
	// Problem says why the client file can't be used: missing, expired, or why it does not read.
	Problem string `json:"problem,omitempty"`
	// SecretsFrom names the Cluster whose secrets file the context uses, when it names none.
	SecretsFrom string `json:"secretsFrom,omitempty"`
}

// view describes the context of the name; the client file is read, never printed.
func view(cfg *contexts.Config, name string, s selection, now time.Time) contextView {
	x := cfg.Contexts[name]
	v := contextView{Name: name, InEffect: name == s.name, Context: *x, Cluster: x.Cluster}
	if x.Client == "" {
		return v
	}
	v.ClientPath = cfg.ClientPath(x.Client)
	c, err := clientfile.Read(v.ClientPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		v.Problem = "missing"
		return v
	case err != nil:
		v.Problem = err.Error()
		return v
	}
	v.User, v.Role = c.Name, c.Role
	if v.Cluster == "" {
		v.Cluster = c.Cluster
	}
	if leaf, err := c.Leaf(); err == nil {
		v.Expires = leaf.NotAfter.UTC()
		if !now.Before(leaf.NotAfter) {
			v.Problem = "expired"
		}
	}
	if cas, err := pki.ValidateClusterCABundle(c.ClusterCA); err == nil {
		for _, ca := range cas {
			v.ClientCA = append(v.ClientCA, fmt.Sprintf("%s (sha256:%s…)", ca.Subject.CommonName, pki.Fingerprint(ca.Raw)[:12]))
		}
	}
	return v
}

// credentialsText is the CLIENT column of context list.
func (v contextView) credentialsText() string {
	switch {
	case v.Problem == "expired":
		return fmt.Sprintf("%s, %s, expired %s", v.User, v.Role, v.Expires.Format(time.DateOnly))
	case v.Problem != "":
		return v.Problem
	case v.User != "":
		return fmt.Sprintf("%s, %s, expires %s", v.User, v.Role, v.Expires.Format(time.DateOnly))
	case v.Secrets != "":
		return "secrets " + v.Secrets
	}
	return ""
}

// describe says what the context selects, as "cluster lab of /home/alice/homelab/chalkos.yaml".
func describe(cluster, file string) string {
	switch {
	case cluster != "" && file != "":
		return "cluster " + cluster + " of " + file
	case cluster != "":
		return "cluster " + cluster
	case file != "":
		return "the cluster files " + file
	}
	return "no cluster files"
}

// noteSelection says on standard error what chose the context in effect when it is not the
// current one, or that ./chalkos.yaml overrides the current one.
func (a *app) noteSelection(s selection) {
	switch {
	case s.by == byEnv:
		fmt.Fprintf(a.stderr, "chalkctl: $%s selects the context %s\n", contexts.Env, s.name)
	case s.overridden != "":
		fmt.Fprintf(a.stderr, "chalkctl: ./%s in the working directory overrides the current context %s\n", fleet.DefaultFile, s.overridden)
	}
}

func (a *app) contextListCommand() *cobra.Command {
	var out flavor.Output
	cmd := a.contextCommand(&cobra.Command{
		Use:     "list",
		Short:   "List the contexts and mark the one in effect",
		Long:    contextListLong,
		Example: contextListExample,
		Args:    cli.NoArgs,
	}, func(a *app, cfg *contexts.Config, named string, _ []string) error {
		s, err := inEffect(cfg, named)
		if err != nil {
			return err
		}
		views := []contextView{}
		now := time.Now()
		for _, name := range cfg.Names() {
			views = append(views, view(cfg, name, s, now))
		}
		if out.JSON() {
			return flavor.WriteJSON(a.stdout, views)
		}
		a.noteSelection(s)
		if len(views) == 0 {
			fmt.Fprintln(a.stderr, "chalkctl: there are no contexts; chalkctl context set creates one")
			return nil
		}
		w := a.table()
		fmt.Fprintln(w, "CURRENT\tNAME\tCLUSTER\tFILE\tCLIENT")
		for _, v := range views {
			mark := ""
			if v.InEffect {
				mark = "*"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", mark, v.Name, v.Cluster, v.File, v.credentialsText())
		}
		return w.Flush()
	})
	out.Register(cmd.Flags())
	return cmd
}

func (a *app) contextUseCommand() *cobra.Command {
	cmd := a.contextCommand(&cobra.Command{
		Use:               "use [NAME]",
		Short:             "Make a context the current one",
		Long:              contextUseLong,
		Example:           contextUseExample,
		Args:              cli.RangeArgs(0, 1),
		ValidArgsFunction: a.contextNames,
	}, func(a *app, cfg *contexts.Config, _ string, args []string) error {
		var name string
		if len(args) == 1 {
			name = args[0]
		} else {
			picked, err := a.pickContext(cfg)
			if err != nil {
				return err
			}
			name = picked
		}
		x, err := cfg.Get(name)
		if err != nil {
			return err
		}
		cfg.Current = name
		if err := cfg.Save(); err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "current context: %s (%s)\n", name, describe(clusterOfContext(cfg, x), x.File))
		if env := os.Getenv(contexts.Env); env != "" {
			fmt.Fprintf(a.stderr, "chalkctl: warning: $%s=%s overrides the current context in this shell\n", contexts.Env, env)
		} else if x.File != "" && workingFilesElsewhere(x.File) {
			fmt.Fprintf(a.stderr, "chalkctl: warning: ./%s in the working directory overrides the current context here\n", fleet.DefaultFile)
		}
		return nil
	})
	return cmd
}

// pickContext lists the contexts and asks on the terminal for a number or a name.
func (a *app) pickContext(cfg *contexts.Config) (string, error) {
	names := cfg.Names()
	if len(names) == 0 {
		return "", errors.New("there are no contexts; chalkctl context set creates one")
	}
	var list strings.Builder
	for i, name := range names {
		mark := " "
		if name == cfg.Current {
			mark = "*"
		}
		x := cfg.Contexts[name]
		fmt.Fprintf(&list, "%s %d  %s  %s\n", mark, i+1, name, describe(clusterOfContext(cfg, x), x.File))
	}
	answer, err := a.askLine(context.Background(), list.String()+"context: ")
	switch {
	case errors.Is(err, errNoTerminal):
		return "", cli.Usagef("name a context: %s", strs.Or(names))
	case err != nil:
		return "", err
	}
	answer = strings.TrimSpace(answer)
	if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(names) {
		return names[n-1], nil
	}
	return answer, nil
}

func (a *app) contextCurrentCommand() *cobra.Command {
	return a.contextCommand(&cobra.Command{
		Use:     "current",
		Short:   "Print the name of the context in effect, for shell prompts",
		Long:    contextCurrentLong,
		Example: contextCurrentExample,
		Args:    cli.NoArgs,
	}, func(a *app, cfg *contexts.Config, named string, _ []string) error {
		s, err := inEffect(cfg, named)
		if err != nil {
			return err
		}
		switch {
		case s.name != "":
			fmt.Fprintln(a.stdout, s.name)
		case s.overridden != "":
			fmt.Fprintln(a.stdout, "./"+fleet.DefaultFile)
		}
		return nil
	})
}

func (a *app) contextShowCommand() *cobra.Command {
	var out flavor.Output
	var ca bool
	cmd := a.contextCommand(&cobra.Command{
		Use:               "show [NAME]",
		Short:             "Show a context and its client's certificate",
		Long:              contextShowLong,
		Example:           contextShowExample,
		Args:              cli.RangeArgs(0, 1),
		ValidArgsFunction: a.contextNames,
	}, func(a *app, cfg *contexts.Config, named string, args []string) error {
		s, err := inEffect(cfg, named)
		if err != nil {
			return err
		}
		name := s.name
		if len(args) == 1 {
			name = args[0]
		}
		if name == "" {
			if s.overridden != "" {
				return fmt.Errorf("./%s in the working directory overrides the current context %s; name a context to show", fleet.DefaultFile, s.overridden)
			}
			return errors.New("no context is in effect; name one to show (chalkctl context list shows the contexts)")
		}
		if _, err := cfg.Get(name); err != nil {
			return err
		}
		if ca {
			return a.printClientCA(cfg, name)
		}
		v := view(cfg, name, s, time.Now())
		if v.Secrets == "" && v.Client == "" {
			v.Secrets, v.SecretsFrom = a.clusterSecretsOf(v)
		}
		if out.JSON() {
			return flavor.WriteJSON(a.stdout, v)
		}
		a.showContext(v)
		return nil
	})
	out.Register(cmd.Flags())
	cmd.Flags().BoolVar(&ca, "ca", false, "print the cluster CAs of the context's client file, PEM, as a Registry's ca and readerCAs take them")
	return cmd
}

// printClientCA prints the cluster CAs of the client file of the context of the name.
func (a *app) printClientCA(cfg *contexts.Config, name string) error {
	x := cfg.Contexts[name]
	if x.Client == "" {
		return fmt.Errorf("context %s holds no client file; issue one with chalkctl client new --context %s", name, name)
	}
	c, err := clientfile.Read(cfg.ClientPath(x.Client))
	if err != nil {
		return err
	}
	fmt.Fprint(a.stdout, c.ClusterCA)
	if !strings.HasSuffix(c.ClusterCA, "\n") {
		fmt.Fprintln(a.stdout)
	}
	return nil
}

// clusterSecretsOf is the secrets file the Cluster of the context names, and the Cluster; empty
// when its cluster files do not read or name none.
func (a *app) clusterSecretsOf(v contextView) (string, string) {
	if v.File == "" {
		return "", ""
	}
	docs, err := a.loadDocuments(context.Background(), flavor.ClusterFlags{File: v.File})
	if err != nil || docs == nil {
		return "", ""
	}
	c, err := chooseCluster(docs, flavor.ClusterFlags{File: v.File, Cluster: v.Cluster}, nil)
	if err != nil {
		return "", ""
	}
	path, err := clusterSecretsPath(c)
	if err != nil || path == "" {
		return "", ""
	}
	return path, c.Name()
}

// showContext prints a context for people.
func (a *app) showContext(v contextView) {
	name := v.Name
	if v.InEffect {
		name += " (in effect)"
	}
	fmt.Fprintf(a.stdout, "name:     %s\n", name)
	if v.File != "" {
		fmt.Fprintf(a.stdout, "file:     %s\n", v.File)
	}
	if v.Cluster != "" {
		fmt.Fprintf(a.stdout, "cluster:  %s\n", v.Cluster)
	}
	if v.ClientPath != "" {
		fmt.Fprintf(a.stdout, "client:   %s\n", v.ClientPath)
		switch {
		case v.Problem == "expired":
			fmt.Fprintf(a.stdout, "          %s with the %s role, expired on %s\n", v.User, v.Role, v.Expires.Format(time.DateOnly))
		case v.Problem != "":
			fmt.Fprintf(a.stdout, "          %s\n", v.Problem)
		default:
			fmt.Fprintf(a.stdout, "          %s with the %s role, expires on %s\n", v.User, v.Role, v.Expires.Format(time.DateOnly))
		}
		for _, ca := range v.ClientCA {
			fmt.Fprintf(a.stdout, "          cluster CA: %s\n", ca)
		}
	}
	switch {
	case v.SecretsFrom != "":
		fmt.Fprintf(a.stdout, "secrets:  %s, from the Cluster %s\n", v.Secrets, v.SecretsFrom)
	case v.Secrets != "":
		fmt.Fprintf(a.stdout, "secrets:  %s\n", v.Secrets)
	}
}

type contextSetFlags struct {
	file, cluster, client, secrets string
}

func (a *app) contextSetCommand() *cobra.Command {
	var f contextSetFlags
	cmd := a.contextCommand(&cobra.Command{
		Use:               "set NAME",
		Short:             "Create a context, or change the fields its flags name",
		Long:              contextSetLong,
		Example:           contextSetExample,
		Args:              cli.ExactArgs(1),
		ValidArgsFunction: a.contextNames,
	}, nil)
	cmd.RunE = func(c *cobra.Command, args []string) error {
		ca := a.with(c)
		ca.warnedFiles = &warnedOnce{}
		cfg, err := ca.loadContexts()
		if err != nil {
			return err
		}
		return ca.contextSet(cfg, args[0], f, c.Flags().Changed)
	}
	fs := cmd.Flags()
	fs.StringVarP(&f.file, "file", "f", "", "cluster files of the context, a file or a folder, made absolute; an empty value removes them")
	fs.StringVarP(&f.cluster, "cluster", "c", "", "cluster of the context's cluster files (default the client file's, with --client); an empty value removes it")
	fs.StringVar(&f.client, "client", "", "client file to copy into the context, which keeps it as clients/NAME.json with mode 0600; an empty value removes it")
	fs.StringVar(&f.secrets, "secrets", "", "secrets file or provider URI of the context, as --secrets takes it, but not -; an empty value removes it")
	return cmd
}

// contextSet creates the context of the name or changes the fields of the flags given, after
// checking what it can: the client file reads and is of the context's cluster, and the cluster
// files, when they read, declare the cluster.
func (a *app) contextSet(cfg *contexts.Config, name string, f contextSetFlags, given func(string) bool) error {
	if err := contexts.ValidName(name); err != nil {
		return cli.Usagef("%v", err)
	}
	var x contexts.Context
	if old := cfg.Contexts[name]; old != nil {
		x = *old
	}
	if given("file") {
		x.File = ""
		if f.file != "" {
			abs, err := filepath.Abs(f.file)
			if err != nil {
				return err
			}
			x.File = abs
		}
	}
	if given("cluster") {
		x.Cluster = f.cluster
	}
	if given("secrets") {
		switch {
		case f.secrets == "-":
			return cli.Usagef("--secrets can't be -: a later command can't read standard input in its place")
		case f.secrets == "" || strings.Contains(f.secrets, "://"):
			x.Secrets = f.secrets
		default:
			abs, err := filepath.Abs(f.secrets)
			if err != nil {
				return err
			}
			x.Secrets = abs
		}
	}
	var client *clientfile.Config
	if given("client") && f.client != "" {
		c, err := clientfile.Read(f.client)
		if err != nil {
			return err
		}
		if x.Cluster == "" {
			x.Cluster = c.Cluster
		}
		if c.Cluster != x.Cluster {
			return fmt.Errorf("%s is a client of cluster %s, not %s", f.client, c.Cluster, x.Cluster)
		}
		client = &c
	}
	if x.File != "" && x.Cluster != "" {
		if docs, err := a.loadDocuments(context.Background(), flavor.ClusterFlags{File: x.File}); err == nil && docs != nil {
			if _, err := docs.Cluster(x.Cluster); err != nil {
				return fmt.Errorf("context %s: %w", name, err)
			}
		}
	}
	if given("client") {
		if old := cfg.Contexts[name]; old != nil && old.Client != "" && cfg.Owned(old.Client) && f.client == "" {
			if err := os.Remove(cfg.ClientPath(old.Client)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		x.Client = ""
	}
	first := len(cfg.Contexts) == 0
	if client != nil {
		data, err := client.Encode()
		if err != nil {
			return err
		}
		rel, err := cfg.WriteClient(name, data)
		if err != nil {
			return err
		}
		x.Client = rel
		fmt.Fprintf(a.stdout, "copied %s to %s (mode 0600); you may delete the original\n", f.client, cfg.ClientPath(rel))
	}
	if err := cfg.Set(name, x); err != nil {
		return err
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	msg := fmt.Sprintf("context %s: %s", name, describe(x.Cluster, x.File))
	if client != nil {
		if leaf, err := client.Leaf(); err == nil {
			msg += fmt.Sprintf(", client %s with the %s role, expires on %s", client.Name, client.Role, leaf.NotAfter.UTC().Format(time.DateOnly))
			if !time.Now().Before(leaf.NotAfter) {
				fmt.Fprintf(a.stderr, "chalkctl: warning: the certificate of %s expired on %s; the context needs a new one\n", f.client, leaf.NotAfter.UTC().Format(time.DateOnly))
			}
		}
	}
	if x.Secrets != "" {
		msg += ", with the secrets file " + x.Secrets
	}
	if first {
		msg += "; " + name + " is the current context"
	}
	fmt.Fprintln(a.stdout, msg)
	return nil
}

func (a *app) contextDeleteCommand() *cobra.Command {
	return a.contextCommand(&cobra.Command{
		Use:               "delete NAME...",
		Short:             "Delete contexts and the client files chalkctl keeps for them",
		Long:              contextDeleteLong,
		Example:           contextDeleteExample,
		Args:              cli.MinimumNArgs(1),
		ValidArgsFunction: a.contextNames,
	}, func(a *app, cfg *contexts.Config, _ string, args []string) error {
		for _, name := range args {
			if _, err := cfg.Get(name); err != nil {
				return err
			}
		}
		var removed []string
		for _, name := range args {
			path, err := cfg.Delete(name)
			if err != nil {
				return err
			}
			removed = append(removed, path)
		}
		if err := cfg.Save(); err != nil {
			return err
		}
		for i, name := range args {
			if removed[i] != "" {
				fmt.Fprintf(a.stdout, "deleted context %s and %s\n", name, removed[i])
			} else {
				fmt.Fprintf(a.stdout, "deleted context %s\n", name)
			}
		}
		return nil
	})
}

package chalkctl

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clientfile"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
)

// credentials are what chalkctl authenticates to nodes with and verifies them by: an admin
// certificate it issues itself from the secrets file, or a client file's certificate.
type credentials struct {
	// secrets is set when the credentials come from the secrets file, and secretsName then names
	// the file, as a refusal of a stale one does; empty for one from standard input.
	secrets     *clustersecrets.Secrets
	secretsName string
	// config is set, with the path it was read from, when they come from a client file.
	config     *clientfile.Config
	configPath string
	cert       *tls.Certificate
	// clusterCA holds the PEM certificates of the cluster CAs nodes are verified by.
	clusterCA string
}

// role is the role the credentials grant: admin for the secrets file, else the role the client
// file's certificate names, empty for one that names none.
func (c *credentials) role() pki.Role {
	if c.secrets != nil {
		return pki.RoleAdmin
	}
	if c.config == nil {
		return ""
	}
	leaf, err := c.config.Leaf()
	if err != nil {
		return ""
	}
	role, _ := pki.RoleOf(leaf)
	return role
}

// roots holds the cluster CAs.
func (c *credentials) roots() (*x509.CertPool, error) {
	pool, err := pki.BundlePool(c.clusterCA)
	if err != nil {
		return nil, fmt.Errorf("the cluster CA: %w", err)
	}
	return pool, nil
}

// secretCredentials are the credentials of the secrets file, with an admin certificate the cluster
// CA issues chalkctl for this run.
func secretCredentials(s clustersecrets.Secrets) (*credentials, error) {
	cert, err := sdk.AdminCertificate(s, "chalkctl", time.Now())
	if err != nil {
		return nil, err
	}
	return &credentials{secrets: &s, cert: cert, clusterCA: s.CABundle()}, nil
}

// loadSecretCredentials reads the secrets file for commands that need it.
func (a *app) loadSecretCredentials(ctx context.Context, s flavor.SecretsFlags) (*credentials, error) {
	secrets, err := a.loadSecrets(ctx, s)
	if err != nil {
		return nil, err
	}
	c, err := secretCredentials(secrets)
	if err != nil {
		return nil, err
	}
	if path, _ := a.secretsPath(ctx, s); path != "-" {
		c.secretsName = filepath.Base(path)
	}
	return c, nil
}

// trustGeneration is the trust generation of the secrets file and its name, which a command
// refuses to deliver from while a node holds a newer generation; zero for a client file.
func (c *credentials) trustGeneration() (uint64, string) {
	if c == nil || c.secrets == nil {
		return 0, ""
	}
	return c.secrets.TrustGeneration, c.secretsName
}

// expiresSoon is whether a client file's certificate is in the last third of its lifetime, when
// chalkctl warns that it expires.
func expiresSoon(leaf *x509.Certificate, now time.Time) bool {
	return leaf.NotAfter.Sub(now) < leaf.NotAfter.Sub(leaf.NotBefore)/3
}

// loadCredentials picks the credentials of the commands a client file may run: --config's client
// file or --secrets's secrets file, not both; else $CHALKOSCONFIG's client file, else
// ~/.config/chalkos/config. Without any of them --secrets holds the secrets file of the Cluster, as
// clusterSecrets decided.
func (a *app) loadCredentials(ctx context.Context, s flavor.SecretsFlags, config string) (*credentials, error) {
	switch {
	case config != "" && s.Path != "":
		return nil, cli.Usagef("pass --secrets or --config, not both")
	case config != "":
		return a.clusterConfigCredentials(ctx, s, config)
	case s.Path != "":
		return a.loadSecretCredentials(ctx, s)
	}
	if path := os.Getenv("CHALKOSCONFIG"); path != "" {
		return a.clusterConfigCredentials(ctx, s, path)
	}
	path := defaultConfigPath(a.home)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no client file at %s; pass --config or --secrets", path)
	}
	return a.clusterConfigCredentials(ctx, s, path)
}

// clusterConfigCredentials reads the client file at path and refuses one of another cluster than
// the command's, when the command has one.
func (a *app) clusterConfigCredentials(ctx context.Context, s flavor.SecretsFlags, path string) (*credentials, error) {
	c, err := a.configCredentials(path)
	if err != nil || s.Cluster == nil {
		return c, err
	}
	name := s.Cluster.Cluster
	if chosen, err := a.chosenCluster(ctx, *s.Cluster); err == nil && chosen != nil {
		name = chosen.Name()
	}
	if name != "" && c.config.Cluster != name {
		return nil, fmt.Errorf("the client file %s is of cluster %s, not %s; issue one of %s with chalkctl client new --cluster %s", path, c.config.Cluster, name, name, name)
	}
	return c, nil
}

// defaultConfigPath is where chalkctl looks for a client file and chalkctl client new writes one.
func defaultConfigPath(home string) string {
	return filepath.Join(home, ".config", "chalkos", "config")
}

// configCredentials reads a client file, refuses it once its certificate expired and warns in
// the last third of its lifetime.
func (a *app) configCredentials(path string) (*credentials, error) {
	c, err := clientfile.Read(path)
	if err != nil {
		return nil, err
	}
	a.warnReadable(path, "a private key")
	leaf, err := c.Leaf()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	expires := leaf.NotAfter.UTC().Format(time.DateOnly)
	switch {
	case !now.Before(leaf.NotAfter):
		return nil, fmt.Errorf("the certificate of %s expired on %s; issue a new one with chalkctl client new", path, expires)
	case expiresSoon(leaf, now):
		fmt.Fprintf(a.stderr, "chalkctl: warning: the certificate of %s expires on %s; issue a new one with chalkctl client new\n", path, expires)
	}
	cert, err := c.TLSCertificate()
	if err != nil {
		return nil, err
	}
	return &credentials{config: &c, configPath: path, cert: cert, clusterCA: c.ClusterCA}, nil
}

// clientValidity is how long the certificate of a client file lives by default, by role: the
// file is issued again from the secrets file at any time, so the more a role may do, the
// shorter. A reader's lasts a year, for dashboards.
var clientValidity = map[pki.Role]time.Duration{
	pki.RoleAdmin:    30 * 24 * time.Hour,
	pki.RoleOperator: 90 * 24 * time.Hour,
	pki.RoleReader:   365 * 24 * time.Hour,
}

type clientNewFlags struct {
	cluster         flavor.ClusterFlags
	secrets         flavor.SecretsFlags
	name, role, out string
	ttl             time.Duration
	overwrite       bool
}

func (a *app) clientNewCommand() *cobra.Command {
	var f clientNewFlags
	cmd := a.command(&cobra.Command{
		Use:         "new",
		Short:       "Write a client file, which operates the cluster without the secrets file",
		Long:        clientNewLong,
		Example:     clientNewExample,
		Args:        cli.NoArgs,
		Annotations: flavor.Meta{Credentials: flavor.SecretsFile}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.clientNew(ctx, f) })
	fs := cmd.Flags()
	f.cluster.Register(fs)
	f.secrets.Cluster = &f.cluster
	f.secrets.Register(fs)
	fs.StringVar(&f.name, "name", "", "the user's name, which the certificate carries")
	fs.StringVar(&f.role, "role", "", "the role the certificate grants: admin, operator or reader")
	cmd.MarkFlagRequired("name")
	cmd.MarkFlagRequired("role")
	fs.DurationVar(&f.ttl, "ttl", 0, "validity of the certificate (default 720h for an admin, 2160h for an operator, 8760h for a reader)")
	fs.StringVar(&f.out, "out", "", "file to write (default ~/.config/chalkos/config)")
	fs.BoolVar(&f.overwrite, "overwrite", false, "replace an existing file")
	return cmd
}

// clientNew issues a client file from the secrets file of the cluster: a certificate of the role
// for a new key, and the cluster CA.
func (a *app) clientNew(ctx context.Context, f clientNewFlags) error {
	if f.name == "" || f.role == "" {
		return cli.Usagef("client new needs a --name and a --role")
	}
	secrets, err := a.loadSecrets(ctx, f.secrets)
	if err != nil {
		return err
	}
	// Nodes refuse a retired name's certificates, and one issued before a cutoff that lies ahead.
	now := time.Now()
	if err := sdk.IssuableName(secrets, f.name, now); err != nil {
		return err
	}
	ttl := f.ttl
	if ttl == 0 {
		ttl = clientValidity[pki.Role(f.role)]
	}
	if ttl > secrets.CutoffLifetime() {
		if err := a.raiseClientLifetime(ctx, f.secrets, ttl, secrets.CutoffLifetime()); err != nil {
			return err
		}
	}
	config, err := clientfile.New(f.name, pki.Role(f.role), secrets.ClientCA(), secrets.CABundle(), secrets.Cluster, ttl, now)
	if err != nil {
		return err
	}
	data, err := config.Encode()
	if err != nil {
		return err
	}
	path := f.out
	if path == "" {
		path = defaultConfigPath(a.home)
	}
	// The file holds the user's private key: a directory created for it is its owner's alone.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// The file holds the user's private key.
	if f.overwrite {
		err = atomicfile.WriteFile(path, data, 0o600)
	} else if _, statErr := os.Stat(path); statErr == nil {
		return fmt.Errorf("%s exists; pass --overwrite to replace it", path)
	} else {
		err = atomicfile.WriteNew(path, data, 0o600)
	}
	if err != nil {
		return err
	}
	leaf, err := config.Leaf()
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "wrote %s for %s with the %s role; its certificate expires on %s\n", path, f.name, f.role, leaf.NotAfter.UTC().Format(time.DateOnly))
	return nil
}

// raiseClientLifetime records ttl in the secrets file sf names as the longest client lifetime,
// before the certificate is issued, when it outlives the longest certificate lifetime the file
// accounts for: a cutoff stays, and a cluster CA rotation's finish waits, until every certificate
// that recorded lifetime covers has expired. clientNew calls it only then, so a default client is
// issued from a secrets file it can't write. A lifetime that can't be recorded, as from a secrets
// file read from standard input or one chalkctl can't write, refuses the client.
func (a *app) raiseClientLifetime(ctx context.Context, sf flavor.SecretsFlags, ttl time.Duration, recorded time.Duration) error {
	path, err := a.secretsPath(ctx, sf)
	if err != nil {
		return err
	}
	if path == "-" {
		return fmt.Errorf("--ttl %v is longer than the longest client lifetime the secrets file accounts for, %v, and a secrets file from standard input can't record a longer one; run client new with a writable secrets file to raise it, or pass a shorter --ttl", ttl, recorded)
	}
	_, err = a.updateSecrets(ctx, sf, func(s *clustersecrets.Secrets) error {
		if !s.RaiseClientLifetime(ttl) {
			return errUnchanged
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("--ttl %v is longer than the longest client lifetime the secrets file accounts for, %v, and recording it failed: %w; run client new with a writable secrets file to raise it, or pass a shorter --ttl", ttl, recorded, err)
	}
	return nil
}

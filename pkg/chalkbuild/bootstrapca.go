package chalkbuild

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"filippo.io/age/plugin"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/chalkos-dev/chalkos/pkg/atomicfile"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// The files bootstrap-ca new writes in --out.
const (
	bootstrapCAFile    = "bootstrap-ca.pem"
	bootstrapCAKeyFile = "bootstrap-ca.key.age"
)

// bootstrapClientValidity is how long a bootstrap client lives by default: a leaked one installs
// machines in maintenance mode until it expires, as no node in maintenance mode holds a list of
// revoked certificates.
const bootstrapClientValidity = 365 * 24 * time.Hour

func bootstrapCACommand() *cobra.Command {
	cmd := cli.Group(&cobra.Command{
		Use:     "bootstrap-ca",
		Short:   "Create a Bootstrap CA and issue its installer client certificates",
		Long:    bootstrapCALong,
		Example: bootstrapCAExample,
	})
	cmd.AddCommand(bootstrapCANewCommand(), bootstrapCAClientCommand())
	return cmd
}

func bootstrapCANewCommand() *cobra.Command {
	var name, out string
	var recipients []string
	cmd := &cobra.Command{
		Use:     "new",
		Short:   "Create a Bootstrap CA: its certificate, for mkImages, and its key, encrypted with age",
		Long:    bootstrapCANewLong,
		Example: bootstrapCANewExample,
		Args:    cli.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return bootstrapCANew(cmd.OutOrStdout(), cmd.ErrOrStderr(), name, out, recipients)
		},
	}
	fs := cmd.Flags()
	fs.StringVar(&name, "name", "", "the CA's subject common name, which chalkd prints in maintenance mode, such as \"acme bootstrap 2027\" (required)")
	fs.StringVar(&out, "out", ".", "directory to write "+bootstrapCAFile+" and "+bootstrapCAKeyFile+" to")
	fs.StringArrayVar(&recipients, "recipient", nil, "age recipient to encrypt the CA's key to: an age public key, an SSH public key, or an age plugin recipient; may be repeated (required)")
	return cmd
}

func bootstrapCANew(stdout, stderr io.Writer, name, out string, recipients []string) error {
	if name == "" {
		return cli.Usagef("bootstrap-ca new needs --name, the CA's common name")
	}
	if len(recipients) == 0 {
		return cli.Usagef("bootstrap-ca new needs --recipient, whom the CA's key is encrypted to")
	}
	parsed, err := ageRecipients(stderr, recipients)
	if err != nil {
		return err
	}
	certPath, keyPath := filepath.Join(out, bootstrapCAFile), filepath.Join(out, bootstrapCAKeyFile)
	// Images carry the certificate: a new CA would leave them without clients.
	for _, p := range []string{certPath, keyPath} {
		if _, err := os.Stat(p); err == nil {
			return fmt.Errorf("%s exists; a Bootstrap CA is created once, and a new one goes in a new directory", p)
		}
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	ca, err := pki.NewCA(name, time.Now())
	if err != nil {
		return err
	}
	key, err := clustersecrets.EncryptAge([]byte(ca.Key), parsed...)
	if err != nil {
		return err
	}
	cert, err := pki.ParseCertificate([]byte(ca.Certificate))
	if err != nil {
		return err
	}
	if err := atomicfile.WriteNew(keyPath, key, 0o600); err != nil {
		return err
	}
	if err := atomicfile.WriteNew(certPath, []byte(ca.Certificate), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %s (%s, fingerprint %s, expires %s)\n", certPath, name, pki.Fingerprint(cert.Raw), expiry(cert))
	fmt.Fprintf(stdout, "wrote %s, encrypted to %s\n", keyPath, strings.Join(recipients, ", "))
	return nil
}

type bootstrapClientFlags struct {
	ca, caKey, name, out string
	identities           []string
	ttl                  time.Duration
}

func bootstrapCAClientCommand() *cobra.Command {
	var f bootstrapClientFlags
	cmd := &cobra.Command{
		Use:     "client",
		Short:   "Issue an installer's client certificate of a Bootstrap CA",
		Long:    bootstrapCAClientLong,
		Example: bootstrapCAClientExample,
		Args:    cli.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return bootstrapCAClient(cmd.OutOrStdout(), cmd.ErrOrStderr(), f)
		},
	}
	fs := cmd.Flags()
	fs.StringVar(&f.ca, "ca", bootstrapCAFile, "the Bootstrap CA's certificate")
	fs.StringVar(&f.caKey, "ca-key", bootstrapCAKeyFile, "the Bootstrap CA's key, age-encrypted as bootstrap-ca new writes it, or a PEM key")
	fs.StringArrayVar(&f.identities, "identity", nil, "age identity file that decrypts --ca-key: age keys, one per line, or an SSH private key; may be repeated (default ~/.config/chalkos/age.key, ~/.ssh/id_ed25519 and ~/.ssh/id_rsa, those that exist)")
	fs.StringVar(&f.name, "name", "", "the client's common name, such as prod-installer (required)")
	fs.StringVar(&f.out, "out", "", "new file to write the certificate and its key to, which a Cluster's spec.bootstrapClients or chalkctl --bootstrap-client names (required)")
	fs.DurationVar(&f.ttl, "ttl", bootstrapClientValidity, "how long the certificate is valid; never beyond the CA")
	return cmd
}

func bootstrapCAClient(stdout, stderr io.Writer, f bootstrapClientFlags) error {
	switch {
	case f.name == "":
		return cli.Usagef("bootstrap-ca client needs --name, the client's common name")
	case f.out == "":
		return cli.Usagef("bootstrap-ca client needs --out, the file to write")
	case f.ttl <= 0:
		return cli.Usagef("--ttl must be positive")
	}
	if _, err := os.Stat(f.out); err == nil {
		return fmt.Errorf("%s exists", f.out)
	}
	certPEM, err := os.ReadFile(f.ca)
	if err != nil {
		return err
	}
	key, err := readCAKey(stderr, f.caKey, f.identities)
	if err != nil {
		return err
	}
	ca := pki.CertKey{Certificate: string(certPEM), Key: string(key)}
	caCert, _, err := ca.Parse()
	if err != nil {
		return fmt.Errorf("%s and %s: %w", f.ca, f.caKey, err)
	}
	// chalkd accepts a client of a Bootstrap CA as an admin, which needs the role in the
	// certificate, as chalkctl's admin certificate has it.
	client, err := pki.IssueClient(ca, f.name, pki.RoleAdmin, f.ttl, time.Now())
	if err != nil {
		return err
	}
	if err := atomicfile.WriteNew(f.out, []byte(client.Certificate+client.Key), 0o600); err != nil {
		return err
	}
	leaf, err := pki.ParseCertificate([]byte(client.Certificate))
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %s: bootstrap client %s of %s, expires %s\n", f.out, f.name, caCert.Subject.CommonName, expiry(leaf))
	return nil
}

// readCAKey reads the CA key at path: decrypted with the identities when age encrypted it, as is.
func readCAKey(stderr io.Writer, path string, identities []string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if format, err := clustersecrets.DetectFormat(data); err != nil || format == clustersecrets.FormatJSON {
		return data, nil
	}
	key, err := clustersecrets.DecryptAge(data, func() ([]age.Identity, error) { return ageIdentities(stderr, identities) })
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return key, nil
}

// ageIdentities parses the identity files, which must all load, or else the default ones that
// exist and load.
func ageIdentities(stderr io.Writer, files []string) ([]age.Identity, error) {
	named := len(files) > 0
	if !named {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		for _, f := range clustersecrets.DefaultIdentityFiles(home) {
			if _, err := os.Stat(f); err == nil {
				files = append(files, f)
			}
		}
	}
	var ids []age.Identity
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err == nil {
			var parsed []age.Identity
			parsed, err = clustersecrets.ParseIdentities(data, pluginUI(stderr), passphrase(f), func() ([]byte, error) { return os.ReadFile(f + ".pub") })
			ids = append(ids, parsed...)
		}
		switch {
		case err != nil && named:
			return nil, fmt.Errorf("identity %s: %w", f, err)
		case err != nil:
			fmt.Fprintf(stderr, "chalkbuild: warning: skipping identity %s: %v\n", f, err)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("no usable age identity was found; pass --identity")
	}
	return ids, nil
}

func ageRecipients(stderr io.Writer, recipients []string) ([]age.Recipient, error) {
	parsed := make([]age.Recipient, 0, len(recipients))
	for _, r := range recipients {
		rec, err := clustersecrets.ParseRecipient(r, pluginUI(stderr))
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, rec)
	}
	return parsed, nil
}

func pluginUI(stderr io.Writer) *plugin.ClientUI {
	return plugin.NewTerminalUI(func(format string, v ...any) {
		fmt.Fprintf(stderr, "chalkbuild: "+format+"\n", v...)
	}, func(format string, v ...any) {
		fmt.Fprintf(stderr, "chalkbuild: warning: "+format+"\n", v...)
	})
}

// passphrase asks for the passphrase of the SSH key file on the terminal.
func passphrase(file string) clustersecrets.SSHPassphrase {
	return func() ([]byte, error) {
		tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			return nil, fmt.Errorf("%s is encrypted and there is no terminal to ask for its passphrase", file)
		}
		defer tty.Close()
		fmt.Fprintf(tty, "Passphrase for %s: ", file)
		defer fmt.Fprintln(tty)
		return term.ReadPassword(int(tty.Fd()))
	}
}

// expiry is the day a certificate expires.
func expiry(cert *x509.Certificate) string {
	return cert.NotAfter.UTC().Format(time.DateOnly)
}

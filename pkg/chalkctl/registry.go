package chalkctl

import (
	"cmp"
	"context"
	"crypto/tls"
	"os"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
)

// registryReader is who chalkctl reads images in registries as for cmd: the default keychain, and
// the cluster CAs and certificate of the credentials the command dials nodes with, the secrets
// file's or a client file's. A command that dials no node, such as validate, takes those of the
// client file $CHALKOSCONFIG or the default path names, when there is one, and never reads a
// secrets file for a read. Without credentials, or when they do not load, it reads with the
// keychain alone, and the error says why.
func (a *app) registryReader(ctx context.Context, cmd *cobra.Command) (ociimage.Reader, error) {
	r := ociimage.Reader{Keychain: authn.DefaultKeychain}
	s, config, ok := a.credentialFlags(cmd)
	if !ok {
		return r, nil
	}
	creds, err := a.loadCredentials(ctx, s, config)
	if err != nil {
		return r, err
	}
	roots, err := creds.roots()
	if err != nil {
		return r, err
	}
	cert := creds.cert
	r.ClusterCAs = roots
	r.Certificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return cert, nil }
	return r, nil
}

// credentialFlags are what loadCredentials takes for cmd: its --secrets, --identity, --file,
// --cluster and --config flags; for a command without --secrets and --config, the client file
// $CHALKOSCONFIG or the default path names. ok is false for such a command without a client file.
func (a *app) credentialFlags(cmd *cobra.Command) (s flavor.SecretsFlags, config string, ok bool) {
	flags := cmd.Flags()
	value := func(name string) string {
		if f := flags.Lookup(name); f != nil {
			return f.Value.String()
		}
		return ""
	}
	if flags.Lookup("file") != nil {
		s.Cluster = &flavor.ClusterFlags{File: value("file"), Cluster: value("cluster")}
	}
	if flags.Lookup("secrets") == nil && flags.Lookup("config") == nil {
		config = cmp.Or(os.Getenv("CHALKOSCONFIG"), defaultConfigPath(a.home))
		if _, err := os.Stat(config); err != nil {
			return s, "", false
		}
		return s, config, true
	}
	s.Path = value("secrets")
	if flags.Lookup("identity") != nil {
		s.Identities, _ = flags.GetStringArray("identity")
	}
	return s, value("config"), true
}

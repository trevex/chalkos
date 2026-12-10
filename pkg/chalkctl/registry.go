package chalkctl

import (
	"context"
	"crypto/tls"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
)

// registryReader is who chalkctl reads images in registries as for cmd: the default keychain, and
// the cluster CAs and certificate of the credentials the command dials nodes with, the secrets
// file's or a client file's. A command that dials no node, such as validate, takes the client file
// of the contexts, as contextCredentials picks it, when there is one, and never reads a secrets
// file for a read. Without credentials, or when they do not load, it reads with the keychain
// alone, and the error says why.
func (a *app) registryReader(ctx context.Context, cmd *cobra.Command) (ociimage.Reader, error) {
	r := ociimage.Reader{Keychain: authn.DefaultKeychain}
	s, client, ok, err := a.credentialFlags(ctx, cmd)
	if !ok || err != nil {
		return r, err
	}
	creds, err := a.loadCredentials(ctx, s, client)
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
// --cluster and --client flags; for a command without --secrets and --client, the client file of
// the contexts for the cluster it runs on. ok is false for such a command without one.
func (a *app) credentialFlags(ctx context.Context, cmd *cobra.Command) (s flavor.SecretsFlags, client string, ok bool, err error) {
	flags := cmd.Flags()
	f := clusterFlagsOf(cmd)
	if flags.Lookup("file") != nil {
		s.Cluster = &f
	}
	if flags.Lookup("secrets") == nil && flags.Lookup("client") == nil {
		sel, err := a.selectionOf(ctx, cmd)
		if err != nil {
			return s, "", false, err
		}
		chosen := f.Cluster
		if flags.Lookup("file") != nil {
			if c, _ := a.chosenCluster(ctx, f); c != nil {
				chosen = c.Name()
			}
		}
		name, client, _, err := a.contextCredentials(sel, f, chosen, clientOnly)
		a.clientContext = name
		return s, client, client != "" && err == nil, err
	}
	s.Path = lookupValue(flags.Lookup("secrets"))
	if flags.Lookup("identity") != nil {
		s.Identities, _ = flags.GetStringArray("identity")
	}
	return s, lookupValue(flags.Lookup("client")), true, nil
}

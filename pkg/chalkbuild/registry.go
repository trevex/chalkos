package chalkbuild

import (
	"context"
	"crypto/tls"
	"fmt"
	"os"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/clientfile"
	"github.com/chalkos-dev/chalkos/pkg/imagepull"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// Registry is how chalkbuild, and chalklab with it, reach a registry on the operator's machine:
// with the credentials of docker's config and its credential helpers, over plain HTTP for a
// registry on a loopback or private address, and with the trust and the client certificate its
// flags name. It never reads a cluster's Mirror or Registry documents, which say how the nodes
// pull.
type Registry struct {
	// CA is a PEM file of the CA certificates that verify the registry, in place of the system's
	// roots; empty is the system's roots.
	CA string
	// ClientFile is a client file, as chalkctl client new writes it, whose certificate and key are
	// presented when the registry asks for a client certificate; empty presents none.
	ClientFile string
}

// AddFlags adds --ca and --client-file, which set r, to fs.
func (r *Registry) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&r.CA, "ca", "", "PEM file of the CA certificates that verify the registry, in place of the system's roots")
	fs.StringVar(&r.ClientFile, "client-file", "", "client file, as chalkctl client new writes it, whose certificate is presented to a registry that asks for one")
}

// Source is the source of ref: its registry, with the credentials of docker's config, reached
// over plain HTTP where ociimage.KeychainSource is, verified by r's CA and presented r's client
// certificate.
func (r Registry) Source(ref string) (ociimage.Source, error) {
	src, err := ociimage.KeychainSource(ref)
	if err != nil {
		return ociimage.Source{}, err
	}
	if r.CA != "" {
		data, err := os.ReadFile(r.CA)
		if err != nil {
			return ociimage.Source{}, fmt.Errorf("--ca: %w", err)
		}
		if src.RootCAs, err = pki.BundlePool(string(data)); err != nil {
			return ociimage.Source{}, fmt.Errorf("--ca %s: %w", r.CA, err)
		}
	}
	if r.ClientFile != "" {
		c, err := clientfile.Read(r.ClientFile)
		if err != nil {
			return ociimage.Source{}, fmt.Errorf("--client-file: %w", err)
		}
		cert, err := c.TLSCertificate()
		if err != nil {
			return ociimage.Source{}, fmt.Errorf("--client-file %s: %w", r.ClientFile, err)
		}
		src.Certificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return cert, nil }
	}
	return src, nil
}

// Sources is Source as the one source of ref, as fleet.Options.Sources takes it.
func (r Registry) Sources(ref string) ([]ociimage.Source, error) {
	src, err := r.Source(ref)
	if err != nil {
		return nil, err
	}
	return []ociimage.Source{src}, nil
}

// Pull pulls the image ref names, by tag or by digest, into dir: as an image directory, or with
// layout as the OCI layout the registry serves, as imagepull.Directory and imagepull.Layout do.
func (r Registry) Pull(ctx context.Context, ref, dir string, layout bool) (imagepull.Pulled, error) {
	src, err := r.Source(ref)
	if err != nil {
		return imagepull.Pulled{}, err
	}
	if layout {
		return imagepull.Layout(ctx, ref, dir, src)
	}
	return imagepull.Directory(ctx, ref, dir, src)
}

// Push pushes img to ref and returns the reference of its manifest by digest.
func (r Registry) Push(ctx context.Context, img v1.Image, ref string) (string, error) {
	src, err := r.Source(ref)
	if err != nil {
		return "", err
	}
	return ociimage.Push(ctx, img, ref, src)
}

package chalkd

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/google/go-containerregistry/pkg/name"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkd/rpc"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/config/slot"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/upgrade"
)

// pullParts returns the stream of the store, hash tree and UKI of the image h describes, pulled
// from ref. newPull pulls it through the Mirror with the Registry documents of the config text
// delivers, or of the pending or the running config when text is empty, as registryDocuments
// chooses, as the node reads registries now (registryReader). A pull that cannot start is the
// request's fault, as is config text that does not parse; a failure to read the pending or the
// running config, or the cluster CAs, is the node's.
func (s *Server) pullParts(ctx context.Context, ref string, h upgrade.Header, text string) (*ociimage.Pull, error) {
	docs, err := s.registryDocuments(ref, text)
	if err != nil {
		return nil, err
	}
	reader, err := s.registryReader()
	if err != nil {
		return nil, err
	}
	pull, err := newPull(ctx, ref, h, docs, reader)
	if err != nil {
		return nil, rpc.Errorf(connect.CodeInvalidArgument, "%w", err)
	}
	return pull, nil
}

// newPull is the stream of the store, hash tree, UKI and, when h names one, boot loader of the
// image h describes, pulled from ref through the Mirror of ref's registry and with the Registry
// documents among docs, as ociimage.RegistrySources gives them for reader. Nothing is fetched
// until the stream or its contract is read.
func newPull(ctx context.Context, ref string, h upgrade.Header, docs []config.Document, reader ociimage.Reader) (*ociimage.Pull, error) {
	if _, err := name.NewDigest(ref, name.StrictValidation); err != nil {
		return nil, fmt.Errorf("%q is no image reference by digest, repository@sha256:…: %w", ref, err)
	}
	regs, err := config.RegistriesOf(docs, config.Documents(docs).Secrets().Lookup)
	if err != nil {
		return nil, fmt.Errorf("pull %s: the Registry and Mirror documents: %w", ref, err)
	}
	sources, err := ociimage.RegistrySources(ref, regs, reader)
	if err != nil {
		return nil, fmt.Errorf("pull %s: %w", ref, err)
	}
	want := ociimage.Header{
		ImageID: h.ImageID, RootHash: hex.EncodeToString(h.RootHash), Architecture: h.Architecture, Platform: h.Platform,
		Revision: h.Provenance.Revision, Tag: h.Provenance.Tag,
	}
	parts := []ociimage.Part{
		{MediaType: ociimage.StoreType, Part: h.Store},
		{MediaType: ociimage.HashTreeType, Part: h.Verity},
		{MediaType: ociimage.UKIType, Part: h.UKI},
	}
	if h.BootLoader.Size > 0 {
		parts = append(parts, ociimage.Part{MediaType: ociimage.BootLoaderType, Part: h.BootLoader})
	}
	return ociimage.NewPull(ctx, ref, sources, want, parts)
}

// registryDocuments returns the config whose Mirror and Registry documents direct the pull of
// ref: the config text delivers, or else the pending config, or else the running config as it
// was delivered, in the order upgradeConfig chooses the image's config. A pending config may name
// the registry the image comes from, and the image boots with what it names.
func (s *Server) registryDocuments(ref, text string) ([]config.Document, error) {
	if text != "" {
		docs, err := config.Parse(strings.NewReader(text))
		if err != nil {
			return nil, rpc.Errorf(connect.CodeInvalidArgument, "pull %s: parse the config: %w", ref, err)
		}
		return docs, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pending, held, err := slot.Read(slot.Pending(s.Loader.Slots))
	if err != nil {
		return nil, fmt.Errorf("pull %s: read the pending config: %w", ref, err)
	}
	if held {
		// chalkd has only parsed the pending config, which an admin stored; the image checks it
		// right after the pull, before it becomes the next boot.
		return pending.Delivered, nil
	}
	_, running, _, err := s.runningSlot()
	if err != nil {
		return nil, fmt.Errorf("pull %s: %w", ref, err)
	}
	return running.Delivered, nil
}

// registryReader is the node as a reader of registries: no keychain, as chalkd authenticates with
// Registry documents alone, the cluster CAs it trusts now, during a rotation old and new, and its
// node certificate, the current one at each handshake, so a renewal during a pull is fine. A node
// without cluster CAs verifies a Registry with ca: cluster by none.
func (s *Server) registryReader() (ociimage.Reader, error) {
	var r ociimage.Reader
	if cas := s.clusterCAs(); strings.TrimSpace(cas) != "" {
		pool, err := pki.BundlePool(cas)
		if err != nil {
			return ociimage.Reader{}, fmt.Errorf("the cluster CAs: %w", err)
		}
		r.ClusterCAs = pool
	}
	if s.Certificate != nil {
		r.Certificate = s.Certificate.GetClientCertificate
	}
	return r, nil
}

// installReader is the node of an install as a reader: the cluster CAs of h's trust bundle and h's
// node certificate and key, as a node in maintenance mode holds no others. The pull comes before
// the install checks them, so they are used as they are: CAs that do not parse verify nothing, and
// a key that does not match fails the handshake of a host that asks for the certificate.
func installReader(h *nodev1.InstallHeader) ociimage.Reader {
	var r ociimage.Reader
	if pool, err := pki.BundlePool(string(h.GetTrust().GetClusterCa())); err == nil {
		r.ClusterCAs = pool
	}
	r.Certificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		cert, err := tls.X509KeyPair(h.GetNodeCertificate(), h.GetNodeKey())
		if err != nil {
			return nil, fmt.Errorf("the install's node certificate: %w", err)
		}
		return &cert, nil
	}
	return r
}

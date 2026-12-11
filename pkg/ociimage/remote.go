package ociimage

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// ParseReference parses a reference to an image in a registry, which must name its registry and
// a tag or a digest, such as ghcr.io/example/node-metal:v1.
func ParseReference(ref string) (name.Reference, error) {
	r, err := name.ParseReference(ref, name.StrictValidation)
	if err != nil {
		return nil, fmt.Errorf("%q is no image reference with a registry and a tag or digest: %w", ref, err)
	}
	return r, nil
}

// KeychainSource is the registry ref names, with the credentials of the default keychain, which
// it reaches over plain HTTP where go-containerregistry does: at localhost:<port>, *.localhost,
// 127.0.0.1, ::1 and RFC 1918 addresses, each with an optional port, after HTTPS fails. Any
// other registry it reaches over HTTPS alone.
func KeychainSource(ref string) (Source, error) {
	r, err := ParseReference(ref)
	if err != nil {
		return Source{}, err
	}
	auth, err := authn.DefaultKeychain.Resolve(r.Context())
	if err != nil {
		return Source{}, fmt.Errorf("the credentials of %s: %w", r.Context().RegistryStr(), err)
	}
	return Source{Auth: auth, Insecure: r.Context().Scheme() == "http"}, nil
}

// Push pushes a chalkos image to ref through src, which names no endpoint, and returns the
// reference of its manifest by digest, repository@sha256:….
func Push(ctx context.Context, img v1.Image, ref string, src Source) (string, error) {
	r, err := ParseReference(ref)
	if err != nil {
		return "", err
	}
	if src.Endpoint != "" {
		return "", fmt.Errorf("push %s: a push goes to the registry the reference names, not to the mirror %s", ref, src.Endpoint)
	}
	s, err := newSource(r, src)
	if err != nil {
		return "", err
	}
	p, err := remote.NewPusher(s.opts...)
	if err != nil {
		return "", err
	}
	if err := p.Push(ctx, s.ref, img); err != nil {
		return "", fmt.Errorf("push %s: %w", ref, err)
	}
	d, err := img.Digest()
	if err != nil {
		return "", err
	}
	return r.Context().Digest(d.String()).String(), nil
}

// Remote is r as src reaches it, and the go-containerregistry options that reach it with src's
// credentials, trust and client certificate, to read or write any image or index there, as
// chalkbuild copy does.
func Remote(r name.Reference, src Source) (name.Reference, []remote.Option, error) {
	s, err := newSource(r, src)
	if err != nil {
		return nil, nil, err
	}
	return s.ref, s.opts, nil
}

// Artifact is a chalkos image in a registry, pinned to its manifest's digest: its header, its
// contract and the contract's metadata.json.
type Artifact struct {
	// Reference is the image's repository and manifest digest, repository@sha256:….
	Reference string
	Header    Header
	Contract  Contract
	Metadata  schema.Metadata
	// Manifest is the image's manifest, whose layers' descriptors Descriptor finds.
	Manifest v1.Manifest
}

// Descriptor is the descriptor of the artifact's layer of the media type: its digest and size.
func (a *Artifact) Descriptor(mediaType types.MediaType) (v1.Descriptor, error) {
	return find(&a.Manifest, mediaType)
}

// Read resolves ref, by tag or by digest, to its manifest's digest and reads the header and the
// contract layer of the chalkos image there, from the first of sources that serves them. A source
// that cannot be reached, answers 401, 403, 404, 429 or 5xx, or gives no answer within
// sourceTimeout is passed over, as Pull passes over one, and the error of the last names each one
// passed over. No sources is KeychainSource's. The artifact's Reference names ref's own
// repository, never a mirror's. Read refuses an index, an image of another artifact type, and a
// contract whose metadata.json describes another image than the header.
func Read(ctx context.Context, ref string, sources []Source) (*Artifact, error) {
	r, err := ParseReference(ref)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		s, err := KeychainSource(ref)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ref, err)
		}
		sources = []Source{s}
	}
	var passed []string
	for i, s := range sources {
		src, err := newSource(r, s)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ref, err)
		}
		sctx, cancel := context.WithTimeout(ctx, sourceTimeout)
		a, err := readFrom(sctx, r, src)
		timedOut := err != nil && sctx.Err() != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded)
		cancel()
		if err == nil {
			return a, nil
		}
		if timedOut {
			err = fmt.Errorf("no answer from %s within %v: %w", src.name, sourceTimeout, err)
		}
		if i == len(sources)-1 || ctx.Err() != nil || !(timedOut || passable(err)) {
			return nil, after(err, passed)
		}
		passed = append(passed, passedOver(src, err))
	}
	return nil, fmt.Errorf("%s: no source to read from", ref)
}

// readFrom reads the artifact r names from one source. The errors of the registry's answers name
// their URL, and the others r.
func readFrom(ctx context.Context, r name.Reference, src source) (*Artifact, error) {
	desc, err := src.puller.Get(ctx, src.ref)
	if err != nil {
		return nil, err
	}
	a, err := artifactOf(r, desc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", r, err)
	}
	return a, nil
}

// artifactOf is the chalkos image desc describes, under r's repository.
func artifactOf(r name.Reference, desc *remote.Descriptor) (*Artifact, error) {
	img, err := imageOf(desc)
	if err != nil {
		return nil, err
	}
	a := &Artifact{Reference: r.Context().Digest(desc.Digest.String()).String()}
	if a.Header, err = ReadHeader(img); err != nil {
		return nil, err
	}
	if a.Contract, a.Metadata, err = contractOf(img, a.Header); err != nil {
		return nil, err
	}
	m, err := img.Manifest()
	if err != nil {
		return nil, err
	}
	a.Manifest = *m
	return a, nil
}

// Image is the image a reference by digest names, as the registry serves it, read through src.
// go-containerregistry checks its manifest against the digest once it fetches it.
func Image(ctx context.Context, ref string, src Source) (v1.Image, error) {
	d, err := name.NewDigest(ref, name.StrictValidation)
	if err != nil {
		return nil, fmt.Errorf("%q is no image reference by digest, repository@sha256:…: %w", ref, err)
	}
	s, err := newSource(d, src)
	if err != nil {
		return nil, err
	}
	desc, err := s.puller.Get(ctx, s.ref)
	if err != nil {
		return nil, err
	}
	return imageOf(desc)
}

// imageOf is the image a descriptor names, refusing an index.
func imageOf(desc *remote.Descriptor) (v1.Image, error) {
	if !desc.MediaType.IsImage() {
		return nil, fmt.Errorf("it is a %s, not an image manifest; a chalkos image is one manifest", desc.MediaType)
	}
	return desc.Image()
}

// contractOf reads img's contract layer and refuses one whose metadata.json describes another
// image than h.
func contractOf(img v1.Image, h Header) (Contract, schema.Metadata, error) {
	c, err := ReadContract(img)
	if err != nil {
		return Contract{}, schema.Metadata{}, err
	}
	md, err := schema.ParseMetadata(c.Metadata)
	if err == nil {
		err = describes(md, h)
	}
	if err != nil {
		return Contract{}, schema.Metadata{}, fmt.Errorf("the contract layer's %w", err)
	}
	return c, md, nil
}

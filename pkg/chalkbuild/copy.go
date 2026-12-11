package chalkbuild

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
)

// The annotations of an image's entry in a copy directory's index.json: the name it was copied
// by, as containerd's image import reads it, and the tag alone, as the OCI image layout defines
// it.
const (
	nameAnnotation = "io.containerd.image.name"
	tagAnnotation  = "org.opencontainers.image.ref.name"
)

// copier copies images from a directory or their registries to directories and registries.
type copier struct {
	reg       Registry
	from      string
	to        []string
	allowTags bool
	stdout    io.Writer
	stderr    io.Writer
}

func copyCommand() *cobra.Command {
	var c copier
	var refsFile string
	cmd := &cobra.Command{
		Use:     "copy --to <dir or registry> [--from <dir>] [<reference>...]",
		Short:   "Copy container images by digest between registries and a directory",
		Long:    copyLong,
		Example: copyExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			refs, err := readRefs(cmd.InOrStdin(), refsFile, args)
			if err != nil {
				return err
			}
			c.stdout, c.stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
			return c.run(cmd.Context(), refs)
		},
	}
	cmd.Flags().StringArrayVar(&c.to, "to", nil, "directory or registry host to copy to; repeat it for several")
	cmd.Flags().StringVar(&c.from, "from", "", "directory to copy from, as copy writes it, in place of the references' registries")
	cmd.Flags().StringVar(&refsFile, "refs", "", "file of references to copy, one per line, or - for standard input")
	cmd.Flags().BoolVar(&c.allowTags, "allow-tags", false, "copy a reference without a digest, as the digest its tag names now")
	c.reg.AddFlags(cmd.Flags())
	_ = cmd.MarkFlagRequired("to")
	return cmd
}

// readRefs is the references of the file, or of stdin for -, one per line, skipping blank lines
// and comments, followed by args.
func readRefs(stdin io.Reader, file string, args []string) ([]string, error) {
	var refs []string
	if file != "" {
		r := stdin
		if file != "-" {
			f, err := os.Open(file)
			if err != nil {
				return nil, fmt.Errorf("--refs: %w", err)
			}
			defer f.Close()
			r = f
		}
		s := bufio.NewScanner(r)
		for s.Scan() {
			if line := strings.TrimSpace(s.Text()); line != "" && !strings.HasPrefix(line, "#") {
				refs = append(refs, line)
			}
		}
		if err := s.Err(); err != nil {
			return nil, fmt.Errorf("--refs: %w", err)
		}
	}
	refs = append(refs, args...)
	if len(refs) == 0 {
		return nil, cli.Usagef("no reference to copy: name one, or a file of them with --refs")
	}
	return refs, nil
}

// imageRef is a reference as copy takes it: a repository with a tag, a digest or both.
type imageRef struct {
	repo   name.Repository
	tag    string
	digest string
}

func parseImageRef(s string) (imageRef, error) {
	base, digest, _ := strings.Cut(s, "@")
	var tag string
	if i := strings.LastIndex(base, ":"); i > strings.LastIndex(base, "/") {
		base, tag = base[:i], base[i+1:]
	}
	repo, err := name.NewRepository(base, name.StrictValidation)
	if err == nil && tag != "" {
		_, err = name.NewTag(base+":"+tag, name.StrictValidation)
	}
	if err == nil && digest != "" {
		_, err = name.NewDigest(base+"@"+digest, name.StrictValidation)
	}
	if err == nil && tag == "" && digest == "" {
		err = errors.New("it names no tag or digest")
	}
	if err != nil {
		return imageRef{}, fmt.Errorf("%q is no image reference: %w", s, err)
	}
	return imageRef{repo: repo, tag: tag, digest: digest}, nil
}

// path is the registry and repository, with Docker Hub as docker.io, as a cluster registry and
// containerd name it.
func (r imageRef) path() string {
	reg := r.repo.RegistryStr()
	if reg == name.DefaultRegistry {
		reg = "docker.io"
	}
	return reg + "/" + r.repo.RepositoryStr()
}

// name is the path and the tag, if r has one.
func (r imageRef) name() string {
	if r.tag == "" {
		return r.path()
	}
	return r.path() + ":" + r.tag
}

func (r imageRef) String() string {
	if r.digest == "" {
		return r.name()
	}
	return r.name() + "@" + r.digest
}

// ref is r on its own registry, by tag where it has one, else by digest.
func (r imageRef) ref() name.Reference {
	if r.tag != "" {
		return r.repo.Tag(r.tag)
	}
	return r.repo.Digest(r.digest)
}

// on is r below the registry host, by tag where it has one, else by digest.
func (r imageRef) on(host string) (name.Reference, error) {
	if strings.Contains(r.repo.RegistryStr(), ":") {
		return nil, fmt.Errorf("%s names its registry with a port, which no repository below another registry may", r)
	}
	if r.tag != "" {
		return name.NewTag(host+"/"+r.path()+":"+r.tag, name.StrictValidation)
	}
	return name.NewDigest(host+"/"+r.path()+"@"+r.digest, name.StrictValidation)
}

// image is an image or an index, as copy reads it from a registry or a directory.
type image struct {
	desc  v1.Descriptor
	index v1.ImageIndex
	img   v1.Image
}

func (c copier) run(ctx context.Context, refs []string) error {
	var src v1.ImageIndex
	if c.from != "" {
		p, err := layout.FromPath(c.from)
		if err == nil {
			src, err = p.ImageIndex()
		}
		if err != nil {
			return fmt.Errorf("--from %s is no directory copy wrote: %w", c.from, err)
		}
	}
	failed := 0
	// fail counts the copies an error fails and prints it.
	fail := func(copies int, format string, args ...any) {
		failed += copies
		fmt.Fprintf(c.stderr, format+"\n", args...)
	}
	for _, s := range refs {
		r, err := parseImageRef(s)
		if err != nil {
			fail(len(c.to), "%v", err)
			continue
		}
		if r.digest == "" && !c.allowTags {
			fail(len(c.to), "%s names no digest; pin it as %s@sha256:<digest>, or give --allow-tags to copy what the tag names now", s, s)
			continue
		}
		var m image
		if src != nil {
			m, err = fromDir(src, r)
		} else {
			m, err = fromRegistry(ctx, r)
		}
		if err != nil {
			fail(len(c.to), "read %s: %v", r, err)
			continue
		}
		if r.digest == "" {
			r.digest = m.desc.Digest.String()
			fmt.Fprintf(c.stdout, "resolved %s to %s\n", s, r)
		}
		for _, to := range c.to {
			present, err := c.copyTo(ctx, to, r, m)
			switch {
			case err != nil:
				fail(1, "copy %s to %s: %v", r, to, err)
			case present:
				fmt.Fprintf(c.stdout, "%s holds %s already\n", to, r)
			default:
				fmt.Fprintf(c.stdout, "copied %s to %s\n", r, to)
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d copies failed", failed, len(refs)*len(c.to))
	}
	return nil
}

// fromRegistry reads the image or index r names from its registry, with the credentials of
// docker's config.
func fromRegistry(ctx context.Context, r imageRef) (image, error) {
	// A reference with a tag and a digest is read by its digest.
	ref := r.ref()
	if r.digest != "" {
		ref = r.repo.Digest(r.digest)
	}
	s, err := ociimage.KeychainSource(ref.String())
	if err != nil {
		return image{}, err
	}
	ref, opts, err := ociimage.Remote(ref, s)
	if err != nil {
		return image{}, err
	}
	desc, err := remote.Get(ref, append(opts, remote.WithContext(ctx))...)
	if err != nil {
		return image{}, err
	}
	m := image{desc: desc.Descriptor}
	switch {
	case desc.MediaType.IsIndex():
		m.index, err = desc.ImageIndex()
	case desc.MediaType.IsImage():
		m.img, err = desc.Image()
	default:
		err = fmt.Errorf("it is a %s, neither an image nor an index", desc.MediaType)
	}
	return m, err
}

// fromDir finds the image or index r names in the index of a copy directory: by its digest, or by
// its name for a reference by tag alone.
func fromDir(src v1.ImageIndex, r imageRef) (image, error) {
	im, err := src.IndexManifest()
	if err != nil {
		return image{}, err
	}
	for _, d := range im.Manifests {
		if r.digest != "" && d.Digest.String() != r.digest || r.digest == "" && d.Annotations[nameAnnotation] != r.name() {
			continue
		}
		m := image{desc: d}
		switch {
		case d.MediaType.IsIndex():
			m.index, err = src.ImageIndex(d.Digest)
		case d.MediaType.IsImage():
			m.img, err = src.Image(d.Digest)
		default:
			err = fmt.Errorf("it is a %s, neither an image nor an index", d.MediaType)
		}
		return m, err
	}
	return image{}, errors.New("the directory does not hold it")
}

// copyTo copies m, which r names, to the directory or registry to, and reports whether it was
// there already.
func (c copier) copyTo(ctx context.Context, to string, r imageRef, m image) (bool, error) {
	if !isRegistry(to) {
		return toDir(to, r, m)
	}
	dest, err := r.on(to)
	if err != nil {
		return false, err
	}
	s, err := c.reg.Source(dest.String())
	if err != nil {
		return false, err
	}
	dest, opts, err := ociimage.Remote(dest, s)
	if err != nil {
		return false, err
	}
	opts = append(opts, remote.WithContext(ctx))
	if d, err := remote.Head(dest, opts...); err == nil && d.Digest == m.desc.Digest {
		return true, nil
	} else if err != nil {
		if te, ok := errors.AsType[*transport.Error](err); !ok || te.StatusCode != 404 {
			return false, err
		}
	}
	if m.index != nil {
		return false, remote.WriteIndex(dest, m.index, opts...)
	}
	return false, remote.Write(dest, m.img, opts...)
}

// isRegistry reports whether a --to names a registry host, with a port, a dot or as localhost,
// and no slash, rather than a directory.
func isRegistry(to string) bool {
	if strings.Contains(to, "/") {
		return false
	}
	if _, err := name.NewRegistry(to, name.StrictValidation); err != nil {
		return false
	}
	return strings.ContainsAny(to, ":.") || to == "localhost"
}

// toDir writes m into the OCI image layout dir, creating it, with its manifests as the source
// serves them and its blobs each checked against its digest, then adds its entry to the layout's
// index, named by r. It reports whether the index had the entry already.
func toDir(dir string, r imageRef, m image) (bool, error) {
	p, err := layout.FromPath(dir)
	if err != nil {
		if entries, rerr := os.ReadDir(dir); rerr == nil && len(entries) > 0 {
			return false, fmt.Errorf("%s holds files but no OCI image layout", dir)
		}
		if p, err = layout.Write(dir, empty.Index); err != nil {
			return false, err
		}
	}
	idx, err := p.ImageIndex()
	if err != nil {
		return false, err
	}
	im, err := idx.IndexManifest()
	if err != nil {
		return false, err
	}
	for _, d := range im.Manifests {
		if d.Digest == m.desc.Digest && d.Annotations[nameAnnotation] == r.name() {
			return true, nil
		}
	}
	if m.index != nil {
		err = writeIndex(dir, m.index)
	} else {
		err = writeImage(dir, m.img)
	}
	if err != nil {
		return false, err
	}
	desc := v1.Descriptor{MediaType: m.desc.MediaType, Digest: m.desc.Digest, Size: m.desc.Size, Annotations: map[string]string{nameAnnotation: r.name()}}
	if r.tag != "" {
		desc.Annotations[tagAnnotation] = r.tag
	}
	return false, p.AppendDescriptor(desc)
}

// writeIndex writes an index's children, then the index's manifest, into the layout dir.
func writeIndex(dir string, idx v1.ImageIndex) error {
	im, err := idx.IndexManifest()
	if err != nil {
		return err
	}
	for _, d := range im.Manifests {
		switch {
		case d.MediaType.IsIndex():
			child, err := idx.ImageIndex(d.Digest)
			if err == nil {
				err = writeIndex(dir, child)
			}
			if err != nil {
				return err
			}
		case d.MediaType.IsImage():
			child, err := idx.Image(d.Digest)
			if err == nil {
				err = writeImage(dir, child)
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("the index holds a %s, neither an image nor an index", d.MediaType)
		}
	}
	return writeManifest(dir, idx)
}

// writeImage writes an image's layers, config and manifest into the layout dir. It leaves out the
// layers a registry need not hold, such as the foreign layers of Windows images, as a push does.
func writeImage(dir string, img v1.Image) error {
	m, err := img.Manifest()
	if err != nil {
		return err
	}
	for _, d := range m.Layers {
		if !d.MediaType.IsDistributable() {
			continue
		}
		l, err := img.LayerByDigest(d.Digest)
		if err != nil {
			return err
		}
		if err := writeBlob(dir, d.Digest, l.Compressed); err != nil {
			return err
		}
	}
	config, err := img.RawConfigFile()
	if err != nil {
		return err
	}
	if err := writeBlob(dir, m.Config.Digest, bytesOpener(config)); err != nil {
		return err
	}
	return writeManifest(dir, img)
}

// writeManifest writes a manifest's bytes, as the source serves them, into the layout dir.
func writeManifest(dir string, t interface {
	RawManifest() ([]byte, error)
	Digest() (v1.Hash, error)
}) error {
	raw, err := t.RawManifest()
	if err != nil {
		return err
	}
	d, err := t.Digest()
	if err != nil {
		return err
	}
	return writeBlob(dir, d, bytesOpener(raw))
}

func bytesOpener(b []byte) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }
}

// writeBlob writes the blob of digest d that open reads into the layout dir, unless the layout
// holds it already, through a temporary file it renames once the bytes match d.
func writeBlob(dir string, d v1.Hash, open func() (io.ReadCloser, error)) error {
	path := filepath.Join(dir, "blobs", d.Algorithm, d.Hex)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if d.Algorithm != "sha256" {
		return fmt.Errorf("blob %s: copy checks sha256 digests alone", d)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	rc, err := open()
	if err != nil {
		return err
	}
	defer rc.Close()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+d.Hex)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), rc)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("blob %s: %w", d, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != d.Hex {
		return fmt.Errorf("blob %s: its bytes have the digest sha256:%s", d, got)
	}
	return os.Rename(tmp.Name(), path)
}

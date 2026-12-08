// Package kube resolves the kubernetes:// sources of Secret documents from Kubernetes Secrets,
// such as the chalkos controller does for a cluster of fleet.chalkos.dev objects, and keeps a
// cluster's secrets store in a Secret. A source kubernetes://<secret>/<key> names the key of a
// Secret in the cluster's namespace.
//
// The store is the cluster's plaintext secrets file under the key secrets.json of a Secret of its
// namespace: the one the Cluster's spec.secrets.secretRef names, else <cluster>-secrets, which
// CreateStore makes. Every write moves the file's store version on and fails with
// ErrStoreConflict when the Secret changed since it was read.
package kube

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
)

// Scheme is the URI scheme of the sources the Resolver reads.
const Scheme = "kubernetes"

// ErrNoKey is Value's error for a Secret that holds no key the source names.
var ErrNoKey = errors.New("no key")

// providerPrefix is the scheme of a provider URI with its "://", as chalkctl reads it.
var providerPrefix = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://`)

// errSyntax is Value's error for a kubernetes:// source that is not kubernetes://<secret>/<key>.
var errSyntax = errors.New("a kubernetes:// source names a Secret and its key: kubernetes://<secret>/<key>")

// Resolver reads the kubernetes:// sources of Secret documents from the Secrets of one namespace.
// It reads each Secret once and is safe for concurrent use.
type Resolver struct {
	ctx       context.Context
	reader    client.Reader
	namespace string

	mu      sync.Mutex
	secrets map[string]*corev1.Secret
}

var _ secretsource.Resolver = (*Resolver)(nil)

// New is a Resolver that reads the Secrets of namespace, the cluster's, through r while ctx lasts.
func New(ctx context.Context, r client.Reader, namespace string) *Resolver {
	return &Resolver{ctx: ctx, reader: r, namespace: namespace}
}

// Value is the value of the key uri names, of a Secret of the Resolver's namespace. file is
// unused: a Secret's name means the same wherever it is written. An error of the read wraps the
// API server's, which apierrors.IsNotFound tells for a missing Secret; a missing key wraps
// ErrNoKey.
func (r *Resolver) Value(uri, _ string) (string, error) {
	name, key, err := parse(uri)
	if err != nil {
		return "", err
	}
	s, err := r.secret(name)
	if err != nil {
		return "", err
	}
	data, ok := s.Data[key]
	if !ok {
		return "", fmt.Errorf("Secret %s/%s has %w %q", r.namespace, name, ErrNoKey, key)
	}
	if !utf8.Valid(data) {
		return "", fmt.Errorf("the value of key %q of Secret %s/%s is not UTF-8 text", key, r.namespace, name)
	}
	return string(data), nil
}

// Placeholder is false: reading a Kubernetes Secret decrypts nothing.
func (*Resolver) Placeholder(string) bool { return false }

// secret reads the Secret name once.
func (r *Resolver) secret(name string) (*corev1.Secret, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.secrets[name]; ok {
		return s, nil
	}
	var s corev1.Secret
	if err := r.reader.Get(r.ctx, client.ObjectKey{Namespace: r.namespace, Name: name}, &s); err != nil {
		return nil, fmt.Errorf("read Secret %s/%s: %w", r.namespace, name, err)
	}
	if r.secrets == nil {
		r.secrets = make(map[string]*corev1.Secret)
	}
	r.secrets[name] = &s
	return &s, nil
}

// parse splits a source kubernetes://<secret>/<key> into the Secret's name and the key.
func parse(uri string) (name, key string, err error) {
	prefix := providerPrefix.FindString(uri)
	if prefix == "" {
		return "", "", errors.New("a Secret source must use a provider URI such as kubernetes://<secret>/<key>")
	}
	if scheme := strings.TrimSuffix(prefix, "://"); !strings.EqualFold(scheme, Scheme) {
		return "", "", fmt.Errorf("unknown secrets provider %q", strings.ToLower(scheme))
	}
	rest := uri[len(prefix):]
	name, key, ok := strings.Cut(rest, "/")
	if !ok || name == "" || key == "" || strings.ContainsAny(key, "/?#") || strings.ContainsAny(name, "?#") {
		return "", "", errSyntax
	}
	return name, key, nil
}

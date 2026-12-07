package kube_test

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource"
	"github.com/chalkos-dev/chalkos/pkg/sdk/secretsource/kube"
)

var _ secretsource.Resolver = (*kube.Resolver)(nil)

// reader holds the Secret bgp in the namespace fleet and the Secret other in another namespace,
// and counts the Gets it serves.
func reader(t *testing.T, gets *int) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "bgp", Namespace: "fleet"},
			Data:       map[string][]byte{"password": []byte("s3cret"), "binary": {0xff, 0xfe}},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "elsewhere"},
			Data:       map[string][]byte{"password": []byte("no")},
		},
	).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			*gets++
			return c.Get(ctx, key, obj, opts...)
		},
	}).Build()
}

// TestValueReadsTheKey reads a key of a Secret of the fleet's namespace, and reads the Secret
// once for every key of it.
func TestValueReadsTheKey(t *testing.T) {
	var gets int
	r := kube.New(t.Context(), reader(t, &gets), "fleet")
	for range 2 {
		got, err := r.Value("kubernetes://bgp/password", "MachineConfig/a")
		if err != nil || got != "s3cret" {
			t.Fatalf("Value = %q, %v", got, err)
		}
	}
	if gets != 1 {
		t.Errorf("read the Secret %d times, want once", gets)
	}
}

// TestValueErrors refuses what names no value, with errors that tell why.
func TestValueErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		uri  string
		want string
		is   func(error) bool
	}{
		"a missing Secret": {
			uri: "kubernetes://none/password", want: `read Secret fleet/none: secrets "none" not found`,
			is: apierrors.IsNotFound,
		},
		"a Secret of another namespace": {
			uri: "kubernetes://other/password", want: `read Secret fleet/other: secrets "other" not found`,
			is: apierrors.IsNotFound,
		},
		"a missing key": {
			uri: "kubernetes://bgp/none", want: `Secret fleet/bgp has no key "none"`,
			is: func(err error) bool { return errors.Is(err, kube.ErrNoKey) },
		},
		"a value not UTF-8": {
			uri: "kubernetes://bgp/binary", want: `the value of key "binary" of Secret fleet/bgp is not UTF-8 text`,
		},
		"another provider": {uri: "file://a.txt", want: `unknown secrets provider "file"`},
		"no provider URI": {
			uri: "password", want: "a Secret source must use a provider URI such as kubernetes://<secret>/<key>",
		},
		"a path with ://": {
			uri: "a/b://c", want: "a Secret source must use a provider URI such as kubernetes://<secret>/<key>",
		},
		"no key":       {uri: "kubernetes://bgp", want: "a kubernetes:// source names a Secret and its key: kubernetes://<secret>/<key>"},
		"an empty key": {uri: "kubernetes://bgp/", want: "a kubernetes:// source names a Secret and its key: kubernetes://<secret>/<key>"},
		"no Secret":    {uri: "kubernetes:///password", want: "a kubernetes:// source names a Secret and its key: kubernetes://<secret>/<key>"},
		"a path":       {uri: "kubernetes://bgp/a/b", want: "a kubernetes:// source names a Secret and its key: kubernetes://<secret>/<key>"},
		"a fragment":   {uri: "kubernetes://bgp/password#/x", want: "a kubernetes:// source names a Secret and its key: kubernetes://<secret>/<key>"},
		"a query":      {uri: "kubernetes://bgp/password?x", want: "a kubernetes:// source names a Secret and its key: kubernetes://<secret>/<key>"},
	} {
		t.Run(name, func(t *testing.T) {
			var gets int
			r := kube.New(t.Context(), reader(t, &gets), "fleet")
			got, err := r.Value(tc.uri, "")
			if err == nil || err.Error() != tc.want {
				t.Fatalf("Value = %q, %v; want the error %q", got, err, tc.want)
			}
			if tc.is != nil && !tc.is(err) {
				t.Errorf("the error %v does not wrap its cause", err)
			}
		})
	}
}

// TestValueTakesTheSchemeInAnyCase reads KUBERNETES:// as kubernetes://, as chalkctl reads its
// providers.
func TestValueTakesTheSchemeInAnyCase(t *testing.T) {
	var gets int
	r := kube.New(t.Context(), reader(t, &gets), "fleet")
	if got, err := r.Value("Kubernetes://bgp/password", ""); err != nil || got != "s3cret" {
		t.Fatalf("Value = %q, %v", got, err)
	}
}

// TestValueEndsWithTheContext reads nothing once the context of the resolver ends.
func TestValueEndsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			return ctx.Err()
		},
	}).Build()
	r := kube.New(ctx, c, "fleet")
	cancel()
	if _, err := r.Value("kubernetes://bgp/password", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("Value = %v, want context.Canceled", err)
	}
}

// TestPlaceholder takes no placeholder: a validation reads Kubernetes Secrets as a delivery does.
func TestPlaceholder(t *testing.T) {
	var gets int
	r := kube.New(t.Context(), reader(t, &gets), "fleet")
	for _, uri := range []string{"kubernetes://bgp/password", "sops://a.yaml", "x"} {
		if r.Placeholder(uri) {
			t.Errorf("Placeholder(%q) = true", uri)
		}
	}
}

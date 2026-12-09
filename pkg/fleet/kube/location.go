package kube

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/chalkos-dev/chalkos/pkg/fleet/v1alpha1"
)

// locationPrefix starts a location.
const locationPrefix = "kubernetes://"

// Location is a namespace of a Kubernetes cluster as chalkctl names it,
// kubernetes://<context>/<namespace>; an empty Context is the kubeconfig's current one.
type Location struct{ Context, Namespace string }

// ParseLocation reads a location. The namespace is what follows the last "/", as context names
// may hold "/", ":" and "@"; the string is not parsed as a URL.
func ParseLocation(s string) (Location, error) {
	rest, ok := strings.CutPrefix(s, locationPrefix)
	i := strings.LastIndex(rest, "/")
	if !ok || i < 0 {
		return Location{}, fmt.Errorf("%q names no location; name one as kubernetes://<context>/<namespace>, or kubernetes:///<namespace> for the current context", s)
	}
	l := Location{Context: rest[:i], Namespace: rest[i+1:]}
	if errs := validation.IsDNS1123Label(l.Namespace); len(errs) > 0 {
		return Location{}, fmt.Errorf("%s: the namespace %q: %s", s, l.Namespace, strings.Join(errs, "; "))
	}
	return l, nil
}

// String is the location as ParseLocation reads it.
func (l Location) String() string { return locationPrefix + l.Context + "/" + l.Namespace }

// Describe names the location in messages, as "namespace chalkos of context admin@lab".
func (l Location) Describe() string {
	if l.Context == "" {
		return "namespace " + l.Namespace + " of the current context"
	}
	return "namespace " + l.Namespace + " of context " + l.Context
}

// Scheme is a scheme of the kinds chalkctl reads and writes: Secrets and the fleet.chalkos.dev
// kinds.
func Scheme() *runtime.Scheme {
	s := runtime.NewScheme()
	// Both only register types: they cannot fail.
	_ = corev1.AddToScheme(s)
	_ = v1.AddToScheme(s)
	return s
}

// Client is a client of the location's Kubernetes cluster, of the kubeconfig $KUBECONFIG names,
// else ~/.kube/config, and its context.
func (l Location) Client() (client.Client, error) {
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{CurrentContext: l.Context},
	).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", l, err)
	}
	c, err := client.New(cfg, client.Options{Scheme: Scheme()})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", l, err)
	}
	return c, nil
}

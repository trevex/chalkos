package chalkctl

import (
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chalkos-dev/chalkos/pkg/fleet/kube"
)

// kubeClient is a client of the location's Kubernetes cluster: a.kube's, which tests set, else
// one of the kubeconfig.
func (a *app) kubeClient(l kube.Location) (client.Client, error) {
	if a.kube != nil {
		return a.kube(l)
	}
	return l.Client()
}

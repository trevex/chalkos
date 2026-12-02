package kubernetes_test

import (
	"context"
	"slices"
	"testing"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	kubernetesview "github.com/trevex/chalkos/pkg/statusview/flavors/kubernetes"
)

// ReadStatus returns the node's Kubernetes status and the problems status summaries count of it.
func TestReadStatus(t *testing.T) {
	var _ sdkflavor.Status = sdkkubernetes.Flavor{}
	conn := controlPlane(t, nil, nil)
	section, err := sdkkubernetes.Flavor{}.ReadStatus(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	k, ok := section.Message.(*kubernetesv1.StatusResponse)
	if !ok {
		t.Fatalf("Message is %T", section.Message)
	}
	if want := kubernetesview.Problems(k); !slices.Equal(section.Problems, want) {
		t.Errorf("Problems = %v, want %v", section.Problems, want)
	}
}

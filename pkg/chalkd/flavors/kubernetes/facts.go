package kubernetes

import (
	"errors"
	"fmt"
	"io/fs"

	"google.golang.org/protobuf/types/known/anypb"

	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
)

var _ flavor.NodeFacts = (*Plugin)(nil)

// RunningFacts are the running image's image.json; nil on an image without it.
func (p *Plugin) RunningFacts() (*anypb.Any, error) {
	return k8s.FactsPayloadOf(p.k.o.ImageFile)
}

// SystemFacts read the image.json of an image's system.
func (p *Plugin) SystemFacts(read func(path string) ([]byte, error)) (*anypb.Any, error) {
	return factsOf(read(k8s.ImageFile))
}

// factsOf wraps an image.json that was read; none when it does not exist or is empty.
func factsOf(data []byte, err error) (*anypb.Any, error) {
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(data) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the image's Kubernetes facts: %w", err)
	}
	return k8s.FactsPayload(data)
}

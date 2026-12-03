// Package kubefacts is the Kubernetes flavor's image facts in the SDK: its name, the facts its
// images' contracts carry and the translation they give config. kubernetes.Flavor embeds it.
// chalkd's Kubernetes plugin returns it alone, since chalkd reads no more of the SDK flavor: so
// chalkd links neither the SDK's root package nor its rotation driver, which the rest of the
// flavor imports.
package kubefacts

import (
	"errors"
	"fmt"
	"io/fs"

	"google.golang.org/protobuf/types/known/anypb"

	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
)

// Flavor is the Kubernetes flavor's image facts.
type Flavor struct{}

var (
	_ sdkflavor.Flavor     = Flavor{}
	_ sdkflavor.ImageFacts = Flavor{}
)

// Name is the Kubernetes flavor's.
func (Flavor) Name() string { return flavor.Kubernetes }

// ContractFacts read the image's Kubernetes facts from its directory's facts/kubernetes.json;
// none when it does not exist or is empty.
func (Flavor) ContractFacts(read func(name string) ([]byte, error)) (*anypb.Any, error) {
	data, err := read(k8s.ContractFactsFile)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(data) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return k8s.FactsPayload(data)
}

// Target adds the translation of an image with the Kubernetes facts f, which config's cluster is
// built from.
func (Flavor) Target(f *anypb.Any, t *config.Target) (bool, error) {
	claimed, err := translate.Target(f, t)
	if err != nil {
		return true, fmt.Errorf("the image's Kubernetes facts: %w", err)
	}
	return claimed, nil
}

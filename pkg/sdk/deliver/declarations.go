package deliver

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// Unread is an image of a cluster whose declarations were not read: one not built yet, with Err
// nil, or one of a registry that could not be read, with Err the read's error.
type Unread struct {
	Cluster, Image string
	Err            error
}

// ClusterDeclarations are what the images of fc's pools declare, which every pool's image must
// declare alike: what chalkctl secrets sync and the chalkos controller generate a cluster's
// materials from. When an image is not built yet, or with lenient an image of a registry cannot be
// read, the declarations are not read and unread names the image; they are not read either for a
// cluster without pools.
func ClusterDeclarations(set *fleet.Set, fc *fleet.Cluster, lenient bool) (cd clustersecrets.ClusterDeclarations, unread *Unread, err error) {
	cd = clustersecrets.ClusterDeclarations{Name: fc.Name(), Flavor: fc.Spec.Flavor}
	type declared struct {
		pool, image, digest string
		// canonical is the declarations decoded and encoded again, which compares them.
		canonical []byte
		d         *materials.Declarations
	}
	var seen []declared
	for _, p := range slices.SortedFunc(slices.Values(fc.Pools), func(a, b *fleet.Pool) int { return strings.Compare(a.Name, b.Name) }) {
		d, flavor, built, err := imageSecrets(set, p.Spec.ImageName)
		if err != nil && lenient {
			return cd, &Unread{Cluster: fc.Name(), Image: p.Spec.ImageName, Err: err}, nil
		}
		if err != nil {
			return cd, nil, fmt.Errorf("MachinePool %s: the image %s: %w", p.Name, p.Spec.ImageName, err)
		}
		if !built {
			return cd, &Unread{Cluster: fc.Name(), Image: p.Spec.ImageName}, nil
		}
		// The declarations are the flavor's of the cluster, as the image's metadata.json says.
		if flavor != fc.Spec.Flavor {
			return cd, nil, fmt.Errorf("Cluster %s: the image %s of MachinePool %s carries the flavor %s, not %s; every image of a cluster carries the cluster's flavor",
				fc.Name(), p.Spec.ImageName, p.Name, cmp.Or(flavor, "none"), cmp.Or(fc.Spec.Flavor, "none"))
		}
		if d == nil && flavor != "" {
			return cd, nil, fmt.Errorf("Cluster %s: the image %s of MachinePool %s carries no secrets.json, which every image of a flavor carries; build it with this version of chalkos",
				fc.Name(), p.Spec.ImageName, p.Name)
		}
		// Only an unflavored image without secrets.json declares nothing; a file that is there,
		// empty or not, is decoded.
		decoded := &materials.Declarations{APIVersion: materials.APIVersion, Flavor: fc.Spec.Flavor}
		if d != nil {
			if decoded, err = materials.Decode(d); err != nil {
				return cd, nil, fmt.Errorf("Cluster %s: the image %s: %w", fc.Name(), p.Spec.ImageName, err)
			}
		}
		canonical, err := json.Marshal(decoded)
		if err != nil {
			return cd, nil, err
		}
		sum := sha256.Sum256(d)
		seen = append(seen, declared{p.Name, p.Spec.ImageName, "sha256:" + hex.EncodeToString(sum[:])[:12], canonical, decoded})
	}
	if len(seen) == 0 {
		return cd, nil, nil
	}
	if slices.ContainsFunc(seen, func(d declared) bool { return !bytes.Equal(d.canonical, seen[0].canonical) }) {
		var list []string
		for _, d := range seen {
			list = append(list, fmt.Sprintf("%s %s %s", d.pool, d.image, d.digest))
		}
		return cd, nil, fmt.Errorf("Cluster %s: the images of its pools declare different materials: %s; every image of a cluster declares the same materials", fc.Name(), strings.Join(list, ", "))
	}
	cd.Declarations = seen[0].d
	return cd, nil, nil
}

// imageSecrets reads the secrets.json of the fleet's image and the flavor its metadata.json names:
// from its directory, or from the contract of its OCI artifact. built is false for a directory that
// does not exist yet; an image without secrets.json has none.
func imageSecrets(set *fleet.Set, name string) (data []byte, flavor string, built bool, err error) {
	img, ok := set.Fleet.Spec.Images[name]
	if !ok {
		return nil, "", false, fmt.Errorf("the Fleet names no image %s", name)
	}
	if dir := img.Source.Directory; dir != "" {
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			return nil, "", false, nil
		}
		md, err := schema.ReadMetadata(dir)
		if err != nil {
			return nil, "", false, err
		}
		data, err := os.ReadFile(filepath.Join(dir, materials.File))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, md.Flavor, true, nil
		}
		return data, md.Flavor, err == nil, err
	}
	a, err := set.Artifact(img.Source.OCI)
	if err != nil {
		return nil, "", false, err
	}
	md, err := schema.ParseMetadata(a.Contract.Metadata)
	if err != nil {
		return nil, "", false, err
	}
	return a.Contract.Secrets, md.Flavor, true, nil
}

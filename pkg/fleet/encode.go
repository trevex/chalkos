package fleet

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// Encode writes cluster files: each cluster with its pools, then the MachineConfigs they name, as
// JSON documents separated by ---, which YAML reads. Paths are written as the specs hold them, and
// a relative source of a MachineConfig's Secret document absolute, so the files read the same
// from any directory.
func Encode(clusters ...*Cluster) ([]byte, error) {
	var b bytes.Buffer
	write := func(v any) error {
		data, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		if b.Len() > 0 {
			b.WriteString("---\n")
		}
		b.Write(data)
		b.WriteByte('\n')
		return nil
	}
	written := map[string]bool{}
	for _, c := range clusters {
		if err := write(Document[ClusterSpec]{APIVersion, KindCluster, Metadata{c.name}, c.Spec}); err != nil {
			return nil, err
		}
		for _, p := range c.Pools {
			if err := write(Document[PoolSpec]{APIVersion, KindMachinePool, Metadata{p.Name}, p.Spec}); err != nil {
				return nil, err
			}
		}
		if c.docs == nil {
			continue
		}
		for _, mc := range c.MachineConfigs() {
			if written[mc.Name] {
				continue
			}
			written[mc.Name] = true
			spec := MachineConfigSpec{}
			for _, d := range mc.Documents {
				obj := schema.DeepCopy(d.Object).(map[string]any)
				if d.IsSecret() && filepath.IsAbs(mc.Path) {
					absoluteSources(obj, filepath.Dir(mc.Path))
				}
				spec.Documents = append(spec.Documents, obj)
			}
			if err := write(Document[MachineConfigSpec]{APIVersion, KindMachineConfig, Metadata{mc.Name}, spec}); err != nil {
				return nil, err
			}
		}
	}
	return b.Bytes(), nil
}

// localSource matches a source of a local file: its provider and the rest of the URI.
var localSource = regexp.MustCompile(`(?i)^(file|sops|age)://(.*)$`)

// absoluteSources makes the local sources of the Secret document obj that are relative absolute,
// against dir.
func absoluteSources(obj map[string]any, dir string) {
	spec, _ := obj["spec"].(map[string]any)
	sources, _ := spec["sources"].(map[string]any)
	for _, k := range slices.Sorted(maps.Keys(sources)) {
		uri, _ := sources[k].(string)
		m := localSource.FindStringSubmatch(uri)
		if m == nil {
			continue
		}
		raw, fragment, hasFragment := strings.Cut(m[2], "#")
		p, err := url.PathUnescape(raw)
		if err != nil || p == "" || filepath.IsAbs(p) {
			continue
		}
		abs := m[1] + "://" + (&url.URL{Path: filepath.Join(dir, p)}).EscapedPath()
		if hasFragment {
			abs += "#" + fragment
		}
		sources[k] = abs
	}
}

// With is the cluster with spec and pools in place of its own, for Encode, as chalklab writes the
// lab's: it names the MachineConfigs of the cluster's documents.
func (c *Cluster) With(spec ClusterSpec, pools []*Pool) *Cluster {
	return &Cluster{name: c.name, Path: c.Path, Spec: spec, Pools: pools, docs: c.docs}
}

// Package secretsource resolves the sources of Secret documents: the values a Secret's
// spec.sources names by provider URI, which a Resolver reads, such as chalkctl's file://,
// sops:// and age:// or a controller's kubernetes://. The package walks a node's documents and
// names no provider itself.
package secretsource

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/chalkos-dev/chalkos/pkg/fleet"
	"github.com/chalkos-dev/chalkos/pkg/schema"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

// Resolver reads the values Secret documents' sources name. A Resolver is bound to the command
// or the reconcile that made it, whose context ends its reads, and may keep what it read for
// every node that names the same source.
type Resolver interface {
	// Value is the value the source uri names, of a Secret declared in file, the fleet
	// documents' file that holds it: a relative path resolves against that file's directory.
	// file is empty for documents that come from no file.
	Value(uri, file string) (string, error)
	// Placeholder reports whether a reader that decrypts nothing, as chalkctl validate and status
	// are, leaves the source uri unread and takes uri for its value, as chalkctl does for sops://
	// and age:// sources.
	Placeholder(uri string) bool
}

// ErrNoResolver is Resolve's error for a Secret that takes values from sources when no Resolver
// reads them.
var ErrNoResolver = errors.New("the Secret documents take values from sources, and no resolver reads them")

// Resolve is nc with the sources of its Secret documents resolved into their spec.data by r; nc
// itself is not changed. With placeholders it reads no source r takes a placeholder for: such a
// key gets the source's URI as its value, and encrypted names the keys of each Secret that hold
// one, as "Secret bgp keys other and password".
func Resolve(nc *fleet.NodeConfig, r Resolver, placeholders bool) (_ *fleet.NodeConfig, encrypted []string, _ error) {
	resolved := *nc
	resolved.Documents = slices.Clone(nc.Documents)
	for i, doc := range resolved.Documents {
		if !doc.IsSecret() {
			continue
		}
		spec, _ := doc.Object["spec"].(map[string]any)
		rawSources, present := spec["sources"]
		if !present {
			continue
		}
		if r == nil {
			return nil, nil, ErrNoResolver
		}
		filename := nc.DocumentPath(doc.ID())
		where := fmt.Sprintf("%s: Secret %q", filename, doc.Name)
		sources, ok := rawSources.(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("%s: spec.sources must map keys to provider URIs", where)
		}
		doc.Object = schema.DeepCopy(doc.Object).(map[string]any)
		spec = doc.Object["spec"].(map[string]any)
		data, ok := spec["data"].(map[string]any)
		if !ok {
			if _, present := spec["data"]; present {
				return nil, nil, fmt.Errorf("%s: spec.data must map keys to strings", where)
			}
			data = make(map[string]any)
		}
		var placeheld []string
		for _, key := range slices.Sorted(maps.Keys(sources)) {
			if _, present := data[key]; present {
				return nil, nil, fmt.Errorf("%s: key %q is defined in both spec.data and spec.sources", where, key)
			}
			value, ok := sources[key].(string)
			if !ok {
				return nil, nil, fmt.Errorf("%s: source for key %q must be a provider URI", where, key)
			}
			if placeholders && r.Placeholder(value) {
				data[key] = value
				placeheld = append(placeheld, key)
				continue
			}
			resolvedValue, err := r.Value(value, filename)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: resolve key %q: %w", where, key, err)
			}
			data[key] = resolvedValue
		}
		switch len(placeheld) {
		case 0:
		case 1:
			encrypted = append(encrypted, fmt.Sprintf("Secret %s key %s", doc.Name, placeheld[0]))
		default:
			encrypted = append(encrypted, fmt.Sprintf("Secret %s keys %s", doc.Name, strs.And(placeheld)))
		}
		spec["data"] = data
		delete(spec, "sources")
		resolved.Documents[i] = doc
	}
	return &resolved, encrypted, nil
}

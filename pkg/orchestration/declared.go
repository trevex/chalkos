package orchestration

import (
	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/config"
)

// DeclaredNode is a node as an operation or a rotation reads it, known by its desired documents
// alone: those as its running and desired config, no image facts and an empty status of the
// flavor.
func DeclaredNode(flavor, name string, docs []config.Document) map[string]any {
	cfg := map[string]any{"version": "", "documents": DocumentList(docs)}
	return map[string]any{
		"name": name, "image": map[string]any{}, "config": cfg,
		"desired":   map[string]any{"image": map[string]any{}, "config": cfg},
		"status":    map[string]any{flavor: map[string]any{}},
		"materials": NoMaterials(),
	}
}

// NoMaterials is node.materials of a node that holds none, or whose status was not read.
func NoMaterials() map[string]any {
	return map[string]any{"cluster": "", "storeVersion": int64(0), "materials": map[string]any{}}
}

// MaterialsOf is node.materials of the materials a node's status reports: their cluster, the
// store version they were cut from, and each material by name with its type, digest and
// accepted values, and where its type has them, whether the node holds its key, its validity and
// its key's name.
func MaterialsOf(st *nodev1.MaterialsStatus) map[string]any {
	if st == nil {
		return NoMaterials()
	}
	ms := map[string]any{}
	for _, m := range st.GetMaterials() {
		v := map[string]any{"type": m.GetType(), "digest": m.GetDigest(), "accepted": int64(m.GetAccepted())}
		if m.Key != nil {
			v["key"] = m.GetKey()
		}
		if m.GetNotBefore() != nil {
			v["notBefore"] = m.GetNotBefore().AsTime()
		}
		if m.GetNotAfter() != nil {
			v["notAfter"] = m.GetNotAfter().AsTime()
		}
		if m.GetKeyName() != "" {
			v["keyName"] = m.GetKeyName()
		}
		ms[m.GetName()] = v
	}
	return map[string]any{"cluster": st.GetCluster(), "storeVersion": int64(st.GetStoreVersion()), "materials": ms}
}

// DocumentList are documents as a descriptor reads them, their Secrets redacted.
func DocumentList(docs []config.Document) []any {
	out := []any{}
	for _, d := range config.Redact(docs).Documents() {
		spec, _ := d.Object["spec"].(map[string]any)
		if spec == nil {
			spec = map[string]any{}
		}
		out = append(out, map[string]any{"apiVersion": d.APIVersion, "kind": d.Kind, "name": d.Name, "spec": spec})
	}
	return out
}

// FlagDefaults are the descriptor's flags at their defaults.
func FlagDefaults(d *Descriptor) map[string]any {
	flags := map[string]any{}
	for name, f := range d.Flags {
		flags[name] = f.Default
	}
	return flags
}

// DeclaredRoles are the roles of a node DeclaredNode gives, with the flags at their defaults: a
// role whose expression cannot be evaluated without facts is not the node's.
func (c *Compiled) DeclaredRoles(node map[string]any) map[string]any {
	d := c.Bundle.Descriptor
	role := map[string]any{}
	for r, e := range d.Roles {
		ok, err := c.Bool(PlaceRoles, e, map[string]any{"node": node, "flags": FlagDefaults(d)})
		role[r] = err == nil && ok
	}
	return role
}

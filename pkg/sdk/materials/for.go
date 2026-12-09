package materials

import (
	"maps"
	"slices"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

// For is the cut of the node of the cluster of s with the documents: its role as the first flavor of
// flavors with roles declares it, else as the roles of the image's descriptor, compiled, declare
// it (no role without either), its static addresses, then Cut. Nil, without an error, for an image
// that declares nothing.
func For(flavors sdkflavor.Set, descriptor *orchestration.Compiled, s clustersecrets.Secrets, d *materials.Declarations, node string, docs []config.Document, now time.Time) (*nodev1.Materials, error) {
	if d == nil {
		return nil, nil
	}
	n := Node{Name: node, Addresses: config.StaticAddresses(docs)}
	if roles := sdkflavor.Hooks[sdkflavor.Roles](flavors); len(roles) > 0 {
		var err error
		if n.Role, err = roles[0].DeclaredRole(oneNode{cluster: s.Cluster, node: node, docs: docs}, node); err != nil {
			return nil, err
		}
	} else if descriptor != nil {
		n.Role = DescriptorRole(descriptor, node, docs)
	}
	return Cut(s, d, n, now)
}

// DescriptorRole is the role of the node with the documents as the descriptor's roles declare it,
// with its flags at their defaults: the names of the roles it holds, and coordinator among them
// when it is one.
func DescriptorRole(descriptor *orchestration.Compiled, node string, docs []config.Document) sdkflavor.Role {
	declared := descriptor.DeclaredRoles(orchestration.DeclaredNode(descriptor.Bundle.Descriptor.Flavor, node, docs))
	var r sdkflavor.Role
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if declared[name] == true {
			r.Names = append(r.Names, name)
			r.Coordinator = r.Coordinator || name == "coordinator"
		}
	}
	return r
}

// oneNode is the cluster of a node as far as its own documents tell.
type oneNode struct {
	cluster, node string
	docs          []config.Document
}

func (o oneNode) Name() string                                { return o.cluster }
func (o oneNode) Partial() bool                               { return false }
func (o oneNode) NodeNames() []string                         { return []string{o.node} }
func (o oneNode) Documents(string) ([]config.Document, error) { return o.docs, nil }

// Current reports whether the node's materials, as its status gives them, are those the cut would
// give: the same cluster, the same digest of every material but leaves, and every leaf present.
// Leaves are issued afresh with each cut, so their digests never match. A node that holds no
// materials holds a cut that gives it none.
func Current(st *nodev1.MaterialsStatus, cut *nodev1.Materials) bool {
	if cut == nil {
		return true
	}
	if st == nil {
		return len(cut.GetMaterials()) == 0
	}
	if st.GetCluster() != cut.GetCluster() {
		return false
	}
	held := map[string]string{}
	for _, m := range st.GetMaterials() {
		held[m.GetName()] = m.GetDigest()
	}
	if len(held) != len(cut.GetMaterials()) {
		return false
	}
	for _, m := range cut.GetMaterials() {
		digest, ok := held[m.GetName()]
		if !ok || (m.GetType() != string(materials.Leaf) && digest != materials.Digest(m)) {
			return false
		}
	}
	return true
}

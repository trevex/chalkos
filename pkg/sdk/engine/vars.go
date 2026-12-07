package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

// nodeVars is the node as a descriptor's CEL sees it: its name, image facts, running config,
// desired config and image, and the facts hook's answer under its flavor. It is made from what the
// run read of the node, once until the run reads it again.
func (p *descriptorPolicy) nodeVars(name string) map[string]any {
	p.mu.Lock()
	v, ok := p.nodes[name]
	gen := p.gen
	p.mu.Unlock()
	if ok {
		return v
	}
	o, _ := p.e.seenAs(name)
	facts := o.Facts
	if facts == nil {
		facts = map[string]any{}
	}
	v = map[string]any{
		"name":      name,
		"image":     orEmpty(o.Image),
		"config":    configVars(o),
		"desired":   map[string]any{"image": p.desiredImage(name, o), "config": p.desiredConfig(name)},
		"status":    map[string]any{p.flavor: facts},
		"materials": orchestration.MaterialsOf(o.Status.GetMaterials()),
	}
	p.mu.Lock()
	// A read of the nodes since the one v was made from replaced it.
	if p.gen == gen {
		if p.nodes == nil {
			p.nodes = map[string]map[string]any{}
		}
		p.nodes[name] = v
	}
	p.mu.Unlock()
	return v
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// configVars is the config the node runs: its version and its documents.
func configVars(o Observation) map[string]any {
	var docs config.Documents
	if o.Config != nil {
		docs = o.Config.Documents()
	}
	return map[string]any{"version": o.Status.GetConfigVersion(), "documents": documentVars(docs)}
}

// documentVars are documents as a descriptor reads them: apiVersion, kind, name and spec.
func documentVars(docs config.Documents) []any {
	out := []any{}
	for _, d := range docs {
		spec, _ := d.Object["spec"].(map[string]any)
		out = append(out, map[string]any{"apiVersion": d.APIVersion, "kind": d.Kind, "name": d.Name, "spec": orEmpty(spec)})
	}
	return out
}

// desiredConfig is the config the cluster's documents give the node, redacted and without a
// version; the config it runs on a cluster known without its documents.
func (p *descriptorPolicy) desiredConfig(name string) map[string]any {
	c := p.e.Nodes.Cluster()
	if c.Partial() {
		o, _ := p.e.seenAs(name)
		running := configVars(o)
		running["version"] = ""
		return running
	}
	docs, err := c.Documents(name)
	if err != nil {
		docs = nil
	}
	return map[string]any{"version": "", "documents": documentVars(config.Redact(docs).Documents())}
}

// desiredImage is the facts of the image the run gives the node: an upgrade's image, a
// rollback's, else the one it runs.
func (p *descriptorPolicy) desiredImage(name string, o Observation) map[string]any {
	// An image without facts has none, whatever the running one has.
	if n := p.e.nodes[name]; n != nil && n.image != nil {
		return orEmpty(imageFacts(n.image.Facts()))
	}
	return orEmpty(o.Image)
}

// changesImage reports whether the run boots the node into another image than it runs: a run
// that stops before the reboot, as until stage or until activate, boots none.
func (p *descriptorPolicy) changesImage(name string) bool {
	return p.e.req.Until == UntilReboot && p.targetsOther(name)
}

// targetsOther reports whether the image the run gives the node, which it boots or stages, is
// another than the one it runs.
func (p *descriptorPolicy) targetsOther(name string) bool {
	n := p.e.nodes[name]
	o, ok := p.e.seenAs(name)
	if n == nil || !ok {
		return false
	}
	running := o.Status.GetBoot().GetRunning().GetRootHash()
	switch p.e.req.Kind {
	case KindUpgrade:
		return n.image != nil && !bytes.Equal(n.image.Header().GetRootHash(), running)
	case KindRollback:
		return !bytes.Equal(p.e.rollbackTo.GetRootHash(), running)
	case KindReboot:
		boot := o.Status.GetBoot()
		return boot.GetStagedState() == nodev1.SlotState_SLOT_STATE_ACTIVE && !bytes.Equal(boot.GetStaged().GetRootHash(), running)
	}
	return false
}

// change is what the run changes on the node: change.image, change.documents, the documents the
// config it gives the node changes, and the descriptor's changes under its flavor, each evaluated
// after the changes it reads.
func (p *descriptorPolicy) change(name string) (map[string]any, error) {
	nv := p.nodeVars(name)
	desired := nv["desired"].(map[string]any)
	documents := []any{}
	if p.delivers(name) {
		documents = changedDocuments(nv["config"], desired["config"])
	}
	return p.changeOver(name, nv, desired, p.changesImage(name), documents)
}

// delivers reports whether the run gives the node its desired config: a delivery does; an
// upgrade with the image it boots into, or by itself to a node that runs the image already
// unless it stops at staging; a reboot and a rollback do not.
func (p *descriptorPolicy) delivers(name string) bool {
	if p.e.nodes[name] == nil {
		return false
	}
	switch p.e.req.Kind {
	case KindDeliver:
		return true
	case KindUpgrade:
		// A run that withholds config, as a resume of one that did, delivers none.
		if p.e.Withheld() {
			return false
		}
		return p.e.req.Until == UntilReboot || p.e.req.Until == UntilActivate && !p.targetsOther(name)
	}
	return false
}

// unchanged is the change of a node the run leaves as it is: no image, no documents, and the
// descriptor's changes with the node's running config and image as desired.
func (p *descriptorPolicy) unchanged(name string) (map[string]any, error) {
	nv := p.nodeVars(name)
	return p.changeOver(name, nv, map[string]any{"image": nv["image"], "config": nv["config"]}, false, []any{})
}

// changeOver is the change of the node called name, of the variables nv, towards desired, its
// image and config, with image and documents as change.image and change.documents.
func (p *descriptorPolicy) changeOver(name string, nv, desired map[string]any, image bool, documents []any) (map[string]any, error) {
	running := map[string]any{"image": nv["image"], "config": nv["config"]}
	fields := map[string]any{}
	ch := map[string]any{"image": image, "documents": documents, p.flavor: fields}
	node := maps.Clone(nv)
	delete(node, "status")
	node["desired"] = desired
	for _, field := range p.c.ChangeOrder {
		v, err := p.c.Eval(orchestration.PlaceChanges, p.d.Changes[field], map[string]any{
			"node": node, "running": running, "desired": desired, "change": ch, "flags": p.flags,
		})
		if err != nil {
			return nil, fmt.Errorf("%s: changes.%s: %w", name, field, err)
		}
		fields[field] = v
	}
	return ch, nil
}

// changedDocuments are the documents whose spec differs between running and desired config, each
// {kind, name, old, new}, old or new null for a document added or removed.
func changedDocuments(running, desired any) []any {
	type key struct{ kind, name string }
	specs := func(c any) (map[key]any, []key) {
		m := map[key]any{}
		var order []key
		for _, d := range c.(map[string]any)["documents"].([]any) {
			doc := d.(map[string]any)
			k := key{doc["kind"].(string), doc["name"].(string)}
			m[k] = doc["spec"]
			order = append(order, k)
		}
		return m, order
	}
	old, oldOrder := specs(running)
	now, nowOrder := specs(desired)
	var out []any
	seen := map[key]bool{}
	for _, k := range slices.Concat(oldOrder, nowOrder) {
		if seen[k] {
			continue
		}
		seen[k] = true
		o, n := old[k], now[k]
		if sameJSON(o, n) {
			continue
		}
		out = append(out, map[string]any{"kind": k.kind, "name": k.name, "old": o, "new": n})
	}
	if out == nil {
		out = []any{}
	}
	return out
}

// sameJSON reports whether two JSON-like values encode alike.
func sameJSON(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// clusterVars is the cluster as a descriptor sees it: its name and every node of the flavor the
// run read, with its roles. It is made once until the run reads the nodes again, and shared: a
// caller that adds to its nodes takes clusterCopy.
func (p *descriptorPolicy) clusterVars() (map[string]any, error) {
	p.mu.Lock()
	c, gen := p.cluster, p.gen
	p.mu.Unlock()
	if c != nil {
		return c, nil
	}
	c, err := p.newClusterVars()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gen == gen {
		p.cluster = c
	}
	return c, nil
}

// clusterCopy is clusterVars with its list of nodes and each node's map copied, so a caller may
// set a node's fields.
func (p *descriptorPolicy) clusterCopy() (map[string]any, error) {
	c, err := p.clusterVars()
	if err != nil {
		return nil, err
	}
	nodes := slices.Clone(c["nodes"].([]any))
	for i, n := range nodes {
		nodes[i] = maps.Clone(n.(map[string]any))
	}
	return map[string]any{"name": c["name"], "nodes": nodes}, nil
}

func (p *descriptorPolicy) newClusterVars() (map[string]any, error) {
	var nodes []any
	for _, name := range p.clusterNodes() {
		role, err := p.roleMap(name)
		if err != nil {
			return nil, err
		}
		n := maps.Clone(p.nodeVars(name))
		n["role"] = role
		nodes = append(nodes, n)
	}
	if nodes == nil {
		nodes = []any{}
	}
	return map[string]any{"name": p.e.Nodes.Cluster().Name(), "nodes": nodes}, nil
}

// clusterNodes are the nodes of the flavor the run read, by name.
func (p *descriptorPolicy) clusterNodes() []string {
	p.e.seenMu.Lock()
	defer p.e.seenMu.Unlock()
	var names []string
	for _, name := range slices.Sorted(maps.Keys(p.e.seen)) {
		if p.e.seen[name].Info.GetFlavor() == p.flavor {
			names = append(names, name)
		}
	}
	return names
}

// stepVars are the variables of a step about target run on node: node, target, role (node's),
// change (target's), cluster and flags.
func (p *descriptorPolicy) stepVars(node, target string) (map[string]any, error) {
	role, err := p.roleMap(node)
	if err != nil {
		return nil, err
	}
	change, err := p.change(target)
	if err != nil {
		return nil, err
	}
	cluster, err := p.clusterVars()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"node": p.nodeVars(node), "role": role, "target": p.nodeVars(target), "change": change,
		"cluster": cluster, "flags": p.flags,
	}, nil
}

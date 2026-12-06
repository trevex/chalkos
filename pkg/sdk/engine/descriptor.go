package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/orchestration"
)

// contractOf reads the orchestration bundle and the flavor facts of the image the node runs, or,
// with staged, of the one in its inactive slot, on conn.
func (e *Engine) contractOf(ctx context.Context, conn *client.Conn, staged bool) (*orchestration.Bundle, map[string]any, error) {
	which := "runs"
	if staged {
		which = "keeps in its inactive slot"
	}
	resp, err := conn.Contract(ctx, &nodev1.ContractRequest{Staged: staged})
	if err != nil {
		return nil, nil, fmt.Errorf("ask for the contract of the image it %s: %w", which, err)
	}
	b, err := orchestration.Load(resp.Orchestration, resp.Hooks)
	if err != nil {
		return nil, nil, fmt.Errorf("the orchestration of the image it %s: %w", which, err)
	}
	return b, imageFacts(resp.FlavorFacts), nil
}

// imageFacts are an image's flavor facts as JSON, as a descriptor's node.image reads them,
// without their type, and facts given as a google.protobuf.Struct are its fields; nil without
// facts, or for facts of a type this program does not link.
func imageFacts(a *anypb.Any) map[string]any {
	if a == nil {
		return nil
	}
	data, err := protojson.Marshal(a)
	if err != nil {
		return nil
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&m) != nil {
		return nil
	}
	if a.MessageIs((*structpb.Struct)(nil)) {
		m, _ = m["value"].(map[string]any)
		return m
	}
	delete(m, "@type")
	return m
}

// compiled is the bundle with its expressions compiled, once per digest.
func (e *Engine) compiled(b *orchestration.Bundle) (*orchestration.Compiled, error) {
	e.seenMu.Lock()
	defer e.seenMu.Unlock()
	if c, ok := e.bundles[b.Digest]; ok {
		return c, nil
	}
	c, err := orchestration.Compile(b)
	if err != nil {
		return nil, fmt.Errorf("the orchestration descriptor of flavor %s: %w", b.Descriptor.Flavor, err)
	}
	if e.bundles == nil {
		e.bundles = map[string]*orchestration.Compiled{}
	}
	e.bundles[b.Digest] = c
	return c, nil
}

// factsOf calls the facts hook of the bundle's descriptor on the node conn reaches, called name,
// and returns its facts; nil for a descriptor without one.
func (e *Engine) factsOf(ctx context.Context, conn *client.Conn, name string, b *orchestration.Bundle) (map[string]any, error) {
	d := b.Descriptor
	if d == nil || d.Facts == nil {
		return nil, nil
	}
	resp, err := hookv1connect.NewHookServiceClient(conn.RPC()).Run(ctx, &hookv1.RunRequest{
		Hook: d.Facts.Hook, Cluster: e.Nodes.Cluster().Name(), Run: e.runID(), Step: "facts/" + name, Target: name, Attempt: 1,
	})
	if err != nil {
		return nil, fmt.Errorf("its facts hook %s: %w", d.Facts.Hook, err)
	}
	if resp.Result != hookv1.RunResponse_RESULT_OK {
		return nil, fmt.Errorf("its facts hook %s answered %s: %s", d.Facts.Hook, answerWord(resp), resp.Message)
	}
	return resp.Facts.AsMap(), nil
}

// runID is the run's ID, empty before Start names it.
func (e *Engine) runID() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rec == nil {
		return ""
	}
	return e.rec.ID
}

// follow decides, per flavor of the run's nodes, which orchestration bundle the run follows, and
// gives each flavor whose bundle has a descriptor a descriptorPolicy in place of its Go policy.
// An upgrade follows its target images' bundle, which must be one per flavor; a rollback the one
// of the image it boots; a reboot or delivery the one the flavor's nodes run, which must be one
// across the cluster. obs are the run's nodes as observed. A recovering run follows none.
func (e *Engine) follow(ctx context.Context, obs map[string]Observation) error {
	if e.req.Recover {
		return nil
	}
	// byFlavor are the bundles' digests, by flavor, with the nodes and the name of what carries
	// each, an image's name or "".
	type carrier struct {
		nodes []string
		name  string
	}
	byFlavor := map[string]map[string]*carrier{}
	bundles := map[string]*orchestration.Bundle{}
	add := func(fl, node, name string, b *orchestration.Bundle) {
		if fl == "" {
			return
		}
		// A bundle without a descriptor, a hook table alone, orchestrates nothing.
		digest := ""
		if b != nil && b.Descriptor != nil {
			digest = b.Digest
			bundles[digest] = b
		}
		if byFlavor[fl] == nil {
			byFlavor[fl] = map[string]*carrier{}
		}
		c := byFlavor[fl][digest]
		if c == nil {
			c = &carrier{name: name}
			byFlavor[fl][digest] = c
		}
		c.nodes = append(c.nodes, node)
	}
	running := false
	var rollback map[string]*orchestration.Bundle
	for _, name := range slices.Sorted(maps.Keys(obs)) {
		o := obs[name]
		fl := o.Info.GetFlavor()
		switch e.req.Kind {
		case KindUpgrade:
			b, err := e.req.Images[name].Bundle()
			if err != nil {
				return fmt.Errorf("%s: %w", e.req.Images[name].Name(), err)
			}
			add(fl, name, e.req.Images[name].Name(), b)
		case KindRollback:
			if rollback == nil {
				var err error
				if rollback, err = e.rollbackBundles(ctx, obs); err != nil {
					return err
				}
			}
			add(fl, name, "", rollback[name])
		default:
			running = running || o.Bundle != nil && o.Bundle.Descriptor != nil
		}
	}
	if running {
		// A reboot or a delivery follows what the flavor's nodes run, over the whole cluster.
		if err := e.observeAll(ctx); err != nil {
			return err
		}
		flavors := map[string]bool{}
		for _, o := range obs {
			flavors[o.Info.GetFlavor()] = true
		}
		for _, name := range slices.Sorted(maps.Keys(e.seen)) {
			if o := e.seen[name]; o.Info != nil && flavors[o.Info.GetFlavor()] {
				add(o.Info.GetFlavor(), name, "", o.Bundle)
			}
		}
	}
	for _, fl := range slices.Sorted(maps.Keys(byFlavor)) {
		digests := byFlavor[fl]
		if len(digests) > 1 {
			var parts []string
			// In the order of their first nodes, which are in name order.
			order := slices.SortedFunc(maps.Keys(digests), func(a, b string) int {
				return strings.Compare(digests[a].nodes[0], digests[b].nodes[0])
			})
			for _, digest := range order {
				c := digests[digest]
				part := shortDigest(digest) + " (" + strings.Join(c.nodes, ", ") + ")"
				if c.name != "" {
					part = c.name + " " + part
				}
				parts = append(parts, part)
			}
			if e.req.Kind == KindUpgrade {
				return fmt.Errorf("the images of the %s flavor carry different orchestration descriptors: %s; build them from the same flavor version", fl, strings.Join(parts, ", "))
			}
			return fmt.Errorf("the nodes of the %s flavor run different orchestration descriptors: %s; finish the upgrade first: chalkctl upgrade", fl, strings.Join(parts, ", "))
		}
		for digest := range digests {
			b := bundles[digest]
			if b == nil || b.Descriptor == nil {
				continue
			}
			c, err := e.compiled(b)
			if err != nil {
				return err
			}
			e.policies[fl] = newDescriptorPolicy(e, fl, c)
		}
	}
	if len(e.descriptors()) == 0 {
		return nil
	}
	return e.observeAll(ctx)
}

// shortDigest is a bundle's digest cut to its first 12 hex digits; "none" without a bundle.
func shortDigest(digest string) string {
	if digest == "" {
		return "none"
	}
	hex := strings.TrimPrefix(digest, "sha256:")
	return "sha256:" + hex[:min(len(hex), 12)] + "…"
}

// rollbackBundles are the bundles of the image a rollback boots, by node of obs: the one a node
// of the cluster runs that runs that image already, else the one staged in a node's inactive slot.
// A node whose slot serves no staged contract, as chalkd serves none of the previous image an
// inactive slot keeps, follows another node's staged one, else the bundle it runs, as a reboot
// does.
func (e *Engine) rollbackBundles(ctx context.Context, obs map[string]Observation) (map[string]*orchestration.Bundle, error) {
	target := e.rollbackTo.GetRootHash()
	all := func(b *orchestration.Bundle) map[string]*orchestration.Bundle {
		out := map[string]*orchestration.Bundle{}
		for name := range obs {
			out[name] = b
		}
		return out
	}
	runner := func() (*orchestration.Bundle, bool) {
		e.seenMu.Lock()
		defer e.seenMu.Unlock()
		for _, name := range slices.Sorted(maps.Keys(e.seen)) {
			if o := e.seen[name]; bytes.Equal(o.Status.GetBoot().GetRunning().GetRootHash(), target) {
				return o.Bundle, true
			}
		}
		return nil, false
	}
	if b, ok := runner(); ok {
		return all(b), nil
	}
	// The rest of the cluster is read only when a node runs a descriptor, which the run would
	// then follow.
	if slices.ContainsFunc(slices.Collect(maps.Values(obs)), func(o Observation) bool { return o.Bundle != nil && o.Bundle.Descriptor != nil }) {
		if err := e.observeAll(ctx); err != nil {
			return nil, err
		}
		if b, ok := runner(); ok {
			return all(b), nil
		}
	}
	staged := map[string]*orchestration.Bundle{}
	var first *orchestration.Bundle
	found := false
	for _, name := range slices.Sorted(maps.Keys(obs)) {
		var b *orchestration.Bundle
		err := e.Nodes.Call(ctx, name, func(conn *client.Conn) error {
			var err error
			b, _, err = e.contractOf(ctx, conn, true)
			return err
		})
		switch {
		case connect.CodeOf(err) == connect.CodeNotFound:
			continue
		case err != nil:
			return nil, err
		}
		staged[name] = b
		if !found {
			first, found = b, true
		}
	}
	out := map[string]*orchestration.Bundle{}
	for name, o := range obs {
		switch b, ok := staged[name]; {
		case ok:
			out[name] = b
		case found:
			out[name] = first
		default:
			out[name] = o.Bundle
		}
	}
	return out, nil
}

// descriptors are the run's descriptor policies, by flavor.
func (e *Engine) descriptors() map[string]*descriptorPolicy {
	out := map[string]*descriptorPolicy{}
	for fl, p := range e.policies {
		if d, ok := p.(*descriptorPolicy); ok {
			out[fl] = d
		}
	}
	return out
}

// observeAll observes every node of the cluster the run has not observed yet, with their roles, as
// a descriptor's cluster reads them, and again a node observed without the inputs of the
// descriptor the run follows for its flavor, as one whose image carries none yet. A node of the run
// that cannot be observed fails the plan; any other is left out of the cluster the descriptor
// sees.
func (e *Engine) observeAll(ctx context.Context) error {
	for _, name := range e.clusterNames() {
		run := slices.Contains(e.req.Nodes, name)
		o, ok := e.seenAs(name)
		if !ok {
			var err error
			if o, err = e.observed(ctx, name); err != nil {
				if run {
					return err
				}
				continue
			}
		}
		// What the front end read may be of another descriptor's inputs too.
		if !readFor(e.inputsOf(o.Info.GetFlavor(), o.Bundle), o) {
			continue
		}
		if _, err := e.Observe(ctx, name, true); err != nil {
			if run {
				return err
			}
			// A node read for another descriptor is left out rather than shown with its inputs.
			e.unsee(name)
		}
	}
	return nil
}

// clusterNames are the cluster's nodes and the run's, by name.
func (e *Engine) clusterNames() []string {
	names := slices.Concat(e.req.All, e.req.Nodes)
	slices.Sort(names)
	return slices.Compact(names)
}

// readFor reports whether the node o observed must be read again for the inputs of b's descriptor:
// b is set, and o was read for another bundle's, or none.
func readFor(b *orchestration.Bundle, o Observation) bool {
	return b != nil && o.inputs != b.Digest
}

// inputsOf is the bundle whose descriptor's config and facts a node of the flavor fl that runs the
// bundle running is read for: the descriptor the run follows for the flavor, else the one the
// node runs; nil for neither.
func (e *Engine) inputsOf(fl string, running *orchestration.Bundle) *orchestration.Bundle {
	if d, ok := e.policies[fl].(*descriptorPolicy); ok {
		return d.c.Bundle
	}
	if running != nil && running.Descriptor != nil {
		return running
	}
	return nil
}

// refresh observes the cluster's nodes again, as the facts of each wave's step are read once, also
// those no read reached before; a node that cannot be read keeps what was read of it before.
func (e *Engine) refresh(ctx context.Context) {
	if len(e.descriptors()) == 0 {
		return
	}
	for _, name := range e.clusterNames() {
		e.Observe(ctx, name, true)
	}
}

// see keeps what was read of the node, which the descriptors' variables are made of.
func (e *Engine) see(name string, o Observation) {
	e.seenMu.Lock()
	defer e.seenMu.Unlock()
	if e.seen == nil {
		e.seen = map[string]Observation{}
	}
	e.seen[name] = o
	for _, p := range e.policies {
		if d, ok := p.(*descriptorPolicy); ok {
			d.forget()
		}
	}
}

// unread are the nodes of the cluster the run could not read, by name.
func (e *Engine) unread() []string {
	e.seenMu.Lock()
	defer e.seenMu.Unlock()
	var names []string
	for _, name := range e.clusterNames() {
		if _, ok := e.seen[name]; !ok {
			names = append(names, name)
		}
	}
	return names
}

// readUnread reads the nodes of the cluster the run could not read once more.
func (e *Engine) readUnread(ctx context.Context) {
	for _, name := range e.unread() {
		e.Observe(ctx, name, true)
	}
}

// unsee forgets what was read of the node, which the descriptors' cluster then leaves out.
func (e *Engine) unsee(name string) {
	e.seenMu.Lock()
	defer e.seenMu.Unlock()
	delete(e.seen, name)
	for _, p := range e.policies {
		if d, ok := p.(*descriptorPolicy); ok {
			d.forget()
		}
	}
}

// seenAs is what was read of the node; false without.
func (e *Engine) seenAs(name string) (Observation, bool) {
	e.seenMu.Lock()
	defer e.seenMu.Unlock()
	o, ok := e.seen[name]
	return o, ok
}

// answerWord is a hook's answer without the enum's prefix, with a denial's reason.
func answerWord(resp *hookv1.RunResponse) string {
	word := strings.TrimPrefix(resp.Result.String(), "RESULT_")
	switch resp.Result {
	case hookv1.RunResponse_RESULT_RETRY:
		word += " " + resp.RetryAfter.AsDuration().String()
	case hookv1.RunResponse_RESULT_DENIED:
		word += " " + reasonOf(resp)
	}
	return word
}

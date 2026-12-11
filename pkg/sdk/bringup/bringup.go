// Package bringup brings a cluster up as the descriptor of its images declares it: it bootstraps a
// cluster the secrets file does not record as initialized on one node, checks an initialized one
// against the ID its nodes report, and has every node that holds no materials join, wave by wave,
// reporting each node that joined.
// Cluster runs it on a cluster of cluster files, with materials cut from its secrets store and
// the endpoint checks of its Endpoint documents, for chalkctl config apply and the chalkos
// controller alike; orchestration tests run Run against fake nodes.
package bringup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/hookcall"
	"github.com/chalkos-dev/chalkos/pkg/sdk/phase"
)

// Request is a bring-up of a cluster.
type Request struct {
	// Bundle is the descriptor and hooks of the cluster's images; its descriptor declares
	// bootstrap and join.
	Bundle *orchestration.Bundle
	// Cluster is the cluster's name; Nodes its nodes in name order, with their desired
	// documents.
	Cluster string
	Nodes   []phase.Node
	// Initialized is the cluster's bootstrap the secrets file records; nil before it.
	Initialized *clustersecrets.Initialized
	// Call runs fn on a connection to the node, under the fence ctx carries; its error names
	// the node.
	Call func(ctx context.Context, node string, fn func(conn *client.Conn) error) error
	// DeliverMaterials sends the node its materials, cut from the secrets.
	DeliverMaterials func(ctx context.Context, node string) error
	// Endpoints checks that the Endpoint documents of the names answer; nil checks none.
	Endpoints func(ctx context.Context, names []string) error
	// Record records the cluster's bootstrap with the ID in the secrets file.
	Record func(ctx context.Context, id string) error
	// Poll is the time between two looks at a joining node.
	Poll time.Duration
	// Say, when set, hears each line of the bring-up.
	Say func(format string, args ...any)
	// OnJoined, when set, hears each node once joined holds for it in this bring-up, and the node
	// that bootstrapped the cluster once its bootstrap answered; it hears a node once per bring-up.
	OnJoined func(ctx context.Context, node string)
	// Await names nodes that hold materials already, whose joined the bring-up waits for, once the
	// nodes without materials joined, and reports, as for a node whose report a stopped bring-up
	// lost; names of no node are ignored.
	Await []string
}

// run is a bring-up under way.
type run struct {
	Request
	comp  *orchestration.Compiled
	d     *orchestration.Descriptor
	nodes map[string]map[string]any
	names []string
	// reported are the nodes OnJoined heard in this bring-up.
	reported map[string]bool
}

// Run brings the cluster up: a bootstrap when it is not initialized, else a check of its ID, then
// the joins. A descriptor without bootstrap does nothing.
func Run(ctx context.Context, r Request) error {
	if r.Bundle == nil || r.Bundle.Descriptor == nil || r.Bundle.Descriptor.Bootstrap == nil {
		return nil
	}
	comp, err := orchestration.Compile(r.Bundle)
	if err != nil {
		return err
	}
	u := &run{Request: r, comp: comp, d: r.Bundle.Descriptor, nodes: map[string]map[string]any{}, reported: map[string]bool{}}
	for _, n := range r.Nodes {
		node := orchestration.DeclaredNode(u.d.Flavor, n.Name, n.Documents)
		node["role"] = comp.DeclaredRoles(node)
		u.nodes[n.Name] = node
		u.names = append(u.names, n.Name)
	}
	if r.Initialized == nil {
		if err := u.bootstrap(ctx); err != nil {
			return err
		}
	} else if err := u.checkID(ctx, *r.Initialized); err != nil {
		return err
	}
	return u.join(ctx)
}

func (u *run) say(format string, args ...any) {
	if u.Say != nil {
		u.Say(format, args...)
	}
}

// joined reports the node, which joined, unless it was reported in this bring-up already.
func (u *run) joined(ctx context.Context, name string) {
	if u.reported[name] {
		return
	}
	u.reported[name] = true
	u.say("join %s: joined", name)
	if u.OnJoined != nil {
		u.OnJoined(ctx, name)
	}
}

// cluster is the cluster as a descriptor reads it.
func (u *run) cluster() map[string]any {
	var list []any
	for _, name := range u.names {
		list = append(list, u.nodes[name])
	}
	return map[string]any{"name": u.Cluster, "nodes": list}
}

// vars are the variables of an expression about the node, as node and target.
func (u *run) vars(name string) map[string]any {
	n := u.nodes[name]
	return map[string]any{"node": n, "target": n, "role": n["role"], "cluster": u.cluster(), "flags": orchestration.FlagDefaults(u.d)}
}

// bootstrap initializes the cluster on the first node by name bootstrap selects, which gets its
// materials first, and records the ID clusterId gives.
func (u *run) bootstrap(ctx context.Context) error {
	bs := u.d.Bootstrap
	first := ""
	for _, name := range u.names {
		ok, err := u.comp.Bool(orchestration.PlaceBootstrap, bs.Select, u.vars(name))
		if err != nil {
			return fmt.Errorf("bootstrap.select of %s: %w", name, err)
		}
		if ok {
			first = name
			break
		}
	}
	if first == "" {
		return fmt.Errorf("cluster %s: no node is one bootstrap's select %q takes, so none can initialize the cluster", u.Cluster, bs.Select)
	}
	u.say("bootstrap %s on %s", u.Cluster, first)
	if err := u.deliver(ctx, first); err != nil {
		return err
	}
	r := &phase.Runner{Compiled: u.comp, Cluster: u.Cluster, Run: "bootstrap-" + u.Cluster, Nodes: u.Nodes, Call: u.Call,
		Say: func(format string, args ...any) { u.say("  "+format, args...) }}
	err := r.Actions(ctx, "bootstrap", orchestration.PlaceBootstrap, bs.Actions, first, nil)
	if denied, ok := errors.AsType[*hookcall.Denied](err); ok && denied.Done(bs.Done) {
		err = nil
	}
	if err != nil {
		return fmt.Errorf("the bootstrap of cluster %s on %s stopped: %w", u.Cluster, first, err)
	}
	vars := u.vars(first)
	vars["steps"] = r.Steps
	v, err := u.comp.Eval(orchestration.PlaceBootstrap, bs.ClusterID, vars)
	if err != nil {
		return fmt.Errorf("bootstrap.clusterId: %w", err)
	}
	id, _ := v.(string)
	if err := u.Record(ctx, id); err != nil {
		return err
	}
	u.say("  store     %s initialized, cluster ID %s", u.Cluster, id)
	u.reported[first] = true
	if u.OnJoined != nil {
		u.OnJoined(ctx, first)
	}
	return nil
}

// checkID compares the ID clusterIdOf gives of the first node that reports one with the recorded
// one; a cluster none of whose nodes answers stops. Without clusterIdOf it checks nothing.
func (u *run) checkID(ctx context.Context, init clustersecrets.Initialized) error {
	expr := u.d.Bootstrap.ClusterIDOf
	if expr == "" {
		return nil
	}
	var unanswered []string
	for _, name := range u.names {
		node, err := u.status(ctx, name)
		if err != nil {
			unanswered = append(unanswered, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		v, err := u.comp.Eval(orchestration.PlaceJoined, expr, map[string]any{"node": node, "role": node["role"]})
		if err != nil {
			return fmt.Errorf("bootstrap.clusterIdOf of %s: %w", name, err)
		}
		switch id, _ := v.(string); {
		case id != "" && id != init.ID:
			return fmt.Errorf("cluster %s: %s reports the cluster ID %s, but the secrets file records %s, initialized at %s: the cluster was created again behind the secrets file's back",
				u.Cluster, name, id, init.ID, init.At.UTC().Format(time.RFC3339))
		case id != "":
			return nil
		}
	}
	return fmt.Errorf("cluster %s: no node reports its cluster ID (%s), but the secrets file records it as initialized at %s (cluster ID %s). chalkctl never bootstraps an initialized cluster again. Bring a node back, or restore the cluster from a backup",
		u.Cluster, strings.Join(unanswered, "; "), init.At.UTC().Format(time.RFC3339), init.ID)
}

// join has the nodes that hold no materials join in the waves of join.order: before a wave the
// endpoints join.endpoints names must answer, then each node of the wave gets its materials, at
// most maxParallel at once, and the next batch goes once joined holds for each, within the
// timeout. After the waves it waits for each node of Await that held materials, within the
// same timeout: such a node may join only once another node got its materials, so it is waited
// for once each node that held none has them.
func (u *run) join(ctx context.Context) error {
	j := u.d.Join
	var joining []string
	for _, name := range u.names {
		var st *nodev1.StatusResponse
		if err := u.reach(ctx, name, func() error {
			return u.Call(ctx, name, func(conn *client.Conn) error {
				var err error
				st, err = conn.Status(ctx, &nodev1.StatusRequest{})
				return err
			})
		}); err != nil {
			return err
		}
		if st.GetMaterials() == nil {
			joining = append(joining, name)
		}
	}
	timeout := u.joinTimeout()
	pending := slices.Clone(joining)
	for i, w := range j.Order {
		var wave []string
		for _, name := range joining {
			vars := u.vars(name)
			vars["change"] = map[string]any{"image": false, "documents": []any{}, u.d.Flavor: map[string]any{}}
			ok, err := u.comp.Bool(orchestration.PlaceOrder, w.Select, vars)
			if err != nil {
				return fmt.Errorf("join.order[%d].select of %s: %w", i, name, err)
			}
			if ok {
				wave = append(wave, name)
			}
		}
		joining = slices.DeleteFunc(joining, func(n string) bool { return slices.Contains(wave, n) })
		if len(wave) == 0 {
			continue
		}
		if err := u.endpoints(ctx); err != nil {
			return err
		}
		parallel := max(w.MaxParallel, 1)
		for len(wave) > 0 {
			batch := wave[:min(parallel, len(wave))]
			wave = wave[len(batch):]
			for _, name := range batch {
				if err := u.deliver(ctx, name); err != nil {
					return err
				}
			}
			for _, name := range batch {
				if err := u.waitJoined(ctx, name, timeout); err != nil {
					return err
				}
				u.joined(ctx, name)
			}
		}
	}
	for _, name := range u.Await {
		if u.reported[name] || slices.Contains(pending, name) || !slices.Contains(u.names, name) {
			continue
		}
		if err := u.waitJoined(ctx, name, timeout); err != nil {
			return err
		}
		u.joined(ctx, name)
	}
	return nil
}

// endpoints checks the endpoints join.endpoints names.
func (u *run) endpoints(ctx context.Context) error {
	expr := u.d.Join.Endpoints
	if expr == "" || u.Endpoints == nil {
		return nil
	}
	v, err := u.comp.Eval(orchestration.PlaceEndpoints, expr, map[string]any{"cluster": u.cluster()})
	if err != nil {
		return fmt.Errorf("join.endpoints: %w", err)
	}
	var names []string
	for _, n := range v.([]any) {
		names = append(names, fmt.Sprint(n))
	}
	return u.Endpoints(ctx, names)
}

// waitJoined looks at the node until joined holds for it, for at most timeout: a look runs under
// the deadline, and joined holding in an answer that came after it does not count.
func (u *run) waitJoined(ctx context.Context, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	lookCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for {
		node, err := u.status(lookCtx, name)
		if err == nil {
			ok, jerr := u.comp.Bool(orchestration.PlaceJoined, u.d.Join.Joined, map[string]any{"node": node, "role": node["role"]})
			if jerr == nil && ok && time.Now().Before(deadline) {
				return nil
			}
			err = jerr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%s did not join within %s: joined %q does not hold (%v)", name, timeout, u.d.Join.Joined, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(u.Poll, time.Until(deadline))):
		}
	}
}

// status is the node as joined and clusterIdOf read it: its declared node with the materials its
// status reports and the facts its flavor's facts hook answers, none without a facts hook.
func (u *run) status(ctx context.Context, name string) (map[string]any, error) {
	node := map[string]any{}
	for k, v := range u.nodes[name] {
		node[k] = v
	}
	facts := map[string]any{}
	err := u.Call(ctx, name, func(conn *client.Conn) error {
		st, err := conn.Status(ctx, &nodev1.StatusRequest{})
		if err != nil {
			return err
		}
		node["materials"] = orchestration.MaterialsOf(st.GetMaterials())
		if fh := u.d.Facts; fh != nil {
			a, err := hookcall.Call(ctx, conn, hookcall.Request{Hook: fh.Hook, Cluster: u.Cluster, Target: name})
			if err == nil && a.Facts != nil {
				facts = a.Facts
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	node["status"] = map[string]any{u.d.Flavor: facts}
	return node, nil
}

// deliver sends the node its materials and says so.
func (u *run) deliver(ctx context.Context, name string) error {
	if err := u.reach(ctx, name, func() error { return u.DeliverMaterials(ctx, name) }); err != nil {
		return err
	}
	u.say("  materials %s", name)
	return nil
}

// joinTimeout is how long a node has to join: join.timeout, else DefaultJoinTimeout.
func (u *run) joinTimeout() time.Duration {
	if u.d.Join != nil && u.d.Join.Timeout != 0 {
		return time.Duration(u.d.Join.Timeout)
	}
	return orchestration.DefaultJoinTimeout
}

// reach runs call, a call of the node, until the node answers it, for at most the join's timeout:
// a node installed just before may still be booting into its installed system, and does not
// answer yet. A call the node did not answer, as its connection was refused or reset, is made
// again every Poll, and the wait is said once; one the node answered, also with an error, is not.
func (u *run) reach(ctx context.Context, name string, call func() error) error {
	deadline := time.Now().Add(u.joinTimeout())
	said := false
	for {
		err := call()
		if err == nil || !unreached(err) || !time.Now().Before(deadline) {
			return err
		}
		if !said {
			u.say("  %s does not answer yet: %v; waiting for it", name, err)
			said = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(u.Poll, time.Until(deadline))):
		}
	}
}

// unreached reports whether err is that of a call the node did not answer because it was not up:
// its connection was refused, reset or closed, or connect found it unavailable. A node that
// answered, also with an error, was reached.
func unreached(err error) bool {
	if client.FromNode(err) {
		return false
	}
	return connect.CodeOf(err) == connect.CodeUnavailable || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

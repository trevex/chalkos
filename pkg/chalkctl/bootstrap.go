package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/sdk/hookcall"
	sdkmaterials "github.com/trevex/chalkos/pkg/sdk/materials"
	"github.com/trevex/chalkos/pkg/sdk/phase"
)

// bringUp is a cluster's bootstrap and joins, as the descriptor of its images declares them: a
// config apply of the cluster runs it, under the run's lock and fence, before it delivers config.
type bringUp struct {
	a    *app
	s    nodeSet
	f    applyConfigFlags
	b    *orchestration.Bundle
	comp *orchestration.Compiled
	// nodes are the cluster's nodes by name, as a descriptor reads them, with their roles.
	nodes map[string]map[string]any
	names []string
}

// bootstrapAndJoin initializes the cluster when the secrets file does not record it as
// initialized and its images' descriptor declares a bootstrap, and then has every node that
// holds no materials join, wave by wave. A cluster initialized already is checked to be the one
// recorded. A cluster without a bootstrap in its descriptor is left as it is.
func (a *app) bootstrapAndJoin(ctx context.Context, f applyConfigFlags, s nodeSet) error {
	if s.cluster.Partial() || s.creds == nil || s.creds.secrets == nil {
		return nil
	}
	b, err := clusterBundle(s.cluster)
	if err != nil || b == nil || b.Descriptor == nil || b.Descriptor.Bootstrap == nil {
		return err
	}
	comp, err := orchestration.Compile(b)
	if err != nil {
		return err
	}
	u := &bringUp{a: a, s: s, f: f, b: b, comp: comp, nodes: map[string]map[string]any{}, names: s.cluster.NodeNames()}
	for _, name := range u.names {
		docs, err := s.cluster.Documents(name)
		if err != nil {
			return err
		}
		node := orchestration.DeclaredNode(b.Descriptor.Flavor, name, docs)
		node["role"] = comp.DeclaredRoles(node)
		u.nodes[name] = node
	}
	if err := u.initialize(ctx); err != nil {
		return err
	}
	return u.join(ctx)
}

// cluster is the cluster as a descriptor reads it.
func (u *bringUp) cluster() map[string]any {
	var list []any
	for _, name := range u.names {
		list = append(list, u.nodes[name])
	}
	return map[string]any{"name": u.s.cluster.name, "nodes": list}
}

// vars are the variables of an expression about the node, as node and target.
func (u *bringUp) vars(name string) map[string]any {
	n := u.nodes[name]
	return map[string]any{"node": n, "target": n, "role": n["role"], "cluster": u.cluster(), "flags": orchestration.FlagDefaults(u.b.Descriptor)}
}

func (u *bringUp) say(format string, args ...any) { fmt.Fprintf(u.a.stdout, format+"\n", args...) }

// initialize bootstraps the cluster on the first node by name bootstrap selects, which gets its
// materials first, and records the ID clusterId gives; once recorded, it checks that the nodes
// that answer report that ID.
func (u *bringUp) initialize(ctx context.Context) error {
	bs, cluster := u.b.Descriptor.Bootstrap, u.s.cluster.name
	if init := u.s.creds.secrets.InitializedOf(cluster); init != nil {
		return u.checkID(ctx, *init)
	}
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
		return fmt.Errorf("cluster %s: no node is one bootstrap's select %q takes, so none can initialize the cluster", cluster, bs.Select)
	}
	u.say("bootstrap %s on %s", cluster, first)
	if err := u.deliverMaterials(ctx, first); err != nil {
		return err
	}
	r := u.runner(fmt.Sprintf("bootstrap-%s", cluster))
	err := r.Actions(ctx, "bootstrap", orchestration.PlaceBootstrap, bs.Actions, first, nil)
	if denied, ok := errors.AsType[*hookcall.Denied](err); ok && denied.Done(bs.Done) {
		err = nil
	}
	if err != nil {
		return fmt.Errorf("the bootstrap of cluster %s on %s stopped: %w", cluster, first, err)
	}
	vars := u.vars(first)
	vars["steps"] = r.Steps
	v, err := u.comp.Eval(orchestration.PlaceBootstrap, bs.ClusterID, vars)
	if err != nil {
		return fmt.Errorf("bootstrap.clusterId: %w", err)
	}
	id, _ := v.(string)
	now := time.Now()
	s, err := u.a.updateSecrets(ctx, u.f.node.Secrets, func(s *clustersecrets.Secrets) error { return s.SetInitialized(cluster, id, now) })
	if err != nil {
		return err
	}
	*u.s.creds.secrets = s
	u.say("  store     %s initialized at %s, cluster ID %s", cluster, now.UTC().Format(time.RFC3339), id)
	return nil
}

// checkID compares the ID clusterIdOf gives of each node that answers with the recorded one: one
// that differs stops, and so does a cluster none of whose nodes answer. Without clusterIdOf it
// checks nothing.
func (u *bringUp) checkID(ctx context.Context, init clustersecrets.Initialized) error {
	expr := u.b.Descriptor.Bootstrap.ClusterIDOf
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
		if id, _ := v.(string); id != "" && id != init.ID {
			return fmt.Errorf("cluster %s: %s reports the cluster ID %s, but the secrets file records %s, initialized at %s: the cluster was created again behind the secrets file's back",
				u.s.cluster.name, name, id, init.ID, init.At.UTC().Format(time.RFC3339))
		} else if id != "" {
			return nil
		}
	}
	return fmt.Errorf("cluster %s: no node reports its cluster ID (%s), but the secrets file records it as initialized at %s (cluster ID %s). chalkctl never bootstraps an initialized cluster again. Bring a node back, or restore the cluster from a backup",
		u.s.cluster.name, strings.Join(unanswered, "; "), init.At.UTC().Format(time.RFC3339), init.ID)
}

// join has the nodes that hold no materials join, in the waves of join.order: before a wave the
// endpoints join.endpoints names must answer, then each node of the wave gets its materials, at
// most maxParallel at once, and the wave is done once joined holds for each, within the timeout.
func (u *bringUp) join(ctx context.Context) error {
	j := u.b.Descriptor.Join
	var joining []string
	for _, name := range u.names {
		st, err := u.nodeStatus(ctx, name)
		if err != nil {
			return err
		}
		if st.GetMaterials() == nil {
			joining = append(joining, name)
		}
	}
	timeout := time.Duration(j.Timeout)
	if timeout == 0 {
		timeout = orchestration.DefaultJoinTimeout
	}
	for i, w := range j.Order {
		var wave []string
		for _, name := range joining {
			vars := u.vars(name)
			vars["change"] = map[string]any{"image": false, "documents": []any{}, u.b.Descriptor.Flavor: map[string]any{}}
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
				if err := u.deliverMaterials(ctx, name); err != nil {
					return err
				}
			}
			for _, name := range batch {
				if err := u.waitJoined(ctx, name, timeout); err != nil {
					return err
				}
				u.say("join %s: joined", name)
			}
		}
	}
	return nil
}

// endpoints checks that every port of every address of the endpoints join.endpoints names
// answers TCP and TLS.
func (u *bringUp) endpoints(ctx context.Context) error {
	expr := u.b.Descriptor.Join.Endpoints
	if expr == "" {
		return nil
	}
	v, err := u.comp.Eval(orchestration.PlaceEndpoints, expr, map[string]any{"cluster": u.cluster()})
	if err != nil {
		return fmt.Errorf("join.endpoints: %w", err)
	}
	list, _ := v.([]any)
	all, err := clusterEndpoints(u.s.cluster)
	if err != nil {
		return err
	}
	var named []namedEndpoint
	for _, n := range list {
		i := slices.IndexFunc(all, func(e namedEndpoint) bool { return e.name == n })
		if i < 0 {
			return fmt.Errorf("join.endpoints names %v, which no Endpoint document of cluster %s is", n, u.s.cluster.name)
		}
		named = append(named, all[i])
	}
	var failed []string
	for _, c := range checkEndpoints(ctx, u.s.cluster.name, named) {
		if !c.ok() {
			failed = append(failed, fmt.Sprintf("%s %s:%d (%s): TCP %s, TLS %s", c.Endpoint, c.Address, c.Port, c.PortName, c.TCP, c.TLS))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("cluster %s: an endpoint does not answer, so no node joins yet: %s", u.s.cluster.name, strings.Join(failed, "; "))
	}
	for _, e := range named {
		u.say("endpoint  %s answers", e.name)
	}
	return nil
}

// waitJoined polls the node until joined holds for it, for at most timeout.
func (u *bringUp) waitJoined(ctx context.Context, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		node, err := u.status(ctx, name)
		if err == nil {
			ok, err := u.comp.Bool(orchestration.PlaceJoined, u.b.Descriptor.Join.Joined, map[string]any{"node": node, "role": node["role"]})
			if err == nil && ok {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not join within %s: joined %q does not hold (%v)", name, timeout, u.b.Descriptor.Join.Joined, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(u.a.poll()):
		}
	}
}

// status is the node as joined and clusterIdOf read it: its declared node with the facts its
// flavor's facts hook answers, or none without a facts hook.
func (u *bringUp) status(ctx context.Context, name string) (map[string]any, error) {
	node := map[string]any{}
	for k, v := range u.nodes[name] {
		node[k] = v
	}
	facts := map[string]any{}
	if fh := u.b.Descriptor.Facts; fh != nil {
		err := u.s.Call(ctx, name, func(conn *client.Conn) error {
			a, err := hookcall.Call(ctx, conn, hookcall.Request{Hook: fh.Hook, Cluster: u.s.cluster.name, Target: name})
			if err == nil && a.Facts != nil {
				facts = a.Facts
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	node["status"] = map[string]any{u.b.Descriptor.Flavor: facts}
	return node, nil
}

// nodeStatus reads the node's status.
func (u *bringUp) nodeStatus(ctx context.Context, name string) (*nodev1.StatusResponse, error) {
	var st *nodev1.StatusResponse
	err := u.s.Call(ctx, name, func(conn *client.Conn) error {
		var err error
		st, err = conn.Status(ctx, &nodev1.StatusRequest{})
		return err
	})
	return st, err
}

// deliverMaterials sends the node its materials, cut from the secrets file by the declarations of
// its image.
func (u *bringUp) deliverMaterials(ctx context.Context, name string) error {
	ct, err := u.s.cluster.imageContractOf(name)
	if err != nil {
		return err
	}
	d, err := ct.Declarations()
	if err != nil {
		return err
	}
	docs, err := u.s.cluster.Documents(name)
	if err != nil {
		return err
	}
	secrets := *u.s.creds.secrets
	cut, err := sdkmaterials.For(u.s.cluster.flavors, secrets, secretsCluster(u.s.cluster, secrets), d, name, docs, time.Now())
	if err != nil || cut == nil {
		return err
	}
	if err := u.s.Call(ctx, name, func(conn *client.Conn) error {
		_, err := conn.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{Materials: cut})
		return err
	}); err != nil {
		return err
	}
	u.say("  materials %s", name)
	return nil
}

// runner runs the descriptor's actions on the cluster's nodes, printing each answer.
func (u *bringUp) runner(run string) *phase.Runner {
	r := &phase.Runner{Compiled: u.comp, Cluster: u.s.cluster.name, Run: run, Call: u.s.Call, Say: func(format string, args ...any) {
		u.say("  "+format, args...)
	}}
	for _, name := range u.names {
		docs, _ := u.s.cluster.Documents(name)
		r.Nodes = append(r.Nodes, phase.Node{Name: name, Documents: docs})
	}
	return r
}

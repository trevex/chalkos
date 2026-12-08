package bringup

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	"github.com/chalkos-dev/chalkos/pkg/sdk/engine"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk/phase"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
)

// Cluster is the bring-up of a cluster of fleet documents, as chalkctl config apply runs it before
// it delivers config: the bootstrap recorded in the cluster's secrets store, the materials each
// node gets cut from it by the declarations of its image, and the endpoint checks join.endpoints
// names, under a token above every node's fence.
type Cluster struct {
	// Setup is the cluster's run setup: the nodes it calls, the fleet documents' cluster, the
	// secrets store whose recorded bootstrap it checks and whose materials it delivers, and the
	// executor that takes the token. Its Output and ClearPending are not used.
	Setup *runsetup.Setup
	// Record records the cluster's bootstrap with the ID in the secrets store. It should update
	// Setup.Secrets to what it wrote: the materials of the nodes that join after the bootstrap
	// are cut from Setup.Secrets.
	Record func(ctx context.Context, id string) error
	// Poll is the time between two looks at a joining node or at one that does not answer yet.
	Poll time.Duration
	// Say, when set, hears each line of the bring-up.
	Say func(format string, args ...any)
}

// Run brings the cluster up as Run does with the bundle of its nodes' images, under a token it
// takes in store over every node. A partial cluster, one without a secrets store, one whose
// images' bundle cannot be read or one whose descriptor declares no bootstrap is not brought up
// and takes no token: the delivery that follows reads each node's image and names what is wrong
// with it.
func (c Cluster) Run(ctx context.Context, store engine.Store) error {
	s := c.Setup
	if s.Cluster.Partial() || s.Secrets == nil {
		return nil
	}
	b, err := s.Cluster.Bundle()
	if err != nil || b == nil || b.Descriptor == nil || b.Descriptor.Bootstrap == nil {
		return nil
	}
	all := s.Cluster.NodeNames()
	ctx, _, err = engine.Take(ctx, store, s.Nodes, s.TakeRequest(all, all))
	if err != nil {
		return err
	}
	name := s.Cluster.Name()
	r := Request{
		Bundle: b, Cluster: name, Initialized: s.Secrets.InitializedOf(name), Call: s.Nodes.Call, Poll: c.Poll, Say: c.Say,
		DeliverMaterials: c.deliverMaterials, Record: c.Record,
		Endpoints: func(ctx context.Context, names []string) error {
			return joinEndpoints(ctx, s.Cluster, names, c.say)
		},
	}
	for _, n := range all {
		docs, err := s.Cluster.Documents(n)
		if err != nil {
			return err
		}
		r.Nodes = append(r.Nodes, phase.Node{Name: n, Documents: docs})
	}
	return Run(ctx, r)
}

func (c Cluster) say(format string, args ...any) {
	if c.Say != nil {
		c.Say(format, args...)
	}
}

// deliverMaterials sends the node its materials, cut from the secrets store by the declarations
// of its image.
func (c Cluster) deliverMaterials(ctx context.Context, name string) error {
	s := c.Setup
	ct, err := s.Cluster.ImageContract(name)
	if err != nil {
		return err
	}
	d, err := ct.Declarations()
	if err != nil {
		return err
	}
	docs, err := s.Cluster.Documents(name)
	if err != nil {
		return err
	}
	comp, err := s.Cluster.Descriptor(name)
	if err != nil {
		return err
	}
	secrets := *s.Secrets
	cut, err := sdkmaterials.For(s.Cluster.Flavors(), comp, secrets, deliver.SecretsCluster(s.Cluster, secrets), d, name, docs, time.Now())
	if err != nil || cut == nil {
		return err
	}
	return s.Nodes.Call(ctx, name, func(conn *client.Conn) error {
		_, err := conn.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{Materials: cut})
		return err
	})
}

// joinEndpoints checks that every port of every address of the cluster's Endpoint documents of
// the names answers TCP and TLS, and says each that does.
func joinEndpoints(ctx context.Context, c *deliver.Cluster, names []string, say func(format string, args ...any)) error {
	all, err := ClusterEndpoints(c)
	if err != nil {
		return err
	}
	var named []Endpoint
	for _, n := range names {
		i := slices.IndexFunc(all, func(e Endpoint) bool { return e.Name == n })
		if i < 0 {
			return fmt.Errorf("join.endpoints names %s, which no Endpoint document of cluster %s is", n, c.Name())
		}
		named = append(named, all[i])
	}
	var failed []string
	for _, ch := range CheckEndpoints(ctx, c.Name(), named) {
		if !ch.OK() {
			failed = append(failed, fmt.Sprintf("%s %s:%d (%s): TCP %s, TLS %s", ch.Endpoint, ch.Address, ch.Port, ch.PortName, ch.TCP, ch.TLS))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("cluster %s: an endpoint does not answer, so no node joins yet: %s", c.Name(), strings.Join(failed, "; "))
	}
	for _, e := range named {
		say("endpoint  %s answers", e.Name)
	}
	return nil
}

package bringup

import (
	"context"
	"errors"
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

// Cluster is the bring-up of a cluster of cluster files, as chalkctl config apply runs it before
// it delivers config: the bootstrap recorded in the cluster's secrets store, the materials each
// node gets cut from it by the declarations of its image, and the endpoint checks join.endpoints
// names, under a token above every node's fence.
type Cluster struct {
	// Setup is the cluster's run setup: the nodes it calls, the cluster files' cluster, the
	// secrets store whose recorded bootstrap it checks and whose materials it delivers, and the
	// executor that takes the token. Its Output.Say hears the bring-up when Say is nil; its
	// ClearPending is not used.
	Setup *runsetup.Setup
	// Record records the cluster's bootstrap with the ID in the secrets store; Run refuses a nil
	// Record. ctx is the run's, which carries its token and may be cancelled once the bootstrap
	// ran: Record should write regardless, as with context.WithoutCancel, or the next bring-up
	// finds the cluster initialized but not recorded and bootstraps it again. It reads the store
	// again for its write and retries the write when another writer changed the store since;
	// clustersecrets.Secrets.SetInitialized changes nothing for an ID already recorded. It should
	// update Setup.Secrets to what it wrote: the materials of the nodes that join after the
	// bootstrap are cut from Setup.Secrets.
	Record func(ctx context.Context, id string) error
	// Poll is the time between two looks at a joining node or at one that does not answer yet;
	// DefaultPoll when not positive.
	Poll time.Duration
	// Say hears each line of the bring-up; Setup.Output.Say when nil, and nothing when both are.
	Say func(format string, args ...any)
	// OnJoined, when set, hears each node once joined holds for it in this bring-up, and the node
	// that bootstrapped the cluster once its bootstrap answered; it hears a node once per bring-up.
	OnJoined func(ctx context.Context, node string)
	// Await names nodes that hold materials already, whose joined the bring-up waits for, once the
	// nodes without materials joined, and reports, as for a node whose report a stopped bring-up
	// lost; names of no node are ignored.
	Await []string
}

// DefaultPoll is the time between two looks at a node of a Cluster without a Poll of its own.
const DefaultPoll = 3 * time.Second

// ErrNoBundle is the error, wrapping the cause, of a Cluster whose images' orchestration bundle
// cannot be read. Run then takes no token and calls no node; chalkctl goes on to the delivery,
// which reads each node's image and names what is wrong with it.
var ErrNoBundle = errors.New("the orchestration bundle of the cluster's images cannot be read")

// Run brings the cluster up as Run does with the bundle of its nodes' images, under a token it
// takes in store over every node. A partial cluster, one without a secrets store or one whose
// descriptor declares no bootstrap is not brought up and takes no token; neither is one whose
// images' bundle cannot be read, for which Run returns ErrNoBundle.
func (c Cluster) Run(ctx context.Context, store engine.Store) error {
	s := c.Setup
	if s.Cluster.Partial() || s.Secrets == nil {
		return nil
	}
	b, err := s.Cluster.Bundle()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoBundle, err)
	}
	if b == nil || b.Descriptor == nil || b.Descriptor.Bootstrap == nil {
		return nil
	}
	if c.Record == nil {
		return errors.New("bringup.Cluster has no Record to record the cluster's bootstrap with")
	}
	if c.Poll <= 0 {
		c.Poll = DefaultPoll
	}
	if c.Say == nil {
		c.Say = s.Output.Say
	}
	all := s.Cluster.NodeNames()
	ctx, _, err = engine.Take(ctx, store, s.Nodes, s.TakeRequest(all, all))
	if err != nil {
		return err
	}
	name := s.Cluster.Name()
	r := Request{
		Bundle: b, Cluster: name, Initialized: s.Secrets.Initialized, Call: s.Nodes.Call, Poll: c.Poll, Say: c.Say,
		DeliverMaterials: c.deliverMaterials, Record: c.Record, OnJoined: c.OnJoined, Await: c.Await,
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
	cut, err := sdkmaterials.For(s.Cluster.Flavors(), comp, secrets, d, name, docs, time.Now())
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

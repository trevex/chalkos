package chalkctl

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/sdk/bringup"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk/phase"
)

// bootstrapAndJoin brings the cluster s reaches up, as package bringup does, with the bundle of
// its images: a bootstrap recorded in the secrets file sf names, joins whose materials come from
// it, and the endpoint checks of status --endpoints.
func (a *app) bootstrapAndJoin(ctx context.Context, f applyConfigFlags, s nodeSet, b *orchestration.Bundle) error {
	cluster := s.cluster.name
	r := bringup.Request{
		Bundle: b, Cluster: cluster, Initialized: s.creds.secrets.InitializedOf(cluster), Call: s.Call, Poll: a.poll(),
		Say:              func(format string, args ...any) { fmt.Fprintf(a.stdout, format+"\n", args...) },
		DeliverMaterials: func(ctx context.Context, name string) error { return deliverMaterials(ctx, s, name) },
		Endpoints:        func(ctx context.Context, names []string) error { return a.joinEndpoints(ctx, s, names) },
		Record: func(ctx context.Context, id string) error {
			sec, err := a.updateSecrets(ctx, f.node.Secrets, func(sec *clustersecrets.Secrets) error { return sec.SetInitialized(cluster, id, time.Now()) })
			if err == nil {
				*s.creds.secrets = sec
			}
			return err
		},
	}
	for _, name := range s.cluster.NodeNames() {
		docs, err := s.cluster.Documents(name)
		if err != nil {
			return err
		}
		r.Nodes = append(r.Nodes, phase.Node{Name: name, Documents: docs})
	}
	return bringup.Run(ctx, r)
}

// joinEndpoints checks that every port of every address of the cluster's Endpoint documents of
// the names answers TCP and TLS, as status --endpoints checks them.
func (a *app) joinEndpoints(ctx context.Context, s nodeSet, names []string) error {
	all, err := clusterEndpoints(s.cluster)
	if err != nil {
		return err
	}
	var named []namedEndpoint
	for _, n := range names {
		i := slices.IndexFunc(all, func(e namedEndpoint) bool { return e.name == n })
		if i < 0 {
			return fmt.Errorf("join.endpoints names %s, which no Endpoint document of cluster %s is", n, s.cluster.name)
		}
		named = append(named, all[i])
	}
	var failed []string
	for _, c := range checkEndpoints(ctx, s.cluster.name, named) {
		if !c.ok() {
			failed = append(failed, fmt.Sprintf("%s %s:%d (%s): TCP %s, TLS %s", c.Endpoint, c.Address, c.Port, c.PortName, c.TCP, c.TLS))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("cluster %s: an endpoint does not answer, so no node joins yet: %s", s.cluster.name, strings.Join(failed, "; "))
	}
	for _, e := range named {
		fmt.Fprintf(a.stdout, "endpoint  %s answers\n", e.name)
	}
	return nil
}

// deliverMaterials sends the node its materials, cut from the secrets file by the declarations of
// its image.
func deliverMaterials(ctx context.Context, s nodeSet, name string) error {
	ct, err := s.cluster.imageContractOf(name)
	if err != nil {
		return err
	}
	d, err := ct.Declarations()
	if err != nil {
		return err
	}
	docs, err := s.cluster.Documents(name)
	if err != nil {
		return err
	}
	comp, err := s.cluster.descriptorOf(name)
	if err != nil {
		return err
	}
	secrets := *s.creds.secrets
	cut, err := sdkmaterials.For(s.cluster.flavors, comp, secrets, secretsCluster(s.cluster, secrets), d, name, docs, time.Now())
	if err != nil || cut == nil {
		return err
	}
	return s.Call(ctx, name, func(conn *client.Conn) error {
		_, err := conn.ApplyConfig(ctx, &nodev1.ApplyConfigRequest{Materials: cut})
		return err
	})
}

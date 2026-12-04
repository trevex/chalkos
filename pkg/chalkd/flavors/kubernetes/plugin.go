// Package kubernetes is chalkd's Kubernetes flavor: it serves KubernetesService and runs the
// node's Kubernetes loops, the control plane's, the join and the VIP election.
package kubernetes

import (
	"context"
	"fmt"

	"connectrpc.com/connect/v2"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/api/kubernetes/v1/kubernetesv1connect"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	knode "github.com/trevex/chalkos/pkg/kubernetes/node"
	"github.com/trevex/chalkos/pkg/pki"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes/kubefacts"
)

// Plugin is chalkd's Kubernetes flavor: it serves KubernetesService for the node's Kubernetes
// side.
type Plugin struct {
	node flavor.Node
	k    *side
}

var _ flavor.Plugin = (*Plugin)(nil)

// New is the Kubernetes flavor of the node: its Kubernetes side with the paths, hooks and timing
// the options give, chalkd's own for zero fields.
func New(node flavor.Node, o Options) *Plugin { return &Plugin{node: node, k: newSide(o)} }

// Paths are the files the node's Kubernetes side reads and writes; tests write them.
func (p *Plugin) Paths() knode.Paths { return p.k.state.Paths }

// Stop ends the loops for good, as Start does once its context ends. Tests that ran the loops
// through deliveries stop them so.
func (p *Plugin) Stop() { p.k.stop() }

// Flavor is the SDK flavor's image facts alone, all chalkd reads of it, so chalkd links neither
// the SDK's root package nor its rotation driver.
func (p *Plugin) Flavor() sdkflavor.Flavor { return kubefacts.Flavor{} }

func (p *Plugin) Register(server *connect.Server) {
	kubernetesv1connect.RegisterKubernetesServiceHandler(server, p)
}

func (p *Plugin) Permissions() map[string]rpc.Permission {
	return map[string]rpc.Permission{
		kubernetesv1connect.KubernetesServiceStatusProcedure:               {Modes: rpc.NormalOnly, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
		kubernetesv1connect.KubernetesServiceBGPStatusProcedure:            {Modes: rpc.NormalOnly, Role: pki.RoleReader, Console: rpc.ConsoleAllowed},
		kubernetesv1connect.KubernetesServiceBootstrapProcedure:            {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true},
		kubernetesv1connect.KubernetesServiceEtcdMembersProcedure:          {Modes: rpc.NormalOnly, Role: pki.RoleReader},
		kubernetesv1connect.KubernetesServiceEtcdRemoveMemberProcedure:     {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true},
		kubernetesv1connect.KubernetesServiceEtcdLeaveProcedure:            {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true},
		kubernetesv1connect.KubernetesServiceRenewNodeCertificateProcedure: {Modes: rpc.NormalOnly, Role: pki.RoleNode},
		kubernetesv1connect.KubernetesServiceRotationStepProcedure:         {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true},
		kubernetesv1connect.KubernetesServiceDrainNodeProcedure:            {Modes: rpc.NormalOnly, Role: pki.RoleOperator, Fenced: true},
		kubernetesv1connect.KubernetesServiceUncordonNodeProcedure:         {Modes: rpc.NormalOnly, Role: pki.RoleOperator, Fenced: true},
		kubernetesv1connect.KubernetesServiceRevokeNodeProcedure:           {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true},
		kubernetesv1connect.KubernetesServiceUnrevokeNodeProcedure:         {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true},
		kubernetesv1connect.KubernetesServicePruneRevokedProcedure:         {Modes: rpc.NormalOnly, Role: pki.RoleAdmin, Fenced: true},
	}
}

// Start runs the loops until ctx ends, then stops them, which releases the VIPs and closes the
// etcd clients.
func (p *Plugin) Start(ctx context.Context) error {
	p.k.startLoops()
	<-ctx.Done()
	p.k.stop()
	return nil
}

func (p *Plugin) Status(ctx context.Context, _ *kubernetesv1.StatusRequest) (*kubernetesv1.StatusResponse, error) {
	st, err := p.k.status(ctx)
	if err != nil {
		return nil, fmt.Errorf("kubernetes: %w", err)
	}
	return st, nil
}

var _ flavor.Actions = (*Plugin)(nil)

// Actions start chalkd's Kubernetes loops again: restart every loop, which reads the cluster when
// it starts; reload the control plane's loop, which reads the materials and applies the control
// plane's objects.
func (p *Plugin) Actions() map[string]func(context.Context) error {
	return map[string]func(context.Context) error{
		"restart": func(ctx context.Context) error { p.k.restart(ctx); return nil },
		"reload":  func(context.Context) error { p.k.reloadControlPlane(); return nil },
	}
}

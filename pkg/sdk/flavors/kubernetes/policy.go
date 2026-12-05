package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/client"
	imageflavor "github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/poll"
	"github.com/trevex/chalkos/pkg/sdk/engine"
	sdkflavor "github.com/trevex/chalkos/pkg/sdk/flavor"
	"github.com/trevex/chalkos/pkg/strs"
)

var _ engine.Orchestrated = Flavor{}

// Policy is the Kubernetes flavor's part in a run: control planes coordinate, one at a time, and
// keep etcd's quorum; nodes of the cluster are drained before a reboot, waited for until their
// Node is Ready, and uncordoned after. Its version-skew constraint orders a delivery that changes
// the API server: control planes first, each held for etcd's quorum and on trial until its
// components run the new images. Its options are allowDowntime, allowDowngrade and
// deleteEmptydirData, "true" or "false".
func (Flavor) Policy(p engine.PolicyParams) engine.Policy { return policy{p, &sync.Map{}} }

type policy struct {
	engine.PolicyParams
	// allowed are the disruptions the run said it accepts, by node and phase, so each is said
	// once.
	allowed *sync.Map
}

func (policy) Flavor() string { return imageflavor.Kubernetes }

func (p policy) Constraints() []engine.Constraint { return []engine.Constraint{skew{p}} }

// NoCoordinator says that the node is drained through a control plane, which the cluster lacks.
func (policy) NoCoordinator(name string) error {
	return fmt.Errorf("%s is drained through a control plane, but the cluster has none to ask; pass --fleet, or give a control plane's address with --address", name)
}

// option reports whether the run sets the option.
func (p policy) option(name string) bool { return p.Options[name] == "true" }

func coordinator(r sdkflavor.Role) bool { return r.Coordinator }
func member(r sdkflavor.Role) bool      { return r.Member }

func (p policy) Phase(ph engine.Phase) engine.PhaseSpec {
	switch ph {
	case engine.BeforeReboot:
		return engine.PhaseSpec{
			Gates:   []engine.Hook{{Name: "etcd-quorum", When: coordinator, Run: p.quorum(true)}},
			Actions: []engine.Hook{{Name: "drain", When: member, Run: p.drain}},
			Timeout: p.GateWait,
		}
	case engine.Ready:
		return engine.PhaseSpec{Gates: []engine.Hook{{Name: "node-ready", When: member, Run: nodeReady}}}
	case engine.AfterReboot:
		return engine.PhaseSpec{Actions: []engine.Hook{{Name: "uncordon", When: member, Completion: true, Run: uncordon}}}
	case engine.BeforeDelivery:
		return engine.PhaseSpec{
			Gates:   []engine.Hook{{Name: "etcd-quorum", When: coordinator, Run: p.quorum(false)}},
			Timeout: p.GateWait,
		}
	case engine.Delivered:
		return engine.PhaseSpec{Gates: []engine.Hook{{Name: "components-current", Run: componentsCurrent}}}
	}
	return engine.PhaseSpec{}
}

// viaControlPlanes calls fn on a control plane as x.Via does, and names the control planes when
// the cluster has none.
func viaControlPlanes(ctx context.Context, x engine.Exec, prefer string, next func(error) bool, fn func(conn *client.Conn) error) error {
	_, err := x.Via(ctx, prefer, next, fn)
	if errors.Is(err, engine.ErrNoCoordinator) {
		return errors.New("the cluster has no control-plane node to ask; pass --fleet")
	}
	return err
}

// quorum is the gate that etcd keeps its quorum while the control plane reboots or, with reboot
// false, restarts its API server: its other voters must be healthy and enough. With one or two
// voters they never are, which only allowDowntime or the run's AllowDisruption accepts. The
// engine retries it for the phase's timeout, as etcd may need a moment after the previous control
// plane came back.
func (p policy) quorum(reboot bool) func(ctx context.Context, x engine.Exec, name string) error {
	return func(ctx context.Context, x engine.Exec, name string) error {
		reason, err := quorumOnce(ctx, x, p.AllowDisruption || p.option("allowDowntime"), name, reboot)
		phase := engine.BeforeDelivery
		if reboot {
			phase = engine.BeforeReboot
		}
		// The run's trail keeps the reason it went ahead, in the words of a descriptor's gate.
		if reason == "" {
			return err
		}
		if _, said := p.allowed.LoadOrStore(name+"/"+string(phase), true); !said {
			x.Say("%s: %s gate etcd-quorum: disruptive, allowed: %q", name, phase, reason)
		}
		return err
	}
}

// quorumOnce checks the quorum once, and returns why the node takes the cluster's API down when
// allowDowntime lets it pass all the same. A reboot keeps every voter, so the quorum counts them
// all, the rebooting one included; etcd.CheckQuorum counts a removal's quorum over the voters
// left. With 4 voters a reboot needs 3 healthy others, a removal 2.
func quorumOnce(ctx context.Context, x engine.Exec, allowDowntime bool, name string, reboot bool) (string, error) {
	var resp *kubernetesv1.EtcdMembersResponse
	err := viaControlPlanes(ctx, x, name, TryNextControlPlane, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.EtcdMembersResponse, error) {
		return Client(conn).EtcdMembers(ctx, &kubernetesv1.EtcdMembersRequest{})
	}))
	if err != nil {
		return "", fmt.Errorf("etcd's members: %w", err)
	}
	voters, healthy, own := 0, 0, false
	for _, m := range resp.Members {
		switch {
		case m.Learner:
			return "", fmt.Errorf("etcd member %s is a learner yet; upgrade once it joined", m.Name)
		case m.Name == name:
			own = true
		case m.Unhealthy == "":
			healthy++
		}
		voters++
	}
	quorum := voters/2 + 1
	switch {
	case !own:
		// A control plane that is no etcd member takes nothing of etcd down.
		return "", nil
	case voters-1 < quorum:
		reason := fmt.Sprintf("etcd has %s, and without %s fewer than the %d its quorum needs: it and the API server are down while %s reboots", strs.Count(voters, "voter"), name, quorum, name)
		if !reboot {
			others := "no other control plane"
			if voters > 1 {
				others = strs.Count(voters-1, "other control plane")
			}
			reason = fmt.Sprintf("the API server of %s restarts, and with %s the cluster's API may be unavailable meanwhile", name, others)
		}
		if allowDowntime {
			return reason, nil
		}
		return "", poll.Permanent{Err: fmt.Errorf("%s; pass --allow-downtime to accept that", reason)}
	case healthy < quorum:
		return "", fmt.Errorf("without %s etcd has %s of %d, fewer than the %d its quorum needs", name, strs.Count(healthy, "healthy voter"), voters, quorum)
	}
	return "", nil
}

// drainElsewhere reports whether a drain that failed so may be run on another control plane: not
// after it timed out, when the node's pods may still be stopping and another drain would only
// wait as long again.
func drainElsewhere(err error) bool {
	return connect.CodeOf(err) != connect.CodeDeadlineExceeded && TryNextControlPlane(err)
}

// drain cordons a node of the cluster and evicts its pods.
func (p policy) drain(ctx context.Context, x engine.Exec, name string) error {
	var resp *kubernetesv1.DrainNodeResponse
	err := viaControlPlanes(ctx, x, name, drainElsewhere, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.DrainNodeResponse, error) {
		return Client(conn).DrainNode(client.Unbounded(ctx), &kubernetesv1.DrainNodeRequest{Node: name, TimeoutSeconds: uint32(p.Timeout / time.Second), DeleteEmptydirData: p.option("deleteEmptydirData")})
	}))
	if err != nil {
		return fmt.Errorf("drain %s: %w", name, err)
	}
	cordon := "cordoned"
	if !resp.Marked {
		cordon = "was cordoned before and stays so"
	}
	x.Say("%s: %s, evicted %s, kept %d", name, cordon, strs.Count(len(resp.Evicted), "pod"), len(resp.Kept)+len(resp.Unmanaged))
	if len(resp.Unmanaged) > 0 {
		x.Say("%s: keeps pods without a controller: %s; nothing starts them elsewhere, and they are deleted for good if the node stays down longer than their tolerations allow", name, strings.Join(resp.Unmanaged, ", "))
	}
	return nil
}

// uncordon makes a node of the cluster schedulable again, when the run cordoned it.
func uncordon(ctx context.Context, x engine.Exec, name string) error {
	var resp *kubernetesv1.UncordonNodeResponse
	err := viaControlPlanes(ctx, x, name, TryNextControlPlane, sdkflavor.Fetch(&resp, func(conn *client.Conn) (*kubernetesv1.UncordonNodeResponse, error) {
		return Client(conn).UncordonNode(ctx, &kubernetesv1.UncordonNodeRequest{Node: name})
	}))
	if err != nil {
		return fmt.Errorf("uncordon %s: %w", name, err)
	}
	if resp.Uncordoned {
		x.Say("%s: uncordoned", name)
	}
	return nil
}

// nodeReady checks that the Node of a node of the cluster is Ready.
func nodeReady(ctx context.Context, x engine.Exec, name string) error {
	return x.Call(ctx, name, func(conn *client.Conn) error {
		k, err := Status(ctx, conn)
		if err != nil {
			return err
		}
		if k.GetNodeReady() != "True" {
			return fmt.Errorf("its Node is not Ready: %s", k.GetNodeReady())
		}
		return nil
	})
}

// componentsCurrent checks that a node of the cluster has its Node Ready, or held back by its
// container network alone, and on a control plane that its static pods run the images its config
// names and are Ready. A node that is no part of the cluster yet has nothing to check.
func componentsCurrent(ctx context.Context, x engine.Exec, name string) error {
	return x.Call(ctx, name, func(conn *client.Conn) error {
		k, err := Status(ctx, conn)
		if err != nil {
			return err
		}
		return deliveredOf(k)
	})
}

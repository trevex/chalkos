// Package rotate gives the rotation driver a cluster's nodes from its cluster documents and tells
// when a rotation that waits for its nodes has waited too long: what chalkctl rotate and the
// controller both need around rotation.Driver.Step.
package rotate

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/poll"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	sdkmaterials "github.com/chalkos-dev/chalkos/pkg/sdk/materials"
	"github.com/chalkos-dev/chalkos/pkg/sdk/rotation"
)

// Nodes are the cluster's nodes as the driver takes them: coordinators first, each group in name
// order, each node with its documents and the declarations of the image the cluster documents give
// it. The driver leaves out the revoked ones.
func Nodes(c *deliver.Cluster) ([]rotation.Node, error) {
	names, err := inOrder(c)
	if err != nil {
		return nil, err
	}
	var nodes []rotation.Node
	for _, name := range names {
		docs, err := c.Documents(name)
		if err != nil {
			return nil, err
		}
		ct, err := c.ImageContract(name)
		if err != nil {
			return nil, err
		}
		d, err := ct.Declarations()
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, rotation.Node{Name: name, Documents: docs, Declarations: d})
	}
	return nodes, nil
}

// inOrder is the cluster's nodes, the coordinators first, each group in name order.
func inOrder(c *deliver.Cluster) ([]string, error) {
	var first, rest []string
	for _, name := range c.NodeNames() {
		ok, err := Coordinator(c, name)
		if err != nil {
			return nil, err
		}
		if ok {
			first = append(first, name)
		} else {
			rest = append(rest, name)
		}
	}
	return append(first, rest...), nil
}

// Coordinator reports whether a flavor the cluster knows declares the node a coordinator in the
// cluster's documents, or, when none declares roles, the descriptor of the node's image.
func Coordinator(c *deliver.Cluster, name string) (bool, error) {
	roles := sdkflavor.Hooks[sdkflavor.Roles](c.Flavors())
	if len(roles) == 0 {
		comp, err := c.Descriptor(name)
		if err != nil || comp == nil {
			return false, err
		}
		docs, err := c.Documents(name)
		if err != nil {
			return false, err
		}
		return sdkmaterials.DescriptorRole(comp, name, docs).Coordinator, nil
	}
	declared := false
	for _, r := range roles {
		role, err := r.DeclaredRole(c, name)
		if err != nil {
			return false, err
		}
		declared = declared || role.Coordinator
	}
	return declared, nil
}

// Waits are the nodes a rotation waits for, each since it was first waited for the same thing.
type Waits struct {
	// timeout bounds a wait for one thing; silence is how long a node may not answer where the
	// driver needs an answer before it sends the node anything.
	timeout, silence time.Duration
	since            map[string]*waited
}

type waited struct {
	what   string
	at     time.Time
	silent poll.Sustained
}

// NewWaits are the waits of a rotation with the timeout and silence.
func NewWaits(timeout, silence time.Duration) *Waits {
	return &Waits{timeout: timeout, silence: silence, since: map[string]*waited{}}
}

// Stop is the error that ends the rotation at waits: a delivery that failed, a node waited for
// the timeout, or one that did not answer for the silence; nil while it waits on. It names every
// node that ends it. A failed delivery ends it after the Step that tried every node, without
// waiting for the nodes it delivered to to confirm: the next Step looks at them again. Stop reads
// time.Now, so a synctest bubble fakes both the timeout and the silence.
func (w *Waits) Stop(waits []rotation.NodeWait) error {
	now := time.Now()
	seen := map[string]bool{}
	var failed []string
	for _, n := range waits {
		seen[n.Node] = true
		if n.Failed {
			failed = append(failed, sdkflavor.Named(n.Node, n.Err).Error())
			continue
		}
		s := w.since[n.Node]
		if s == nil || s.what != n.What {
			s = &waited{what: n.What, at: now, silent: poll.Sustained{Window: w.silence}}
			w.since[n.Node] = s
		}
		if !n.Unanswered {
			s.silent.Reset()
		}
		switch {
		case n.Unanswered && s.silent.Holds():
			// The sentence names the node, so the error goes without its name.
			failed = append(failed, sdkflavor.Named(n.Node, fmt.Errorf("%s does not answer: %w", n.Node, sdkflavor.Unnamed(n.Node, n.Err))).Error())
		case now.Sub(s.at) >= w.timeout:
			failed = append(failed, sdkflavor.Named(n.Node, fmt.Errorf("waiting for %s: %w", n.What, n.Err)).Error())
		}
	}
	for name := range w.since {
		if !seen[name] {
			delete(w.since, name)
		}
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

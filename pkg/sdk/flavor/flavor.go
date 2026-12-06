// Package flavor is what a flavor declares once for every program: the SDK, chalkctl, chalkd and
// the console find its optional parts by type assertion on a Flavor, and each program's adapter
// package adds only what needs that program's runtime: chalkd's Node, chalkctl's commands and
// terminal, the console's TUI. It imports low-level packages alone, so pkg/sdk, pkg/sdk/rotation
// and every flavor's own packages import it.
package flavor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/outputs"
	"github.com/trevex/chalkos/pkg/schema"
)

// Flavor is a flavor's part shared by every program.
type Flavor interface {
	// Name is the flavor, as /etc/chalkos/flavor and a node's Info name it.
	Name() string
}

// Set is the flavors a program knows; the zero Set serves plain images.
type Set []Flavor

// Check refuses two flavors of one name.
func (s Set) Check() error {
	seen := map[string]bool{}
	for _, f := range s {
		if seen[f.Name()] {
			return fmt.Errorf("two flavors are called %s", f.Name())
		}
		seen[f.Name()] = true
	}
	return nil
}

// Hooks are the flavors of s that implement the part T, in the set's order.
func Hooks[T any](s Set) []T {
	var list []T
	for _, f := range s {
		if h, ok := f.(T); ok {
			list = append(list, h)
		}
	}
	return list
}

// NodeDocuments are the documents a node gets of docs, after every flavor's Documents filter.
func (s Set) NodeDocuments(docs []config.Document) []config.Document {
	for _, d := range Hooks[Documents](s) {
		docs = d.NodeDocuments(docs)
	}
	return docs
}

// ContractFacts are the facts of the flavor of an image's contract, whose files read reads by their
// names in the image's directory; nil for an image whose flavor has none. An image carries one
// flavor, so the facts of two are refused.
func (s Set) ContractFacts(read func(name string) ([]byte, error)) (*anypb.Any, error) {
	var facts *anypb.Any
	var first Flavor
	for _, f := range s {
		p, ok := f.(ImageFacts)
		if !ok {
			continue
		}
		got, err := p.ContractFacts(read)
		if err != nil {
			return nil, err
		}
		if got == nil {
			continue
		}
		if facts != nil {
			return nil, fmt.Errorf("the image's contract carries facts of the %s and %s flavors", first.Name(), f.Name())
		}
		facts, first = got, f
	}
	return facts, nil
}

// Target adds to t the translation of an image with the facts, which are not nil, by the first
// flavor that claims them; claimed is false when none does.
func (s Set) Target(facts *anypb.Any, t *config.Target) (claimed bool, err error) {
	for _, p := range Hooks[ImageFacts](s) {
		if claimed, err = p.Target(facts, t); claimed || err != nil {
			return claimed, err
		}
	}
	return false, nil
}

// ImageFacts is a flavor whose images carry facts config is translated with.
type ImageFacts interface {
	// ContractFacts reads the facts of an image's contract: read takes a file name within the
	// image's directory, as its contract layer holds it. They are nil for an image without them.
	ContractFacts(read func(name string) ([]byte, error)) (*anypb.Any, error)
	// Target adds to t's translators the flavor's translation of an image with the facts; claimed
	// is false for facts of another flavor.
	Target(facts *anypb.Any, t *config.Target) (claimed bool, err error)
}

// Validators is a flavor that links the Go code of its images' validator programs, which run
// in-process wherever config is checked against a node's image, so config is refused before it
// reaches the node. The image runs its own programs again, which decide.
type Validators interface {
	// Validators are the flavor's validators that an image of the schemas runs, by the names the
	// image gives them; none for an image without the flavor's kinds.
	Validators(s *schema.Schemas) []outputs.LinkedValidator
}

// Documents is a flavor that filters the documents a node gets.
type Documents interface {
	// NodeDocuments are the documents of a node's files that the node gets: docs or a new slice,
	// with no document changed.
	NodeDocuments(docs []config.Document) []config.Document
}

// Status reads the flavor's part of a node's status; the programs' adapters write it.
type Status interface {
	// ReadStatus reads the flavor's part of the status of the node conn reaches, whose image
	// carries the flavor.
	ReadStatus(ctx context.Context, conn *client.Conn) (Section, error)
}

// Section is a flavor's part of a node's status.
type Section struct {
	// Message is the flavor's status as its service answers it; status -o json prints it under
	// the flavor's name.
	Message proto.Message
	// Problems are what the section shows wrong, each in a few words, which status summaries and
	// the console count.
	Problems []string
}

// Roles is a flavor whose nodes take parts in its cluster that change how a rollout treats
// them.
type Roles interface {
	// DeclaredRole reads the node's part from the cluster's documents: its Names and whether it is
	// a Coordinator. It does not know whether the node serves the cluster yet, so Member and Held
	// stay unset.
	DeclaredRole(c Cluster, node string) (Role, error)
	// ObservedRole asks the node conn reaches for its part.
	ObservedRole(ctx context.Context, conn *client.Conn) (Role, error)
}

// Role is a node's part in its flavor's cluster.
type Role struct {
	// Names are the flavor's names of the part, such as "controlplane".
	Names []string
	// Coordinator is set for a node that acts for the others; coordinators go first, one at a
	// time.
	Coordinator bool
	// Member is set for a node that serves the cluster, which a rollout releases only once it does
	// again, and which stays held after it fell back.
	Member bool
	// Held completes "it stays" for a held member, such as "cordoned".
	Held string
}

// NodeCAHolders is a flavor some of whose nodes hold the node CA and renew node certificates
// with it, as Kubernetes's control planes do.
type NodeCAHolders interface {
	// NodeCAHolders are the cluster's nodes that hold the node CA.
	NodeCAHolders(c Cluster) []string
}

// Revoker is a flavor's part of a revocation: what the cluster's own software must refuse beyond
// chalkd, such as Kubernetes's admission of retired node names.
type Revoker interface {
	// Revoke applies the entry through nodes, which reach the cluster under the command's fence,
	// and returns a line that says what it did; "" for an entry the flavor needs nothing for.
	Revoke(ctx context.Context, nodes Nodes, e Entry) (string, error)
}

// Entry is a revocation as a flavor sees it: a cutoff (Retired false) or a retired name.
type Entry struct {
	Name         string
	IssuedBefore time.Time
	Retired      bool
}

// ClusterChecks is a flavor that checks a cluster's nodes together.
type ClusterChecks interface {
	// CheckCluster refuses the cluster's nodes when their documents do not go together, such as
	// nodes of one cluster that describe it differently.
	CheckCluster(c Cluster) error
	// ClusterWarnings are what the documents of the cluster's nodes together warrant a warning
	// for, such as a setting whose default leaves the cluster open.
	ClusterWarnings(c Cluster) []string
}

// Cluster is what a program knows of a cluster: chalkctl's fleet documents, a rotation's nodes,
// later a fleet's documents.
type Cluster interface {
	// Name is the cluster's name in messages.
	Name() string
	// Partial reports whether the cluster is known without its nodes' documents.
	Partial() bool
	// NodeNames are the cluster's nodes in name order; none on a partial cluster.
	NodeNames() []string
	// Documents are the node's documents after Set.NodeDocuments; none on a partial cluster.
	// Callers read them and never change them.
	Documents(node string) ([]config.Document, error)
}

// Nodes reaches a cluster's nodes with one set of credentials.
type Nodes interface {
	// Cluster is the cluster the nodes are of.
	Cluster() Cluster
	// Call runs fn on a connection to the installed node; fn's error names the node.
	Call(ctx context.Context, node string, fn func(conn *client.Conn) error) error
	// ViaFirst calls fn on the first of names that answers, moving on past those whose error next
	// accepts, and returns the node that answered. The error names the node that gave it.
	ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error)
}

// ViaFirst calls fn through call on the first of names that answers, moving on past those whose
// error next accepts, and returns the node that answered; the error names the node that gave it.
// It implements Nodes.ViaFirst on top of Nodes.Call.
func ViaFirst(ctx context.Context, call func(context.Context, string, func(*client.Conn) error) error, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	if len(names) == 0 {
		return "", errors.New("no node to ask")
	}
	var last error
	for _, name := range names {
		err := call(ctx, name, fn)
		if err == nil {
			return name, nil
		}
		last = Named(name, err)
		if !next(err) {
			return "", last
		}
	}
	return "", fmt.Errorf("none of %s answered: %w", strings.Join(names, ", "), last)
}

// Fetch returns a callback for Call and ViaFirst that runs rpc and keeps its response's message
// in *msg.
func Fetch[T any](msg **T, rpc func(conn *client.Conn) (*T, error)) func(conn *client.Conn) error {
	return func(conn *client.Conn) error {
		res, err := rpc(conn)
		if err == nil {
			*msg = res
		}
		return err
	}
}

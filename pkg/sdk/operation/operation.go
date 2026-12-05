// Package operation runs a flavor's operations: hook calls on nodes their CEL selects, leaves
// issued from the cluster's managed CAs, templates rendered, outputs written. It runs as the
// holder of the secrets file, or of a client file for an operation that issues nothing.
package operation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/orchestration"
	"github.com/trevex/chalkos/pkg/sdk/hookcall"
)

// Request is one run of an operation.
type Request struct {
	Bundle *orchestration.Bundle
	// Name is the operation's name; Args its arguments by name, those not given taking their
	// defaults.
	Name string
	Args map[string]any
	// Cluster is the cluster's name, and Secrets the secrets file an issue step issues from;
	// the zero value for an operation that issues nothing.
	Cluster string
	Secrets clustersecrets.Secrets
	// Documents are each node's desired documents, by name: a hook step's on selects nodes by the
	// roles they declare, and config.documents and endpoints are the first node's.
	Documents map[string][]config.Document
	// Dial reaches a node; ctx carries the fence a write hook's call needs.
	Dial func(ctx context.Context, node string) (*client.Conn, error)
	// Outputs are the paths of outputs to files, by output name, "-" for standard output; an
	// output not named goes to its file's default path, or to standard output without a file.
	Outputs map[string]string
	// Overwrite lets an output replace a file.
	Overwrite bool
	Now       func() time.Time
	// Out is standard output, which outputs without a file go to, and Log where the trail's
	// lines go as the steps end.
	Out, Log io.Writer
}

// Result is what the run did: its trail, with credentials as digests.
type Result struct {
	Trail []string
}

// Run runs the operation's steps in order and writes their outputs. A hook step that answers
// RETRY is asked again after its delay until ctx ends; DENIED or a failed hook ends the run.
func Run(ctx context.Context, r Request) (*Result, error) {
	op, ok := r.Bundle.Descriptor.Operations[r.Name]
	if !ok {
		return nil, fmt.Errorf("the flavor %s has no operation %s", r.Bundle.Descriptor.Flavor, r.Name)
	}
	c, err := orchestration.Compile(r.Bundle)
	if err != nil {
		return nil, err
	}
	args, err := withDefaults(op, r.Args)
	if err != nil {
		return nil, err
	}
	id := make([]byte, 4)
	rand.Read(id)
	x := &run{Request: r, op: op, c: c, id: "op-" + hex.EncodeToString(id), steps: map[string]any{}, res: &Result{}}
	if x.Now == nil {
		x.Now = time.Now
	}
	x.vars = map[string]any{
		"args": args, "steps": x.steps, "cluster": map[string]any{"name": r.Cluster},
		"flags": flagDefaults(r.Bundle.Descriptor), "materials": materialVars(r.Secrets, r.Cluster),
	}
	x.vars["config"], x.vars["endpoints"] = x.documentVars()
	for _, s := range op.Steps {
		// A step that has not begun when the operation's time is up does nothing.
		if err := ctx.Err(); err != nil {
			return x.res, fmt.Errorf("%s: %w", s.Key(), err)
		}
		var v stepValue
		var err error
		switch s.Engine {
		case orchestration.EngineIssue:
			v, err = x.issue(s)
		case orchestration.EngineRender:
			v, err = x.render(s)
		default:
			v, err = x.hook(ctx, s)
		}
		if err != nil {
			return x.res, fmt.Errorf("%s: %w", s.Key(), err)
		}
		x.steps[s.Key()] = v.vars()
		if s.Output != nil {
			if err := ctx.Err(); err != nil {
				return x.res, fmt.Errorf("%s: %w", s.Key(), err)
			}
			if err := x.output(*s.Output, v); err != nil {
				return x.res, err
			}
		}
	}
	return x.res, nil
}

// run is a run of an operation.
type run struct {
	Request
	op    orchestration.Operation
	c     *orchestration.Compiled
	id    string
	vars  map[string]any
	steps map[string]any
	res   *Result
}

// stepValue is what a step gives: what later steps read of it as steps.<name>, and its outputs
// in each form.
type stepValue interface {
	vars() any
	// text is the step's text; data its value as JSON gives it.
	text() string
	data() any
}

// trail adds a line to the trail and writes it to Log.
func (x *run) trail(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	x.res.Trail = append(x.res.Trail, line)
	if x.Log != nil {
		fmt.Fprintln(x.Log, line)
	}
}

// line is a trail line of the step's word, what it did and its result.
func line(word, what, result string) string {
	return strings.TrimRight(fmt.Sprintf("%-7s %-51s %s", word, what, result), " ")
}

// eval evaluates an expression of the operation's steps.
func (x *run) eval(expr string) (any, error) {
	return x.c.EvalOp(orchestration.PlaceOperation, x.Name, expr, x.vars)
}

// hookValue is a hook step's answer: its facts, which later steps read, and its message, its
// text.
type hookValue struct {
	facts   map[string]any
	message string
}

func (h hookValue) vars() any    { return h.facts }
func (h hookValue) text() string { return h.message }
func (h hookValue) data() any    { return h.facts }

// hook calls the step's hook on one node its on.anyOf selects, past those it does not reach, or
// on every node its on.each selects, in name order. The facts of an on.each step are each
// node's, by name.
func (x *run) hook(ctx context.Context, s orchestration.OpStep) (stepValue, error) {
	expr := s.On.AnyOf
	if expr == "" {
		expr = s.On.Each
	}
	nodes, err := x.matching(expr)
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("no node of cluster %s is one of %q", x.Cluster, expr)
	}
	args := map[string]any{}
	for name, e := range s.Args {
		if args[name], err = x.eval(e); err != nil {
			return nil, fmt.Errorf("the argument %s: %w", name, err)
		}
	}
	in, err := structpb.NewStruct(args)
	if err != nil {
		return nil, err
	}
	write := x.Bundle.Writes(s.Hook)
	if s.On.Each != "" {
		facts := map[string]any{}
		var messages []string
		for _, node := range nodes {
			a, err := x.callOn(ctx, s, node, in)
			if err != nil {
				return nil, err
			}
			facts[node] = a.Facts
			messages = append(messages, node+": "+a.Message)
		}
		return hookValue{facts: facts, message: strings.Join(messages, "\n")}, nil
	}
	var last error
	for _, node := range nodes {
		a, err := x.callOn(ctx, s, node, in)
		if err == nil {
			return hookValue{facts: orEmpty(a.Facts), message: a.Message}, nil
		}
		// A node that answered, whatever it answered, is the step's node. A read passes over a
		// node it did not reach; a write only over one its call never left for, since the node
		// may have run it.
		if answered(err) || write && !client.NotSent(err) || !write && client.FromNode(err) || ctx.Err() != nil {
			return nil, err
		}
		x.trail("%s", line(s.Key(), fmt.Sprintf("%s on %s", s.Hook, node), "not reached: "+err.Error()))
		last = err
	}
	return nil, last
}

// answered reports whether err is the hook's answer, or its failure, rather than a call that did
// not reach its node.
func answered(err error) bool {
	_, denied := errors.AsType[*hookcall.Denied](err)
	_, failed := errors.AsType[*hookcall.Failed](err)
	return denied || failed
}

// callOn calls the step's hook on node, again after each RETRY's delay until ctx ends.
func (x *run) callOn(ctx context.Context, s orchestration.OpStep, node string, args *structpb.Struct) (*hookcall.Answer, error) {
	conn, err := x.Dial(ctx, node)
	if err != nil {
		return nil, client.Unsent(err)
	}
	defer conn.Close()
	what := fmt.Sprintf("%s on %s", s.Hook, node)
	// A credential's message is its value, which the trail never holds.
	message := func(m string) string {
		if s.Output != nil && s.Output.Type == orchestration.OutputCredential {
			return "(credential, redacted)"
		}
		return m
	}
	for attempt := uint32(1); ; attempt++ {
		a, err := hookcall.Call(ctx, conn, hookcall.Request{
			Hook: s.Hook, Cluster: x.Cluster, Run: x.id, Step: x.Name + "/" + s.Key(), Target: node, Args: args, Attempt: attempt,
		})
		retry, ok := errors.AsType[*hookcall.Retry](err)
		switch {
		case err == nil:
			x.trail("%s", line(s.Key(), what, "OK  "+message(a.Message)))
			return a, nil
		case !ok:
			if answered(err) {
				x.trail("%s", line(s.Key(), what, "FAILED"))
			}
			return nil, err
		}
		x.trail("%s", line(s.Key(), what, fmt.Sprintf("RETRY in %s  %s", retry.After, message(retry.Message))))
		wait := retry.After
		if wait <= 0 {
			wait = time.Second
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", ctx.Err(), retry)
		case <-time.After(wait):
		}
	}
}

// matching are the cluster's nodes, by name, for which expr holds as an operation step's on,
// with each node known by its desired documents and its roles over them.
func (x *run) matching(expr string) ([]string, error) {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(x.Documents)) {
		node := x.declaredNode(name)
		role := map[string]any{}
		for r, e := range x.Bundle.Descriptor.Roles {
			ok, err := x.c.Bool(orchestration.PlaceRoles, e, map[string]any{"node": node, "flags": x.vars["flags"]})
			// A role that cannot be evaluated without facts is not the node's.
			role[r] = err == nil && ok
		}
		vars := maps.Clone(x.vars)
		vars["node"], vars["role"] = node, role
		ok, err := x.c.BoolOp(orchestration.PlaceOperationNode, x.Name, expr, vars)
		if err != nil {
			return nil, fmt.Errorf("%s: on %q: %w", name, expr, err)
		}
		if ok {
			names = append(names, name)
		}
	}
	return names, nil
}

// declaredNode is the node as an operation sees it: its desired config as running and desired,
// and no image facts or status.
func (x *run) declaredNode(name string) map[string]any {
	cfg := map[string]any{"version": "", "documents": documentList(x.Documents[name])}
	return map[string]any{
		"name": name, "image": map[string]any{}, "config": cfg,
		"desired": map[string]any{"image": map[string]any{}, "config": cfg},
		"status":  map[string]any{x.Bundle.Descriptor.Flavor: map[string]any{}},
	}
}

// documentList are documents as a descriptor reads them, their Secrets redacted.
func documentList(docs []config.Document) []any {
	out := []any{}
	for _, d := range config.Redact(docs).Documents() {
		spec, _ := d.Object["spec"].(map[string]any)
		out = append(out, map[string]any{"apiVersion": d.APIVersion, "kind": d.Kind, "name": d.Name, "spec": orEmpty(spec)})
	}
	return out
}

// documentVars are config, with the first node's documents by kind, each the document of a kind
// that appears once and the documents by name of one that appears more often, and endpoints, its
// Endpoint documents by name with their URLs by port name.
func (x *run) documentVars() (map[string]any, map[string]any) {
	var docs []config.Document
	if names := slices.Sorted(maps.Keys(x.Documents)); len(names) > 0 {
		docs = x.Documents[names[0]]
	}
	byKind := map[string][]any{}
	for _, d := range documentList(docs) {
		kind := d.(map[string]any)["kind"].(string)
		byKind[kind] = append(byKind[kind], d)
	}
	documents := map[string]any{}
	for kind, ds := range byKind {
		if len(ds) == 1 {
			documents[kind] = ds[0]
			continue
		}
		named := map[string]any{}
		for _, d := range ds {
			named[d.(map[string]any)["name"].(string)] = d
		}
		documents[kind] = named
	}
	endpoints := map[string]any{}
	for _, d := range config.Documents(docs).Of(config.CoreAPI, "Endpoint") {
		e, err := config.Documents(docs).Endpoint(d.Name)
		if err != nil {
			continue
		}
		addresses, ports, urls := []any{}, []any{}, map[string]any{}
		for _, a := range e.Addresses {
			addresses = append(addresses, a.String())
		}
		for _, p := range e.Ports {
			ports = append(ports, map[string]any{"name": p.Name, "port": int64(p.Port)})
			if u, err := e.URL(config.EndpointRef{Name: d.Name, Port: p.Name}); err == nil {
				urls[p.Name] = u
			}
		}
		endpoints[d.Name] = map[string]any{"host": e.Host, "addresses": addresses, "ports": ports, "urls": urls}
	}
	return map[string]any{"documents": documents}, endpoints
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// flagDefaults are the descriptor's flags at their defaults.
func flagDefaults(d *orchestration.Descriptor) map[string]any {
	flags := map[string]any{}
	for name, f := range d.Flags {
		flags[name] = f.Default
	}
	return flags
}

// withDefaults are the arguments given, and each other argument's default, else its type's zero
// value. An argument the operation does not take is refused.
func withDefaults(op orchestration.Operation, given map[string]any) (map[string]any, error) {
	schemas, err := orchestration.ArgSchemas(op)
	if err != nil {
		return nil, err
	}
	args := map[string]any{}
	for name, v := range given {
		if _, ok := schemas[name]; !ok {
			return nil, fmt.Errorf("the operation takes no argument %s", name)
		}
		args[name] = v
	}
	for name, s := range schemas {
		if _, ok := args[name]; ok {
			continue
		}
		switch {
		case s.Default != nil:
			args[name] = s.Default
		case s.Type == "string":
			args[name] = ""
		case s.Type == "boolean":
			args[name] = false
		case s.Type == "integer":
			args[name] = int64(0)
		case s.Type == "array":
			args[name] = []any{}
		}
	}
	return args, nil
}

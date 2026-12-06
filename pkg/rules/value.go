package rules

import (
	"fmt"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"

	"github.com/chalkos-dev/chalkos/pkg/config"
)

// A StringRule is a CEL expression over the config a node runs and the node that gives a string,
// such as the name of the Endpoint a node renews its certificate through. It reads config and
// node, as an effect's rule does, and no facts.
type StringRule struct {
	// Where names the option the expression is of, for its errors.
	Where, Expr string

	program cel.Program
}

// CompileString compiles expr, the expression of the option where.
func CompileString(where, expr string) (*StringRule, error) {
	r := &StringRule{Where: where, Expr: expr}
	fail := func(err error) error { return fmt.Errorf("%s: %q: %w", where, expr, err) }
	base, err := newEnv("config")
	if err != nil {
		return nil, err
	}
	env, parsed, facts, err := parseRule(base, []string{"facts"}, expr)
	switch {
	case err != nil:
		return nil, fail(err)
	case len(facts) > 0:
		return nil, fail(fmt.Errorf("reads facts, which it cannot"))
	}
	if r.program, _, err = program(env, parsed[0], cel.StringType, estimator{}); err != nil {
		return nil, fail(err)
	}
	return r, nil
}

// String evaluates the expression for the node called node running docs.
func (r *StringRule) String(docs config.Redacted, node string) (string, error) {
	out, _, err := r.program.Eval(map[string]any{"config": ConfigOf(docs), "node": nodeOf(node, docs.Documents())})
	if err != nil {
		return "", fmt.Errorf("%s: %s", r.Where, cannotEvaluate("the expression", err, nil))
	}
	s, ok := out.(types.String)
	if !ok {
		return "", fmt.Errorf("%s yields %s, not a string", r.Where, out.Type().TypeName())
	}
	return string(s), nil
}

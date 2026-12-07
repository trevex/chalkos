package operation

import (
	"strings"
	"text/template"

	"github.com/chalkos-dev/chalkos/pkg/orchestration"
)

// rendered is a render step's text.
type rendered string

func (r rendered) vars() any    { return string(r) }
func (r rendered) text() string { return string(r) }
func (r rendered) data() any    { return string(r) }

// render executes the step's template with its values. A value the template names that the step
// does not give is an error.
func (x *run) render(s orchestration.OpStep) (stepValue, error) {
	values := map[string]any{}
	for name, expr := range s.Render.Values {
		v, err := x.eval(expr)
		if err != nil {
			return nil, err
		}
		values[name] = v
	}
	t, err := template.New(s.Key()).Funcs(orchestration.RenderFuncs).Option("missingkey=error").Parse(s.Render.Template)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	if err := t.Execute(&b, values); err != nil {
		return nil, err
	}
	what := s.Key()
	if s.Output != nil {
		what = s.Output.Name
	}
	x.trail("%s", line("render", what, "OK"))
	return rendered(b.String()), nil
}

package orchestration

import (
	"encoding/json"
	"errors"
	"fmt"

	"cel.dev/cel-go/common/types"
)

// Plan is what a descriptor's plan hook answers as its facts: the stages a run takes its nodes
// through, in order.
type Plan struct {
	Stages []Stage `json:"stages"`
}

// RestStage is the name of the stage the engine adds after a plan's stages, for the nodes they
// leave unchanged; a plan's stage may not take it.
const RestStage = "rest"

// The images a stage gives its nodes.
const (
	ImageRunning = "running"
	ImageDesired = "desired"
)

// Stage is a stage of a plan: the nodes Select holds for, in waves of Order (the descriptor's when
// empty), get Config and Image once Requires holds; a stage whose Done holds before it starts is
// skipped. Select is CEL of PlaceStage, Requires and Done of PlaceStageRule; Versions are their
// stage.versions.
type Stage struct {
	Name     string         `json:"name"`
	Select   string         `json:"select"`
	Order    []Wave         `json:"order,omitempty"`
	Config   *StageConfig   `json:"config,omitempty"`
	Image    string         `json:"image"`
	Requires string         `json:"requires,omitempty"`
	Done     string         `json:"done,omitempty"`
	Versions map[string]any `json:"versions,omitempty"`
}

// StageConfig is the config a stage gives its nodes: the desired documents, written "desired",
// or merge patches on each node's running documents, written {"patches": […]}.
type StageConfig struct {
	Desired bool
	Patches []StagePatch
}

// StagePatch is an RFC 7386 merge patch on the running document of the kind and name.
type StagePatch struct {
	Kind  string         `json:"kind"`
	Name  string         `json:"name"`
	Patch map[string]any `json:"patch"`
}

// MarshalJSON writes "desired" or {"patches": […]}.
func (c StageConfig) MarshalJSON() ([]byte, error) {
	if c.Desired {
		return json.Marshal("desired")
	}
	return json.Marshal(map[string][]StagePatch{"patches": c.Patches})
}

// UnmarshalJSON reads "desired" or {"patches": […]}.
func (c *StageConfig) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		if s != "desired" {
			return fmt.Errorf("config: %q; it is \"desired\" or {\"patches\": […]}", s)
		}
		*c = StageConfig{Desired: true}
		return nil
	}
	var m struct {
		Patches []StagePatch `json:"patches"`
	}
	if err := strict(data, &m); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if len(m.Patches) == 0 {
		return errors.New(`config: {"patches": […]} gives no patch`)
	}
	*c = StageConfig{Patches: m.Patches}
	return nil
}

// DecodePlan reads a plan hook's facts, refusing unknown fields and stages without a name, a
// select or an image, of a name taken twice or of the rest stage's name.
func DecodePlan(data []byte) (*Plan, error) {
	var p Plan
	if err := strict(data, &p); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, s := range p.Stages {
		switch {
		case s.Name == "":
			return nil, fmt.Errorf("stages[%d] has no name", i)
		case s.Name == RestStage:
			return nil, fmt.Errorf("stage %s: the engine names the stage after a plan's stages so", s.Name)
		case seen[s.Name]:
			return nil, fmt.Errorf("stage %s comes twice", s.Name)
		case s.Select == "":
			return nil, fmt.Errorf("stage %s selects no nodes", s.Name)
		case s.Image != ImageRunning && s.Image != ImageDesired:
			return nil, fmt.Errorf("stage %s: image %q; it is %q or %q", s.Name, s.Image, ImageRunning, ImageDesired)
		}
		if s.Config != nil {
			patched := map[[2]string]bool{}
			for _, p := range s.Config.Patches {
				k := [2]string{p.Kind, p.Name}
				if patched[k] {
					return nil, fmt.Errorf("stage %s patches %s %s twice", s.Name, p.Kind, p.Name)
				}
				patched[k] = true
			}
		}
		seen[s.Name] = true
	}
	return &p, nil
}

// CheckBool compiles the expression of place, as Eval does on first use, and refuses one that
// gives no bool; one of dynamic type is left to Bool.
func (c *Compiled) CheckBool(place Place, expr string) error {
	p, err := c.program(place, "", expr)
	if err != nil {
		return err
	}
	if out := p.out; !out.IsExactType(types.BoolType) && !out.IsExactType(types.DynType) {
		return fmt.Errorf("%s gives %s, not a bool", expr, out)
	}
	return nil
}

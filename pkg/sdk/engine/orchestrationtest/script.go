// Package orchestrationtest runs a flavor's orchestration descriptor and hooks against a simulated
// cluster in virtual time and gives the run's trail, which an orchestration test compares with a
// golden file. chalkosLib.orchestrationTest writes the test's script; the package's test binary,
// chalkos-orchestration-test, runs it. A script is a scenario of package sim of one cluster and one
// run, which sim simulates; a rotation, which sim does not run, goes to the rotation driver
// against rotationtest's nodes.
package orchestrationtest

// Script is an orchestration test: the run, the nodes with their config and facts, the hooks'
// and cluster health's scripted answers, and the run's flags.
type Script struct {
	// Run is "upgrade", "reboot", "deliver", "rotate" or "bring-up"; Target is the material or
	// group a rotation rotates.
	Run    string `json:"run"`
	Target string `json:"target,omitempty"`
	// Node is the node a reboot reboots; Image the image an upgrade gives every node.
	Node  string                `json:"node,omitempty"`
	Image *ScriptImage          `json:"image,omitempty"`
	Nodes map[string]ScriptNode `json:"nodes"`
	// Hooks script hooks' answers by hook and node, in order, the last one repeating:
	// {"leader-transfer": {"db-2": ["RETRY", "OK"]}}. An answer is "OK [message]", "RETRY [delay
	// [message]]", "DENIED REASON [message]", "FAILED [message]" or "HANG". A hook without answers
	// answers OK.
	Hooks map[string]map[string][]string `json:"hooks,omitempty"`
	// Health is the answers of the descriptor's cluster health hooks on every node, in order, the
	// last one repeating, unless Hooks scripts the hook on that node.
	Health []string `json:"health,omitempty"`
	// Set are --set values by flavor and flag; AllowDisruption, AllowDegraded and MaxUnavailable
	// the flags of the same names.
	Set             map[string]map[string]any `json:"set,omitempty"`
	AllowDisruption bool                      `json:"allowDisruption,omitempty"`
	AllowDegraded   string                    `json:"allowDegraded,omitempty"`
	MaxUnavailable  int                       `json:"maxUnavailable,omitempty"`
}

// ScriptNode is a node of the fake cluster.
type ScriptNode struct {
	// Config is the node's desired documents as YAML or JSON; Running those it runs, Config when
	// empty.
	Config  string `json:"config"`
	Running string `json:"running,omitempty"`
	// Status is node.status: the facts its flavor's facts hook answers, by flavor.
	Status map[string]map[string]any `json:"status,omitempty"`
	// HookFacts are the facts a hook answers with on the node in place of its status, by hook,
	// as a plan hook's stages.
	HookFacts map[string]map[string]any `json:"hookFacts,omitempty"`
	// Image is the flavor facts of the image it runs, node.image.
	Image map[string]any `json:"image,omitempty"`
}

// ScriptImage is the image an upgrade gives the nodes: its name and its flavor facts. It carries
// the same descriptor and hooks as the image the nodes run.
type ScriptImage struct {
	Name  string         `json:"name"`
	Facts map[string]any `json:"facts,omitempty"`
}

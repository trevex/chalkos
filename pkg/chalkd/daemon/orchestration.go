package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/cli"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/orchestration"
)

// orchestrationCommand is chalkd orchestration check, which an image's build runs to check its
// flavor's descriptor against its hooks and write the files the image carries.
func orchestrationCommand() *cobra.Command {
	group := cli.Group(&cobra.Command{Use: "orchestration", Short: "Check a flavor's orchestration descriptor"})
	var flavorName, spec, out, secrets, deliveryCheck string
	check := &cobra.Command{
		Use:   "check [DESCRIPTOR.json]",
		Short: "Check a descriptor against its hooks and write hooks.json and orchestration.json",
		Long: "Check the descriptor against the hooks --hooks names, write hooks.json and the descriptor,\n" +
			"normalised, as orchestration.json to --out, and print each problem on a line of its own.\n" +
			"--hooks maps each hook's name to its builtin, program, role and sandbox, and to describe:\n" +
			"the file holding the description its program, or chalkd hooks describe, printed. Without a\n" +
			"descriptor it writes hooks.json alone. --secrets names the image's secrets.json, whose\n" +
			"materials the descriptor's operations issue from. --delivery-check names the hook chalkd calls\n" +
			"before a delivery changes the node, which must be a delivery check.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var descriptor string
			if len(args) == 1 {
				descriptor = args[0]
			}
			problems, err := checkOrchestration(flavorName, spec, out, secrets, deliveryCheck, descriptor)
			if err != nil {
				return err
			}
			for _, p := range problems {
				fmt.Fprintln(cmd.ErrOrStderr(), p)
			}
			if len(problems) > 0 {
				return cli.Status(1)
			}
			return nil
		},
	}
	check.Flags().StringVar(&flavorName, "flavor", "", "the image's flavor")
	check.Flags().StringVar(&spec, "hooks", "", "the hooks as the image's modules declare them, as JSON")
	check.Flags().StringVar(&out, "out", "", "the directory to write hooks.json and orchestration.json to")
	check.Flags().StringVar(&secrets, "secrets", "", "the image's secrets.json, its declarations of materials")
	check.Flags().StringVar(&deliveryCheck, "delivery-check", "", "the hook chalkd calls before a delivery changes the node")
	for _, f := range []string{"flavor", "hooks", "out"} {
		_ = check.MarkFlagRequired(f)
	}
	group.AddCommand(check)
	return group
}

// hookSpec is what an image's modules declare of a hook, without its schema, which the
// description in the file Describe names gives.
type hookSpec struct {
	Builtin   bool           `json:"builtin"`
	Program   []string       `json:"program"`
	Role      string         `json:"role"`
	Sandbox   map[string]any `json:"sandbox"`
	Materials []string       `json:"materials"`
	Describe  string         `json:"describe"`
}

// checkOrchestration writes the hook table of the hooks the file spec declares, and the
// descriptor, when there is one, to out, and returns the descriptor's problems, checked against
// the declarations of materials in the file secrets, when one is named. deliveryCheck names the
// table's delivery check; empty for none.
func checkOrchestration(flavorName, spec, out, secrets, deliveryCheck, descriptor string) ([]orchestration.Problem, error) {
	data, err := os.ReadFile(spec)
	if err != nil {
		return nil, err
	}
	var specs map[string]hookSpec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&specs); err != nil {
		return nil, fmt.Errorf("%s: %w", spec, err)
	}
	table := hook.Table{APIVersion: hook.TableAPIVersion, Flavor: flavorName, Hooks: map[string]hook.Entry{},
		Points: hook.Points{DeliveryCheck: deliveryCheck}}
	descriptions := map[string]*hookv1.Description{}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(specs)) {
		s := specs[name]
		d, ok := descriptions[s.Describe]
		if !ok {
			if d, err = readDescription(s.Describe); err != nil {
				return nil, fmt.Errorf("hook %s: %w", name, err)
			}
			descriptions[s.Describe] = d
		}
		i := slices.IndexFunc(d.Hooks, func(h *hookv1.HookSchema) bool { return h.Name == name })
		if i < 0 {
			described := make([]string, 0, len(d.Hooks))
			for _, h := range d.Hooks {
				described = append(described, h.Name)
			}
			errs = append(errs, fmt.Errorf("hook %s: its program describes no hook called %s (it describes: %s)", name, name, strings.Join(described, ", ")))
			continue
		}
		schema, err := protojson.Marshal(d.Hooks[i])
		if err != nil {
			return nil, err
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, schema); err != nil {
			return nil, err
		}
		table.Hooks[name] = hook.Entry{Builtin: s.Builtin, Program: s.Program, Role: s.Role, Sandbox: s.Sandbox, Materials: s.Materials, Schema: compact.Bytes()}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	hooks, err := json.MarshalIndent(table, "", "  ")
	if err != nil {
		return nil, err
	}
	hooks = append(hooks, '\n')
	var orch []byte
	if descriptor != "" {
		data, err := os.ReadFile(descriptor)
		if err != nil {
			return nil, err
		}
		d, err := orchestration.Decode(data)
		if err != nil {
			return nil, err
		}
		if d.Flavor != flavorName {
			return nil, fmt.Errorf("%s is of flavor %s; the image's is %s", descriptor, d.Flavor, flavorName)
		}
		if orch, err = json.MarshalIndent(d, "", "  "); err != nil {
			return nil, err
		}
		orch = append(orch, '\n')
	}
	b, err := orchestration.Load(orch, hooks)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(out, hook.TableFile), hooks, 0o644); err != nil {
		return nil, err
	}
	if orch != nil {
		if err := os.WriteFile(filepath.Join(out, orchestration.File), orch, 0o644); err != nil {
			return nil, err
		}
	}
	var decl *materials.Declarations
	if secrets != "" {
		data, err := os.ReadFile(secrets)
		if err != nil {
			return nil, err
		}
		if decl, err = materials.Decode(data); err != nil {
			return nil, fmt.Errorf("%s: %w", secrets, err)
		}
	}
	return orchestration.Check(b, decl), nil
}

// readDescription reads a Description, as chalkd hooks describe prints it, or the ProgramResponse
// of a program that answered METHOD_DESCRIBE.
func readDescription(file string) (*hookv1.Description, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var resp hookv1.ProgramResponse
	if err := protojson.Unmarshal(data, &resp); err == nil && resp.GetDescription() != nil {
		return resp.GetDescription(), nil
	}
	var d hookv1.Description
	if err := protojson.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("%s holds no description: %w", file, err)
	}
	return &d, nil
}

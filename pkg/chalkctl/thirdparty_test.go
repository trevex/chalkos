package chalkctl_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
)

type acmeFlavor struct{}

func (acmeFlavor) Name() string { return "acmedb" }

// acme is a flavor from outside chalkos: one command at the root, in a group of its own.
type acme struct{}

func (acme) Flavor() sdkflavor.Flavor { return acmeFlavor{} }
func (acme) Title() string            { return "Acme" }
func (acme) Commands(h flavor.Host) map[string][]*cobra.Command {
	cmd := &cobra.Command{Use: "acme-backup", Short: "Back up the cluster's databases", Args: cobra.NoArgs}
	cmd.Annotations = flavor.Meta{Credentials: flavor.Admin}.Annotations()
	return map[string][]*cobra.Command{"": {h.Command(cmd, func(flavor.Host, context.Context, []string) error { return nil })}}
}

// chalkctl built with a third flavor lists its command in a help group titled by the flavor.
func TestNewWithAThirdPartyFlavor(t *testing.T) {
	root := chalkctl.New(chalkctl.Options{Flavors: []flavor.Plugin{acme{}}})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--help"})
	if status := chalkctl.Execute(context.Background(), root); status != 0 {
		t.Fatalf("--help exits with %d", status)
	}
	const group = "Acme:\n  acme-backup  Back up the cluster's databases\n\n"
	if help := out.String(); !strings.Contains(help, group) {
		t.Errorf("help lacks the Acme group:\n%s", help)
	}
}

// Two flavors of one name are a programming error of the program that builds chalkctl.
func TestNewRefusesTwoFlavorsOfOneName(t *testing.T) {
	defer func() {
		r := recover()
		err, _ := r.(error)
		if err == nil || !strings.Contains(err.Error(), "two flavors are called acmedb") {
			t.Errorf("recovered %v", r)
		}
	}()
	chalkctl.New(chalkctl.Options{Flavors: []flavor.Plugin{acme{}, acme{}}})
}

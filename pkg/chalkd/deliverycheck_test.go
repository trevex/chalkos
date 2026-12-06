package chalkd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/chalkdtest"
	"github.com/trevex/chalkos/pkg/client"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/command"
	"github.com/trevex/chalkos/pkg/config/slot"
	"github.com/trevex/chalkos/pkg/flavor"
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/hook/runner"
	"github.com/trevex/chalkos/pkg/install"
	"github.com/trevex/chalkos/pkg/reason"
)

// deliveryCheckTable is a hook table whose delivery check is the program check-delivery.
func deliveryCheckTable(t *testing.T) *hook.Table {
	t.Helper()
	schema, err := protojson.Marshal(hook.DeliveryCheck("check-delivery", nil, hook.Reasons("NOT_NOW")).Schema())
	if err != nil {
		t.Fatal(err)
	}
	table, err := hook.ParseTable(fmt.Appendf(nil, `{"apiVersion": "hooks.chalkos.dev/v1", "flavor": "acmedb",
		"hooks": {"check-delivery": {"program": ["/nix/store/aaaa-acmedb/bin/hooks"], "role": "operator", "schema": %s}},
		"points": {"deliveryCheck": "check-delivery"}}`, schema))
	if err != nil {
		t.Fatal(err)
	}
	return table
}

// checkedServer is configServer with a delivery check that answers as answer says, and records
// the deliveries it was told of.
func checkedServer(t *testing.T, answer func(d hook.Delivery) string) (*Server, *[]hook.Delivery) {
	t.Helper()
	s, _ := configServer(t)
	s.HookTable = deliveryCheckTable(t)
	s.HookJournal = (&fakeJournal{}).open
	var seen []hook.Delivery
	s.HookRunner = &fixtureRunner{script: func(_ context.Context, p runner.Program, _ io.Writer) ([]byte, error) {
		var req hookv1.ProgramRequest
		if err := protojson.Unmarshal(p.Stdin, &req); err != nil {
			return nil, err
		}
		b, err := req.Run.Args.MarshalJSON()
		if err != nil {
			return nil, err
		}
		var d hook.Delivery
		if err := json.Unmarshal(b, &d); err != nil {
			return nil, err
		}
		seen = append(seen, d)
		out := answer(d)
		if out == "" {
			return nil, &command.Error{Status: "exit 1"}
		}
		return []byte(out), nil
	}}
	return s, &seen
}

func TestDeliveryCheckSeesTheDelivery(t *testing.T) {
	s, seen := checkedServer(t, func(hook.Delivery) string {
		return `{"run": {"result": "RESULT_OK", "facts": {"warnings": ["the cluster is degraded"]}}}`
	})
	before, err := slot.Version(slotOf(t, s))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := sendConfig(s, nextConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(resp.Warnings, "acmedb/check-delivery: the cluster is degraded") {
		t.Errorf("warnings %v", resp.Warnings)
	}
	if len(*seen) != 1 {
		t.Fatalf("the check ran %d times", len(*seen))
	}
	d := (*seen)[0]
	if d.APIVersion != hook.DeliveryAPIVersion || d.Phase != hook.PhaseApply || d.DryRun || d.Materials != nil || d.NodeCertificate {
		t.Errorf("delivery %+v", d)
	}
	if d.Config == nil || d.Config.Version != hashOf(t, nextConfig) || d.Running == nil || d.Running.Version != before {
		t.Fatalf("config %+v, running %+v", d.Config, d.Running)
	}
	demo, ok := d.Config.Document("demo.example.org/v1alpha1", "Demo", "one")
	if !ok || !strings.Contains(fmt.Sprint(demo), "second") {
		t.Errorf("the delivered Demo: %v", demo)
	}
	all, _ := json.Marshal(d)
	if strings.Contains(string(all), "s3cret") {
		t.Errorf("the check saw a secret value: %s", all)
	}
	if d.Trust.Cluster != s.Certificate.Cluster() || d.Trust.OSCA == "" || d.Trust.Replaced {
		t.Errorf("trust %+v", d.Trust)
	}

	// A dry run is checked too, and says so.
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: baseConfig, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 2 || !(*seen)[1].DryRun {
		t.Errorf("the dry run's check: %+v", *seen)
	}
}

func TestDeliveryCheckRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		answer string
		code   connect.Code
		reason reason.Reason
		md     map[string]string
		msg    string
	}{
		"denied": {`{"run": {"result": "RESULT_DENIED", "message": "not today", "reason": {"reason": "NOT_NOW"}}}`,
			connect.CodeFailedPrecondition, reason.Reason{Domain: "acmedb", Name: "NOT_NOW"}, nil,
			"the delivery was refused by acmedb/check-delivery: acmedb/NOT_NOW: not today; nothing on the node changed"},
		"busy": {`{"run": {"result": "RESULT_RETRY", "retryAfter": "5s", "message": "a member joins"}}`,
			connect.CodeAborted, reason.DeliveryBusy, map[string]string{"hook": "check-delivery", "retryAfter": "5s"},
			"acmedb/check-delivery: a member joins (retry in 5s)"},
		"failed": {"", connect.CodeInternal, reason.HookFailed, nil, "the delivery check check-delivery failed"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := checkedServer(t, func(hook.Delivery) string { return tc.answer })
			before, err := slot.Version(slotOf(t, s))
			if err != nil {
				t.Fatal(err)
			}
			_, err = sendConfig(s, nextConfig)
			if codeOf(err) != tc.code || reasonOf(err) != tc.reason || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("error %v (%v, %v), want %v %v %q", err, codeOf(err), reasonOf(err), tc.code, tc.reason, tc.msg)
			}
			if tc.md != nil {
				_, md := client.ReasonOf(domainCodes.Error(err))
				for k, v := range tc.md {
					if md[k] != v {
						t.Errorf("metadata %v, want %v", md, tc.md)
					}
				}
			}
			if after, err := slot.Version(slotOf(t, s)); err != nil || after != before {
				t.Errorf("the slot holds %s, was %s: %v", after, before, err)
			}
		})
	}
}

// An image without a delivery check takes deliveries without one.
func TestNoDeliveryCheck(t *testing.T) {
	s, seen := checkedServer(t, func(hook.Delivery) string { return "" })
	s.HookTable.Points.DeliveryCheck = ""
	if _, err := sendConfig(s, nextConfig); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 0 {
		t.Errorf("a check ran %d times", len(*seen))
	}
}

// TestStagedDeliveryCheck checks that config for the staged image is checked by that image's
// delivery check, run from its store, and that the running image's check is not asked.
func TestStagedDeliveryCheck(t *testing.T) {
	s, _ := stagedServer(t, fixtureSchemas(t))
	s.HookJournal = (&fakeJournal{}).open
	img := imageWith(t, s, fixtureSchemas(t), "")
	table, err := json.Marshal(deliveryCheckTable(t))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(string(img), "nix/store/x/etc/chalkos/hooks.json"), string(table))
	fakeImageSlots(t, s).read = func(_ context.Context, _ []byte, read func(imageStore, string) error) error {
		return read(img, "/nix/store/x")
	}
	var calls []runner.Program
	s.HookRunner = &fixtureRunner{script: func(_ context.Context, p runner.Program, _ io.Writer) ([]byte, error) {
		calls = append(calls, p)
		return []byte(`{"run": {"result": "RESULT_DENIED", "message": "the staged image refuses", "reason": {"reason": "NOT_NOW"}}}`), nil
	}}
	err = sendStaged(s, nextConfig)
	if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "the staged image refuses") {
		t.Fatalf("error %v", err)
	}
	if len(calls) != 1 || calls[0].Store != img.Dir() {
		t.Fatalf("calls %+v, want one from the staged store %s", calls, img.Dir())
	}
	var req hookv1.ProgramRequest
	if err := protojson.Unmarshal(calls[0].Stdin, &req); err != nil {
		t.Fatal(err)
	}
	if phase := req.Run.Args.Fields["phase"].GetStringValue(); phase != hook.PhaseStaged {
		t.Errorf("phase %q", phase)
	}
	if v := slotVersion(t, s, stagedImage); v == hashOf(t, nextConfig) {
		t.Error("the staged slot took the refused config")
	}
}

// TestInstallDeliveryCheck checks that an install from parts is checked by the installed image's
// delivery check, from its store, with the header's materials without their keys, and refused
// when the check denies.
func TestInstallDeliveryCheck(t *testing.T) {
	for _, deny := range []bool{false, true} {
		t.Run(fmt.Sprint("deny ", deny), func(t *testing.T) {
			s, _ := newTestServer(t, maintenance, vda)
			s.Installer = true
			s.Plugins = chalkdtest.Plugins(t, flavor.None, chalktestPlugin(s))
			s.HookJournal = (&fakeJournal{}).open
			img := imageWith(t, s, fixtureSchemas(t), `{"version": 1}`)
			table, err := json.Marshal(deliveryCheckTable(t))
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(string(img), "nix/store/x/etc/chalkos/hooks.json"), string(table))
			var got install.PartsRequest
			var checked install.Checked
			s.FromParts = checkedFromParts(img, &got, &checked)
			var seen []*hookv1.ProgramRequest
			s.HookRunner = &fixtureRunner{script: func(_ context.Context, p runner.Program, _ io.Writer) ([]byte, error) {
				var req hookv1.ProgramRequest
				if err := protojson.Unmarshal(p.Stdin, &req); err != nil {
					return nil, err
				}
				seen = append(seen, &req)
				if p.Store != img.Dir() {
					t.Errorf("the check ran from %s, want the installed image's store", p.Store)
				}
				if deny {
					return []byte(`{"run": {"result": "RESULT_DENIED", "message": "wrong materials", "reason": {"reason": "NOT_NOW"}}}`), nil
				}
				return []byte(`{"run": {"result": "RESULT_OK"}}`), nil
			}}
			h := header(t, &nodev1.InstallHeader_Disk{Disk: &nodev1.DiskReference{Serial: "chalk-target"}})
			h.Config = endpointConfig
			contractOf(h).Schemas = fixtureSchemas(t)
			contractOf(h).FlavorFacts = factsPayload(t, `{"version": 1}`)
			h.Materials = labMaterials(t, false, "n1")
			declared, err := json.Marshal(secretstest.Declarations())
			if err != nil {
				t.Fatal(err)
			}
			contractOf(h).Secrets = declared
			h.Image = &nodev1.ImageHeader{ImageId: "chalkos", Platform: "metal", Architecture: "x86-64", RootHash: newImage}

			err = sendInstall(t, s, h, nil)
			if deny {
				if codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "wrong materials") {
					t.Errorf("a denied install: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(seen) != 1 {
				t.Fatalf("the check ran %d times", len(seen))
			}
			b, _ := seen[0].Run.Args.MarshalJSON()
			var d hook.Delivery
			if err := json.Unmarshal(b, &d); err != nil {
				t.Fatal(err)
			}
			ca := d.Materials.Items["ca"]
			if d.Phase != hook.PhaseInstall || d.Config == nil || d.Running != nil || !d.Trust.Replaced || ca.Type != "x509-ca" || !strings.Contains(ca.Certificate, "BEGIN CERTIFICATE") {
				t.Errorf("delivery %+v", d)
			}
			if strings.Contains(string(b), "PRIVATE KEY") {
				t.Errorf("the check saw a key: %s", b)
			}
		})
	}
}

// TestInPlaceInstallDeliveryCheck checks that an install in place of the running image, which
// runs in maintenance mode without hooks to serve, is checked by the delivery check of the
// running image's contract.
func TestInPlaceInstallDeliveryCheck(t *testing.T) {
	s, _ := newTestServer(t, maintenance, vda)
	writeSchemas(t, s)
	table, err := json.Marshal(deliveryCheckTable(t))
	if err != nil {
		t.Fatal(err)
	}
	write(t, contractFile(s, hook.TableFile), string(table))
	s.HookJournal = (&fakeJournal{}).open
	var phases []string
	s.HookRunner = &fixtureRunner{script: func(_ context.Context, p runner.Program, _ io.Writer) ([]byte, error) {
		var req hookv1.ProgramRequest
		if err := protojson.Unmarshal(p.Stdin, &req); err != nil {
			return nil, err
		}
		phases = append(phases, req.Run.Args.Fields["phase"].GetStringValue())
		return []byte(`{"run": {"result": "RESULT_DENIED", "message": "not here", "reason": {"reason": "NOT_NOW"}}}`), nil
	}}
	s.InPlace = func(context.Context, install.Request, []byte) error { t.Error("installed"); return nil }
	h := header(t, &nodev1.InstallHeader_InPlace{InPlace: &nodev1.InPlace{}})
	h.Config = baseConfig
	if err := sendInstall(t, s, h, nil); codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "not here") {
		t.Errorf("error %v", err)
	}
	if !slices.Equal(phases, []string{hook.PhaseInstall}) {
		t.Errorf("the check ran for %v", phases)
	}
}

package chalkd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
	"github.com/chalkos-dev/chalkos/pkg/contract"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/tool/tooltest"
)

// materialsServer is configServer whose image declares the materials of secretstest.Declarations,
// with demo.service granted the leaf client when grant is set.
func materialsServer(t *testing.T, grant bool) (*Server, *tooltest.Runner) {
	t.Helper()
	s, r := configServer(t)
	d := secretstest.Declarations()
	if grant {
		d.GrantTo = map[string][]string{"demo.service": {"client"}}
	}
	declared, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	writeContract(t, s, contract.SecretsFile, string(declared))
	r.Calls = nil
	return s, r
}

// materialNamed is the material of ms called name.
func materialNamed(t *testing.T, ms *nodev1.Materials, name string) *nodev1.Material {
	t.Helper()
	i := slices.IndexFunc(ms.Materials, func(m *nodev1.Material) bool { return m.Name == name })
	if i < 0 {
		t.Fatalf("no material %s", name)
	}
	return ms.Materials[i]
}

// demoRestarted is whether demo.service was restarted or try-restarted.
func demoRestarted(r *tooltest.Runner) bool {
	return slices.ContainsFunc(r.Calls, func(c string) bool {
		return strings.HasPrefix(c, "systemctl try-restart") && strings.Contains(c, "demo.service")
	})
}

// Delivered materials are stored on STATE and reported by status.
func TestApplyConfigDeliversMaterials(t *testing.T) {
	s, _ := materialsServer(t, false)
	ms := labMaterials(t, false, "n1")
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms}); err != nil {
		t.Fatal(err)
	}
	index, err := materials.ReadIndex(materialsDir(s.Paths.StateDir))
	if err != nil || index.Materials["ca"].Digest != materials.Digest(ms.Materials[0]) {
		t.Fatalf("the stored materials are %+v: %v", index, err)
	}
	st, err := s.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if m := st.GetMaterials(); m.GetCluster() != "lab" || len(m.GetMaterials()) != 3 || m.GetMaterials()[0].GetDigest() != materials.Digest(ms.Materials[0]) {
		t.Errorf("status reports the materials %v", m)
	}
	// Each with its type and, for a certificate, whether the node holds its key and its validity,
	// as the built-in fact materials reads them from the index.
	for _, m := range st.GetMaterials().GetMaterials() {
		e := index.Materials[m.GetName()]
		if m.GetType() != string(e.Type) || m.GetType() == "" {
			t.Errorf("%s is of type %q, the index says %q", m.GetName(), m.GetType(), e.Type)
		}
		if e.Type == materials.X509CA || e.Type == materials.Leaf {
			if m.Key == nil || e.NotAfter == nil || !m.GetNotAfter().AsTime().Equal(*e.NotAfter) {
				t.Errorf("%s: key %v, not after %v, the index says %v", m.GetName(), m.Key, m.GetNotAfter(), e.NotAfter)
			}
		}
	}
}

// Materials refused before the node changes: the materials of an image that declares none, a
// material that does not hold what its type holds, and a node issuer of another cluster CA. A
// refused delivery runs nothing and stores nothing.
func TestApplyConfigRefusesShare(t *testing.T) {
	plain, _ := configServer(t)
	s, r := materialsServer(t, false)
	other, err := pki.NewClusterCA("lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	otherNodeIssuer, err := pki.NewNodeIssuer(other, "lab", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	foreignNodeIssuer := cutMaterials(t, secretstest.Cluster(t, "lab", time.Now()), otherNodeIssuer, true, "n1", time.Now())
	broken := labMaterials(t, false, "n1")
	broken.Materials[0].Current = []byte("not a certificate")
	for name, tc := range map[string]struct {
		s     *Server
		share *nodev1.Materials
	}{
		"no declarations":                     {plain, labMaterials(t, false, "n1")},
		"broken share":                        {s, broken},
		"a node issuer of another cluster CA": {s, foreignNodeIssuer},
	} {
		if _, err := tc.s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: tc.share}); codeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want invalid_argument", name, err)
		}
	}
	if len(r.Calls) != 0 {
		t.Errorf("a refused share ran %v", r.Calls)
	}
	if _, err := os.Stat(materialsDir(s.Paths.StateDir)); err == nil {
		t.Error("a refused share was stored")
	}
}

// A delivery is refused with materials the image does not declare, with materials of an older
// store version than the node holds, and with the materials of another cluster than those the node
// holds.
func TestApplyConfigRefusesUndeclaredMaterials(t *testing.T) {
	s, _ := materialsServer(t, false)
	undeclared := labMaterials(t, false, "n1")
	undeclared.Materials = append(undeclared.Materials, &nodev1.Material{Name: "undeclared", Type: "random", Current: []byte("x")})
	_, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: undeclared})
	if want := "the materials name undeclared, which the image does not declare"; codeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), want) {
		t.Errorf("undeclared: %v, want %q", err, want)
	}
	older := labMaterials(t, false, "n1")
	newer := labMaterials(t, false, "n1")
	older.StoreVersion, newer.StoreVersion = 0, 9
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: newer}); err != nil {
		t.Fatal(err)
	}
	_, err = s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: older})
	if want := "the node holds materials of store version 9, newer than the delivered ones' 0"; codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), want) {
		t.Errorf("older: %v, want %q", err, want)
	}
	edge := labMaterials(t, false, "n1")
	edge.Cluster, edge.StoreVersion = "edge", 9
	_, err = s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: edge})
	if want := "the node holds the materials of cluster lab; a node moves to another cluster by a reinstall"; codeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), want) {
		t.Errorf("another cluster: %v, want %q", err, want)
	}
}

// A coordinator's materials store its node issuer, which restarts nothing that no unit is granted.
func TestApplyConfigRecordsNodeIssuerWithoutRestarts(t *testing.T) {
	s, r := materialsServer(t, false)
	ms := labMaterials(t, true, "n1")
	resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms})
	if err != nil {
		t.Fatal(err)
	}
	held, err := materials.Read(materialsDir(s.Paths.StateDir), materials.NodeIssuer)
	if err != nil || string(held.Cert) != testNodeIssuer(t).Certificate {
		t.Errorf("the node issuer was not stored: %v", err)
	}
	if len(r.Calls) != 0 || len(resp.RestartedUnits) != 0 {
		t.Errorf("a new node issuer ran %v, restarted %v", r.Calls, resp.RestartedUnits)
	}
}

// The same materials delivered again change no file a unit reads, so nothing restarts and no
// flavor action runs: a delivery that changes nothing does nothing.
func TestApplyConfigTheSameShareAgainDoesNothing(t *testing.T) {
	s, r := materialsServer(t, true)
	ms := labMaterials(t, false, "n1")
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms}); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	resp, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.RestartedUnits) != 0 || demoRestarted(r) {
		t.Errorf("restarted %v, ran %v", resp.RestartedUnits, r.Calls)
	}
}

// A delivery that stores new materials and fails before it grants them leaves the granted units on
// the generation before. Its retry carries no materials, as chalkctl sends none once the node
// reports the stored generation, and activates that generation all the same: it grants it and
// restarts the units whose files it changed.
func TestApplyConfigRetryWithoutMaterialsActivatesTheStoredOnes(t *testing.T) {
	s, r := materialsServer(t, true)
	first := labMaterials(t, false, "n1")
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: baseConfig, Materials: first}); err != nil {
		t.Fatal(err)
	}
	next := labMaterials(t, false, "n1")
	if materials.Digest(materialNamed(t, first, "client")) == materials.Digest(materialNamed(t, next, "client")) {
		t.Fatal("the two generations hold the same client certificate")
	}
	// A file where the granted units' materials go.
	granted := filepath.Join(s.Loader.RunDir, "materials")
	if err := os.RemoveAll(granted); err != nil {
		t.Fatal(err)
	}
	write(t, granted, "")
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: baseConfig, Materials: next}); err == nil || !strings.Contains(err.Error(), "grant the materials") {
		t.Fatalf("err = %v, want the grants' failure", err)
	}
	if err := os.Remove(granted); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: baseConfig}); err != nil {
		t.Fatal(err)
	}
	if !demoRestarted(r) {
		t.Errorf("ran %v, want demo.service restarted on the files the retry granted", r.Calls)
	}
	want := string(materialNamed(t, next, "client").Leaf)
	if got := readFile(t, filepath.Join(granted, "demo.service", "client.cert.pem")) + readFile(t, filepath.Join(granted, "demo.service", "client.key.pem")); got != want {
		t.Errorf("demo.service is granted %q, want the stored generation's %q", got, want)
	}
}

// A delivery of materials alone after one whose config for the granted units could not be written
// writes that config before it restarts the units the failed delivery changed, and keeps the
// baseline while it cannot; once it is applied whole, a retry of the config restarts nothing.
func TestApplyConfigWritesTheGrantedConfigForAShareAfterAFailure(t *testing.T) {
	s, r := materialsServer(t, false)
	// A file where demo's credentials go.
	credentials := filepath.Join(s.Loader.RunDir, "credentials", "demo")
	if err := os.RemoveAll(credentials); err != nil {
		t.Fatal(err)
	}
	write(t, credentials, "")
	next := strings.Replace(baseConfig, "token: s3cret", "token: n3w", 1)
	if _, err := sendConfig(s, next); err == nil || !strings.Contains(err.Error(), "write the config for the granted units") {
		t.Fatalf("err = %v, want the granted units' config to fail", err)
	}
	share := labMaterials(t, false, "n1")
	send := func() (*nodev1.ApplyConfigResponse, error) {
		return s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: share})
	}
	r.Calls = nil
	if _, err := send(); err == nil || !strings.Contains(err.Error(), "write the config for the granted units") {
		t.Fatalf("err = %v, want the granted units' config to fail again", err)
	}
	if demoRestarted(r) {
		t.Errorf("ran %v, want demo left alone on the files from before", r.Calls)
	}
	if _, err := os.Stat(s.Paths.EffectsBaseline); err != nil {
		t.Fatalf("baseline after a share that failed: %v", err)
	}
	if err := os.Remove(credentials); err != nil {
		t.Fatal(err)
	}
	var credential string
	r.Before = func(line string) {
		if line == "systemctl try-restart demo.service" {
			b, _ := os.ReadFile(filepath.Join(credentials, "demo.token"))
			credential = string(b)
		}
	}
	resp, err := send()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.RestartedUnits, []string{"demo.service"}) || credential != "n3w" {
		t.Errorf("restarted %v, demo's credential %q when it restarted; want demo on the new one", resp.RestartedUnits, credential)
	}
	if _, err := os.Stat(s.Paths.EffectsBaseline); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("baseline after a delivery applied whole: %v", err)
	}
	r.Before = nil
	if resp, err = sendConfig(s, next); err != nil || len(resp.RestartedUnits) != 0 {
		t.Errorf("the retry of the config restarted %v: %v", resp.GetRestartedUnits(), err)
	}
}

// A delivery that changes a material granted to a unit try-restarts the unit after its effects,
// as the unit reads its credentials when it starts; one whose granted materials are unchanged
// restarts nothing for them.
func TestDeliveryRestartsGrantedUnits(t *testing.T) {
	s, r := materialsServer(t, true)
	ms := labMaterials(t, false, "n1")
	restarts := func() int {
		n := 0
		for _, c := range r.Calls {
			if strings.HasPrefix(c, "systemctl try-restart") && strings.Contains(c, "demo.service") {
				n++
			}
		}
		return n
	}
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: baseConfig, Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if restarts() != 1 {
		t.Fatalf("the first delivery ran %v, want demo.service try-restarted once", r.Calls)
	}
	r.Calls = nil
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: baseConfig, Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if restarts() != 0 {
		t.Errorf("a delivery of the same materials ran %v, want no restart of demo.service", r.Calls)
	}
}

// A delivery whose effects fail once it granted changed materials still restarts the units they
// are granted to: its retry finds their files current and would restart nothing.
func TestDeliveryRestartsGrantedUnitsWhenItsEffectsFail(t *testing.T) {
	s, r := materialsServer(t, true)
	writeEffects(t, s, `{"demo": {"outputs": ["demo"], "restart": ["demo.service"]}, "failing": {"when": "true", "run": ["hook"]}}`)
	r.Rules = append([]tooltest.Rule{{Prefix: "hook", Err: errors.New("exit status 1")}}, r.Rules...)
	r.Calls = nil
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: labMaterials(t, false, "n1")}); err == nil {
		t.Fatal("the delivery whose effects fail passed")
	}
	if !demoRestarted(r) {
		t.Errorf("ran %v, want demo.service try-restarted", r.Calls)
	}
}

// grantedDemo is a node whose image grants demo.service the client certificate, and which holds
// materials delivered with config; the files granted to demo.service last changed at changed on
// the monotonic clock.
func grantedDemo(t *testing.T, changed time.Duration) (*Server, *tooltest.Runner, *nodev1.Materials) {
	t.Helper()
	s, r := materialsServer(t, true)
	ms := labMaterials(t, false, "n1")
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Config: baseConfig, Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if err := materials.MarkChanged(s.Loader.RunDir, "demo.service", changed); err != nil {
		t.Fatal(err)
	}
	r.Calls = nil
	return s, r, ms
}

// showDemo is the rule that has systemctl show demo.service in state, started at since on the
// monotonic clock.
func showDemo(state string, since time.Duration) tooltest.Rule {
	return tooltest.Rule{
		Prefix: "systemctl show --property=Names,ActiveState,InactiveExitTimestampMonotonic demo.service",
		Out:    fmt.Sprintf("Names=demo.service\nActiveState=%s\nInactiveExitTimestampMonotonic=%d\n", state, since.Microseconds()),
	}
}

// Status reports a granted unit as pending while it runs but started before its files last
// changed, or failed; not once it started since, nor while it is inactive. Status only reads.
func TestStatusReportsPendingUnits(t *testing.T) {
	changed := time.Hour
	for _, c := range []struct {
		name  string
		state string
		since time.Duration
		want  []string
	}{
		{"started before", "active", changed - time.Second, []string{"demo.service"}},
		{"starting since before", "activating", changed - time.Second, []string{"demo.service"}},
		{"started since", "active", changed + time.Microsecond, nil},
		{"failed", "failed", changed + time.Second, []string{"demo.service"}},
		{"inactive", "inactive", 0, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, r, _ := grantedDemo(t, changed)
			r.Rules = append([]tooltest.Rule{showDemo(c.state, c.since)}, r.Rules...)
			st, err := s.Status(context.Background(), &nodev1.StatusRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if got := st.GetMaterials().GetPendingUnits(); !slices.Equal(got, c.want) || len(st.GetMaterials().GetMaterials()) == 0 {
				t.Errorf("materials %v, want pending units %v", st.GetMaterials(), c.want)
			}
			for _, call := range r.Calls {
				if strings.HasPrefix(call, "systemd-run") || strings.Contains(call, "start") && !strings.HasPrefix(call, "systemctl show") {
					t.Errorf("Status ran %q", call)
				}
			}
		})
	}
}

// A grant interrupted once the new materials were written leaves demo.service on the files before,
// though it started since they last changed: Status reports it pending until a grant gives it the
// new files and it starts again.
func TestStatusReportsUnitsOfAnInterruptedGrantPending(t *testing.T) {
	s, r, _ := grantedDemo(t, time.Hour)
	if err := materials.Write(materialsDir(s.Paths.StateDir), labMaterials(t, false, "n1")); err != nil {
		t.Fatal(err)
	}
	pending := func(since time.Duration) []string {
		t.Helper()
		r.Rules = append([]tooltest.Rule{showDemo("active", since)}, r.Rules...)
		st, err := s.Status(context.Background(), &nodev1.StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return st.GetMaterials().GetPendingUnits()
	}
	if got := pending(time.Hour + time.Second); !slices.Equal(got, []string{"demo.service"}) {
		t.Errorf("pending units after the interrupted grant = %v, want demo.service", got)
	}
	if _, err := s.Loader.GrantMaterials(); err != nil {
		t.Fatal(err)
	}
	changed, err := materials.Changed(s.Loader.RunDir, "demo.service")
	if err != nil {
		t.Fatal(err)
	}
	if got := pending(changed); !slices.Equal(got, []string{"demo.service"}) {
		t.Errorf("pending units after the grant, before a restart = %v, want demo.service", got)
	}
	if got := pending(changed + time.Microsecond); len(got) != 0 {
		t.Errorf("pending units after the restart = %v, want none", got)
	}
}

// A node that cannot tell which granted units are pending reports no materials, so no reader
// takes the materials it holds for materials in use.
func TestStatusWithoutUnitStatesReportsNoMaterials(t *testing.T) {
	s, r, _ := grantedDemo(t, time.Hour)
	r.Rules = append([]tooltest.Rule{{Prefix: "systemctl show --property=Names", Err: errors.New("exit status 1")}}, r.Rules...)
	st, err := s.Status(context.Background(), &nodev1.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if st.Materials != nil || !slices.ContainsFunc(st.Errors, func(e *nodev1.SectionError) bool { return e.Section == "materials" }) {
		t.Errorf("materials %v, errors %v; want none and the section's error", st.Materials, st.Errors)
	}
}

// A delivery whose granted files are current restarts the granted units that started before the
// files last changed, as after a restart that failed; it restarts none that started since.
func TestDeliveryRestartsPendingUnits(t *testing.T) {
	changed := time.Hour
	s, r, ms := grantedDemo(t, changed)
	r.Rules = append([]tooltest.Rule{showDemo("active", changed-time.Second)}, r.Rules...)
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if !demoRestarted(r) {
		t.Errorf("the retry ran %v, want demo.service try-restarted", r.Calls)
	}
	s, r, ms = grantedDemo(t, changed)
	r.Rules = append([]tooltest.Rule{showDemo("active", changed+time.Second)}, r.Rules...)
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if demoRestarted(r) {
		t.Errorf("the retry ran %v, want no restart of demo.service", r.Calls)
	}
}

// A delivery restarts a granted unit that failed, as one whose restart onto its files failed
// before, with systemctl restart: try-restart leaves a failed unit as it is.
func TestDeliveryRevivesFailedGrantedUnits(t *testing.T) {
	changed := time.Hour
	s, r, ms := grantedDemo(t, changed)
	r.Rules = append([]tooltest.Rule{showDemo("failed", changed+time.Second)}, r.Rules...)
	if _, err := s.ApplyConfig(context.Background(), &nodev1.ApplyConfigRequest{Materials: ms}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Calls, "systemctl restart demo.service") || demoRestarted(r) {
		t.Errorf("the retry ran %v, want demo.service restarted, not try-restarted", r.Calls)
	}
}

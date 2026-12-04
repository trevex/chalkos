package orchestration

import (
	"strings"
	"testing"
)

func TestLibrary(t *testing.T) {
	c := compiled(t)
	for expr, want := range map[string]any{
		`imageVersion("registry.k8s.io/kube-apiserver:v1.37.3").minor`:     int64(37),
		`version("1.36.7").minorsTo(version("1.37.3"))`:                    int64(1),
		`version("1.37.3") < version("1.37.10")`:                           true,
		`version("1.37.3") >= version("1.37.3")`:                           true,
		`version("1.37.3") == imageVersion("r.io/k:v1.37.3")`:              true,
		`version("1.37.3") != version("1.37.4")`:                           true,
		`imageVersion("r.io/k:v1.37.3")`:                                   "1.37.3",
		`string(version("v2.0.1").patch) + "/" + string(version("2.0.1"))`: "1/2.0.1",
	} {
		got, err := c.Eval(PlaceRoles, expr, nil)
		if err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", expr, got, err, want)
		}
	}
	for expr, want := range map[string]string{
		`imageVersion("r.io/k:latest").major == 1`:          "imageVersion: r.io/k:latest has no version tag",
		`version("1.36.7").minorsTo(version("2.0.0")) == 1`: "minorsTo: 1.36.7 and 2.0.0 are of different majors",
		`version("one").major == 1`:                         `version: "one" is no version`,
	} {
		if _, err := c.Eval(PlaceRoles, expr, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", expr, err, want)
		}
	}
}

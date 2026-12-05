package orchestration

import "testing"

func TestDecodePlanRefuses(t *testing.T) {
	for _, tc := range []struct{ plan, err string }{
		{`{"stages": [{"name": "rest", "select": "true", "image": "running"}]}`, "stage rest: the engine names the stage after a plan's stages so"},
		{`{"stages": [{"name": "a", "select": "true", "image": "running"}, {"name": "a", "select": "true", "image": "running"}]}`, "stage a comes twice"},
		{`{"stages": [{"name": "a", "select": "true", "image": "running", "config": {"patches": [
			{"kind": "Cluster", "name": "default", "patch": {}}, {"kind": "Cluster", "name": "default", "patch": {}}]}}]}`, "stage a patches Cluster default twice"},
	} {
		if _, err := DecodePlan([]byte(tc.plan)); err == nil || err.Error() != tc.err {
			t.Errorf("err = %v, want %s", err, tc.err)
		}
	}
}

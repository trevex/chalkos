package orchestration

import (
	"testing"
	"time"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
)

// voters are healthy voters of the names, cp1 leading.
func voters(names ...string) []Member {
	var out []Member
	for i, n := range names {
		out = append(out, Member{ID: string(rune('a' + i)), Name: n, Leader: i == 0})
	}
	return out
}

// etcd keeps its quorum while a voter reboots when its other voters are healthy and enough; with
// fewer than three voters the gate passes, as the descriptor's disruption gate decides then.
func TestQuorum(t *testing.T) {
	down := func(m []Member, names ...string) []Member {
		for i := range m {
			for _, n := range names {
				if m[i].Name == n {
					m[i].Unhealthy = "context deadline exceeded"
				}
			}
		}
		return m
	}
	learner := voters("cp1", "cp2", "cp3")
	learner[2].Learner = true
	for name, tc := range map[string]struct {
		members []Member
		args    QuorumArgs
		result  hookv1.RunResponse_Result
		after   time.Duration
		message string
	}{
		"three healthy":                {voters("cp1", "cp2", "cp3"), QuorumArgs{"cp1", true}, hookv1.RunResponse_RESULT_OK, 0, "without cp1 etcd has 2 healthy voters of 3"},
		"three, one other down":        {down(voters("cp1", "cp2", "cp3"), "cp3"), QuorumArgs{"cp1", true}, hookv1.RunResponse_RESULT_RETRY, 5 * time.Second, "without cp1 etcd has 1 healthy voter of 3, fewer than the 2 its quorum needs"},
		"four healthy":                 {voters("cp1", "cp2", "cp3", "cp4"), QuorumArgs{"cp1", true}, hookv1.RunResponse_RESULT_OK, 0, "without cp1 etcd has 3 healthy voters of 4"},
		"four, one other down":         {down(voters("cp1", "cp2", "cp3", "cp4"), "cp4"), QuorumArgs{"cp1", true}, hookv1.RunResponse_RESULT_RETRY, 5 * time.Second, "without cp1 etcd has 2 healthy voters of 4, fewer than the 3 its quorum needs"},
		"the rebooting one down":       {down(voters("cp1", "cp2", "cp3"), "cp1"), QuorumArgs{"cp1", true}, hookv1.RunResponse_RESULT_OK, 0, "without cp1 etcd has 2 healthy voters of 3"},
		"not a member":                 {voters("cp1", "cp2", "cp3"), QuorumArgs{"cp4", true}, hookv1.RunResponse_RESULT_OK, 0, "cp4 is no etcd member"},
		"a learner":                    {learner, QuorumArgs{"cp1", true}, hookv1.RunResponse_RESULT_RETRY, 10 * time.Second, "etcd member cp3 is a learner yet; it joins first"},
		"one voter, a reboot":          {voters("cp1"), QuorumArgs{"cp1", true}, hookv1.RunResponse_RESULT_OK, 0, "etcd has 1 voter, and without cp1 fewer than the 1 its quorum needs"},
		"two voters, a reboot":         {voters("cp1", "cp2"), QuorumArgs{"cp1", true}, hookv1.RunResponse_RESULT_OK, 0, "etcd has 2 voters, and without cp1 fewer than the 2 its quorum needs"},
		"two voters, a restart":        {voters("cp1", "cp2"), QuorumArgs{"cp1", false}, hookv1.RunResponse_RESULT_OK, 0, "etcd has 2 voters; the API server of cp1 restarts"},
		"a learner that never started": {append(voters("cp1", "cp2"), Member{ID: "ff", Learner: true}), QuorumArgs{"cp1", true}, hookv1.RunResponse_RESULT_RETRY, 10 * time.Second, "etcd member ff (not started) is a learner yet"},
	} {
		t.Run(name, func(t *testing.T) {
			resp := answer(t, Quorum(tc.members, tc.args))
			if resp.Result != tc.result || resp.GetRetryAfter().AsDuration() != tc.after || !contains(resp.Message, tc.message) {
				t.Errorf("Quorum = %s after %v %q, want %s after %v %q", resp.Result, resp.GetRetryAfter().AsDuration(), resp.Message, tc.result, tc.after, tc.message)
			}
		})
	}
}

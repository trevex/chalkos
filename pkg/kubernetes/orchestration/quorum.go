// Package orchestration holds the Kubernetes flavor's orchestration decisions: whether etcd keeps
// its quorum, a node's facts, how a change of the cluster is split into stages and whether a
// node's components run what it was given. chalkd's built-in hooks call them, and chalkctl's test
// fakes call the same functions, so both run the same decisions.
package orchestration

import (
	"fmt"
	"time"

	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/pkg/strs"
)

// Domain is the domain of the reasons the Kubernetes hooks deny with.
const Domain = "kubernetes.chalkos.dev"

// The reasons the Kubernetes hooks deny with.
const (
	QuorumAtRisk         = Domain + "/QUORUM_AT_RISK"
	NotEtcdMember        = Domain + "/NOT_ETCD_MEMBER"
	NotAMember           = Domain + "/NOT_A_MEMBER"
	MemberNotFound       = Domain + "/MEMBER_NOT_FOUND"
	Refused              = Domain + "/REFUSED"
	EmptyDirVolumes      = Domain + "/EMPTYDIR_VOLUMES"
	DrainFailed          = Domain + "/DRAIN_FAILED"
	DowngradeUnsupported = Domain + "/DOWNGRADE_UNSUPPORTED"
	MinorSkipped         = Domain + "/MINOR_SKIPPED"
	MajorDiffers         = Domain + "/MAJOR_DIFFERS"
	KubeletNewer         = Domain + "/KUBELET_NEWER"
	KubeletTooOld        = Domain + "/KUBELET_TOO_OLD"
	VersionsDiffer       = Domain + "/VERSIONS_DIFFER"
	VersionUnknown       = Domain + "/VERSION_UNKNOWN"
)

// Reasons are the reasons each Kubernetes hook may deny with, by hook.
var Reasons = map[string][]string{
	"plan":               {VersionsDiffer, MajorDiffers, MinorSkipped, DowngradeUnsupported, KubeletNewer, KubeletTooOld, VersionUnknown},
	"etcd-quorum":        {NotEtcdMember, Refused},
	"etcd-health":        {NotEtcdMember, Refused},
	"etcd-members":       {NotEtcdMember, Refused},
	"etcd-remove-member": {QuorumAtRisk, NotEtcdMember, MemberNotFound, Refused},
	"etcd-leave":         {NotAMember, QuorumAtRisk, Refused},
	"api-servers":        {NotEtcdMember, Refused},
	"drain":              {EmptyDirVolumes, DrainFailed, NotEtcdMember, Refused},
	"uncordon":           {NotEtcdMember, Refused},
}

// QuorumArgs are etcd-quorum's: the node that reboots (Reboot) or whose API server restarts.
type QuorumArgs struct {
	Node   string `json:"node"`
	Reboot bool   `json:"reboot"`
}

// Member is a member of etcd as the etcd hooks give it: its ID in hex, its name (empty while it
// has not started), why it is unhealthy ("" when healthy) and whether it leads.
type Member struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	PeerURLs  []string `json:"peerUrls"`
	Learner   bool     `json:"learner"`
	Unhealthy string   `json:"unhealthy,omitempty"`
	Leader    bool     `json:"leader"`
}

// The waits of etcd-quorum's RETRY answers: for a learner to be promoted, and for unhealthy
// members to come back.
const (
	learnerRetry   = 10 * time.Second
	unhealthyRetry = 5 * time.Second
)

// Quorum says whether etcd keeps its quorum while a.Node reboots or restarts its API server:
// OK when its other voters are healthy and enough, or when it is no member; RETRY while a member
// is a learner or too few others are healthy. A reboot keeps every voter, so the quorum counts
// them all, the rebooting one included: with 4 voters a reboot needs 3 healthy others. Fewer than
// three voters, which lose the quorum while one is down, is no denial here: the descriptor's
// disruptive condition asks --allow-disruption for it.
func Quorum(members []Member, a QuorumArgs) hook.Result[hook.None] {
	voters, healthy, own := 0, 0, false
	for _, m := range members {
		switch {
		case m.Learner:
			return hook.Retry[hook.None](learnerRetry, "etcd member %s is a learner yet; it joins first", memberName(m))
		case m.Name == a.Node:
			own = true
		case m.Unhealthy == "":
			healthy++
		}
		voters++
	}
	quorum := voters/2 + 1
	switch {
	case !own:
		// A control plane that is no etcd member takes nothing of etcd down.
		return hook.OK(hook.None{}, "%s is no etcd member", a.Node)
	case voters-1 < quorum:
		if !a.Reboot {
			return hook.OK(hook.None{}, "etcd has %s; the API server of %s restarts", strs.Count(voters, "voter"), a.Node)
		}
		return hook.OK(hook.None{}, "etcd has %s, and without %s fewer than the %d its quorum needs", strs.Count(voters, "voter"), a.Node, quorum)
	case healthy < quorum:
		return hook.Retry[hook.None](unhealthyRetry, "without %s etcd has %s of %d, fewer than the %d its quorum needs", a.Node, strs.Count(healthy, "healthy voter"), voters, quorum)
	}
	return hook.OK(hook.None{}, "without %s etcd has %s of %d", a.Node, strs.Count(healthy, "healthy voter"), voters)
}

// memberName is a member's name, or its ID while it has not started.
func memberName(m Member) string {
	if m.Name == "" {
		return fmt.Sprintf("%s (not started)", m.ID)
	}
	return m.Name
}

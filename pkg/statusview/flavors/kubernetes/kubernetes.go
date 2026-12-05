// Package kubernetes writes the Kubernetes flavor's section of a node's status, which chalkctl
// status prints and the console's Kubernetes tab shows.
package kubernetes

import (
	"cmp"
	"fmt"
	"io"
	"time"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/statusview"
)

// Write writes the node's part in its cluster, the versions it runs, the revoked nodes a control
// plane lists and the node's pods that do not run.
func Write(w io.Writer, k *kubernetesv1.StatusResponse) error {
	for _, line := range StatusLines(k) {
		fmt.Fprintln(w, line)
	}
	t := statusview.Table(w)
	for _, line := range revokedLines(k) {
		fmt.Fprintln(t, line)
	}
	for _, line := range podLines(k) {
		fmt.Fprintln(t, line)
	}
	return t.Flush()
}

// StatusLines are the lines of the node's part in its cluster and of the versions it runs, or the
// line of a node whose config gives no cluster.
func StatusLines(k *kubernetesv1.StatusResponse) []string {
	if k.GetPhase() == kubernetesv1.Phase_PHASE_NO_CLUSTER {
		return []string{"kubernetes: " + k.GetState()}
	}
	return []string{kubernetesLine(k), versionsLine(k)}
}

// WriteRevoked writes the revoked nodes a control plane lists, or why it could not read them.
func WriteRevoked(w io.Writer, k *kubernetesv1.StatusResponse) error {
	t := statusview.Table(w)
	for _, line := range revokedLines(k) {
		fmt.Fprintln(t, line)
	}
	return t.Flush()
}

// MorePods is how many of the node's pods that do not run the status counts beyond those it
// lists.
func MorePods(k *kubernetesv1.StatusResponse) int {
	return max(0, int(k.GetPodsNotRunningTotal())-len(k.GetPodsNotRunning()))
}

// kubernetesLine is the status line of the node's Kubernetes side. A Ready condition that is not
// True comes with its reason and message.
func kubernetesLine(k *kubernetesv1.StatusResponse) string {
	line := fmt.Sprintf("kubernetes %s: %s", k.Kind, k.State)
	if k.NodeReady != "" {
		line += ", node ready: " + k.NodeReady
		if why := readyWhy(k); k.NodeReady != "True" && why != "" {
			line += " (" + why + ")"
		}
	}
	if k.Vip != "" {
		line += ", vip " + k.Vip
	}
	if k.ControlPlane != "" {
		line += ", control plane " + k.ControlPlane
	}
	return line
}

// readyWhy is the reason and the message of the Node's Ready condition, joined by a colon when
// both are set.
func readyWhy(k *kubernetesv1.StatusResponse) string {
	if k.NodeReadyReason != "" && k.NodeReadyMessage != "" {
		return k.NodeReadyReason + ": " + k.NodeReadyMessage
	}
	return k.NodeReadyReason + k.NodeReadyMessage
}

// versionsLine is the status line of the versions the node runs: the API server its config names
// and its image's kubelet, and on a control plane whether its static pods run what the config
// names.
func versionsLine(k *kubernetesv1.StatusResponse) string {
	line := fmt.Sprintf("kubernetes versions: API server %s, kubelet %s", k.GetApiServerVersion(), k.GetKubeletVersion())
	if p := k.GetControlPlanePods(); p != "" {
		line += ", control-plane pods " + p
	}
	return line
}

// revokedLines are the status lines of the nodes a control plane lists as revoked, or of why
// it could not read them.
func revokedLines(k *kubernetesv1.StatusResponse) []string {
	if k.RevokedNodesError != "" {
		return []string{"revoked nodes unknown: " + k.RevokedNodesError}
	}
	if len(k.RevokedNodes) == 0 {
		return nil
	}
	lines := []string{"revoked nodes:"}
	for _, n := range k.RevokedNodes {
		lines = append(lines, "  "+n.Name+"\t"+RevokedSince(n))
	}
	if p, warn := RevokedFill(k.RevokedListLength, k.RevokedListCapacity); warn {
		lines = append(lines, fmt.Sprintf("  the list is %d%% full; %s", p, MakeRevokedRoom("")))
	}
	return lines
}

// podLines are the status lines of the node's pods that do not run, with how many the status
// leaves out, or of why they could not be read.
func podLines(k *kubernetesv1.StatusResponse) []string {
	if k.PodsError != "" {
		return []string{"pods unknown: " + k.PodsError}
	}
	if len(k.PodsNotRunning) == 0 {
		return nil
	}
	lines := []string{"pods not running:"}
	for _, p := range k.PodsNotRunning {
		lines = append(lines, fmt.Sprintf("  %s/%s\t%s\t%s", p.Namespace, p.Name, p.Phase, cmp.Or(p.Reason, "-")))
	}
	if n := MorePods(k); n > 0 {
		lines = append(lines, fmt.Sprintf("  and %d more", n))
	}
	return lines
}

// MakeRevokedRoom says how to make room in the list of revoked nodes of a control plane of the
// cluster; "" names the cluster as <cluster>.
func MakeRevokedRoom(cluster string) string {
	if cluster == "" {
		cluster = "<cluster>"
	}
	return "drop the expired revocations with chalkctl node prune-revoked, or rotate the CAs with " +
		"chalkctl rotate os-ca and chalkctl rotate " + cluster + "/cas, each to its finish, which drops the nodes revoked before both"
}

// RevokedFill is how full a control plane's list of revoked nodes is at that length of a
// capacity, in whole percent, and whether it is more than 80% full, which chalkctl warns about.
// A capacity of 0, as on a node that keeps no list, is never full.
func RevokedFill(length, capacity uint32) (percent int, warn bool) {
	c, n := uint64(capacity), uint64(length)
	if c == 0 {
		return 0, false
	}
	return int(n * 100 / c), n*5 > c*4
}

// RevokedSince says when a node was revoked.
func RevokedSince(n *kubernetesv1.RevokedNode) string {
	if n.RevokedAt == nil {
		return "at an unknown time"
	}
	return "since " + n.RevokedAt.AsTime().UTC().Format(time.RFC3339)
}

// Problems are what the node's Kubernetes status shows wrong, each in a few words, for the summary
// of its status: a failed preparation, a control plane whose etcd data is missing, a Node that is
// not Ready, a control plane that does not serve the node's certificates, control-plane pods behind
// the config, pods that do not run, lists that could not be read, and a list of revoked nodes more
// than 80% full.
func Problems(k *kubernetesv1.StatusResponse) []string {
	var p []string
	switch k.GetPhase() {
	case kubernetesv1.Phase_PHASE_PREPARATION_FAILED:
		p = append(p, "Kubernetes preparation failed")
	case kubernetesv1.Phase_PHASE_ETCD_DATA_MISSING:
		p = append(p, "etcd data missing")
	}
	if r := k.GetNodeReady(); r != "" && r != "True" {
		p = append(p, "Kubernetes node not ready")
	}
	if k.GetControlPlane() != "" && !k.GetControlPlaneCurrent() {
		p = append(p, "control plane not current")
	}
	if c := k.GetControlPlanePods(); c != "" && c != "current" {
		p = append(p, "control-plane pods: "+c)
	}
	switch n := k.GetPodsNotRunningTotal(); {
	case k.GetPodsError() != "":
		p = append(p, "pods unknown")
	case n == 1:
		p = append(p, "1 pod not running")
	case n > 1:
		p = append(p, fmt.Sprintf("%d pods not running", n))
	}
	if k.GetRevokedNodesError() != "" {
		p = append(p, "revoked nodes unknown")
	}
	if pct, warn := RevokedFill(k.GetRevokedListLength(), k.GetRevokedListCapacity()); warn {
		p = append(p, fmt.Sprintf("revoked nodes list %d%% full", pct))
	}
	return p
}

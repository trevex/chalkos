package kubernetes

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/trevex/chalkos/pkg/clustersecrets"
	sdkkubernetes "github.com/trevex/chalkos/pkg/sdk/flavors/kubernetes"
	sdkrotation "github.com/trevex/chalkos/pkg/sdk/rotation"
	kubernetesview "github.com/trevex/chalkos/pkg/statusview/flavors/kubernetes"
)

// PauseLines say what the operator does at the pauses of the rotations of the Kubernetes CAs and
// keys, and with which commands. The service-account key's names when the finish's guard passes,
// OldTokensExpired, from the nodes' Cluster documents.
func (p *Plugin) PauseLines(g sdkrotation.Gate, rot clustersecrets.Rotation, nodes []sdkrotation.Node) []string {
	var line string
	switch kind := g.Target; {
	case kind.Name == sdkkubernetes.TargetCAs && g.Phase == clustersecrets.PhaseAccept:
		line = fmt.Sprintf("Every node trusts the old and the new Kubernetes CAs, and chalkos's addons and the workloads of the Addon documents, StatefulSets included, restarted. Restart your other workloads that talk to the API server, so they trust both CAs too; pods started from now on do. Issue new kubeconfigs now with chalkctl kubeconfig: they carry both CAs and work throughout the rotation and after it; kubeconfigs from before the rotation stop verifying the API server at the switch. Then continue with chalkctl rotate %s --resume, which makes the new CAs issue.", kind)
	case kind.Name == sdkkubernetes.TargetCAs:
		line = fmt.Sprintf("The new Kubernetes CAs issue every certificate of the cluster, and the kubelets requested new serving certificates. Kubeconfigs from before the rotation cannot verify the API server any more and are refused after the finish: issue them again with chalkctl kubeconfig. Then remove the old CAs with chalkctl rotate %s --finish.", kind)
	case kind.Name == sdkkubernetes.TargetServiceAccountKey:
		from := "once the cluster's token lifetime has passed since the switch"
		if at, err := sdkkubernetes.OldTokensExpired(rot.Switched, nodes); err == nil {
			from = "from " + at.Local().Format(time.RFC3339)
		} else {
			from += fmt.Sprintf(" (the Cluster documents give no token lifetime: %v)", err)
		}
		line = fmt.Sprintf("The API server signs tokens with the new service-account key, and chalkos's addons and the workloads of the Addon documents, StatefulSets included, restarted with new tokens. The tokens of other pods expire or are renewed by their kubelets within the cluster's token lifetime after every control plane applied the switch; finish %s with chalkctl rotate %s --finish.", from, kind)
	case kind.Name == sdkkubernetes.TargetEncryptionKey:
		line = fmt.Sprintf("etcd holds every encrypted object under the new key; remove the old key with chalkctl rotate %s --finish.", kind)
	default:
		return nil
	}
	return append([]string{line}, g.Notes...)
}

// GuardError says to finish the service-account key's rotation once the cluster's token lifetime
// has passed since its switch, or with --now. The encryption key's guard is chalkctl's to word.
func (p *Plugin) GuardError(g sdkrotation.Guard) error {
	if g.Target.Name != sdkkubernetes.TargetServiceAccountKey {
		return nil
	}
	return fmt.Errorf("tokens signed with the old service-account key are valid until %s, the cluster's longest token lifetime and a minute for clock skew after every control plane applied the switch; finish then, or pass --now to refuse the tokens not renewed yet", g.Until.Local().Format(time.RFC3339))
}

// FinishAdvice names chalkctl kubeconfig, which issues the kubeconfigs again after the Kubernetes
// CAs' rotation.
func (p *Plugin) FinishAdvice(target clustersecrets.Target, advice string) string {
	if target.Name != sdkkubernetes.TargetCAs {
		return advice
	}
	return strings.TrimSuffix(advice, ".") + " with chalkctl kubeconfig."
}

// PrunedLine names chalkctl's commands in how to make room in the revoked nodes' list.
func (p *Plugin) PrunedLine(cluster, line string) string {
	return strings.ReplaceAll(line, sdkkubernetes.RevokedRoomAdvice, kubernetesview.MakeRevokedRoom(cluster))
}

// StepError says to give a rewrite of the encrypted objects that outlasted --timeout more time,
// with again, the command that repeats it, whose last word is its flag.
func (p *Plugin) StepError(err error, again string) error {
	var rt *sdkkubernetes.RewriteTimeoutError
	if !errors.As(err, &rt) {
		return err
	}
	return fmt.Errorf("%w; the rewrite of the encrypted objects took longer than --timeout %v, so give it more time, as with %s --timeout %v. %s repeats the rewrite safely: it writes every object back unchanged, those rewritten already included",
		rt.Err, rt.Timeout, again, 2*rt.Timeout, again[strings.LastIndex(again, " ")+1:])
}

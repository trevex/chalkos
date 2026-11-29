package kubernetes

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/manifests"
)

// controlPlanePods reads the mirror pods of the node's apiserver, controller-manager, scheduler
// and etcd, and returns each with what is not so of it, in that order, and a summary of the first
// three: controlPlaneCurrent once every one runs the cluster's image and is Ready, else the first
// problem. A Ready mirror pod naming the new image is the new pod's, as the kubelet replaces it
// with its static pod. etcd is left out of the summary: its image is no version the rollout
// compares, and the API server answers only while etcd serves. When the pods cannot be listed,
// there are none and the summary says why.
func controlPlanePods(ctx context.Context, cs kubernetes.Interface, c k8s.Cluster, node string) ([]*kubernetesv1.ControlPlanePod, string) {
	pods, err := cs.CoreV1().Pods(metav1.NamespaceSystem).List(ctx, metav1.ListOptions{
		LabelSelector: manifests.Selector(""),
		FieldSelector: fields.OneTermEqualSelector("spec.nodeName", node).String(),
		// The API server's watch cache serves the list, which reads etcd only for a list of the
		// latest version.
		ResourceVersion: "0",
	})
	if err != nil {
		return nil, fmt.Sprintf("its static pods are unknown: %v", err)
	}
	byComponent := map[string]*corev1.Pod{}
	for i := range pods.Items {
		p := &pods.Items[i]
		// The field selector is checked again: a client that ignores it, as client-go's fake does,
		// returns every node's pods.
		if _, mirror := p.Annotations[corev1.MirrorPodAnnotationKey]; mirror && p.Spec.NodeName == node {
			byComponent[p.Labels[manifests.LabelComponent]] = p
		}
	}
	var list []*kubernetesv1.ControlPlanePod
	summary := controlPlaneCurrent
	for _, want := range []struct {
		component, image string
		summed           bool
	}{
		{"kube-apiserver", c.Images.KubeAPIServer, true},
		{"kube-controller-manager", c.Images.KubeControllerManager, true},
		{"kube-scheduler", c.Images.KubeScheduler, true},
		{"etcd", c.Images.Etcd, false},
	} {
		cp := &kubernetesv1.ControlPlanePod{Name: want.component}
		p := byComponent[want.component]
		if p != nil {
			cp.Ready = podReady(p)
			if len(p.Spec.Containers) > 0 {
				cp.Image = p.Spec.Containers[0].Image
			}
		}
		switch {
		case p == nil:
			cp.Message = want.component + " has no mirror pod yet"
		case len(p.Spec.Containers) == 0:
			cp.Message = want.component + " has no container"
		case cp.Image != want.image:
			cp.Message = fmt.Sprintf("%s runs %s, not %s", want.component, cp.Image, want.image)
		case !cp.Ready:
			cp.Message = want.component + " is not Ready"
		}
		if want.summed && cp.Message != "" && summary == controlPlaneCurrent {
			summary = cp.Message
		}
		list = append(list, cp)
	}
	return list, summary
}

// staticPodsOnFiles checks that the mirror pod of each static pod written on the node carries the
// hash its manifest names of the files in PKI the pod mounts, want by component, and is Ready: the
// kubelet replaced the pod once those files changed, and the new one runs on them. The kubelet restarts a pod on a
// new encryption config or trust bundle too, which leaves the certificates it serves as they are.
func staticPodsOnFiles(ctx context.Context, cs kubernetes.Interface, node string, want map[string]string) error {
	pods, err := cs.CoreV1().Pods(metav1.NamespaceSystem).List(ctx, metav1.ListOptions{
		LabelSelector: manifests.Selector(""),
		FieldSelector: fields.OneTermEqualSelector("spec.nodeName", node).String(),
		// The watch cache lags etcd at most by an older state of the pods, which waits longer.
		ResourceVersion: "0",
	})
	if err != nil {
		return fmt.Errorf("its static pods are unknown: %w", err)
	}
	byComponent := map[string]*corev1.Pod{}
	for i := range pods.Items {
		p := &pods.Items[i]
		if _, mirror := p.Annotations[corev1.MirrorPodAnnotationKey]; mirror && p.Spec.NodeName == node {
			byComponent[p.Labels[manifests.LabelComponent]] = p
		}
	}
	for _, component := range slices.Sorted(maps.Keys(want)) {
		switch p := byComponent[component]; {
		case p == nil:
			return fmt.Errorf("%s has no mirror pod yet", component)
		case p.Annotations[manifests.CertificatesAnnotation] != want[component]:
			return fmt.Errorf("%s runs on files the node replaced", component)
		case !podReady(p):
			return fmt.Errorf("%s is not Ready", component)
		}
	}
	return nil
}

// podReady reports whether the pod's Ready condition is True.
func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// maxPodsNotRunning is how many of the pods that do not run the status lists.
const maxPodsNotRunning = 20

// podsNotRunning are the pods that do not run, as notRunning tells: the first maxPodsNotRunning
// in phaseOrder, then namespace and name order, and how many there are.
func podsNotRunning(pods []corev1.Pod) ([]*kubernetesv1.NodePod, int) {
	var list []*kubernetesv1.NodePod
	for _, p := range pods {
		if reason, ok := notRunning(p); ok {
			list = append(list, &kubernetesv1.NodePod{Namespace: p.Namespace, Name: p.Name, Phase: string(p.Status.Phase), Reason: reason})
		}
	}
	slices.SortFunc(list, func(a, b *kubernetesv1.NodePod) int {
		return cmp.Or(cmp.Compare(phaseOrder(a.Phase), phaseOrder(b.Phase)), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	return list[:min(len(list), maxPodsNotRunning)], len(list)
}

// phaseOrder orders the pods that do not run: pending ones first, as they wait to start, then
// running ones with a problem, then failed ones and the rest.
func phaseOrder(phase string) int {
	switch corev1.PodPhase(phase) {
	case corev1.PodPending:
		return 0
	case corev1.PodRunning:
		return 1
	case corev1.PodFailed:
		return 2
	}
	return 3
}

// notRunning reports whether a pod does not run, and why: its phase is neither Running nor
// Succeeded, or it runs with a container that waits. A failed pod of a Job runs no more, as the
// Job's record of a run, and counts as neither. The reason is containerProblem's, else the pod's
// own.
func notRunning(p corev1.Pod) (reason string, ok bool) {
	reason, waits := containerProblem(p.Status)
	switch p.Status.Phase {
	case corev1.PodSucceeded:
		return "", false
	case corev1.PodRunning:
		return reason, waits
	case corev1.PodFailed:
		if ownedByJob(p) {
			return "", false
		}
	}
	return cmp.Or(reason, p.Status.Reason), true
}

// containerProblem is the reason of the first init container that waits with a reason or ended
// with an error, prefixed Init:, as kubectl shows it, else of the first container that waits;
// waits is set when a container waits.
func containerProblem(s corev1.PodStatus) (reason string, waits bool) {
	for _, c := range s.InitContainerStatuses {
		switch {
		case c.State.Waiting != nil && c.State.Waiting.Reason != "":
			return "Init:" + c.State.Waiting.Reason, true
		case c.State.Terminated != nil && c.State.Terminated.ExitCode != 0:
			return "Init:" + cmp.Or(c.State.Terminated.Reason, "Error"), false
		}
	}
	for _, c := range s.ContainerStatuses {
		if c.State.Waiting != nil {
			return c.State.Waiting.Reason, true
		}
	}
	return "", false
}

// ownedByJob reports whether a Job owns the pod.
func ownedByJob(p corev1.Pod) bool {
	return slices.ContainsFunc(p.OwnerReferences, func(o metav1.OwnerReference) bool { return o.Kind == "Job" })
}

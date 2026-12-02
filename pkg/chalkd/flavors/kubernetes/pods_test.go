package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	"github.com/trevex/chalkos/pkg/kubernetes/manifests"
)

// mirrorPod is the mirror pod of a component's static pod on the node, running the image.
func mirrorPod(component, node, image string, ready bool) *corev1.Pod {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: component + "-" + node, Namespace: metav1.NamespaceSystem,
			Labels:      map[string]string{"component": component, "tier": "control-plane"},
			Annotations: map[string]string{corev1.MirrorPodAnnotationKey: "hash"},
		},
		Spec:   corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: component, Image: image}}},
		Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: status}}},
	}
}

// The control plane's pods are current once each of its three components' mirror pods on the
// node names the cluster's image and is Ready; another node's pods do not count.
func TestControlPlanePods(t *testing.T) {
	c := k8s.Cluster{Images: k8s.Images{
		KubeAPIServer:         "registry.k8s.io/kube-apiserver:v1.37.2",
		KubeControllerManager: "registry.k8s.io/kube-controller-manager:v1.37.2",
		KubeScheduler:         "registry.k8s.io/kube-scheduler:v1.37.2",
	}}
	current := func() []runtime.Object {
		return []runtime.Object{
			mirrorPod("kube-apiserver", "cp1", c.Images.KubeAPIServer, true),
			mirrorPod("kube-controller-manager", "cp1", c.Images.KubeControllerManager, true),
			mirrorPod("kube-scheduler", "cp1", c.Images.KubeScheduler, true),
		}
	}
	for name, tc := range map[string]struct {
		pods []runtime.Object
		want string
	}{
		"current": {current(), "current"},
		"old image": {append(current()[:2], mirrorPod("kube-scheduler", "cp1", "registry.k8s.io/kube-scheduler:v1.37.1", true)),
			"kube-scheduler runs registry.k8s.io/kube-scheduler:v1.37.1, not registry.k8s.io/kube-scheduler:v1.37.2"},
		"not Ready": {append(current()[1:], mirrorPod("kube-apiserver", "cp1", c.Images.KubeAPIServer, false)), "kube-apiserver is not Ready"},
		"another node's": {append(current()[1:], mirrorPod("kube-apiserver", "cp2", c.Images.KubeAPIServer, true)),
			"kube-apiserver has no mirror pod yet"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, got := controlPlanePods(context.Background(), fake.NewClientset(tc.pods...), c, "cp1"); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
	cs := fake.NewClientset()
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	if _, got := controlPlanePods(context.Background(), cs, c, "cp1"); got != "its static pods are unknown: connection refused" {
		t.Errorf("a failed list: %q", got)
	}
}

// The static pods are listed from the API server's watch cache, not from etcd.
func TestControlPlanePodsFromTheWatchCache(t *testing.T) {
	cs := fake.NewClientset()
	var version string
	cs.PrependReactor("list", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		version = a.(k8stesting.ListActionImpl).ListOptions.ResourceVersion
		return false, nil, nil
	})
	controlPlanePods(context.Background(), cs, k8s.Cluster{}, "cp1")
	if version != "0" {
		t.Errorf("listed at resource version %q, want 0", version)
	}
}

// Each component's pod, etcd's included, is reported with its image, its readiness and what is
// not so of it; one without a mirror pod has no image. etcd does not count towards the summary.
func TestControlPlanePodsOneByOne(t *testing.T) {
	c := k8s.Cluster{Images: k8s.Images{
		KubeAPIServer:         "registry.k8s.io/kube-apiserver:v1.37.2",
		KubeControllerManager: "registry.k8s.io/kube-controller-manager:v1.37.2",
		KubeScheduler:         "registry.k8s.io/kube-scheduler:v1.37.2",
		Etcd:                  "registry.k8s.io/etcd:3.7.0-0",
	}}
	pods, summary := controlPlanePods(context.Background(), fake.NewClientset(
		mirrorPod("kube-apiserver", "cp1", c.Images.KubeAPIServer, true),
		mirrorPod("kube-scheduler", "cp1", "registry.k8s.io/kube-scheduler:v1.37.1", false),
		mirrorPod("etcd", "cp1", c.Images.Etcd, true),
	), c, "cp1")
	want := []*kubernetesv1.ControlPlanePod{
		{Name: "kube-apiserver", Image: c.Images.KubeAPIServer, Ready: true},
		{Name: "kube-controller-manager", Message: "kube-controller-manager has no mirror pod yet"},
		{Name: "kube-scheduler", Image: "registry.k8s.io/kube-scheduler:v1.37.1",
			Message: "kube-scheduler runs registry.k8s.io/kube-scheduler:v1.37.1, not registry.k8s.io/kube-scheduler:v1.37.2"},
		{Name: "etcd", Image: c.Images.Etcd, Ready: true},
	}
	if len(pods) != len(want) {
		t.Fatalf("pods %v, want %v", pods, want)
	}
	for i := range want {
		if !proto.Equal(pods[i], want[i]) {
			t.Errorf("pod %d = %v, want %v", i, pods[i], want[i])
		}
	}
	if summary != "kube-controller-manager has no mirror pod yet" {
		t.Errorf("summary %q, want the first problem", summary)
	}

	pods, summary = controlPlanePods(context.Background(), fake.NewClientset(
		mirrorPod("kube-apiserver", "cp1", c.Images.KubeAPIServer, true),
		mirrorPod("kube-controller-manager", "cp1", c.Images.KubeControllerManager, true),
		mirrorPod("kube-scheduler", "cp1", c.Images.KubeScheduler, true),
		mirrorPod("etcd", "cp1", c.Images.Etcd, false),
	), c, "cp1")
	if summary != "current" || pods[3].GetMessage() != "etcd is not Ready" {
		t.Errorf("summary %q, etcd %v; want current and etcd not Ready", summary, pods[3])
	}

	cs := fake.NewClientset()
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	if pods, _ := controlPlanePods(context.Background(), cs, c, "cp1"); len(pods) != 0 {
		t.Errorf("a failed list reports %v, want none", pods)
	}
}

// The static pods run on the node's files once each one written has a Ready mirror pod on the node
// that carries the certificates hash of its manifest; one on the files before is named, as is one
// without a mirror pod, also when another pod carries its labels.
func TestStaticPodsOnFiles(t *testing.T) {
	onFiles := func(component, node, hash string, ready bool) *corev1.Pod {
		p := mirrorPod(component, node, "image", ready)
		p.Annotations[manifests.CertificatesAnnotation] = hash
		return p
	}
	// notMirror is the pod as a pod the kubelet did not create from a static pod.
	notMirror := func(p *corev1.Pod) *corev1.Pod {
		delete(p.Annotations, corev1.MirrorPodAnnotationKey)
		return p
	}
	want := map[string]string{"etcd": "e2", "kube-apiserver": "a2"}
	for name, tc := range map[string]struct {
		pods []runtime.Object
		want string
	}{
		"current":          {[]runtime.Object{onFiles("etcd", "cp1", "e2", true), onFiles("kube-apiserver", "cp1", "a2", true)}, ""},
		"the files before": {[]runtime.Object{onFiles("etcd", "cp1", "e2", true), onFiles("kube-apiserver", "cp1", "a1", true)}, "kube-apiserver runs on files the node replaced"},
		"not Ready":        {[]runtime.Object{onFiles("etcd", "cp1", "e2", false), onFiles("kube-apiserver", "cp1", "a2", true)}, "etcd is not Ready"},
		"another node's":   {[]runtime.Object{onFiles("etcd", "cp1", "e2", true), onFiles("kube-apiserver", "cp2", "a2", true)}, "kube-apiserver has no mirror pod yet"},
		"no mirror pod":    {nil, "etcd has no mirror pod yet"},
		"not a mirror pod": {[]runtime.Object{onFiles("etcd", "cp1", "e2", true), notMirror(onFiles("kube-apiserver", "cp1", "a2", true))},
			"kube-apiserver has no mirror pod yet"},
	} {
		t.Run(name, func(t *testing.T) {
			err := staticPodsOnFiles(context.Background(), fake.NewClientset(tc.pods...), "cp1", want)
			if got := fmt.Sprint(err); tc.want == "" && err != nil || tc.want != "" && got != tc.want {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

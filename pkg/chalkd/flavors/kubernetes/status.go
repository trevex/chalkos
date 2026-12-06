package kubernetes

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	knode "github.com/trevex/chalkos/pkg/kubernetes/node"
	"github.com/trevex/chalkos/pkg/kubernetes/nodeip"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
)

// preparation is how far the preparation of the node's Kubernetes files got.
type preparation struct {
	// failure is why the last preparation failed; "" unless it did.
	failure string
	// done is set once a preparation succeeded.
	done bool
}

// readPreparation reads how far the preparation of the node's Kubernetes files got.
func readPreparation(s knode.State) (preparation, error) {
	reason, err := s.PreparationError()
	if err != nil || reason != "" {
		return preparation{failure: reason}, err
	}
	done, err := s.Prepared()
	return preparation{done: done}, err
}

// problem says why the node's Kubernetes files cannot be used, "" once they can.
func (p preparation) problem() string {
	switch {
	case p.failure != "":
		return "preparation failed: " + p.failure
	case !p.done:
		return "preparing"
	}
	return ""
}

// statusTimeout bounds each read of the status from the API server, the retired names and the
// Node apart.
const statusTimeout = 5 * time.Second

// status describes the node's Kubernetes state.
func (k *side) status(ctx context.Context) (*kubernetesv1.StatusResponse, error) {
	c, err := k.cluster()
	switch {
	case errors.Is(err, errNoCluster):
		return &kubernetesv1.StatusResponse{Phase: kubernetesv1.Phase_PHASE_NO_CLUSTER, State: "no cluster: the node's config gives none for this image"}, nil
	case err != nil:
		return nil, err
	}
	st := &kubernetesv1.StatusResponse{Kind: c.Kind, Phase: kubernetesv1.Phase_PHASE_PREPARING, ApiServerVersion: c.APIServerVersion, KubeletVersion: c.Version}
	if _, err := os.Stat(k.state.MaterialsFact()); errors.Is(err, os.ErrNotExist) {
		st.State = "no materials"
		return st, nil
	}
	if prep, err := readPreparation(k.state); err != nil {
		return nil, err
	} else if problem := prep.problem(); problem != "" {
		st.State = problem
		if prep.failure != "" {
			st.Phase = kubernetesv1.Phase_PHASE_PREPARATION_FAILED
		}
		return st, nil
	}
	m, leftovers, err := k.state.ReadMembership()
	if err != nil {
		return nil, err
	}
	// The materials of a bootstrapped control plane, which reaches its own API server.
	var share *kpki.Secrets
	switch {
	case c.Kind == k8s.KindWorker:
		st.State, st.Phase = "joined", kubernetesv1.Phase_PHASE_JOINED
	case m == knode.MembershipLeft:
		st.State, st.Phase = "left etcd; reinstall the node to join the cluster again", kubernetesv1.Phase_PHASE_LEFT
		return st, nil
	case m == knode.MembershipBootstrapped && leftovers.EtcdDataMissing:
		st.State, st.Phase = "etcd data missing: restore etcd or reinstall the node", kubernetesv1.Phase_PHASE_ETCD_DATA_MISSING
		return st, nil
	case m == knode.MembershipBootstrapped:
		st.State, st.Phase = "bootstrapped", kubernetesv1.Phase_PHASE_BOOTSTRAPPED
		k.mu.Lock()
		if k.split != "" {
			st.State += ": " + k.split
		}
		st.AddonsApplied = k.appliedLocked()
		k.mu.Unlock()
		if len(c.VIP.Addresses) > 0 {
			st.Vip = "standby"
			if k.vipHolder.Load() {
				st.Vip = "holder"
			}
		}
		if s, err := k.state.ReadSecrets(); err == nil {
			share = &s
			st.ControlPlane, st.ControlPlaneCurrent = controlPlaneCurrent, true
			if err := k.hooks.CheckControlPlane(ctx, c, s); err != nil {
				st.ControlPlane, st.ControlPlaneCurrent = err.Error(), false
			}
		}
	default:
		st.State = k.joinStatus(c, m == knode.MembershipJoining)
		st.Phase = kubernetesv1.Phase_PHASE_WAITING
		if m == knode.MembershipJoining {
			st.Phase = kubernetesv1.Phase_PHASE_JOINING
		}
		return st, nil
	}
	if c.Kind == k8s.KindControlPlane {
		rctx, cancel := context.WithTimeout(ctx, statusTimeout)
		k.revokedStatus(rctx, st)
		cancel()
	}
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	node, err := k.hooks.Node(ctx)
	if err != nil {
		st.NodeReady = fmt.Sprintf("unknown: %v", err)
		return st, nil
	}
	st.NodeReady, st.NodeReadyReason, st.NodeReadyMessage = nodeReady(node)
	if pods, err := k.hooks.Pods(ctx, node.Name); err != nil {
		st.PodsError = err.Error()
	} else {
		list, total := podsNotRunning(pods)
		st.PodsNotRunning, st.PodsNotRunningTotal = list, uint32(total)
	}
	if share != nil {
		if cs, err := k.hooks.APIClient(c, *share); err != nil {
			st.ControlPlanePods = "its static pods are unknown: " + err.Error()
		} else {
			st.ControlPlaneStaticPods, st.ControlPlanePods = controlPlanePods(ctx, cs, c, node.Name)
		}
		st.ControlPlanePodsCurrent = st.ControlPlanePods == controlPlaneCurrent
	}
	if c.Kind == k8s.KindWorker {
		if problem := missingPodRanges(c, node); problem != "" {
			st.State += ": " + problem
		}
	}
	return st, nil
}

// controlPlaneCurrent is the control plane's state in the status once checkControlPlane passes,
// and that of its static pods once they run the images its running config names and are Ready.
const controlPlaneCurrent = "current"

// checkControlPlane checks that the API server and etcd present the certificates in the control
// plane's files, that the API server answers ready, that the static pods written are rendered
// from those files, and that each one's mirror pod carries the hash of the files in PKI the pod
// mounts now and is Ready. Once the files are replaced, the kubelet starts the static pods again;
// until then they run on the files before, as an API server on its encryption config before,
// which serves the same certificates.
func (k *side) checkControlPlane(ctx context.Context, c k8s.Cluster, share kpki.Secrets) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, server := range []struct{ name, url, file string }{
		{"the API server", c.LocalAPIServer(), kpki.FileAPIServer},
		{"etcd", k.localEtcd(c), kpki.FileEtcdServer},
	} {
		u, err := url.Parse(server.url)
		if err != nil {
			return fmt.Errorf("%s: %v", server.name, err)
		}
		if err := servesFile(ctx, u.Host, filepath.Join(k.state.PKI, server.file)); err != nil {
			return fmt.Errorf("%s %v", server.name, err)
		}
	}
	if !k.hooks.APIServerReady(ctx, c, share) {
		return errors.New("the API server is not ready")
	}
	if stale, err := k.state.StaticPodsStale(); err != nil {
		return err
	} else if stale {
		return errors.New("its static pods are not rendered from its files yet")
	}
	want, err := k.state.StaticPodCertificates()
	if err != nil {
		return err
	}
	n, err := k8s.ReadNode(k.state.NodeFile)
	if err != nil {
		return err
	}
	cs, err := k.hooks.APIClient(c, share)
	if err != nil {
		return fmt.Errorf("its static pods are unknown: %w", err)
	}
	return staticPodsOnFiles(ctx, cs, n.Name, want)
}

// servesFile checks that the TLS server at addr presents the certificate the file holds. The
// server is not verified: its certificate is only compared with the file, and nothing is sent.
func servesFile(ctx context.Context, addr, file string) error {
	want, err := flavor.ReadPEMCertificate(file)
	if err != nil {
		return fmt.Errorf("has no certificate: %v", err)
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second}, Config: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("does not answer: %v", err)
	}
	defer conn.Close()
	if got := conn.(*tls.Conn).ConnectionState().PeerCertificates; len(got) == 0 || !got[0].Equal(want) {
		return errors.New("serves certificates the node replaced")
	}
	return nil
}

// kubeletClient is a client of the API server with the kubelet's credentials, which may read the
// node's own Node and the pods bound to it.
func (k *side) kubeletClient() (kubernetes.Interface, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", k.state.Kubeconfig())
	if err != nil {
		return nil, err
	}
	cfg.Timeout = 5 * time.Second
	return kubernetes.NewForConfig(cfg)
}

// node reads the node's Node object with the kubelet's credentials.
func (k *side) node(ctx context.Context) (*corev1.Node, error) {
	n, err := k8s.ReadNode(k.state.NodeFile)
	if err != nil {
		return nil, err
	}
	client, err := k.kubeletClient()
	if err != nil {
		return nil, err
	}
	return client.CoreV1().Nodes().Get(ctx, n.Name, metav1.GetOptions{})
}

// pods lists the pods bound to the node with the kubelet's credentials, from the API server's
// watch cache.
func (k *side) pods(ctx context.Context, node string) ([]corev1.Pod, error) {
	client, err := k.kubeletClient()
	if err != nil {
		return nil, err
	}
	list, err := client.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		FieldSelector:   fields.OneTermEqualSelector("spec.nodeName", node).String(),
		ResourceVersion: "0",
	})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// nodeReady returns the status, the reason and the message of the Node's Ready condition.
func nodeReady(node *corev1.Node) (status, reason, message string) {
	for _, cond := range node.Status.Conditions {
		if cond.Type == corev1.NodeReady {
			return string(cond.Status), cond.Reason, cond.Message
		}
	}
	return string(corev1.ConditionUnknown), "", ""
}

// missingPodRanges says which of the cluster's families the Node has no pod range of, once the
// controller-manager allocated it any. The controller-manager allocates ranges of the families
// the control plane runs with, which a worker's image cannot change.
func missingPodRanges(c k8s.Cluster, node *corev1.Node) string {
	if len(node.Spec.PodCIDRs) == 0 {
		return ""
	}
	families := c.Families()
	have := map[nodeip.Family]bool{}
	for _, cidr := range node.Spec.PodCIDRs {
		if p, err := netip.ParsePrefix(cidr); err == nil {
			have[nodeip.FamilyOf(p.Addr())] = true
		}
	}
	var missing []string
	for _, f := range families {
		if !have[f] {
			missing = append(missing, string(f))
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("the Node has no %s pod range; the control plane allocates ranges of the families the cluster was created with", strings.Join(missing, " or "))
}

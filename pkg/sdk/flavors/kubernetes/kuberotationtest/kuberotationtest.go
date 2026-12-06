// Package kuberotationtest extends rotationtest's fake chalkd nodes with the Kubernetes flavor: the
// materials a node of a kind holds, the kubelet's certificates, and the Kubernetes API a control
// plane answers, for the tests of the Kubernetes flavor's rotation and of chalkctl rotate.
package kuberotationtest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	hookv1 "github.com/trevex/chalkos/pkg/api/hook/v1"
	"github.com/trevex/chalkos/pkg/api/hook/v1/hookv1connect"
	kubernetesv1 "github.com/trevex/chalkos/pkg/api/kubernetes/v1"
	"github.com/trevex/chalkos/pkg/api/kubernetes/v1/kubernetesv1connect"
	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/clustersecrets"
	"github.com/trevex/chalkos/pkg/clustersecrets/secretstest"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/flavor"
	k8s "github.com/trevex/chalkos/pkg/kubernetes"
	korch "github.com/trevex/chalkos/pkg/kubernetes/orchestration"
	kpki "github.com/trevex/chalkos/pkg/kubernetes/pki"
	"github.com/trevex/chalkos/pkg/kubernetes/translate"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/sdk/rotation"
	"github.com/trevex/chalkos/pkg/sdk/rotation/rotationtest"
)

// Spec is a node of a Cluster: its name, its Kubernetes kind, "" without Kubernetes, and its
// cluster in the secrets, empty for the Kubernetes one New picks.
type Spec struct{ Name, Kind, Cluster string }

// Cluster is fake nodes that trust and serve what a rotation delivers them and report it in
// their status, with the Kubernetes flavor on those of a kind. Its fields steer what the nodes
// answer; a test that changes one while a rotation runs holds Mu.
type Cluster struct {
	*rotationtest.Cluster
	// Nodes are the cluster's nodes, including those without a Kubernetes kind; they are the
	// same nodes as the embedded Cluster's, with the Kubernetes flavor's part of each.
	Nodes map[string]*Node

	// OnShare, when set, runs as a node receives its share of the materials.
	OnShare func(node string)
	// Encrypted counts the objects etcd holds by encryption key name.
	Encrypted map[string]uint64
	// FirstKey is the name of the encryption key the secrets held when New built the cluster, which
	// etcd's objects are first encrypted with.
	FirstKey string
	// SlowRewrite makes the rewrite of encrypted objects last until the call times out.
	SlowRewrite bool
	// StepErr, by control plane, is the error of each of its rotation steps, as of one whose API
	// server does not answer.
	StepErr map[string]error
	// StaleRewrite makes the rewrite leave the objects under the first encryption key there, as
	// when a control plane still encrypts with the old key.
	StaleRewrite bool
	// Revoked are the nodes the control planes list as revoked; RevokedErr says, by control
	// plane, why one could not read them.
	Revoked    []*kubernetesv1.RevokedNode
	RevokedErr map[string]string
	// States makes control planes report a Kubernetes state other than bootstrapped.
	States map[string]string
	// Pruned are the nodes PruneRevoked drops; PruneErr, when set, is its error.
	Pruned   []string
	PruneErr error
	// RefreshErr, when set, is the error of every refresh of a revocation; OnRefresh, when set,
	// runs first, with Mu held. RefreshedAt is when a refresh or a new revocation is dated.
	RefreshErr  error
	OnRefresh   func(node string)
	RefreshedAt time.Time
}

// Node is a fake chalkd node's Kubernetes flavor: the materials it holds and the fingerprints of the
// CAs that issued its kubelet's certificates (the Kubernetes CA and the kubelet serving CA), and
// the Kubernetes API it answers for a node of a kind.
type Node struct {
	*rotationtest.Node
	kubernetesv1connect.UnimplementedKubernetesServiceHandler
	c *Cluster
	// Kind is the node's Kubernetes kind, "" without Kubernetes.
	Kind string

	Share                         *kpki.Secrets
	KubeletClient, KubeletServing string
}

var _ rotationtest.Flavor = (*Node)(nil)

// FlavorName is the Kubernetes flavor's.
func (n *Node) FlavorName() string { return flavor.Kubernetes }

// Register registers the Kubernetes API and the hooks beside the node API.
func (n *Node) Register(server *connect.Server) {
	kubernetesv1connect.RegisterKubernetesServiceHandler(server, n)
	hookv1connect.RegisterHookServiceHandler(server, hooks{n})
}

// ApplyFlavor applies the node's materials. Control planes issue their kubelet's client certificate
// from them; workers get one in them.
func (n *Node) ApplyFlavor(ms *nodev1.Materials) error {
	n.c.Record(n.Name + " share")
	// OnShare runs without Mu, so it may take it.
	n.c.Mu.Lock()
	onShare := n.c.OnShare
	n.c.Mu.Unlock()
	if onShare != nil {
		onShare(n.Name)
	}
	share, err := kpki.ReadSecrets(materials.Reader(ms))
	if err != nil {
		return err
	}
	if err := share.Validate(share.Kind(), n.Name); err != nil {
		return err
	}
	n.Mu.Lock()
	defer n.Mu.Unlock()
	n.Share = &share
	if share.Kubelet != nil {
		n.KubeletClient = issuerFingerprint(n.c.T, share.Kubelet.Certificate, share.CABundle())
		return nil
	}
	n.KubeletClient = rotationtest.Fingerprint(n.c.T, share.CA.Certificate)
	return nil
}

// AddStatus adds the flavor's trust and certificates to st, once ApplyFlavor gave the node materials.
func (n *Node) AddStatus(st *nodev1.StatusResponse) {
	n.Mu.Lock()
	defer n.Mu.Unlock()
	s := n.Share
	if s == nil {
		return
	}
	cp := n.Kind == k8s.KindControlPlane
	t := n.c.T
	bundles := []struct{ name, bundle, issuing string }{{"Kubernetes CA", s.CABundle(), s.CA.Certificate}}
	if cp {
		bundles = append(bundles,
			struct{ name, bundle, issuing string }{"front-proxy CA", s.FrontProxyCABundle(), s.FrontProxyCA.Certificate},
			struct{ name, bundle, issuing string }{"etcd CA", s.EtcdCABundle(), s.EtcdCA.Certificate},
			struct{ name, bundle, issuing string }{"kubelet serving CA", s.KubeletServingCABundle(), s.KubeletServingCA.Certificate})
	}
	for _, b := range bundles {
		fps, _ := pki.Fingerprints(b.bundle)
		tr := &nodev1.TrustStatus{Name: b.name, Fingerprints: fps}
		if cp {
			tr.Issuing = rotationtest.Fingerprint(t, b.issuing)
		}
		st.Trust = append(st.Trust, tr)
	}
	if cp {
		pubs, _ := s.ServiceAccountPublicKeys()
		sa := &nodev1.TrustStatus{Name: "service-account keys"}
		for _, p := range pubs {
			fp, _ := pki.PublicKeyFingerprint(p)
			sa.Fingerprints = append(sa.Fingerprints, fp)
		}
		sa.Issuing = sa.Fingerprints[0]
		enc := &nodev1.TrustStatus{Name: "encryption keys"}
		for _, k := range s.EncryptionKeys() {
			enc.Fingerprints = append(enc.Fingerprints, k.Fingerprint())
		}
		enc.Issuing = enc.Fingerprints[0]
		st.Trust = append(st.Trust, sa, enc)
		st.Certificates = append(st.Certificates, &nodev1.CertificateStatus{Name: "node CA", Fingerprint: rotationtest.Fingerprint(t, s.NodeCA.Certificate)})
	}
	st.Certificates = append(st.Certificates,
		&nodev1.CertificateStatus{Name: "kubelet client", Issuer: n.KubeletClient},
		&nodev1.CertificateStatus{Name: "kubelet serving", Issuer: n.KubeletServing})
}

// Status answers the Kubernetes API's own status: the node's Kubernetes phase, a control plane's
// revoked nodes, and the state a test's Cluster.States sets instead.
func (n *Node) Status(ctx context.Context, _ *kubernetesv1.StatusRequest) (*kubernetesv1.StatusResponse, error) {
	if err := n.Refuse(); err != nil {
		return nil, err
	}
	n.Mu.Lock()
	s := n.Share
	n.Mu.Unlock()
	if s == nil {
		return &kubernetesv1.StatusResponse{Kind: n.Kind, State: "no share", Phase: kubernetesv1.Phase_PHASE_PREPARING}, nil
	}
	if n.Kind != k8s.KindControlPlane {
		return &kubernetesv1.StatusResponse{Kind: n.Kind, State: "joined", Phase: kubernetesv1.Phase_PHASE_JOINED}, nil
	}
	state := "current"
	if n.c.Held("stale", n.Name) {
		state = "stale"
	}
	k := &kubernetesv1.StatusResponse{Kind: n.Kind, State: "bootstrapped", Phase: kubernetesv1.Phase_PHASE_BOOTSTRAPPED, ControlPlane: state, ControlPlaneCurrent: state == "current"}
	n.c.Mu.Lock()
	defer n.c.Mu.Unlock()
	if cs, ok := n.c.States[n.Name]; ok {
		phase := kubernetesv1.Phase_PHASE_WAITING
		if cs == "no share" {
			phase = kubernetesv1.Phase_PHASE_PREPARING
		}
		return &kubernetesv1.StatusResponse{Kind: n.Kind, State: cs, Phase: phase}, nil
	}
	k.RevokedNodes, k.RevokedNodesError = n.c.Revoked, n.c.RevokedErr[n.Name]
	return k, nil
}

// hooks is a node's HookService: its etcd-members hook.
type hooks struct{ n *Node }

// Run answers the etcd-members hook with cp1 and cp2 as etcd's members, held as learner or
// unhealthy as a test's Cluster.Held asks; a node held "silent" answers only once the call ends.
// A worker denies it NOT_ETCD_MEMBER, as chalkd does.
func (h hooks) Run(ctx context.Context, req *hookv1.RunRequest) (*hookv1.RunResponse, error) {
	n := h.n
	if err := n.Refuse(); err != nil {
		return nil, err
	}
	if req.Hook != "etcd-members" {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "no hook %s", req.Hook)
	}
	if n.Kind != k8s.KindControlPlane {
		domain, name, _ := strings.Cut(korch.NotEtcdMember, "/")
		return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_DENIED, Reason: &nodev1.ReasonDetail{Domain: domain, Reason: name},
			Message: "the node is a worker; ask a control-plane node"}, nil
	}
	n.c.Record(n.Name + " quorum")
	if n.c.Held("silent", n.Name) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	members := []any{map[string]any{"name": "cp1"}, map[string]any{"name": "cp2"}}
	switch {
	case n.c.Held("learner", ""):
		members[1].(map[string]any)["learner"] = true
	case n.c.Held("unhealthy", ""):
		members[1].(map[string]any)["unhealthy"] = "no answer"
	}
	facts, err := structpb.NewStruct(map[string]any{"members": members})
	if err != nil {
		return nil, err
	}
	return &hookv1.RunResponse{Result: hookv1.RunResponse_RESULT_OK, Facts: facts}, nil
}

// PruneRevoked reports the Cluster's Pruned, or PruneErr when set.
func (n *Node) PruneRevoked(context.Context, *kubernetesv1.PruneRevokedRequest) (*kubernetesv1.PruneRevokedResponse, error) {
	if err := n.Refuse(); err != nil {
		return nil, err
	}
	n.c.Record(n.Name + " prune revoked")
	n.c.Mu.Lock()
	defer n.c.Mu.Unlock()
	if n.c.PruneErr != nil {
		return nil, n.c.PruneErr
	}
	return &kubernetesv1.PruneRevokedResponse{Pruned: n.c.Pruned, ListLength: 2, ListCapacity: 90_000}, nil
}

// RevokeNode refreshes the revocation of a node the Cluster lists as revoked, which it lists as
// revoked at RefreshedAt from then on, or revokes one again, as a refresh does for a node dropped
// from the list since it was read.
func (n *Node) RevokeNode(_ context.Context, req *kubernetesv1.RevokeNodeRequest) (*kubernetesv1.RevokeNodeResponse, error) {
	if err := n.Refuse(); err != nil {
		return nil, err
	}
	if !req.Refresh {
		n.c.Record(n.Name + " revoke " + req.Node)
		n.c.Mu.Lock()
		defer n.c.Mu.Unlock()
		n.c.Revoked = append(n.c.Revoked, &kubernetesv1.RevokedNode{Name: req.Node, RevokedAt: timestamppb.New(n.c.RefreshedAt)})
		return &kubernetesv1.RevokeNodeResponse{RevokedAt: timestamppb.New(n.c.RefreshedAt)}, nil
	}
	n.c.Record(n.Name + " refresh " + req.Node)
	n.c.Mu.Lock()
	defer n.c.Mu.Unlock()
	if n.c.OnRefresh != nil {
		n.c.OnRefresh(req.Node)
	}
	if n.c.RefreshErr != nil {
		return nil, n.c.RefreshErr
	}
	for i, r := range n.c.Revoked {
		if r.Name == req.Node {
			// The list is replaced, not changed, as a status already returned may hold it.
			list := slices.Clone(n.c.Revoked)
			list[i] = &kubernetesv1.RevokedNode{Name: r.Name, RevokedAt: timestamppb.New(n.c.RefreshedAt)}
			n.c.Revoked = list
			return &kubernetesv1.RevokeNodeResponse{RevokedAt: timestamppb.New(n.c.RefreshedAt)}, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, "node "+req.Node+" is not revoked")
}

// RotationStep answers a control plane's rotation step: it renews the kubelet serving
// certificate's fingerprint, restarts addons, lists legacy token Secrets, and counts or rewrites
// etcd's encrypted objects, by the Cluster's Encrypted.
func (n *Node) RotationStep(ctx context.Context, req *kubernetesv1.RotationStepRequest) (*kubernetesv1.RotationStepResponse, error) {
	if err := n.Refuse(); err != nil {
		return nil, err
	}
	n.c.Mu.Lock()
	slow, stepErr := n.c.SlowRewrite, n.c.StepErr[n.Name]
	n.c.Mu.Unlock()
	if stepErr != nil {
		return nil, stepErr
	}
	if slow && req.Step == kubernetesv1.RotationStep_ROTATION_STEP_REWRITE_ENCRYPTED {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	n.Mu.Lock()
	defer n.Mu.Unlock()
	n.c.Record(fmt.Sprintf("%s %s", n.Name, strings.TrimPrefix(req.Step.String(), "ROTATION_STEP_")))
	resp := &kubernetesv1.RotationStepResponse{}
	switch req.Step {
	case kubernetesv1.RotationStep_ROTATION_STEP_RENEW_KUBELET_SERVING:
		n.KubeletServing = rotationtest.Fingerprint(n.c.T, n.Share.KubeletServingCA.Certificate)
	case kubernetesv1.RotationStep_ROTATION_STEP_RESTART_ADDONS:
		resp.Restarted = []string{"kube-system/Deployment/coredns", "apps/DaemonSet/on-delete"}
		resp.NotWaited = []string{"apps/DaemonSet/on-delete"}
	case kubernetesv1.RotationStep_ROTATION_STEP_LIST_TOKEN_SECRETS:
		resp.TokenSecrets = []string{"default/legacy"}
	case kubernetesv1.RotationStep_ROTATION_STEP_REWRITE_ENCRYPTED:
		n.c.Mu.Lock()
		current := n.Share.EncryptionKeys()[0].Name
		var moved uint64
		for key, count := range n.c.Encrypted {
			resp.Rewritten += count
			if key != current && (!n.c.StaleRewrite || key != n.c.FirstKey) {
				delete(n.c.Encrypted, key)
				moved += count
			}
		}
		if moved > 0 {
			n.c.Encrypted[current] += moved
		}
		n.c.Mu.Unlock()
		fallthrough
	case kubernetesv1.RotationStep_ROTATION_STEP_COUNT_ENCRYPTED:
		n.c.Mu.Lock()
		for key, count := range n.c.Encrypted {
			resp.Encrypted = append(resp.Encrypted, &kubernetesv1.EncryptedObjects{Resource: "secrets", Key: key, Objects: count})
		}
		n.c.Mu.Unlock()
	}
	return resp, nil
}

// issuerFingerprint is the fingerprint of the CA of bundle that issued certificate.
func issuerFingerprint(t *testing.T, certificate, bundle string) string {
	t.Helper()
	cert, _ := pki.ParseCertificate([]byte(certificate))
	cas, _ := pki.ParseBundle(bundle)
	for _, ca := range cas {
		if cert.CheckSignatureFrom(ca) == nil {
			return pki.Fingerprint(ca.Raw)
		}
	}
	return ""
}

// New serves the nodes with certificates of the secrets' node CA, trusting their OS CA, and
// Kubernetes shares of them on nodes of a kind, from the materials of the secrets' Kubernetes
// cluster: the cluster of the nodes of a kind, else the secrets' only cluster, or lab. etcd holds 3
// objects under the first encryption key.
func New(t *testing.T, s clustersecrets.Secrets, nodes []Spec) *Cluster {
	t.Helper()
	names := s.ClusterNames()
	if len(names) != 1 {
		names = []string{"lab"}
	}
	// The nodes of a kind are of one Kubernetes cluster, whose materials they get.
	named := ""
	for _, spec := range nodes {
		if spec.Kind == "" || spec.Cluster == "" {
			continue
		}
		if named != "" && named != spec.Cluster {
			t.Fatalf("the Kubernetes nodes name the clusters %s and %s; a Cluster serves one", named, spec.Cluster)
		}
		named = spec.Cluster
	}
	if named != "" {
		names = []string{named}
	}
	k, err := s.KubernetesOf(names[0])
	if err != nil {
		t.Fatal(err)
	}
	c := &Cluster{
		Nodes:       map[string]*Node{},
		Encrypted:   map[string]uint64{k.EncryptionKeyName: 3},
		FirstKey:    k.EncryptionKeyName,
		RefreshedAt: time.Now(),
	}
	var specs []rotationtest.Spec
	for _, spec := range nodes {
		kn := &Node{c: c, Kind: spec.Kind}
		c.Nodes[spec.Name] = kn
		rs := rotationtest.Spec{Name: spec.Name, Cluster: spec.Cluster}
		if spec.Kind != "" {
			rs.Cluster = names[0]
		}
		if spec.Kind != "" {
			nodeCA, err := s.ClusterOf(names[0])
			if err != nil {
				t.Fatal(err)
			}
			share, err := kpki.ReadSecrets(materials.Reader(secretstest.KubernetesMaterials(t, k, nodeCA.NodeCA.Current.CertKey(), spec.Kind, spec.Name, time.Now())))
			if err != nil {
				t.Fatal(err)
			}
			kn.Share = &share
			kn.KubeletClient = rotationtest.Fingerprint(t, k.CA.Certificate)
			kn.KubeletServing = rotationtest.Fingerprint(t, k.KubeletServingCA.Certificate)
			rs.Flavor = kn
		}
		specs = append(specs, rs)
	}
	c.Cluster = rotationtest.New(t, s, specs)
	for name, kn := range c.Nodes {
		kn.Node = c.Cluster.Nodes[name]
	}
	return c
}

// RotationNodes are the nodes of names as a rotation's caller passes them, in the order given, at
// their addresses, those of a Kubernetes kind with a Node document of that type and the
// Kubernetes images' declarations.
func (c *Cluster) RotationNodes(names ...string) []rotation.Node {
	nodes := c.Cluster.RotationNodes(names...)
	for i, name := range names {
		if kind := c.Nodes[name].Kind; kind != "" {
			nodes[i].Documents = []config.Document{{APIVersion: translate.API, Kind: "Node", Name: "default", Object: map[string]any{"spec": map[string]any{"type": kind}}}}
			nodes[i].Declarations = secretstest.KubernetesDeclarations()
		}
	}
	return nodes
}

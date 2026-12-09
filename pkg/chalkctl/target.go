package chalkctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/spf13/pflag"

	nodev1 "github.com/chalkos-dev/chalkos/pkg/api/node/v1"
	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/client"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	"github.com/chalkos-dev/chalkos/pkg/sdk/deliver"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/sdk/runsetup"
)

// nodeFlags are the flags of a command that reaches a cluster's nodes, with what the command
// needs of the cluster.
type nodeFlags struct {
	flavor.NodeFlags
	// needs names a command that needs the nodes' config. Only cluster files give that config, so
	// without one the command is refused before any credentials are read.
	needs string
}

// target is a node of the cluster with the credentials chalkctl reaches it with. secrets holds
// the secrets file for the commands that need it, and nothing for a client file.
type target struct {
	cluster *cluster
	name    string
	creds   *credentials
	secrets clustersecrets.Secrets
	addr    string
	// source says where addr comes from, for errors reaching it.
	source string
	// nodes are the nodes it was reached among, at the addresses --address gives.
	nodes nodeSet
}

// target addresses a node with the secrets file.
func (a *app) target(ctx context.Context, n nodeFlags, name string) (*target, error) {
	return a.reachOne(ctx, n, name, false)
}

// clientTarget addresses a node with the secrets file or a client file.
func (a *app) clientTarget(ctx context.Context, n nodeFlags, name string) (*target, error) {
	return a.reachOne(ctx, n, name, true)
}

// reachOne addresses a node, with a client file too when clientFile is set.
func (a *app) reachOne(ctx context.Context, n nodeFlags, name string, clientFile bool) (*target, error) {
	s, err := a.reach(ctx, n, name, clientFile)
	if err != nil {
		return nil, err
	}
	return s.target(name)
}

// reach reaches the nodes of the cluster the flags name with the secrets file or, with
// clientFile, with the secrets file or a client file. A bare --address ADDR reaches one, the
// node the command names; one is empty for a command that reaches several nodes.
func (a *app) reach(ctx context.Context, n nodeFlags, one string, clientFile bool) (nodeSet, error) {
	var named []string
	if one != "" {
		named = []string{one}
	}
	c, err := a.nodeCluster(ctx, n, named...)
	if err != nil {
		return nodeSet{}, err
	}
	if !c.Partial() {
		a.warnHandover(n.NodeFlags, runsName(c))
	}
	addresses, err := n.addresses(c, one)
	if err != nil {
		return nodeSet{}, err
	}
	var creds *credentials
	if clientFile {
		creds, err = a.loadCredentials(ctx, n.Secrets, n.Config)
	} else {
		creds, err = a.loadSecretCredentials(ctx, n.Secrets)
	}
	if err != nil {
		return nodeSet{}, err
	}
	return nodeSet{cluster: c, creds: creds, addresses: addresses, release: a.releases}, nil
}

// addresses are the addresses --address gives, by node, as Addresses.Resolve gives them. It
// refuses a NODE=ADDR whose node no cluster in the cluster files has, or another cluster than
// the command's.
func (n nodeFlags) addresses(c *cluster, one string) (map[string]string, error) {
	addresses, err := n.Address.Resolve(one)
	if err != nil {
		return nil, err
	}
	for name := range addresses {
		if !c.Partial() && c.Fleet().Pool(name) == nil {
			if other, err := c.docs.NodeCluster(name); err == nil {
				return nil, cli.Usagef("--address %s=%s: %s is a node of cluster %s, not of %s", name, addresses[name], name, other.Name(), c.name)
			}
		}
		if err := c.Node(name); err != nil {
			return nil, err
		}
	}
	return addresses, nil
}

// nodeCluster loads the cluster the command's flags and the nodes it names choose, and refuses a
// partial one when the command needs the nodes' config.
func (a *app) nodeCluster(ctx context.Context, n nodeFlags, nodes ...string) (*cluster, error) {
	c, err := a.loadCluster(ctx, n.ClusterFlags, nodes...)
	if err != nil {
		return nil, err
	}
	if n.needs != "" {
		if err := c.RequireNodes(n.needs); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// dialInstalled is dialNode for a node whose certificate is valid.
func dialInstalled(t *target) (*client.Conn, error) {
	return dialNode(t, false)
}

// dialNode connects to an installed node and verifies it by the cluster CA, its name and, with the
// secrets file, its cluster's node issuer.
// ignoreValidity also accepts an expired node certificate; only node renew passes it.
// With a client file, a failed handshake names the file: one of another cluster carries another
// cluster CA. The secrets file keeps the handshake's own error.
func dialNode(t *target, ignoreValidity bool) (*client.Conn, error) {
	roots, err := t.creds.roots()
	if err != nil {
		return nil, err
	}
	trust := sdk.Trust{ClusterCAs: roots, Name: t.name, IgnoreValidity: ignoreValidity, Source: t.source}
	// With the secrets file, the node's certificate comes from the node issuer of the secrets'
	// cluster; a client file names no cluster.
	if t.creds.secrets != nil {
		own, err := sdk.TrustOf(t.secrets)
		if err != nil {
			return nil, err
		}
		trust.NodeIssuers, trust.Cluster = own.NodeIssuers, own.Cluster
	}
	if path := t.creds.configPath; t.creds.config != nil {
		trust.Untrusted = func(err error, refused bool) error {
			if refused {
				return fmt.Errorf("the node does not accept this client file, %s; is it another cluster's, or from before a finished rotation of the cluster CA? Issue a new one with chalkctl client new --cluster %s (%w)", path, cmp.Or(t.creds.config.Cluster, "<cluster>"), err)
			}
			return fmt.Errorf("this client file's cluster CA does not verify the node's certificate, %s: is the file another cluster's or from before a finished rotation of the cluster CA, then issue a new one with chalkctl client new --cluster %s; or does the address reach another cluster's node? (%w)", path, cmp.Or(t.creds.config.Cluster, "<cluster>"), err)
		}
	}
	conn, err := sdk.Dial(t.addr, trust, t.creds.cert)
	if err != nil {
		return nil, err
	}
	return t.nodes.release.watch(conn, t.name), nil
}

// pinFlags verifies a node in maintenance mode, which serves a self-signed certificate, and adds
// the bootstrap clients chalkctl offers it.
type pinFlags struct {
	fingerprint      string
	insecure         bool
	bootstrapClients []string
}

func (p *pinFlags) register(fs *pflag.FlagSet) {
	fs.StringVar(&p.fingerprint, "fingerprint", "", "SHA-256 fingerprint the node prints on its console in maintenance mode")
	fs.BoolVar(&p.insecure, "insecure", false, "accept any certificate and print the node's fingerprint")
	fs.StringArrayVar(&p.bootstrapClients, "bootstrap-client", nil, bootstrapClientUsage)
}

func (p pinFlags) set() bool { return p.fingerprint != "" || p.insecure }

// validate refuses flags that name neither a fingerprint nor --insecure, or both.
func (p pinFlags) validate() error {
	if p.fingerprint != "" && p.insecure {
		return errors.New("pass either --fingerprint or --insecure")
	}
	if !p.set() {
		return errors.New("a node in maintenance mode is verified by its certificate's fingerprint; pass --fingerprint FP, or --insecure to accept any certificate")
	}
	return nil
}

// dialPinned connects to the node in maintenance mode at addr, which messages name node, offering it m.
func (a *app) dialPinned(p pinFlags, addr, source, node string, m maintenanceClients) (*client.Conn, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	return sdk.Dial(addr, a.trust(sdk.Trust{Fingerprint: p.fingerprint, Insecure: p.insecure, Source: source}, m, node), nil)
}

// clientsOf are the clients chalkctl offers the node t in maintenance mode: the bootstrap clients
// of its Cluster and of p, then the certificate of its credentials.
func (a *app) clientsOf(t *target, p pinFlags) (maintenanceClients, error) {
	return a.maintenanceClients(t.cluster.Fleet(), t.cluster.docs, p.bootstrapClients, t.creds)
}

// nodePinFlags are the flags of a command that reaches an installed node or, with a fingerprint
// or --insecure, a node in maintenance mode.
type nodePinFlags struct {
	node nodeFlags
	pin  pinFlags
}

// dialEither connects to a node in maintenance mode when a fingerprint or --insecure is given,
// and to an installed node otherwise.
func (a *app) dialEither(t *target, p pinFlags) (*client.Conn, error) {
	if p.set() {
		m, err := a.clientsOf(t, p)
		if err != nil {
			return nil, err
		}
		conn, err := a.dialPinned(p, t.addr, t.source, t.name, m)
		if err != nil {
			return nil, err
		}
		return t.nodes.release.watch(conn, t.name), nil
	}
	return dialInstalled(t)
}

// nodeAddressesUsage is the usage of --address of a command that reaches one node or several:
// config apply and upgrade.
const nodeAddressesUsage = "address of a node's chalkd as NODE=ADDR, or as ADDR alone when the command names one node, where ADDR is host or host:port; may be repeated (default each node's address in the cluster files)"

// namedAddressesUsage is the usage of --address of rotate, which reaches every node and none alone.
const namedAddressesUsage = "address of a node's chalkd as NODE=ADDR, where ADDR is host or host:port; may be repeated (default each node's address in the cluster files)"

// namedAddresses is --address of a command that takes NODE=ADDR only, which help shows as such.
type namedAddresses struct{ *flavor.Addresses }

func (namedAddresses) Type() string { return "NODE=ADDR" }

// nodeSet reaches the nodes of a cluster with one set of credentials: each at the address
// --address gives for it, or else at the cluster files'.
type nodeSet struct {
	cluster   *cluster
	creds     *credentials
	addresses map[string]string
	// release warns of nodes of another release than chalkctl's.
	release *releaseCheck
}

// target addresses a node of the set, at the address --address gives for it or else at the
// cluster files'.
func (s nodeSet) target(name string) (*target, error) {
	if err := s.cluster.Node(name); err != nil {
		return nil, err
	}
	addr, source, err := s.cluster.address(s.addresses[name], name)
	if err != nil {
		return nil, err
	}
	t := &target{cluster: s.cluster, name: name, creds: s.creds, addr: addr, source: source, nodes: s}
	if s.creds.secrets != nil {
		if err := deliver.RequireSecretsOf(s.cluster.Cluster, *s.creds.secrets); err != nil {
			return nil, err
		}
		t.secrets = *s.creds.secrets
	}
	return t, nil
}

// Call runs fn on a connection to an installed node of the set.
func (s nodeSet) Call(_ context.Context, name string, fn func(conn *client.Conn) error) error {
	t, err := s.target(name)
	if err != nil {
		return err
	}
	return callNode(t, fn)
}

// callNode runs fn on a connection to an installed node and closes the connection, as
// runsetup.Nodes calls it: its error names the node.
func callNode(t *target, fn func(conn *client.Conn) error) error {
	return runsetup.Nodes{
		Dial:  func(context.Context, string) (*client.Conn, error) { return dialInstalled(t) },
		Hints: t.hints(),
	}.Call(context.Background(), t.name, fn)
}

// hints are what client.Describe adds to the errors of calls to t: the role its credentials grant
// and chalkctl's release.
func (t *target) hints() client.Hints {
	h := client.Hints{Client: "chalkctl", Role: t.creds.role(), Credentials: "the secrets file"}
	if t.creds.secrets == nil && t.creds.config != nil {
		h.Credentials = "the client file " + t.creds.configPath
	}
	if r := t.nodes.release; r != nil && knownRelease(r.ours) {
		h.Release = r.ours
	}
	return h
}

// setup is the run setup of the cluster s reaches, without output: what its renewer and the
// catch-up of its trust read.
func (s nodeSet) setup() *runsetup.Setup {
	st := &runsetup.Setup{Nodes: s, Cluster: s.cluster.Cluster}
	if s.creds != nil && s.creds.secrets != nil {
		st.Secrets, st.SecretsName = s.creds.secrets, s.creds.secretsName
	}
	return st
}

// nodeStatus reads an installed node's status.
func nodeStatus(ctx context.Context, t *target) (*nodev1.StatusResponse, error) {
	var st *nodev1.StatusResponse
	err := callNode(t, sdkflavor.Fetch(&st, func(conn *client.Conn) (*nodev1.StatusResponse, error) {
		return conn.Status(ctx, &nodev1.StatusRequest{})
	}))
	return st, err
}

// ViaFirst calls fn on the first of the nodes named that answers: it moves on past those whose
// error next accepts. It returns the node that answered; the error names the node that gave it.
func (s nodeSet) ViaFirst(ctx context.Context, names []string, next func(error) bool, fn func(conn *client.Conn) error) (string, error) {
	return sdkflavor.ViaFirst(ctx, s.Call, names, next, fn)
}

// names are the cluster's nodes: the cluster files', or without them those --address names.
func (s nodeSet) names() []string {
	if s.cluster.Partial() {
		return slices.Sorted(maps.Keys(s.addresses))
	}
	return s.cluster.NodeNames()
}

// soleNode is the node of names that a bare --address ADDR reaches: the one node named, or none
// of several.
func soleNode(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return ""
}

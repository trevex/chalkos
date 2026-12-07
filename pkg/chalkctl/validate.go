package chalkctl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/sdk"
	sdkflavor "github.com/chalkos-dev/chalkos/pkg/sdk/flavor"
	"github.com/chalkos-dev/chalkos/pkg/storage"
	"github.com/chalkos-dev/chalkos/pkg/strs"
)

type validateFlags struct {
	cluster flavor.ClusterFlags
	output  flavor.Output
}

func (a *app) validateCommand() *cobra.Command {
	var f validateFlags
	cmd := a.command(&cobra.Command{
		Use:         "validate [<node>...]",
		Short:       "Check nodes' config against the schemas of their images",
		Long:        validateLong,
		Example:     validateExample,
		Args:        cobra.ArbitraryArgs,
		Annotations: flavor.Meta{Credentials: flavor.NoCredentials}.Annotations(),
	}, func(a *app, ctx context.Context, pos []string) error { return a.validate(ctx, f, pos) })
	f.cluster.Register(cmd.Flags())
	f.output.Register(cmd.Flags())
	return cmd
}

// validate checks the config of the nodes named, or of every node, and names each invalid one,
// cluster by cluster: every cluster is checked, and the errors of all of them end the command.
// The flavors chalkctl knows check a cluster's nodes together first, as every command does on
// loading the fleet documents. A config that leaves the node's secrets unencrypted draws a
// warning, and so does what one of those flavors warns about the nodes together. A valid node is
// refused too when its config disagrees with another valid node of its cluster, or one not
// checked, on a field either node's image marks as held alike by every node of a cluster; each
// pair of nodes is named once. With -o json, one document holds every cluster's results.
func (a *app) validate(ctx context.Context, f validateFlags, names []string) error {
	out := validation{Nodes: []nodeValidation{}, Warnings: []string{}, Disagreements: []string{}}
	// clusterFailure is a cluster's failures, its invalid nodes and its disagreements.
	type clusterFailure struct{ cluster, failed string }
	var failures []clusterFailure
	clusters := 0
	err := a.perCluster(ctx, &f.cluster, names, f.output.JSON(), func(names []string) error {
		v, failed, err := a.validateCluster(ctx, f, names)
		if err != nil {
			return err
		}
		clusters++
		out.Nodes = append(out.Nodes, v.Nodes...)
		out.Warnings = append(out.Warnings, v.Warnings...)
		out.Disagreements = append(out.Disagreements, v.Disagreements...)
		if failed != "" {
			failures = append(failures, clusterFailure{f.cluster.Cluster, failed})
		}
		return nil
	})
	// The clusters checked before an error that stops validate are printed all the same.
	if f.output.JSON() && (err == nil || clusters > 0) {
		if werr := flavor.WriteJSON(a.stdout, out); werr != nil {
			return werr
		}
	}
	if err != nil {
		return err
	}
	var msgs []string
	for _, c := range failures {
		if clusters > 1 {
			msgs = append(msgs, "cluster "+c.cluster+": "+c.failed)
		} else {
			msgs = append(msgs, c.failed)
		}
	}
	if len(msgs) > 0 {
		return errors.New(strings.Join(msgs, "\n"))
	}
	return nil
}

// validateCluster validates the nodes named of the cluster f names, or every node of it. It
// prints each valid node and the warnings unless with -o json, and returns the cluster's results
// and its failures, the invalid nodes and the disagreements; an error stops validate.
func (a *app) validateCluster(ctx context.Context, f validateFlags, names []string) (validation, string, error) {
	out := validation{Nodes: []nodeValidation{}, Warnings: []string{}, Disagreements: []string{}}
	set, err := a.loadFleet(ctx, f.cluster)
	if err != nil {
		return out, "", err
	}
	if set == nil {
		return out, "", errors.New("validate needs fleet documents, which give the cluster's nodes and their config; pass --fleet")
	}
	fc, err := chooseCluster(set, f.cluster, nil)
	if err != nil {
		return out, "", err
	}
	// The cluster is read without its check, which validate runs once it knows the nodes.
	c := a.clusterOf(ctx, set, fc)
	file := set.Display(fc.Path)
	// A node named twice is checked once; a node the cluster does not have is a usage error,
	// before any node is checked.
	var nodes []string
	for _, name := range names {
		if fc.Pool(name) == nil {
			return out, "", cli.Usagef("the cluster %s of %s has no node %s; its nodes are %s", fc.Name(), file, name, strings.Join(fc.NodeNames(), ", "))
		}
		if !slices.Contains(nodes, name) {
			nodes = append(nodes, name)
		}
	}
	if len(nodes) == 0 {
		if nodes = fc.NodeNames(); len(nodes) == 0 {
			return out, "", fmt.Errorf("the cluster %s of %s has no node", fc.Name(), file)
		}
	}
	if err := c.check(); err != nil {
		return out, "", fmt.Errorf("%s: %w", file, err)
	}
	var failed failures
	contracts := map[string]sdk.Contract{}
	invalid := map[string]bool{}
	for _, name := range nodes {
		v, ct, err := validateNode(ctx, c, name)
		v.Cluster = fc.Name()
		if err != nil {
			failed.add(name, err)
			invalid[name] = true
			out.Nodes = append(out.Nodes, nodeValidation{Cluster: fc.Name(), Node: name, Error: err.Error(), Warnings: []string{}})
			continue
		}
		contracts[name] = ct
		out.Nodes = append(out.Nodes, v)
		if f.output.JSON() {
			continue
		}
		fmt.Fprintln(a.stdout, v.line())
		for _, w := range v.Warnings {
			fmt.Fprintln(a.stderr, "warning: "+w)
		}
	}
	out.Disagreements, out.Warnings = disagreements(c, nodes, contracts, invalid)
	for _, cc := range sdkflavor.Hooks[sdkflavor.ClusterChecks](c.flavors) {
		out.Warnings = append(out.Warnings, cc.ClusterWarnings(c)...)
	}
	if !f.output.JSON() {
		for _, w := range out.Warnings {
			fmt.Fprintln(a.stderr, "warning: "+w)
		}
	}
	var msgs []string
	if failed.nodes > 0 {
		msgs = append(msgs, "the config of "+strs.Count(failed.nodes, "node")+" is invalid:\n"+failed.String())
	}
	msgs = append(msgs, out.Disagreements...)
	return out, strings.Join(msgs, "\n"), nil
}

// disagreements are the errors of the pairs of nodes that disagree on a field every node of a
// cluster holds alike, each pair once: every valid node among nodes, compared with its contract,
// and every other node of the cluster but the invalid ones, whose errors validate names already.
// The warnings name each node compared whose image cannot be read, as FixedAcross warns of it; a
// node among nodes whose image cannot be read is invalid already.
func disagreements(c *cluster, nodes []string, contracts map[string]sdk.Contract, invalid map[string]bool) (msgs, warnings []string) {
	msgs, warnings = []string{}, []string{}
	compared := map[[2]string]bool{}
	for _, name := range nodes {
		ct, ok := contracts[name]
		if !ok {
			continue
		}
		for _, other := range c.NodeNames() {
			if invalid[other] || compared[[2]string{other, name}] {
				continue
			}
			compared[[2]string{name, other}] = true
			ws, err := c.FixedAcross(ct, name, []string{other})
			for _, w := range ws {
				warnings = append(warnings, "node "+name+": "+w)
			}
			if err != nil {
				msgs = append(msgs, err.Error())
			}
		}
	}
	return msgs, warnings
}

// failures are the errors of the nodes whose config is invalid, each once with the nodes it is
// the error of, in the order they first failed: a broken file the nodes share is named once.
type failures struct {
	nodes  int
	errors []*failure
}

// failure is an error and the nodes it is the error of. prefixed tells whether one of the errors
// named its node first, as "node <name>: ", which the error's line names the nodes by instead.
type failure struct {
	msg      string
	nodes    []string
	prefixed bool
}

// add records the error of a node's config.
func (f *failures) add(name string, err error) {
	f.nodes++
	msg, prefixed := strings.CutPrefix(err.Error(), "node "+name+": ")
	i := slices.IndexFunc(f.errors, func(e *failure) bool { return e.msg == msg })
	if i < 0 {
		i = len(f.errors)
		f.errors = append(f.errors, &failure{msg: msg})
	}
	f.errors[i].nodes = append(f.errors[i].nodes, name)
	f.errors[i].prefixed = f.errors[i].prefixed || prefixed
}

// String is an error per line, after the nodes it is the error of: "node n1: " for one node and
// "nodes n1, n2: " for more; an error that names its node itself stands alone.
func (f failures) String() string {
	lines := make([]string, len(f.errors))
	for i, e := range f.errors {
		switch {
		case len(e.nodes) > 1:
			lines[i] = "nodes " + strings.Join(e.nodes, ", ") + ": " + e.msg
		case e.prefixed:
			lines[i] = "node " + e.nodes[0] + ": " + e.msg
		default:
			lines[i] = e.msg
		}
	}
	return strings.Join(lines, "\n")
}

// validation is what validate -o json prints.
type validation struct {
	// Nodes are the nodes checked, in the order checked.
	Nodes []nodeValidation `json:"nodes"`
	// Warnings are what the flavors warn of the nodes' config together, and the nodes compared
	// with another node whose image cannot be read.
	Warnings []string `json:"warnings"`
	// Disagreements are the errors of the pairs of nodes whose config disagrees on a field every
	// node of a cluster holds alike, which the nodes' own checks pass.
	Disagreements []string `json:"disagreements"`
}

// nodeValidation is the result of checking a node's config, as validate -o json prints it.
type nodeValidation struct {
	// Cluster is the node's cluster in the fleet documents.
	Cluster string `json:"cluster"`
	Node    string `json:"node"`
	// Valid is set when the node's config passed the checks of validate.
	Valid bool `json:"valid"`
	// Error says why it did not; the fields after it are then left out.
	Error string `json:"error,omitempty"`
	// Image is the image's name in the fleet documents, ImageReference the manifest of an image
	// from a registry by its digest, and ImageName, Platform and RootHash the image's metadata.
	Image          string `json:"image,omitempty"`
	ImageReference string `json:"imageReference,omitempty"`
	ImageName      string `json:"imageName,omitempty"`
	Platform       string `json:"platform,omitempty"`
	RootHash       string `json:"rootHash,omitempty"`
	// ConfigVersion is the config's version, as status names it; left out when validate does not
	// know it, as for Secret values from sources it does not decrypt.
	ConfigVersion string `json:"configVersion,omitempty"`
	// Warnings are what the node's valid config warrants a warning for.
	Warnings []string `json:"warnings"`
}

// line is the line validate prints of a node whose config is valid.
func (v nodeValidation) line() string {
	image := v.Image
	if v.ImageReference != "" {
		// The tag may move; the line names the manifest the config was checked against.
		image += " at " + v.ImageReference
	}
	version := "config " + v.ConfigVersion
	if v.ConfigVersion == "" {
		version = "config version unknown"
	}
	return fmt.Sprintf("%s: valid for the image %s (%s on %s, root hash %.12s), %s", v.Node, image, v.ImageName, v.Platform, v.RootHash, version)
}

// validateNode checks a node's config against the image the fleet documents name for it, as the
// node would, with what a valid config warrants a warning for, and the contract of the image it
// checked against. Its errors and warnings name the node.
func validateNode(ctx context.Context, cl *cluster, name string) (nodeValidation, sdk.Contract, error) {
	_, md, err := cl.Image(name)
	if err != nil {
		return nodeValidation{}, sdk.Contract{}, err
	}
	nc, encrypted, err := cl.CheckedConfig(name)
	if err != nil {
		return nodeValidation{}, sdk.Contract{}, err
	}
	c, err := cl.ImageContract(name)
	if err != nil {
		return nodeValidation{}, sdk.Contract{}, fmt.Errorf("node %s: %w", name, err)
	}
	d, err := sdk.Check(ctx, c, nc.Name, nc.Documents)
	if err != nil {
		return nodeValidation{}, sdk.Contract{}, fmt.Errorf("node %s: %w", name, err)
	}
	v := nodeValidation{
		Node: name, Valid: true, Image: nc.ImageName, ImageName: md.Name, Platform: md.Platform, RootHash: md.RootHash,
		ConfigVersion: d.Version, Warnings: []string{},
	}
	for _, w := range d.Unpinned {
		v.Warnings = append(v.Warnings, fmt.Sprintf("node %s: %s", name, w))
	}
	// STATE follows the SystemDisk's encryption mode, and holds the node's keys and secrets.
	if d.Identity.Storage.Encryption == storage.EncryptionNone {
		v.Warnings = append(v.Warnings, fmt.Sprintf("node %s: its SystemDisk's encryption.mode is none, so STATE, which holds the node's keys and secrets, is not encrypted", name))
	}
	if nc.ImageOCI != "" {
		a, err := nc.Artifact()
		if err != nil {
			return nodeValidation{}, sdk.Contract{}, err
		}
		v.ImageReference = a.Reference
	}
	if len(encrypted) > 0 {
		// The version hashes the Secret values, which validate does not decrypt.
		v.ConfigVersion = ""
		v.Warnings = append(v.Warnings, fmt.Sprintf("node %s: used placeholders for %s, as validate decrypts no sops or age source; chalkctl config apply --dry-run %s reads their sources", name, strs.And(encrypted), name))
	}
	return v, c, nil
}

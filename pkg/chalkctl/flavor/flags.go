package flavor

import (
	"cmp"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/fleet"
)

// ClusterFlags name the cluster files and the cluster a command operates.
type ClusterFlags struct {
	// File is --file: a cluster file or a folder of them; empty for $CHALKOSFILE's, else the
	// default file, when it exists.
	File string
	// Cluster is -c/--cluster, the cluster the command runs on; empty takes the one
	// $CHALKOSCLUSTER names, else the cluster files' only Cluster (of Flavor, when set).
	Cluster string
	// Flavor, set by a flavor's commands, narrows the clusters a command without --cluster picks
	// from to those of the flavor.
	Flavor string
}

// Register registers -f/--file and -c/--cluster.
func (f *ClusterFlags) Register(fs *pflag.FlagSet) {
	fs.StringVarP(&f.File, "file", "f", "", "cluster file, or a folder whose *.yaml and *.yml files are read in name order, without its subfolders; they name the clusters, their nodes, the nodes' addresses and config files (default $"+fleet.Env+", else "+fleet.DefaultFile+" in the current directory, when it exists)")
	fs.StringVarP(&f.Cluster, "cluster", "c", "", "cluster to operate, of those the cluster files name (default $"+fleet.ClusterEnv+" when there are cluster files, else the only one)")
}

// Path is the cluster files --file names, else those $CHALKOSFILE names; empty when
// neither names any.
func (f ClusterFlags) Path() string { return cmp.Or(f.File, os.Getenv(fleet.Env)) }

// SecretsFlags say where the secrets file is and how to decrypt it.
type SecretsFlags struct {
	// Path is --secrets, - for standard input.
	Path string
	// Identities are --identity, the files of age identities that decrypt the secrets file and age
	// sources.
	Identities []string
	// Cluster are the same command's cluster flags, whose Cluster names the secrets file when
	// --secrets does not; nil for a command without cluster files.
	Cluster *ClusterFlags
}

// Register registers --secrets and --identity.
func (f *SecretsFlags) Register(fs *pflag.FlagSet) {
	fs.StringVar(&f.Path, "secrets", "", "secrets file path (.age, .enc.*, or plaintext), provider URI, or - for standard input (default the spec.secrets.file.path of the command's Cluster)")
	f.RegisterIdentity(fs)
}

// RegisterIdentity registers --identity for commands that read age sources.
func (f *SecretsFlags) RegisterIdentity(fs *pflag.FlagSet) {
	fs.StringArrayVar(&f.Identities, "identity", nil, "file holding an age identity to decrypt the secrets with; may be repeated (default ~/.config/chalkos/age.key, ~/.ssh/id_ed25519, ~/.ssh/id_rsa)")
}

// NodeFlags are the flags of a command that reaches a cluster's nodes.
type NodeFlags struct {
	ClusterFlags
	Secrets SecretsFlags
	// Address is --address.
	Address Addresses
	// Config is --config, the client file of a command that a client file may run.
	Config string
	// RunsDir is --runs-dir, where the cluster's run lock and record are, of a command that
	// changes nodes or reads the record.
	RunsDir string
	// TakeOver is --take-over: run a cluster whose run record says the chalkos controller runs it.
	TakeOver bool
}

// Register registers --file, --cluster, the secrets file's flags and --address, of a command
// that needs the secrets file.
func (f *NodeFlags) Register(fs *pflag.FlagSet) {
	f.ClusterFlags.Register(fs)
	f.Secrets.Cluster = &f.ClusterFlags
	f.Secrets.Register(fs)
	fs.Var(&f.Address, "address", "address of a node's chalkd: ADDR for the one node the command reaches, or NODE=ADDR for any node, where ADDR is host or host:port; may be repeated (default each node's address in the cluster files)")
}

// RegisterClient registers the flags of a command that a client file may run: those of Register
// and --config.
func (f *NodeFlags) RegisterClient(fs *pflag.FlagSet) {
	f.Register(fs)
	fs.StringVar(&f.Config, "config", "", "client file to authenticate with instead of the secrets file (default $CHALKOSCONFIG, else ~/.config/chalkos/config, unless --secrets is given)")
}

// RunsDirEnv names the environment variable that gives --runs-dir's default.
const RunsDirEnv = "CHALKOSRUNSDIR"

// RegisterRunsDir registers --runs-dir alone, of a command that reads or writes the cluster's run
// record without running the cluster, as chalkctl cluster import does.
func (f *NodeFlags) RegisterRunsDir(fs *pflag.FlagSet) {
	fs.StringVar(&f.RunsDir, "runs-dir", "", "directory of the cluster's run lock and run record (default $"+RunsDirEnv+", else runs/ beside the secrets file, else $XDG_STATE_HOME/chalkos/runs)")
}

// RegisterRuns registers --runs-dir and --take-over, of a command that changes nodes, and so
// takes the cluster's run lock and a fencing token, or that reads the cluster's run record.
func (f *NodeFlags) RegisterRuns(fs *pflag.FlagSet) {
	f.RegisterRunsDir(fs)
	fs.BoolVar(&f.TakeOver, "take-over", false, "run the cluster although its run record says the chalkos controller runs it, as when the controller's cluster is down; the controller is not told")
}

// Addresses are the values of --address, which may be repeated: ADDR, host or host:port, is the
// address of the one node the command reaches, and NODE=ADDR that of any node of the cluster. No
// host or host:port holds "=". Of two values for one node, the later counts.
type Addresses struct{ values []string }

func (a *Addresses) String() string { return strings.Join(a.values, ",") }

// Type names the value for pflag, which help shows.
func (a *Addresses) Type() string { return "[NODE=]ADDR" }

func (a *Addresses) Set(v string) error {
	node, addr, named := strings.Cut(v, "=")
	if !named {
		addr = v
	}
	if addr == "" || named && node == "" {
		return errors.New("want ADDR or NODE=ADDR")
	}
	a.values = append(a.values, v)
	return nil
}

// Values are the values given, in order.
func (a Addresses) Values() []string { return a.values }

// Bare is the last ADDR given without a node; empty when there is none.
func (a Addresses) Bare() string {
	for _, v := range slices.Backward(a.values) {
		if !strings.Contains(v, "=") {
			return v
		}
	}
	return ""
}

// Named reports whether a NODE=ADDR is among the values.
func (a Addresses) Named() bool {
	return slices.ContainsFunc(a.values, func(v string) bool { return strings.Contains(v, "=") })
}

// Resolve gives the addresses by node. A bare ADDR is the address of one, the node the command
// reaches; one is empty for a command that reaches several nodes, which refuses a bare ADDR.
func (a Addresses) Resolve(one string) (map[string]string, error) {
	addresses := map[string]string{}
	for _, v := range a.values {
		node, addr, named := strings.Cut(v, "=")
		if !named {
			if one == "" {
				return nil, cli.Usagef("--address %q: with several nodes, give each node's address as NODE=ADDR", v)
			}
			node, addr = one, v
		}
		addresses[node] = addr
	}
	return addresses, nil
}

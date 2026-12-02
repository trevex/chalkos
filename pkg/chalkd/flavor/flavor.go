// Package flavor is what chalkd's flavors plug in with. A flavor is a Plugin compiled into chalkd
// that serves its own API beside the node API and implements the optional hook interfaces below,
// which chalkd finds by type assertion. chalkd mounts every compiled plugin's API and starts the
// active plugin, the one of the flavor the image carries; each hook says which plugins chalkd
// asks. A flavor that writes what it derives from the running config implements
// nodeconfig.Writer, which the config loader asks of the active plugin at boot and after each
// delivery.
//
// An image carries one flavor at most, which modules/node/flavor.nix enforces, so at most one
// plugin is active.
package flavor

import (
	"context"
	"crypto/tls"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/anypb"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/rpc"
	"github.com/trevex/chalkos/pkg/config"
	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/tool"
)

// Plugin is a flavor of chalkd.
type Plugin interface {
	// Name is the flavor, as /etc/chalkos/flavor names it.
	Name() string
	// Register registers the flavor's API on server, as connect's generated Register…Handler does.
	// chalkd registers that of every compiled plugin, so that it answers for a flavor the image
	// lacks.
	Register(server *connect.Server)
	// Permissions are the modes, least role and console access of each of the flavor's procedures;
	// chalkd asks every compiled plugin.
	Permissions() map[string]rpc.Permission
	// Start runs the flavor's background loops until ctx ends and returns once they stopped. chalkd
	// starts the active plugin, in normal mode alone.
	Start(ctx context.Context) error
}

// Node is what the common chalkd gives its plugins.
type Node interface {
	// NodeName is the node's name for the commands messages advise: the subject of its node
	// certificate, or <node>, which chalkctl replaces with the name it was called with.
	NodeName() string
	// NodeCertificate is the certificate chalkd serves; nil while it serves none, as in
	// maintenance mode.
	NodeCertificate() Certificate
	// Changes is held by the calls that change the node, as ApplyConfig holds it.
	Changes() sync.Locker
	// Runner runs the node's programs.
	Runner() tool.Runner
	// Slot returns the running image's config slot on STATE.
	Slot() (string, error)
}

// Certificate is the node certificate chalkd serves, as plugins use it.
type Certificate interface {
	// Current is the certificate and key served now.
	Current() *pki.NodeCredential
	// OSCA is the OS CAs the node trusts (PEM).
	OSCA() string
	// GetClientCertificate presents the certificate to a peer, as tls.Config takes it.
	GetClientCertificate(*tls.CertificateRequestInfo) (*tls.Certificate, error)
}

// Health is a plugin whose flavor decides whether a boot is healthy once it runs. chalkd asks the
// active plugin.
type Health interface {
	// Health checks the flavor's services. checked is false while the flavor runs nothing to check
	// yet, such as a flavor whose services have not started; the common checks decide then.
	Health(ctx context.Context) (checked bool, err error)
}

// Certificates is a plugin whose flavor holds certificates and trusts CAs of its own. chalkd asks
// the active plugin.
type Certificates interface {
	// Certificates are the flavor's certificates and what it trusts, as Status reports them.
	Certificates(ctx context.Context, now time.Time) ([]*nodev1.CertificateStatus, []*nodev1.TrustStatus)
}

// Delivery is a plugin whose flavor takes payloads with config deliveries and checks the
// identity's part of its own. What a flavor writes from the config is the hook nodeconfig.Writer.
type Delivery interface {
	// Accepts reports whether the payload is one of the flavor's. chalkd asks the plugins it asks
	// to Plan.
	Accepts(payload *anypb.Any) bool
	// CheckIdentity checks the flavor's part of an identity, as config translates to it, before a
	// slot keeps it. chalkd asks every compiled plugin: the identity may be for another image, as
	// an upgrade's slot is, so the check passes without the flavor's part.
	CheckIdentity(identity []byte) error
	// Plan checks a delivery before the node changes and returns what applying it does; it changes
	// nothing itself, since a dry run calls it too and drops the Commit it returns. chalkd asks the
	// active plugin, and the installer, whose image carries no flavor, every compiled plugin.
	Plan(ctx context.Context, d Planned) (Commit, error)
}

// Issuer is a plugin whose flavor issues the node's own certificate when it renews. chalkd asks
// the active plugin.
type Issuer interface {
	// IssueNodeCertificate returns a node certificate for the key of the PKCS #10 request,
	// followed by the certificate of the node CA that issued it (PEM).
	IssueNodeCertificate(ctx context.Context, request []byte) (string, error)
}

// ImageFacts is a plugin whose flavor's images carry facts config is translated with.
type ImageFacts interface {
	// RunningFacts are the running image's facts; nil for an image without them. chalkd asks the
	// active plugin.
	RunningFacts() (*anypb.Any, error)
	// SystemFacts reads an image's facts from its NixOS system: read takes a path within that
	// system. chalkd check asks every compiled plugin, for the image it checks config for, whose
	// system is not the one the sandbox runs.
	SystemFacts(read func(path string) ([]byte, error)) (*anypb.Any, error)
	// ContractFacts reads the facts of an image's contract: read takes a file name within the
	// image's directory, as its contract layer holds it. chalkd asks every compiled plugin.
	ContractFacts(read func(name string) ([]byte, error)) (*anypb.Any, error)
	// Target adds to t's translators the flavor's translation of an image with the facts; claimed
	// is false for facts of another flavor. chalkd asks every compiled plugin, as the facts may be
	// another image's.
	Target(facts *anypb.Any, t *config.Target) (claimed bool, err error)
}

// Commands is a plugin that adds chalkd subcommands, run as chalkd <flavor> <name>. chalkd adds
// those of every compiled plugin below a command named after the flavor.
type Commands interface {
	Commands() []*cobra.Command
}

// Actions is a plugin with actions on what only the running chalkd holds, which effects name as
// <flavor>:<action>. chalkd runs those of the active plugin.
type Actions interface {
	Actions() map[string]func(context.Context) error
}

// Package reason names why a node refused a request as a (domain, name) pair. chalkd attaches it
// to the error as a nodev1.ReasonDetail; a client matches on the pair with client.IsReason, never
// on the message. chalkos.dev holds the node's own reasons, a flavor's API group the flavor's, and
// a kind's API group the reasons of its change rules. The package takes the standard library and
// pkg/constants alone, so the programs every image and the initrd carry name reasons without the
// node API.
package reason

import (
	"fmt"

	"github.com/chalkos-dev/chalkos/pkg/constants"
)

// Core is the domain of the node's own reasons.
const Core = "chalkos.dev"

// configRefusedKey is the metadata key every refusal by an image's own checks carries, with the
// value "true", whatever its reason.
const configRefusedKey = "configRefused"

// ConfigRefusedMetadata is the metadata of a refusal by an image's own checks, or by chalkd's own
// check of the config, that stands until the config or the image changes: configRefused "true".
func ConfigRefusedMetadata() map[string]string { return map[string]string{configRefusedKey: "true"} }

// IsConfigRefused reports whether a refusal's metadata is that of ConfigRefusedMetadata.
func IsConfigRefused(md map[string]string) bool { return md[configRefusedKey] == "true" }

// Reason is why a node refused: a domain and a name in UPPER_SNAKE_CASE, unique within it.
type Reason struct{ Domain, Name string }

// The node's own reasons.
var (
	// TrialRecordUnreadable: the record of the config's trial cannot be read; the node refuses
	// other changes until RollbackConfig restores the previous config.
	TrialRecordUnreadable = Reason{Core, "TRIAL_RECORD_UNREADABLE"}
	// ConfigRefused: the image refused the config itself, until the config or the image changes.
	ConfigRefused = Reason{Core, "CONFIG_REFUSED"}
	// InstalledAndReboots: the node accepted an install and reboots into it.
	InstalledAndReboots = Reason{Core, "INSTALLED_AND_REBOOTS"}
	// StaleFence: a call that changes the node carried a fencing token older than the newest the
	// node accepted, from an executor whose run another one took over. The metadata names the
	// token (fence), the node's (accepted) and when it accepted it (acceptedAt).
	StaleFence = Reason{Core, "STALE_FENCE"}
	// FenceRequired: a call that changes the node carried no fencing token while the node holds
	// one. The metadata names the node's token (accepted) and when it accepted it (acceptedAt).
	FenceRequired = Reason{Core, "FENCE_REQUIRED"}
	// HookFailed: a hook failed rather than answered: its program exited non-zero, timed out,
	// printed more than 1 MiB or no response, or answered against its schema. The metadata names
	// the hook (hook) and the call (callId).
	HookFailed = Reason{Core, "HOOK_FAILED"}
	// HookArgs: a call named no hook of the image's hook table, its call ID is not 8 to 32
	// lower-case hex digits, its arguments do not match the hook's schema, a write hook's call
	// names no run or step, or one too long or not valid as a name, or the step holds the result
	// of another hook. The metadata names the hook (hook).
	HookArgs = Reason{Core, "HOOK_ARGS"}
	// DeliveryBusy: the image's delivery check answered that the node cannot take the delivery
	// yet; nothing changed, and the caller tries again. The metadata names the hook (hook) and
	// when to try again (retryAfter, a Go duration).
	DeliveryBusy = Reason{Core, "DELIVERY_BUSY"}
	// NotAnIssuer: the node holds no node issuer its trust issues with, so it signs no node
	// certificate for another node.
	NotAnIssuer = Reason{Core, "NOT_AN_ISSUER"}
	// BadCertificateRequest: a certificate request does not parse, is not signed with its key or
	// is for another key than ECDSA P-256.
	BadCertificateRequest = Reason{Core, "BAD_CERTIFICATE_REQUEST"}
	// NotIssuable: the node's trust issues no certificate for the name: it is retired, or its
	// revocation cutoff lies after now.
	NotIssuable = Reason{Core, "NOT_ISSUABLE"}
	// UnsupportedOnPlatform: the node's platform cannot do what the call asks, such as a reboot
	// or an upgrade on the container platform.
	UnsupportedOnPlatform = Reason{Core, "UNSUPPORTED_ON_PLATFORM"}
)

// String is domain/NAME, such as storage.chalkos.dev/NO_FALLBACK_SECRET; NAME alone without a
// domain; empty for the zero Reason.
func (r Reason) String() string {
	switch {
	case r.Name == "":
		return ""
	case r.Domain == "":
		return r.Name
	}
	return r.Domain + "/" + r.Name
}

// IsZero reports whether r is no reason.
func (r Reason) IsZero() bool { return r == Reason{} }

// ParseRule reads NAME or domain/NAME, as a change rule names its reason. A bare NAME has no
// Domain; the caller supplies the one it stands in. It refuses Core: a rule's refusal with a
// reason of the node's own, such as INSTALLED_AND_REBOOTS, would tell a client something the node
// did not do. lib/kinds/schema.nix refuses the same reasons as the image is built.
func ParseRule(s string) (Reason, error) {
	m := constants.Reason.FindStringSubmatch(s)
	if m == nil {
		return Reason{}, fmt.Errorf("%q is no reason: %s", s, constants.ReasonForm)
	}
	r := Reason{Domain: m[2], Name: m[len(m)-1]}
	if r.Domain == Core {
		return Reason{}, fmt.Errorf("%q is in %s, the domain of the node's own reasons: write NAME, in the API group of the rule's kind, or domain/NAME in a domain of your own", s, Core)
	}
	return r, nil
}

// Detailed is an error that gives its reason, and metadata a client may print or act on, before
// chalkd answers with it, such as an error of rpc.Reasonf or a *check.Refusal.
type Detailed interface {
	ReasonDetail() (Reason, map[string]string)
}

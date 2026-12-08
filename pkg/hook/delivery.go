package hook

import (
	"context"
	"reflect"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
)

// DeliveryAPIVersion is the version of the arguments a delivery check takes.
const DeliveryAPIVersion = "delivery.chalkos.dev/v1"

// MaxDeliveryTimeout bounds a delivery check's timeout: chalkd holds the node's change lock while
// it runs.
const MaxDeliveryTimeout = 2 * time.Minute

// The phases of a delivery, as a delivery check is told of them.
const (
	// PhaseApply is a delivery to the running image: ApplyConfig, or its dry run.
	PhaseApply = "apply"
	// PhaseStaged is config for an image that does not run yet: the image staged in the inactive
	// slot, or the image an upgrade writes.
	PhaseStaged = "staged"
	// PhaseInstall is the config, materials and trust an install writes.
	PhaseInstall = "install"
)

// Delivery is what a delivery check is told of a delivery before the node changes. Documents are
// redacted as the image's rules see them: a Secret value, and the data of an embedded Secret, is
// its SHA-256. Materials carry their public parts alone.
type Delivery struct {
	// APIVersion is DeliveryAPIVersion.
	APIVersion string `json:"apiVersion"`
	// Phase is PhaseApply, PhaseStaged or PhaseInstall.
	Phase string `json:"phase"`
	// DryRun is set for a dry run of a delivery to the running image, which changes nothing.
	DryRun bool `json:"dryRun"`
	// Config is the config the node runs once the delivery is applied; nil for a delivery that
	// keeps the node's config, such as one of materials alone.
	Config *DeliveryConfig `json:"config"`
	// Running is the config the node runs now; nil when it runs none, as at an install.
	Running *DeliveryConfig `json:"running"`
	// Materials are the materials the delivery carries; nil without.
	Materials *DeliveryMaterials `json:"materials"`
	// Trust is what the node trusts once the delivery is applied.
	Trust DeliveryTrust `json:"trust"`
	// NodeCertificate is set when the delivery replaces the node's certificate.
	NodeCertificate bool `json:"nodeCertificate"`
}

// DeliveryConfig is a config: its version and its documents, with their defaults, redacted.
type DeliveryConfig struct {
	Version   string           `json:"version"`
	Documents []map[string]any `json:"documents"`
}

// Document is the document of the kind and name, as Documents holds it; false without one.
func (c *DeliveryConfig) Document(apiVersion, kind, name string) (map[string]any, bool) {
	if c == nil {
		return nil, false
	}
	for _, d := range c.Documents {
		if d["apiVersion"] == apiVersion && d["kind"] == kind {
			if md, _ := d["metadata"].(map[string]any); md["name"] == name {
				return d, true
			}
		}
	}
	return nil, false
}

// DeliveryMaterials are the materials of a delivery by name, for the cluster they are of.
type DeliveryMaterials struct {
	Cluster string                      `json:"cluster"`
	Items   map[string]DeliveryMaterial `json:"items"`
}

// DeliveryMaterial is one material without its secret parts.
type DeliveryMaterial struct {
	// Type is x509-ca, signing-key, named-symmetric-key, random or leaf.
	Type string `json:"type"`
	// Digest is the material's digest, as the node's status reports it.
	Digest string `json:"digest"`
	// Certificate is an x509-ca's or a leaf's PEM certificate; empty for the other types.
	Certificate string `json:"certificate,omitempty"`
	// WithKey is set for a material the node receives with its key.
	WithKey bool `json:"withKey"`
}

// DeliveryTrust is what a node trusts.
type DeliveryTrust struct {
	// Cluster is the cluster the node belongs to; empty for a node that trusts no node issuer.
	Cluster string `json:"cluster"`
	// Replaced is set when the delivery replaces the cluster CAs and node issuers the node trusts.
	Replaced bool `json:"replaced"`
	// ClusterCA is the cluster CAs, PEM, the one that issues first.
	ClusterCA string `json:"clusterCA"`
}

// DeliveryFacts are a delivery check's answer besides its result: warnings the delivery's
// response carries to the client.
type DeliveryFacts struct {
	Warnings []string `json:"warnings,omitempty"`
}

// DeliveryCheck is the hook an image names as its delivery check (chalkos.nodeHooks.deliveryCheck):
// a read hook chalkd calls before a delivery changes the node. OK lets the delivery go on, Denied
// refuses it, Retry refuses it as busy, which the caller tries again after the delay. Its timeout
// is at most MaxDeliveryTimeout.
func DeliveryCheck(name string, fn func(ctx context.Context, c Call, d Delivery) Result[DeliveryFacts], opts ...Option) Handler {
	return Read(name, fn, opts...)
}

// DeliverySchema is the argument schema of every delivery check, which an image's build compares
// a hook's with.
func DeliverySchema() *structpb.Struct {
	s, _, err := schemaOf(reflect.TypeFor[Delivery](), "/args")
	if err != nil {
		panic(err)
	}
	return mustStruct(s)
}

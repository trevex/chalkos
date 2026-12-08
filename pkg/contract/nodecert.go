package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/chalkos-dev/chalkos/pkg/config"
	"github.com/chalkos-dev/chalkos/pkg/rules"
)

// NodeCertificateFile is how the image's nodes renew their node certificates.
const NodeCertificateFile = "node-certificate.json"

// NodeCertificate is how an image's nodes renew their node certificates, besides from a node issuer
// they hold.
type NodeCertificate struct {
	// RenewVia names the node to renew through; nil for none.
	RenewVia *RenewVia `json:"renewVia,omitempty"`
}

// RenewVia is the Endpoint through whose chalkd a node renews its certificate.
type RenewVia struct {
	// EndpointExpr is CEL over the config the node runs and the node: the Endpoint's name.
	EndpointExpr string `json:"endpoint"`
	// Port names the Endpoint's port of chalkd; chalkd's own port when the Endpoint has none of
	// the name.
	Port string `json:"port"`

	rule *rules.StringRule
}

// Endpoint is the name of the Endpoint the node called node, running docs, renews through.
func (r *RenewVia) Endpoint(docs config.Redacted, node string) (string, error) {
	return r.rule.String(docs, node)
}

// readNodeCertificate reads file, refusing unknown fields and compiling its expression; the zero
// NodeCertificate without the file.
func readNodeCertificate(file string) (NodeCertificate, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return NodeCertificate{}, nil
	}
	if err != nil {
		return NodeCertificate{}, err
	}
	var n NodeCertificate
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&n); err != nil {
		return NodeCertificate{}, fmt.Errorf("%s: %w", file, err)
	}
	if n.RenewVia != nil {
		if n.RenewVia.rule, err = rules.CompileString("chalkos.nodeCertificate.renewVia.endpoint", n.RenewVia.EndpointExpr); err != nil {
			return NodeCertificate{}, fmt.Errorf("%s: %w", file, err)
		}
	}
	return n, nil
}

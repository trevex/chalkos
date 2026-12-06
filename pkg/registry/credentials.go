package registry

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"

	"github.com/trevex/chalkos/pkg/pki"
	"github.com/trevex/chalkos/pkg/trustlists"
)

// loadCredentials reads the node certificate's chain and key from the one file chalkd keeps them
// in, the OS CAs that client certificates verify against, and, unless trust is empty, the lists
// of chalkd's trust.json, which the OS CAs must verify. The registry reads them once: its unit
// gets them as systemd credentials, copies the files' service user may read, and restarts when
// chalkd replaces one.
func loadCredentials(certificate, ca, trust string) (tls.Certificate, *x509.CertPool, trustlists.Lists, error) {
	pair, err := tls.LoadX509KeyPair(certificate, certificate)
	if err != nil {
		return tls.Certificate{}, nil, trustlists.Lists{}, fmt.Errorf("the node certificate: %w", err)
	}
	bundle, err := os.ReadFile(ca)
	if err != nil {
		return tls.Certificate{}, nil, trustlists.Lists{}, fmt.Errorf("the OS CAs: %w", err)
	}
	osCAs, err := pki.ParseBundle(string(bundle))
	if err != nil {
		return tls.Certificate{}, nil, trustlists.Lists{}, fmt.Errorf("the OS CAs: %w", err)
	}
	roots := x509.NewCertPool()
	for _, c := range osCAs {
		roots.AddCert(c)
	}
	if trust == "" {
		return pair, roots, trustlists.Lists{}, nil
	}
	data, err := os.ReadFile(trust)
	if err != nil {
		return tls.Certificate{}, nil, trustlists.Lists{}, fmt.Errorf("the node's trust: %w", err)
	}
	var f trustlists.File
	if err := json.Unmarshal(data, &f); err != nil {
		return tls.Certificate{}, nil, trustlists.Lists{}, fmt.Errorf("the node's trust: %w", err)
	}
	lists, err := trustlists.Verify(f.Revocations, f.Retired, osCAs)
	if err != nil {
		return tls.Certificate{}, nil, trustlists.Lists{}, fmt.Errorf("the node's trust: %w", err)
	}
	return pair, roots, lists, nil
}

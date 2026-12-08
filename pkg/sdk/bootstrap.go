package sdk

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"fmt"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/pki"
	"github.com/chalkos-dev/chalkos/pkg/schema"
)

// CheckImageBootstrapCA refuses an image whose metadata names a Bootstrap CA that issued none of
// the client certificates. A node that boots the image in maintenance mode accepts clients of
// that CA alone, also after an install that failed after activating the image, so it would refuse
// every one of them, and the error wraps ErrBootstrapRefused and names the image's CAs. An image
// without a Bootstrap CA accepts any client in maintenance mode and passes.
func CheckImageBootstrapCA(md schema.Metadata, clients []tls.Certificate) error {
	if md.BootstrapCA == "" {
		return nil
	}
	cas, err := pki.ParseCABundle(md.BootstrapCA)
	if err != nil {
		return fmt.Errorf("the image's Bootstrap CA: %w", err)
	}
	pool := x509.NewCertPool()
	for _, ca := range cas {
		pool.AddCert(ca)
	}
	now := time.Now()
	for _, c := range clients {
		if len(c.Certificate) == 0 {
			continue
		}
		leaf, err := x509.ParseCertificate(c.Certificate[0])
		if err != nil {
			continue
		}
		if _, err := pki.VerifyClient([]*x509.Certificate{leaf}, pool, now); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%w: the image accepts installers of %s alone in maintenance mode, and none of the client certificates comes from it",
		ErrBootstrapRefused, describeCAs(cas))
}

// describeCAs names CA certificates by subject and the start of their fingerprint, as "the
// Bootstrap CA acme bootstrap 2027 (ab12cd34)".
func describeCAs(cas []*x509.Certificate) string {
	names := make([]string, len(cas))
	for i, ca := range cas {
		names[i] = fmt.Sprintf("%s (%s)", ca.Subject.CommonName, pki.Fingerprint(ca.Raw)[:8])
	}
	return bootstrapCAs(names)
}

// bootstrapCAs names Bootstrap CAs by their names.
func bootstrapCAs(names []string) string {
	if len(names) == 1 {
		return "the Bootstrap CA " + names[0]
	}
	return "the Bootstrap CAs " + strings.Join(names, ", ")
}

// describeAcceptableCAs names the CAs of a TLS certificate request, DER subjects, by their
// common name, as "the Bootstrap CA acme bootstrap 2027"; a subject that does not decode is
// named by its text.
func describeAcceptableCAs(subjects [][]byte) string {
	names := make([]string, len(subjects))
	for i, der := range subjects {
		var rdn pkix.RDNSequence
		if _, err := asn1.Unmarshal(der, &rdn); err != nil {
			names[i] = fmt.Sprintf("%x", der)
			continue
		}
		var n pkix.Name
		n.FillFromRDNSequence(&rdn)
		names[i] = n.CommonName
		if names[i] == "" {
			names[i] = n.String()
		}
	}
	return bootstrapCAs(names)
}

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
// the client certificates, as chalkd would accept them: chained to it, with the intermediates a
// certificate presents, and as an admin. A node that boots the image in maintenance mode accepts
// clients of that CA alone, also after an install that failed after activating the image, so it
// would refuse every one of them, and the error wraps ErrBootstrapRefused and names the image's
// CAs. An image without a Bootstrap CA accepts any client in maintenance mode and passes.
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
		if acceptsAsAdmin(c, pool, now) {
			return nil
		}
	}
	return fmt.Errorf("%w: the image accepts installers of %s alone in maintenance mode, and none of the client certificates comes from it",
		ErrBootstrapRefused, describeCAs(cas))
}

// acceptsAsAdmin reports whether a node that verifies clients by pool accepts c as an admin, as
// chalkd decides: c's chain, its certificate and the intermediates it presents, verifies, and
// pki.ClientRole of the chains is admin, which needs a certificate the pool's CA issued directly.
func acceptsAsAdmin(c tls.Certificate, pool *x509.CertPool, now time.Time) bool {
	presented := make([]*x509.Certificate, 0, len(c.Certificate))
	for _, der := range c.Certificate {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return false
		}
		presented = append(presented, cert)
	}
	chains, err := pki.VerifyClient(presented, pool, now)
	if err != nil {
		return false
	}
	role, ok := pki.ClientRole(chains)
	return ok && role == pki.RoleAdmin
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

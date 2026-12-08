package sdk

import (
	"crypto/tls"
	"fmt"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// AdminValidity is how long an admin certificate from AdminCertificate lives: it serves one run
// of a command or one reconcile and is never stored.
const AdminValidity = time.Hour

// AdminCertificate is an admin client certificate the issuing cluster CA of s issues to name at
// now, so the nodes of that cluster alone accept it, those that missed a rotation's accept phase
// among them: the
// caller's own name, which chalkd's logs and errors carry, such as "chalkctl" or a Cluster API
// provider's.
func AdminCertificate(s clustersecrets.Secrets, name string, now time.Time) (*tls.Certificate, error) {
	ck, err := pki.IssueClient(s.CA.Current.CertKey(), name, pki.RoleAdmin, AdminValidity, now)
	if err != nil {
		return nil, fmt.Errorf("issue an admin certificate: %w", err)
	}
	cert, err := tls.X509KeyPair([]byte(ck.Certificate), []byte(ck.Key))
	if err != nil {
		return nil, fmt.Errorf("load the admin certificate: %w", err)
	}
	return &cert, nil
}

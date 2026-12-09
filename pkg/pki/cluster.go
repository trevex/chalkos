package pki

import (
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// clusterCAPrefix starts the common name of every cluster CA; the cluster and the month follow.
const clusterCAPrefix = "chalkos cluster CA "

// NewClusterCA creates a cluster's root CA: self-signed ECDSA P-256, valid for ten years, that
// issues client certificates and the cluster's node issuer. Its path length of 2 lets a node be
// verified through the cross certificate of its successor (CrossSign) as well. Its subject names
// the cluster and the month it was made, so a log line or a refusal tells clusters' CAs apart.
func NewClusterCA(cluster string, now time.Time) (CertKey, error) {
	commonName, err := clusterSubject(clusterCAPrefix, cluster, now)
	if err != nil {
		return CertKey{}, fmt.Errorf("a cluster CA %w", err)
	}
	return newRootCA(commonName, 2, now)
}

// PathTooShortError is CrossSign's refusal of an old CA whose path length allows fewer CAs below
// it than a chain through the cross certificate needs.
type PathTooShortError struct {
	CA            string
	PathLen, Need int
}

func (e *PathTooShortError) Error() string {
	return fmt.Sprintf("the CA %s has a path length of %d, too short for a chain through a cross certificate, which needs %d", e.CA, e.PathLen, e.Need)
}

// CrossSign is the cross certificate of next, a new CA, signed by old, the one it replaces:
// next's subject and key under old. A holder that serves it after its chain verifies for a client
// that trusts old alone. below is how many CAs such a chain has under old, the cross certificate
// included: two for a cluster CA, whose node certificates come from a node issuer, one for a
// material CA that issues leaves. It refuses an old CA whose path length allows fewer, with a
// *PathTooShortError.
func CrossSign(old CertKey, next string, below int, now time.Time) (string, error) {
	oldCert, _, err := old.Parse()
	if err != nil {
		return "", fmt.Errorf("the old CA: %w", err)
	}
	if oldCert.MaxPathLenZero || oldCert.MaxPathLen >= 0 && oldCert.MaxPathLen < below {
		return "", &PathTooShortError{CA: oldCert.Subject.CommonName, PathLen: max(oldCert.MaxPathLen, 0), Need: below}
	}
	nextCert, err := ParseOneCertificate(next)
	if err != nil {
		return "", fmt.Errorf("the new CA: %w", err)
	}
	if err := checkRoot(nextCert); err != nil {
		return "", fmt.Errorf("the new CA: %w", err)
	}
	template, err := newTemplate("", nil, now, CAValidity)
	if err != nil {
		return "", err
	}
	template.RawSubject, template.SubjectKeyId = nextCert.RawSubject, nextCert.SubjectKeyId
	template.IsCA, template.BasicConstraintsValid = true, true
	template.MaxPathLen, template.MaxPathLenZero = below-1, below == 1
	template.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	der, err := issueFor(old, template, nextCert.PublicKey, now)
	if err != nil {
		return "", err
	}
	return EncodeCertificate(der), nil
}

// CheckCrossSigned checks that cross is ca's cross certificate signed by signer: ca's subject and
// key, a CA, and signer's signature.
func CheckCrossSigned(cross, ca, signer *x509.Certificate) error {
	switch {
	case !bytes.Equal(cross.RawSubject, ca.RawSubject) || !bytes.Equal(cross.RawSubjectPublicKeyInfo, ca.RawSubjectPublicKeyInfo):
		return fmt.Errorf("the cross certificate is not of the CA %s", ca.Subject.CommonName)
	case checkSigningCA(cross) != nil:
		return errors.New("the cross certificate is no CA certificate")
	case cross.CheckSignatureFrom(signer) != nil:
		return fmt.Errorf("the cross certificate is not signed by the CA %s", signer.Subject.CommonName)
	}
	return nil
}

// ClusterCACluster is the cluster a cluster CA's subject names; empty for another subject.
func ClusterCACluster(cert *x509.Certificate) string {
	return subjectCluster(clusterCAPrefix, cert)
}

// clusterSubject is the common name of a CA of the cluster: the prefix, the cluster and the month
// of now.
func clusterSubject(prefix, cluster string, now time.Time) (string, error) {
	if cluster == "" || strings.ContainsFunc(cluster, unicode.IsSpace) {
		return "", fmt.Errorf("names its cluster, a name without spaces; got %q", cluster)
	}
	return prefix + cluster + " " + now.UTC().Format("2006-01"), nil
}

// subjectCluster is the cluster a common name made by clusterSubject with the prefix names; empty
// for another subject.
func subjectCluster(prefix string, cert *x509.Certificate) string {
	rest, ok := strings.CutPrefix(cert.Subject.CommonName, prefix)
	if !ok {
		return ""
	}
	cluster, month, ok := strings.Cut(rest, " ")
	if !ok || cluster == "" {
		return ""
	}
	if _, err := time.Parse("2006-01", month); err != nil {
		return ""
	}
	return cluster
}

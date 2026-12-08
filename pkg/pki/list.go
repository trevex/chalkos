package pki

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
)

// errListSignature is a list whose signature no trusted cluster CA made.
var errListSignature = errors.New("the list's signature does not verify under any trusted cluster CA")

// SignList signs a revocation or retired list with the cluster CA's key: ECDSA P-256 over the
// SHA-256 of the list's bytes, ASN.1 encoded. Nodes verify it with the cluster CAs of their trust,
// so a list can come from no one but the holder of the secrets file.
func SignList(clusterCA CertKey, list []byte) ([]byte, error) {
	_, key, err := clusterCA.Parse()
	if err != nil {
		return nil, fmt.Errorf("sign list: %w", err)
	}
	digest := sha256.Sum256(list)
	return key.Sign(rand.Reader, digest[:], nil)
}

// VerifyList checks a list's signature against each of the cluster CAs; any one suffices, as during
// a cluster CA rotation both are trusted.
func VerifyList(clusterCAs []*x509.Certificate, list, signature []byte) error {
	for _, ca := range clusterCAs {
		if ca.CheckSignature(x509.ECDSAWithSHA256, list, signature) == nil {
			return nil
		}
	}
	return errListSignature
}

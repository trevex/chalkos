package pki

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
)

// errListSignature is a list whose signature no trusted OS CA made.
var errListSignature = errors.New("the list's signature does not verify under any trusted OS CA")

// SignList signs a revocation or retired list with the OS CA's key: ECDSA P-256 over the SHA-256
// of the list's bytes, ASN.1 encoded. Nodes verify it with the OS CAs of their trust, so a list
// can come from no one but the holder of the secrets file.
func SignList(osCA CertKey, list []byte) ([]byte, error) {
	_, key, err := osCA.Parse()
	if err != nil {
		return nil, fmt.Errorf("sign list: %w", err)
	}
	digest := sha256.Sum256(list)
	return key.Sign(rand.Reader, digest[:], nil)
}

// VerifyList checks a list's signature against each of the OS CAs; any one suffices, as during an
// OS CA rotation both are trusted.
func VerifyList(osCAs []*x509.Certificate, list, signature []byte) error {
	for _, ca := range osCAs {
		if ca.CheckSignature(x509.ECDSAWithSHA256, list, signature) == nil {
			return nil
		}
	}
	return errListSignature
}

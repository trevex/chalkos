package chalkd

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"time"

	nodev1 "github.com/trevex/chalkos/pkg/api/node/v1"
	"github.com/trevex/chalkos/pkg/chalkd/flavor"
	"github.com/trevex/chalkos/pkg/materials"
	"github.com/trevex/chalkos/pkg/pki"
)

// materialCertificates are the certificates of the x509-ca materials and leaves the node holds,
// as "material <name>" and "leaf <name>", in the order of their names; none without materials.
func (s *Server) materialCertificates(now time.Time) []*nodev1.CertificateStatus {
	snap, err := materials.Open(materialsDir(s.Paths.StateDir))
	if err != nil {
		return nil
	}
	var cas []*x509.Certificate
	type held struct {
		name string
		cert *x509.Certificate
		leaf bool
	}
	var all []held
	for _, name := range slices.Sorted(maps.Keys(snap.Index.Materials)) {
		t := snap.Index.Materials[name].Type
		if t != materials.X509CA && t != materials.Leaf {
			continue
		}
		f, err := snap.Read(name)
		if err != nil {
			continue
		}
		cert, err := pki.FirstCertificate(f.Cert)
		if err != nil {
			continue
		}
		if t == materials.X509CA {
			cas = append(cas, cert)
		}
		all = append(all, held{name, cert, t == materials.Leaf})
	}
	var list []*nodev1.CertificateStatus
	for _, h := range all {
		if h.leaf {
			list = append(list, flavor.CertificateStatus("leaf "+h.name, h.cert, flavor.IssuerIn(h.cert, cas), flavor.LeafProblem(h.cert, now)))
			continue
		}
		problem := flavor.CAProblem(h.cert, now, pki.CAWarning)
		list = append(list, flavor.CertificateStatus("material "+h.name, h.cert, nil, problem))
	}
	return list
}

// fileCertificates are the certificates of the files the image declares, by their names. A file
// that cannot be read is named as the certificate's problem, unless it is optional and missing.
func (s *Server) fileCertificates(now time.Time) []*nodev1.CertificateStatus {
	declared := s.Loader.Contract.StatusFiles.Certificates
	var list []*nodev1.CertificateStatus
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		c := declared[name]
		cert, err := flavor.ReadPEMCertificate(c.File)
		switch {
		case errors.Is(err, fs.ErrNotExist) && c.Optional:
		case err != nil:
			list = append(list, &nodev1.CertificateStatus{Name: name, Problem: fmt.Sprintf("cannot read %s: %v", c.File, err)})
		default:
			list = append(list, flavor.CertificateStatus(name, cert, nil, flavor.LeafProblem(cert, now)))
		}
	}
	return list
}

// fileTrust is what the image's services trust, from the files the image declares: the
// fingerprints of each certificate and public key, and of the one that issued the declared leaf.
// A trust none of whose files can be read is left out.
func (s *Server) fileTrust() []*nodev1.TrustStatus {
	declared := s.Loader.Contract.StatusFiles.Trusts
	var list []*nodev1.TrustStatus
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		t := declared[name]
		st := &nodev1.TrustStatus{Name: name}
		var certs []*x509.Certificate
		for _, file := range t.Files {
			data, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			for {
				var block *pem.Block
				if block, data = pem.Decode(data); block == nil {
					break
				}
				switch block.Type {
				case "CERTIFICATE":
					if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
						certs = append(certs, cert)
					}
					st.Fingerprints = append(st.Fingerprints, pki.Fingerprint(block.Bytes))
				case "PUBLIC KEY":
					st.Fingerprints = append(st.Fingerprints, pki.Fingerprint(block.Bytes))
				}
			}
		}
		if len(st.Fingerprints) == 0 {
			continue
		}
		if t.IssuingLeaf != "" {
			if leaf, err := flavor.ReadPEMCertificate(t.IssuingLeaf); err == nil {
				if issuer := flavor.IssuerIn(leaf, certs); issuer != nil {
					st.Issuing = pki.Fingerprint(issuer.Raw)
				}
			}
		}
		list = append(list, st)
	}
	return list
}

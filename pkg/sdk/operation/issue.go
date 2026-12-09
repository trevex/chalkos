package operation

import (
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"strings"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/materials"
	"github.com/chalkos-dev/chalkos/pkg/orchestration"
	"github.com/chalkos-dev/chalkos/pkg/pki"
)

// issued is an issue step's leaf: its certificate and key, and the certificate of the CA that
// issued it, each PEM. It is a credential.
type issued struct{ cert, key, ca string }

func (i issued) vars() any {
	return map[string]any{"cert": i.cert, "key": i.key, "ca": i.ca}
}
func (i issued) text() string { return i.cert + i.key }
func (i issued) data() any    { return i.vars() }

// issue issues the step's leaf from its x509-ca material of the cluster, as IssuerOf chooses it
// during a rotation.
func (x *run) issue(s orchestration.OpStep) (stepValue, error) {
	is := s.Issue
	ca, err := x.Secrets.IssuerOf(is.From)
	if err != nil {
		return nil, err
	}
	cn, err := x.evalString(is.Subject.CommonName)
	if err != nil {
		return nil, fmt.Errorf("subject.commonName: %w", err)
	}
	var orgs []string
	if is.Subject.Organizations != "" {
		v, err := x.eval(is.Subject.Organizations)
		if err != nil {
			return nil, fmt.Errorf("subject.organizations: %w", err)
		}
		list, _ := v.([]any)
		for _, o := range list {
			s, ok := o.(string)
			if !ok {
				return nil, fmt.Errorf("subject.organizations gives %v, not a list of strings", v)
			}
			orgs = append(orgs, s)
		}
	}
	text, err := x.evalString(is.Validity)
	if err != nil {
		return nil, fmt.Errorf("validity: %w", err)
	}
	validity, err := time.ParseDuration(text)
	if err != nil || validity <= 0 {
		return nil, fmt.Errorf("validity %q is no positive duration, such as 8h", text)
	}
	leaf := pki.Leaf{CommonName: cn, Organization: orgs, Validity: validity}
	for _, u := range is.Usages {
		leaf.Client = leaf.Client || u == "client"
		leaf.Server = leaf.Server || u == "server"
	}
	ck, err := pki.IssueLeaf(ca, leaf, x.Now())
	if err != nil {
		return nil, err
	}
	if cert, err := pki.ParseCertificate([]byte(ck.Certificate)); err == nil && (x.expires.IsZero() || cert.NotAfter.Before(x.expires)) {
		x.expires = cert.NotAfter
	}
	what := fmt.Sprintf("%s from %s/%s, CN=%s", s.Key(), x.Cluster, is.From, cn)
	if len(orgs) > 0 {
		what += " O=" + strings.Join(orgs, ",")
	}
	x.trail("%s", line("issue", what+", "+text, "OK  "+digest(ck.Certificate)+" (credential, redacted)"))
	return issued{cert: ck.Certificate, key: ck.Key, ca: ca.Certificate}, nil
}

// evalString evaluates an expression that gives a string.
func (x *run) evalString(expr string) (string, error) {
	v, err := x.eval(expr)
	if err != nil {
		return "", err
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s gives %v, not a string", expr, v)
	}
	return s, nil
}

// digest is a value's SHA-256 as the trail shows it, its first 12 hex digits.
func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(sum[:])[:12] + "…"
}

// materialVars are the public parts of the cluster's managed materials, materials.<name>: an
// x509-ca's cert and trust, and a signing key's publicKey, all PEM. trust holds the certificates
// clustersecrets.PublicValues trusts: during a rotation the new one besides the current, from
// when it issues, so a file rendered then trusts servers through the switch and goes stale only
// when the accept phase is applied and at the finish.
func materialVars(s clustersecrets.Secrets) map[string]any {
	out := map[string]any{}
	for name, m := range s.Materials {
		if m == nil {
			continue
		}
		v := map[string]any{"cert": "", "trust": "", "publicKey": ""}
		switch m.Type {
		case materials.X509CA:
			v["cert"] = m.Current.Certificate
			trust := m.Current.Certificate
			if _, trusted, err := s.PublicValues(name); err == nil {
				trust = ""
				for _, c := range trusted {
					trust += c.Certificate
				}
			}
			v["trust"] = trust
		case materials.SigningKey:
			v["publicKey"] = publicKey(m.Current.Key)
		default:
			continue
		}
		out[name] = v
	}
	return out
}

// publicKey is the PEM public key of a PEM PKCS#8 private key, empty for one it cannot read.
func publicKey(private string) string {
	block, _ := pem.Decode([]byte(private))
	if block == nil {
		return ""
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return ""
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return ""
	}
	der, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return ""
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

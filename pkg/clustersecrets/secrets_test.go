package clustersecrets

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
	"filippo.io/age/plugin"

	"golang.org/x/crypto/ssh"

	"github.com/chalkos-dev/chalkos/pkg/pki"
)

func noIdentities() ([]age.Identity, error) { return nil, errors.New("asked for an identity") }

// Generate makes one cluster's secrets: a cluster CA naming it, a node issuer under that CA
// naming it, a recovery secret, empty signed lists at trust generation 1, and no materials.
func TestGenerateMakesOneCluster(t *testing.T) {
	s, err := Generate("prod", "kubernetes", now)
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != 5 || s.Cluster != "prod" || s.Flavor != "kubernetes" || s.TrustGeneration != 1 || s.StoreVersion != 0 || len(s.Materials) != 0 {
		t.Errorf("s = %v", s)
	}
	ca, _, err := s.CA.Current.CertKey().Parse()
	if err != nil {
		t.Fatal(err)
	}
	if pki.ClusterCACluster(ca) != "prod" {
		t.Errorf("the cluster CA is %q", ca.Subject.CommonName)
	}
	issuer, _, err := s.NodeIssuer.Current.CertKey().Parse()
	if err != nil {
		t.Fatal(err)
	}
	if !pki.IsNodeIssuer(issuer) || pki.NodeIssuerCluster(issuer) != "prod" {
		t.Errorf("the node issuer is %q", issuer.Subject.CommonName)
	}
	if err := pki.VerifyNodeIssuer(s.NodeIssuer.Current.Certificate, s.CA.Current.Certificate); err != nil {
		t.Errorf("the node issuer: %v", err)
	}
	if len(s.RecoverySecret) != RecoverySecretSize {
		t.Errorf("recovery secret of %d bytes", len(s.RecoverySecret))
	}
	if err := s.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"version": 5`, `"cluster": "prod"`, `"ca": {`, `"nodeIssuer": {`, `"recoverySecret"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("the file lacks %s", key)
		}
	}
	for _, gone := range []string{`"osCA"`, `"clusters"`, `"accepted": {`} {
		if strings.Contains(string(data), gone) {
			t.Errorf("the file holds %s", gone)
		}
	}
	if _, err := Generate("", "", now); err == nil {
		t.Error("generated secrets of no cluster")
	}
}

// Each cluster's file has a CA of its own: two clusters share no key or recovery secret.
func TestClustersShareNothing(t *testing.T) {
	a, _ := Generate("a", "", now)
	b, _ := Generate("b", "", now)
	if a.CA.Current.Key == b.CA.Current.Key || a.NodeIssuer.Current.Key == b.NodeIssuer.Current.Key || bytes.Equal(a.RecoverySecret, b.RecoverySecret) {
		t.Error("two clusters share a CA key or the recovery secret")
	}
}

// A file whose cluster CA names another cluster, or whose node issuer the CA did not sign, is
// refused.
func TestValidateRefusesAMismatchedCA(t *testing.T) {
	a, _ := Generate("a", "", now)
	otherA, _ := Generate("a", "", now)
	mixed := a
	mixed.CA = otherA.CA
	if err := mixed.Validate(); err == nil || !strings.Contains(err.Error(), "nodeIssuer") {
		t.Errorf("node issuer of another CA: %v", err)
	}
	renamed := a
	renamed.Cluster = "b"
	if err := renamed.Validate(); err == nil || !strings.Contains(err.Error(), "the cluster CA names the cluster a") {
		t.Errorf("cluster renamed: %v", err)
	}
	unnamed := a
	unnamed.Cluster = ""
	if err := unnamed.Validate(); err == nil || !strings.Contains(err.Error(), "names no cluster") {
		t.Errorf("no cluster: %v", err)
	}
}

func TestCheckCluster(t *testing.T) {
	s := generate(t)
	if err := s.CheckCluster("lab"); err != nil {
		t.Error(err)
	}
	if err := s.CheckCluster("edge"); err == nil || err.Error() != "the secrets file is cluster lab's, not edge's" {
		t.Errorf("CheckCluster(edge) = %v", err)
	}
}

func TestValidateMaterial(t *testing.T) {
	foreign, err := pki.NewCA("foreign", now)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		material Material
		want     string
	}{
		"an x509-ca whose key does not match": {Material{Type: "x509-ca", Current: Value{Certificate: generate(t).CA.Current.Certificate, Key: foreign.Key}},
			"materials.m: private key does not belong to the certificate"},
		"a signing-key that does not parse": {Material{Type: "signing-key", Current: Value{Key: "not a key"}},
			"materials.m: the key is no PEM PRIVATE KEY"},
		"a named-symmetric-key without a name": {Material{Type: "named-symmetric-key", Current: Value{Key: "c2l4dGVlbiBieXRlIGtleSE="}},
			`materials.m: the name "" is empty or holds a colon, space or control character`},
		"a random without a value": {Material{Type: "random"},
			"materials.m: no value"},
		"another type": {Material{Type: "leaf", Current: Value{Value: []byte("x")}},
			`materials.m: type "leaf" is none of x509-ca, signing-key, named-symmetric-key, random`},
	} {
		s := generate(t)
		s.Materials["m"] = &tc.material
		if err := s.Validate(); err == nil || err.Error() != tc.want {
			t.Errorf("%s: Validate = %v, want %q", name, err, tc.want)
		}
	}
}

// The public half names the cluster and holds the cluster CAs and node issuers, no key.
func TestPublic(t *testing.T) {
	s := generate(t)
	p := s.Public()
	if p.Version != 5 || p.Cluster != "lab" || len(p.CA) != 1 || p.CA[0] != s.CA.Current.Certificate ||
		len(p.NodeIssuer) != 1 || p.NodeIssuer[0] != s.NodeIssuer.Current.Certificate {
		t.Errorf("Public = %+v", p)
	}
	data, _ := json.Marshal(p)
	if strings.Contains(string(data), "PRIVATE KEY") || strings.Contains(string(data), `"key"`) {
		t.Error("the public half holds a key")
	}
	back, err := ReadPublic(data)
	if err != nil || back.Cluster != "lab" {
		t.Errorf("ReadPublic = %+v, %v", back, err)
	}
}

// During a rotation of the cluster CA the public half lists the old CA after the new one.
func TestPublicListsTheAcceptedCA(t *testing.T) {
	s := generate(t)
	old := s.CA.Current.Certificate
	mustDo(t, s.BeginRotation(Target{Cluster: "lab", Name: TargetCA}, nil, now))
	mustDo(t, s.RecordApplied(now))
	mustDo(t, s.SwitchRotation())
	if p := s.Public(); len(p.CA) != 2 || p.CA[0] != s.CA.Current.Certificate || p.CA[1] != old {
		t.Errorf("Public().CA = %d certificates", len(p.CA))
	}
}

func TestStringRedacts(t *testing.T) {
	s := generate(t)
	s.Materials["token"] = &Material{Type: "random", Current: Value{Value: []byte("a token of the lab")}}
	out := fmt.Sprintf("%v %+v %#v %s %v %#v", s, s, s, s, s.Materials, s.CA)
	for _, secret := range []string{"PRIVATE KEY", string(s.RecoverySecret), base64.StdEncoding.EncodeToString(s.RecoverySecret),
		labMaterial(s, "encryptionKey").Current.Key, "a token of the lab", base64.StdEncoding.EncodeToString([]byte("a token of the lab"))} {
		if strings.Contains(out, secret) {
			t.Errorf("%s holds %q", out, secret)
		}
	}
	if !strings.Contains(out, "cluster: lab") || !strings.Contains(out, "version: 5") || !strings.Contains(out, "token") {
		t.Errorf("%s does not name the version, the cluster and the materials", out)
	}
}

func TestReadPlaintext(t *testing.T) {
	s := generate(t)
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Read(data, noIdentities)
	if err != nil {
		t.Fatal(err)
	}
	if got.CA.Current.CertKey() != s.CA.Current.CertKey() || labNodeIssuer(t, got) != labNodeIssuer(t, s) || !bytes.Equal(got.RecoverySecret, s.RecoverySecret) {
		t.Error("plaintext round trip changed the secrets")
	}
}

func TestReadAge(t *testing.T) {
	s := generate(t)
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	recipient, err := ParseRecipient(id.Recipient().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := s.Encrypt(recipient)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encrypted, []byte("PRIVATE KEY")) {
		t.Fatal("the encrypted file contains a plaintext key")
	}
	var armored bytes.Buffer
	w := armor.NewWriter(&armored)
	w.Write(encrypted)
	w.Close()

	ids, err := ParseIdentities([]byte("# key\n"+id.String()+"\n"), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"binary": encrypted, "armored": armored.Bytes()} {
		got, err := Read(data, func() ([]age.Identity, error) { return ids, nil })
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.CA.Current.CertKey() != s.CA.Current.CertKey() || !bytes.Equal(got.RecoverySecret, s.RecoverySecret) {
			t.Errorf("%s: round trip changed the secrets", name)
		}
	}

	other, _ := age.GenerateX25519Identity()
	if _, err := Read(encrypted, func() ([]age.Identity, error) { return []age.Identity{other}, nil }); err == nil {
		t.Error("decrypted with an identity that is not a recipient")
	}
}

func TestReadSSH(t *testing.T) {
	s := generate(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	recipient, err := ParseRecipient(strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))), nil)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := s.Encrypt(recipient)
	if err != nil {
		t.Fatal(err)
	}

	plainKey, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	protected, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("hunter2"))
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	passphrase := func() ([]byte, error) { asked++; return []byte("hunter2"), nil }
	for name, block := range map[string]*pem.Block{"plain": plainKey, "encrypted": protected} {
		ids, err := ParseIdentities(pem.EncodeToMemory(block), nil, passphrase, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := Read(encrypted, func() ([]age.Identity, error) { return ids, nil }); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if asked != 1 {
		t.Errorf("asked for the passphrase %d times, want once", asked)
	}
}

func TestReadRejects(t *testing.T) {
	s := generate(t)
	broken := s
	broken.RecoverySecret = broken.RecoverySecret[:8]
	short, _ := broken.Encode()
	for name, data := range map[string][]byte{
		"garbage":         []byte("not secrets"),
		"short secret":    short,
		"empty version 3": []byte(`{"version": 3}`),
	} {
		if _, err := Read(data, noIdentities); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseRecipientRejectsUnknown(t *testing.T) {
	if _, err := ParseRecipient("github:someone", nil); err == nil {
		t.Error("accepted an unknown recipient type")
	}
}

func TestParseIdentitiesDoesNotEchoLines(t *testing.T) {
	_, err := ParseIdentities([]byte("my-secret-password\n"), nil, nil, nil)
	if err == nil || strings.Contains(err.Error(), "my-secret-password") {
		t.Errorf("err = %v, want an error that does not repeat the line", err)
	}
}

func TestParseRecipientRejectsSecretKey(t *testing.T) {
	input := "AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"
	_, err := ParseRecipient(input, nil)
	if err == nil {
		t.Fatal("accepted a secret key as a recipient")
	}
	if strings.Contains(err.Error(), input) {
		t.Errorf("err = %v, want an error that does not repeat the input", err)
	}
	// Case-insensitive, as age itself prints the prefix upper-case only.
	if _, err := ParseRecipient(strings.ToLower(input), nil); err == nil {
		t.Error("accepted a lower-case secret key as a recipient")
	}
}

func TestParseRecipientPluginRequiresUI(t *testing.T) {
	recipient := plugin.EncodeRecipient("yubikey", []byte{1, 2, 3, 4})
	if _, err := ParseRecipient(recipient, nil); err == nil {
		t.Error("accepted a plugin recipient without a UI")
	}
}

func TestParseIdentitiesPluginRequiresUI(t *testing.T) {
	identity := plugin.EncodeIdentity("yubikey", []byte{1, 2, 3, 4})
	if _, err := ParseIdentities([]byte(identity+"\n"), nil, nil, nil); err == nil {
		t.Error("accepted a plugin identity without a UI")
	}
}

func TestParseIdentitiesSSHNilPassphrase(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	protected, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("hunter2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseIdentities(pem.EncodeToMemory(protected), nil, nil, nil); err == nil {
		t.Error("accepted an encrypted SSH key without a passphrase callback")
	}
}

func TestParseIdentitiesSSHNilPublicKeyCallback(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	// Legacy PEM encryption is the one SSH key format without an embedded public key.
	//lint:ignore SA1019 the test needs a key that carries no public key
	block, err := x509.EncryptPEMBlock(rand.Reader, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key), []byte("hunter2"), x509.PEMCipherAES128)
	if err != nil {
		t.Fatal(err)
	}
	passphrase := func() ([]byte, error) { return []byte("hunter2"), nil }
	if _, err := ParseIdentities(pem.EncodeToMemory(block), nil, passphrase, nil); err == nil {
		t.Error("accepted an SSH key with no embedded public key and no public key callback")
	}
}

func TestReadArmoredLeadingWhitespace(t *testing.T) {
	s := generate(t)
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	recipient, err := ParseRecipient(id.Recipient().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := s.Encrypt(recipient)
	if err != nil {
		t.Fatal(err)
	}
	var armored bytes.Buffer
	w := armor.NewWriter(&armored)
	w.Write(encrypted)
	w.Close()
	padded := append([]byte("\n  "), armored.Bytes()...)

	ids, err := ParseIdentities([]byte(id.String()+"\n"), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Read(padded, func() ([]age.Identity, error) { return ids, nil }); err != nil {
		t.Errorf("armored file with leading whitespace did not decrypt: %v", err)
	}
}

func TestSecretsValidateRejectsANonCAClusterCA(t *testing.T) {
	s := generate(t)
	leaf, err := pki.SelfSigned("not-a-ca", now)
	if err != nil {
		t.Fatal(err)
	}
	s.CA = caMaterial(leaf)
	if err := s.Validate(); err == nil || !strings.HasPrefix(err.Error(), "ca: ") {
		t.Errorf("Validate() = %v, want a refusal of the ca", err)
	}
}

func TestReadRefusesOtherVersions(t *testing.T) {
	s := generate(t)
	for _, version := range []int{1, 2, 3, 4, 6} {
		old := s
		old.Version = version
		data, _ := old.Encode()
		_, err := Read(data, noIdentities)
		want := fmt.Sprintf("version %d is not supported; chalkos reads version 5 only, so generate new secrets with chalkctl gen secrets --cluster <name>", version)
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("version %d: %v, want %q", version, err, want)
		}
		if _, ok := errors.AsType[*VersionError](err); !ok {
			t.Errorf("version %d: %v is no VersionError", version, err)
		}
	}
}

// A version-4 file is refused for its version, with what to do, not for fields version 5 lacks.
func TestReadJSONRefusesVersion4(t *testing.T) {
	_, err := ReadJSON([]byte(`{"version": 4, "osCA": {}, "clusters": {}}`))
	var v *VersionError
	if !errors.As(err, &v) || v.Got != 4 {
		t.Fatalf("err = %v", err)
	}
	if want := "chalkos reads version 5 only, so generate new secrets with chalkctl gen secrets --cluster <name>"; !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestReadRefusesAFileWithoutTrustGeneration(t *testing.T) {
	s := generate(t)
	s.TrustGeneration = 0
	data, _ := s.Encode()
	_, err := Read(data, noIdentities)
	if want := "trustGeneration is missing"; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("Read = %v, want %q", err, want)
	}
}

func TestReadPublicRefusesOtherVersions(t *testing.T) {
	_, err := ReadPublic([]byte(`{"version": 4, "osCA": {"certificate": ""}, "clusters": {}}`))
	if want := "the public secrets file is version 4; chalkos reads version 5 only"; err == nil || err.Error() != want {
		t.Errorf("ReadPublic = %v, want %q", err, want)
	}
}

func TestSecretsValidateRejectsNodeIssuer(t *testing.T) {
	other, err := pki.NewClusterCA("lab", now)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := pki.NewNodeIssuer(other, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	leafCA, err := pki.NewCA("chalkos cluster CA lab 2026-10", now)
	if err != nil {
		t.Fatal(err)
	}
	underLeafCA, err := pki.NewNodeIssuer(leafCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(s *Secrets){
		"from another cluster CA": func(s *Secrets) { s.NodeIssuer = caMaterial(foreign) },
		"the cluster CA itself":   func(s *Secrets) { s.NodeIssuer = s.CA },
		"a material's CA":         func(s *Secrets) { s.NodeIssuer = caMaterial(labMaterial(*s, "ca").Current.CertKey()) },
		"without its key":         func(s *Secrets) { s.NodeIssuer.Current.Key = "" },
		"under a CA of leaves only": func(s *Secrets) {
			s.CA, s.NodeIssuer = caMaterial(leafCA), caMaterial(underLeafCA)
		},
		"missing": func(s *Secrets) { s.NodeIssuer = Material{} },
	} {
		s := generate(t)
		edit(&s)
		err := s.Validate()
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), "PRIVATE KEY") {
			t.Errorf("%s: the error holds a key", name)
		}
	}
}

// TestEncodeAs checks that each format reads back as the secrets it was made from.
func TestEncodeAs(t *testing.T) {
	s := generate(t)
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []Format{FormatJSON, FormatAge, FormatArmoredAge} {
		data, err := s.EncodeAs(format, id.Recipient())
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DetectFormat(data); err != nil || got != format {
			t.Errorf("format %d encodes as %d, %v", format, got, err)
		}
		read, err := Read(data, func() ([]age.Identity, error) { return []age.Identity{id}, nil })
		if err != nil || read.CA.Current.CertKey() != s.CA.Current.CertKey() {
			t.Errorf("format %d does not read back: %v", format, err)
		}
	}
	if _, err := s.EncodeAs(FormatAge); err == nil {
		t.Error("encrypted to no recipient")
	}
}

// TestReadPublic checks that the public half reads back, never carries the recipients the
// secrets file records, and that recipients an older public file records are ignored.
func TestReadPublic(t *testing.T) {
	s := generate(t)
	s.Recipients = []string{"age1example"}
	pub := s.Public()
	data, _ := json.Marshal(pub)
	if strings.Contains(string(data), "age1example") {
		t.Errorf("the public half holds the recipients: %s", data)
	}
	older := strings.Replace(string(data), "{", `{"recipients": ["age1example"],`, 1)
	got, err := ReadPublic([]byte(older))
	if err != nil || got.CA[0] != s.CA.Current.Certificate {
		t.Errorf("ReadPublic = %+v, %v", got, err)
	}
	pub.Version = 2
	data, _ = json.Marshal(pub)
	if _, err := ReadPublic(data); err == nil {
		t.Error("read a public file of version 2")
	}
}

// Clone shares nothing with the secrets it copies: changing the copy's rotation, accepted values
// or keys leaves the original as it is.
func TestCloneSharesNothing(t *testing.T) {
	s := generate(t)
	mustDo(t, s.BeginRotation(Target{Cluster: "lab", Name: TargetCA}, nil, time.Now()))
	c, err := s.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if c.CA.Current.CertKey() != s.CA.Current.CertKey() || c.Rotation.Phase != s.Rotation.Phase || c.CA.Next == nil {
		t.Fatalf("the clone differs: %v", c)
	}
	c.Rotation.Phase = PhaseSwitch
	c.CA.Next.Certificate = "changed"
	c.Materials["encryptionKey"].Current.Key = "changed"
	if s.Rotation.Phase != PhaseAccept || s.CA.Next.Certificate == "changed" || s.Materials["encryptionKey"].Current.Key == "changed" {
		t.Error("changing the clone changed the secrets")
	}
}

// TestFixtureSecretsAreValid reads the tests' secrets file, which test/fixtures/secrets/generate.sh
// writes: a valid version-5 file of the fixtures' cluster test.
func TestFixtureSecretsAreValid(t *testing.T) {
	data, err := os.ReadFile("../../test/fixtures/secrets/test.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ReadJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	if s.Cluster != "test" || s.Flavor != "chalktest" {
		t.Errorf("the fixture is cluster %q of flavor %q", s.Cluster, s.Flavor)
	}
}

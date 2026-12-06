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
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
	"filippo.io/age/plugin"

	"golang.org/x/crypto/ssh"

	"github.com/trevex/chalkos/pkg/pki"
)

func noIdentities() ([]age.Identity, error) { return nil, errors.New("asked for an identity") }

func TestGenerateHoldsCoreMaterialAlone(t *testing.T) {
	s, err := Generate(now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.Version != 4 || s.StoreVersion != 0 || len(s.Clusters) != 0 || len(s.RecoverySecret) != RecoverySecretSize {
		t.Errorf("Generate = %v, want version 4, store version 0, a recovery secret and no cluster", s)
	}
	if _, _, err := s.OSCA.Parse(); err != nil {
		t.Errorf("OS CA: %v", err)
	}
}

func TestAddCluster(t *testing.T) {
	s, err := Generate(now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddCluster("lab", "kubernetes", now); err != nil {
		t.Fatal(err)
	}
	nodeCA, _, err := labNodeCA(t, s).Parse()
	if err != nil {
		t.Fatal(err)
	}
	if !pki.IsNodeCA(nodeCA) {
		t.Error("the node CA is no node CA")
	}
	if err := pki.ValidateNodeCA(labNodeCA(t, s), s.OSCA.Certificate); err != nil {
		t.Errorf("the node CA: %v", err)
	}
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	if s.Clusters["edge"].Flavor != "router" {
		t.Errorf("edge's flavor = %q", s.Clusters["edge"].Flavor)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	err = s.AddCluster("lab", "kubernetes", now)
	if want := "the secrets file holds the cluster lab already"; err == nil || err.Error() != want {
		t.Errorf("adding lab again: %v, want %q", err, want)
	}
}

func TestAddClusterGivesEachClusterItsNodeCA(t *testing.T) {
	s, err := Generate(now)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"lab", "edge"} {
		if err := s.AddCluster(c, "", now); err != nil {
			t.Fatal(err)
		}
	}
	lab, edge := labNodeCA(t, s), s.Clusters["edge"].NodeCA.Current.CertKey()
	if lab == edge {
		t.Fatal("both clusters hold the same node CA")
	}
	for c, ca := range map[string]pki.CertKey{"lab": lab, "edge": edge} {
		cert, _, err := ca.Parse()
		if err != nil {
			t.Fatal(err)
		}
		if want := "chalkos node CA " + c + " 2026-10"; cert.Subject.CommonName != want {
			t.Errorf("%s's node CA is %q, want %q", c, cert.Subject.CommonName, want)
		}
		if err := pki.ValidateNodeCA(ca, s.OSCA.Certificate); err != nil {
			t.Errorf("%s's node CA: %v", c, err)
		}
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRefusesANodeCANamingAnotherCluster(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	other, err := pki.NewNodeCA(s.OSCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	s.Clusters["edge"].NodeCA = nodeCAMaterial(other)
	err = s.Validate()
	if want := "clusters.edge.nodeCA: the node CA names the cluster lab"; err == nil || err.Error() != want {
		t.Errorf("Validate = %v, want %q", err, want)
	}
	s.Clusters["edge"].NodeCA = s.Clusters["lab"].NodeCA
	if err := s.Validate(); err == nil {
		t.Error("two clusters holding the same node CA validate")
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
		"an x509-ca whose key does not match": {Material{Type: "x509-ca", Current: Value{Certificate: generate(t).OSCA.Certificate, Key: foreign.Key}},
			"clusters.lab.materials.m: private key does not belong to the certificate"},
		"a signing-key that does not parse": {Material{Type: "signing-key", Current: Value{Key: "not a key"}},
			"clusters.lab.materials.m: the key is no PEM PRIVATE KEY"},
		"a named-symmetric-key without a name": {Material{Type: "named-symmetric-key", Current: Value{Key: "c2l4dGVlbiBieXRlIGtleSE="}},
			`clusters.lab.materials.m: the name "" is empty or holds a colon, space or control character`},
		"a random without a value": {Material{Type: "random"},
			"clusters.lab.materials.m: no value"},
		"another type": {Material{Type: "leaf", Current: Value{Value: []byte("x")}},
			`clusters.lab.materials.m: type "leaf" is none of x509-ca, signing-key, named-symmetric-key, random`},
	} {
		s := generate(t)
		s.Clusters["lab"].Materials["m"] = &tc.material
		if err := s.Validate(); err == nil || err.Error() != tc.want {
			t.Errorf("%s: Validate = %v, want %q", name, err, tc.want)
		}
	}
}

func TestPublicHoldsCertificatesAlone(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	s.Clusters["edge"].Materials = map[string]*Material{"token": {Type: "random", Current: Value{Value: []byte("a token of the edge")}}}
	pub := s.Public()
	if pub.Version != 4 || pub.OSCA.Certificate != s.OSCA.Certificate || pub.OSCA.Key != "" {
		t.Errorf("public OS CA = %v", pub.OSCA)
	}
	k := kube(t, s)
	lab := pub.Clusters["lab"]
	if lab.NodeCA != labNodeCA(t, s).Certificate || pub.Clusters["edge"].NodeCA != s.Clusters["edge"].NodeCA.Current.Certificate {
		t.Error("the public half lacks a cluster's node CA")
	}
	if len(lab.Materials) != 4 || lab.Materials["ca"] != k.CA.Certificate || lab.Materials["kubeletServingCA"] != k.KubeletServingCA.Certificate {
		t.Errorf("the public materials of lab = %v, want the four CA certificates", lab.Materials)
	}
	if len(pub.Clusters["edge"].Materials) != 0 {
		t.Errorf("the public materials of edge = %v, want none", pub.Clusters["edge"].Materials)
	}
	data, err := json.Marshal(pub)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"key"`) || strings.Contains(string(data), "PRIVATE KEY") || strings.Contains(string(data), "token") {
		t.Errorf("the public half holds a key: %s", data)
	}
	read, err := ReadPublic(data)
	if err != nil || read.Clusters["lab"].Materials["etcdCA"] != k.EtcdCA.Certificate {
		t.Errorf("ReadPublic = %v, %v", read, err)
	}
}

func TestStringRedacts(t *testing.T) {
	s := generate(t)
	if err := s.AddCluster("edge", "router", now); err != nil {
		t.Fatal(err)
	}
	s.Clusters["edge"].Materials = map[string]*Material{"token": {Type: "random", Current: Value{Value: []byte("a token of the edge")}}}
	out := fmt.Sprintf("%v %+v %#v %s %v %#v %v", s, s, s, s, *s.Clusters["lab"], s.Clusters["edge"], s.Clusters["edge"].Materials)
	k := kube(t, s)
	for _, secret := range []string{"PRIVATE KEY", string(s.RecoverySecret), base64.StdEncoding.EncodeToString(s.RecoverySecret),
		base64.StdEncoding.EncodeToString(k.EncryptionKey), "a token of the edge", base64.StdEncoding.EncodeToString([]byte("a token of the edge"))} {
		if strings.Contains(out, secret) {
			t.Errorf("%s holds %q", out, secret)
		}
	}
	if !strings.Contains(out, "edge lab") || !strings.Contains(out, "version: 4") {
		t.Errorf("%s does not name the version and the clusters", out)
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
	if got.OSCA != s.OSCA || labNodeCA(t, got) != labNodeCA(t, s) || !bytes.Equal(got.RecoverySecret, s.RecoverySecret) {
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
		if got.OSCA != s.OSCA || !bytes.Equal(got.RecoverySecret, s.RecoverySecret) {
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

func TestSecretsValidateRejectsNonCAOSCA(t *testing.T) {
	s := generate(t)
	leaf, err := pki.SelfSigned("not-a-ca", now)
	if err != nil {
		t.Fatal(err)
	}
	s.OSCA = leaf
	if err := s.Validate(); err == nil || !strings.HasPrefix(err.Error(), "osCA: ") {
		t.Errorf("Validate() = %v, want a refusal of the osCA", err)
	}
}

func TestReadRefusesOtherVersions(t *testing.T) {
	s := generate(t)
	for _, version := range []int{1, 2, 3, 5} {
		old := s
		old.Version = version
		data, _ := old.Encode()
		_, err := Read(data, noIdentities)
		want := fmt.Sprintf("version %d is not supported; chalkos reads version 4 only, so generate new secrets with chalkctl gen secrets", version)
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("version %d: %v, want %q", version, err, want)
		}
		if _, ok := errors.AsType[*VersionError](err); !ok {
			t.Errorf("version %d: %v is no VersionError", version, err)
		}
	}
	// A version 3 file holds fields version 4 lacks: it is refused for its version all the same.
	_, err := Read([]byte(`{"version": 3, "kubernetes": {}, "nodeCA": {}}`), noIdentities)
	if err == nil || !strings.Contains(err.Error(), "version 3 is not supported") {
		t.Errorf("a version 3 file: %v", err)
	}
}

// A file without a trust generation predates it, and is refused as a file of another format is.
func TestReadRefusesAFileWithoutTrustGeneration(t *testing.T) {
	s := generate(t)
	s.TrustGeneration = 0
	data, _ := s.Encode()
	_, err := Read(data, noIdentities)
	if want := "trustGeneration is missing; this file predates the trust generation, so generate new secrets with chalkctl gen secrets"; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("Read = %v, want %q", err, want)
	}
}

func TestReadPublicRefusesOtherVersions(t *testing.T) {
	_, err := ReadPublic([]byte(`{"version": 3, "osCA": {"certificate": ""}, "kubernetes": {}}`))
	if want := "the public secrets file is version 3; chalkos reads version 4 only"; err == nil || err.Error() != want {
		t.Errorf("ReadPublic = %v, want %q", err, want)
	}
}

func TestSecretsValidateRejectsNodeCA(t *testing.T) {
	other, err := pki.NewOSCA(now)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := pki.NewNodeCA(other, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	leafCA, err := pki.NewCA("chalkos OS CA", now)
	if err != nil {
		t.Fatal(err)
	}
	rootWithoutIntermediates := generate(t)
	rootWithoutIntermediates.OSCA = leafCA
	underLeafCA, err := pki.NewNodeCA(leafCA, "lab", now)
	if err != nil {
		t.Fatal(err)
	}
	rootWithoutIntermediates.SetNodeCA("lab", underLeafCA)
	for name, edit := range map[string]func(s *Secrets){
		"from another OS CA":            func(s *Secrets) { s.SetNodeCA("lab", foreign) },
		"the OS CA itself":              func(s *Secrets) { s.SetNodeCA("lab", s.OSCA) },
		"a Kubernetes CA":               func(s *Secrets) { s.SetNodeCA("lab", kube(t, *s).CA) },
		"without its key":               func(s *Secrets) { s.SetNodeCA("lab", pki.CertKey{Certificate: labNodeCA(t, *s).Certificate}) },
		"under an OS CA of leaves only": func(s *Secrets) { *s = rootWithoutIntermediates },
		"missing":                       func(s *Secrets) { s.SetNodeCA("lab", pki.CertKey{}) },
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
		if err != nil || read.OSCA != s.OSCA {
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
	if err != nil || got.OSCA.Certificate != s.OSCA.Certificate {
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
	if err := s.BeginRotation(Target{Name: TargetOSCA}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	c, err := s.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if c.OSCA != s.OSCA || c.Rotation.Phase != s.Rotation.Phase || len(c.Accepted.OSCA) != 1 {
		t.Fatalf("the clone differs: %v", c)
	}
	c.Rotation.Phase = PhaseSwitch
	c.Accepted.OSCA[0] = "changed"
	c.Clusters["lab"].Materials["encryptionKey"].Current.Key = "changed"
	if s.Rotation.Phase != PhaseAccept || s.Accepted.OSCA[0] == "changed" || s.Clusters["lab"].Materials["encryptionKey"].Current.Key == "changed" {
		t.Error("changing the clone changed the secrets")
	}
}

// TestFixtureSecretsAreValid reads the tests' secrets file, which test/fixtures/secrets/generate.sh
// writes: a valid version 4 file with a part for each cluster of the fixtures' fleet documents.
func TestFixtureSecretsAreValid(t *testing.T) {
	data, err := os.ReadFile("../../test/fixtures/secrets/secrets.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ReadJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bgp", "ha", "lab", "routers", "test"}; !slices.Equal(s.ClusterNames(), want) {
		t.Errorf("the clusters %v, want %v", s.ClusterNames(), want)
	}
	for _, c := range []string{"bgp", "ha", "lab"} {
		if _, err := s.KubernetesOf(c); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
	// ReadJSON validated each node CA: under the OS CA and naming its cluster.
	for _, c := range s.ClusterNames() {
		cert, err := pki.ParseCertificate([]byte(s.Clusters[c].NodeCA.Current.Certificate))
		if err != nil || pki.NodeCACluster(cert) != c {
			t.Errorf("%s's node CA names the cluster %q (%v)", c, pki.NodeCACluster(cert), err)
		}
	}
}

// A rotation record in the format of an earlier build, which names its kind, is refused with what
// to do about it.
func TestReadJSONRefusesARotationOfAnEarlierFormat(t *testing.T) {
	data, err := generate(t).Encode()
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["rotation"] = map[string]any{"kind": "kubernetes-ca", "cluster": "lab", "phase": "accept"}
	old, _ := json.Marshal(raw)
	if _, err := ReadJSON(old); err == nil || !strings.Contains(err.Error(), "finish the rotation with the chalkctl that began it") {
		t.Errorf("ReadJSON = %v", err)
	}
}

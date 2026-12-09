package materials

import (
	"strings"
	"testing"
	"time"
)

// valid are declarations with a material of each type, a leaf, shares and a granted unit.
func valid() Declarations {
	return Declarations{
		APIVersion: APIVersion,
		Flavor:     "acmedb",
		Materials: map[string]Material{
			"replicationCA": {Type: X509CA, Subject: &Subject{CommonName: "acmedb replication"}, Algorithm: "ecdsa-p256", Lifetime: "5y", CrossSign: true},
			"signer":        {Type: SigningKey, Algorithm: "ed25519"},
			"encryption":    {Type: NamedSymmetricKey, Bytes: 32, NameTemplate: "acmedb-{time}"},
			"clusterToken":  {Type: Random, Bytes: 32},
		},
		Leaves: map[string]LeafSpec{
			"replication": {From: "replicationCA", Subject: Subject{CommonName: "node.name"}, DNSNames: "[node.name]", Usages: []string{"server", "client"}, Lifetime: "90d", RenewBefore: "30d"},
		},
		Shares: []Share{
			{To: "role.voter", Key: []string{"clusterToken", "nodeIssuer"}, Trust: []string{"replicationCA", "signer"}, Leaves: []string{"replication"}},
		},
		GrantTo: map[string][]string{"acmedb.service": {"replicationCA", "clusterToken", "replication"}},
	}
}

func TestDecodeRefusesAnotherVersion(t *testing.T) {
	_, err := Decode([]byte(`{"apiVersion": "secrets.chalkos.dev/v2"}`))
	want := "secrets.json is secrets.chalkos.dev/v2; this chalkos reads secrets.chalkos.dev/v1alpha1"
	if err == nil || err.Error() != want {
		t.Fatalf("Decode = %v, want %q", err, want)
	}
}

func TestDecodeRefusesUnknownFields(t *testing.T) {
	_, err := Decode([]byte(`{"apiVersion": "secrets.chalkos.dev/v1alpha1", "flavor": "x", "material": {}}`))
	if err == nil || !strings.Contains(err.Error(), `unknown field "material"`) {
		t.Fatalf("Decode = %v, want an unknown field", err)
	}
}

func TestDecode(t *testing.T) {
	d, err := Decode([]byte(`{"apiVersion": "secrets.chalkos.dev/v1alpha1", "flavor": "acmedb",
		"materials": {"clusterToken": {"type": "random", "bytes": 32}},
		"shares": [{"to": "true", "key": ["clusterToken"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if d.Materials["clusterToken"].Bytes != 32 || d.Shares[0].Key[0] != "clusterToken" {
		t.Fatalf("Decode = %+v", d)
	}
}

func TestValidate(t *testing.T) {
	if err := valid().Validate(); err != nil {
		t.Fatalf("Validate of valid declarations: %v", err)
	}
	for _, tc := range []struct {
		name   string
		change func(d *Declarations)
		want   string
	}{
		{"material name", func(d *Declarations) { d.Materials["Bad-name"] = Material{Type: Random, Bytes: 32} },
			`material "Bad-name": a name starts with a lower-case letter and holds letters and digits`},
		{"leaf name", func(d *Declarations) { d.Leaves["leaf_1"] = d.Leaves["replication"] },
			`leaf "leaf_1": a name starts with a lower-case letter and holds letters and digits`},
		{"nodeIssuer material", func(d *Declarations) { d.Materials[NodeIssuer] = Material{Type: Random, Bytes: 32} },
			"material nodeIssuer: the name is core material's"},
		{"nodeIssuer leaf", func(d *Declarations) { d.Leaves[NodeIssuer] = d.Leaves["replication"] },
			"leaf nodeIssuer: the name is core material's"},
		{"node material", func(d *Declarations) { d.Materials[Node] = Material{Type: Random, Bytes: 32} },
			"material node: the name is core material's"},
		{"material and leaf of one name", func(d *Declarations) { d.Leaves["clusterToken"] = d.Leaves["replication"] },
			"leaf clusterToken: a material has the name already"},
		{"group of a material's name", func(d *Declarations) {
			d.Materials["backupToken"] = Material{Type: Random, Bytes: 32, Group: "clusterToken"}
		}, "material backupToken: the group clusterToken has the name of a material or leaf"},
		{"group of a leaf's name", func(d *Declarations) {
			d.Materials["backupToken"] = Material{Type: Random, Bytes: 32, Group: "replication"}
		}, "material backupToken: the group replication has the name of a material or leaf"},
		{"group name", func(d *Declarations) {
			d.Materials["backupToken"] = Material{Type: Random, Bytes: 32, Group: "Tokens!"}
		},
			`material backupToken: group "Tokens!": a name starts with a lower-case letter and holds letters and digits`},
		{"unknown type", func(d *Declarations) { d.Materials["x"] = Material{Type: "x509"} },
			`material x: type "x509" is none of x509-ca, signing-key, named-symmetric-key, random`},
		{"leaf as a material's type", func(d *Declarations) { d.Materials["x"] = Material{Type: Leaf} },
			`material x: type "leaf" is none of x509-ca, signing-key, named-symmetric-key, random`},
		{"x509-ca without a common name", func(d *Declarations) {
			d.Materials["replicationCA"] = Material{Type: X509CA, Subject: &Subject{}, Algorithm: "ecdsa-p256", Lifetime: "5y"}
		}, "material replicationCA: an x509-ca names subject.commonName"},
		{"x509-ca without a subject", func(d *Declarations) {
			d.Materials["replicationCA"] = Material{Type: X509CA, Algorithm: "ecdsa-p256", Lifetime: "5y"}
		}, "material replicationCA: an x509-ca names subject.commonName"},
		{"x509-ca algorithm", func(d *Declarations) {
			d.Materials["replicationCA"] = Material{Type: X509CA, Subject: &Subject{CommonName: "x"}, Algorithm: "ed25519", Lifetime: "5y"}
		}, `material replicationCA: algorithm "ed25519" of an x509-ca is not ecdsa-p256`},
		{"x509-ca lifetime", func(d *Declarations) {
			d.Materials["replicationCA"] = Material{Type: X509CA, Subject: &Subject{CommonName: "x"}, Algorithm: "ecdsa-p256", Lifetime: "5 years"}
		}, `material replicationCA: lifetime "5 years": want a number and y, d, h or m, such as 90d`},
		{"signing-key algorithm", func(d *Declarations) { d.Materials["signer"] = Material{Type: SigningKey, Algorithm: "rsa-2048"} },
			`material signer: algorithm "rsa-2048" is none of ecdsa-p256, ed25519, rsa-3072`},
		{"bytes too few", func(d *Declarations) { d.Materials["clusterToken"] = Material{Type: Random, Bytes: 8} },
			"material clusterToken: bytes 8 is not from 16 to 64"},
		{"bytes too many", func(d *Declarations) {
			d.Materials["encryption"] = Material{Type: NamedSymmetricKey, Bytes: 65, NameTemplate: "k-{time}"}
		}, "material encryption: bytes 65 is not from 16 to 64"},
		{"name template without time", func(d *Declarations) {
			d.Materials["encryption"] = Material{Type: NamedSymmetricKey, Bytes: 32, NameTemplate: "acmedb"}
		}, `material encryption: nameTemplate "acmedb" holds {time} and otherwise lower-case letters, digits and dashes`},
		{"name template characters", func(d *Declarations) {
			d.Materials["encryption"] = Material{Type: NamedSymmetricKey, Bytes: 32, NameTemplate: "Key_{time}"}
		}, `material encryption: nameTemplate "Key_{time}" holds {time} and otherwise lower-case letters, digits and dashes`},
		{"subject of a random", func(d *Declarations) {
			d.Materials["clusterToken"] = Material{Type: Random, Bytes: 32, Subject: &Subject{CommonName: "x"}}
		}, "material clusterToken: subject does not apply to a random"},
		{"bytes of an x509-ca", func(d *Declarations) {
			d.Materials["replicationCA"] = Material{Type: X509CA, Subject: &Subject{CommonName: "x"}, Algorithm: "ecdsa-p256", Lifetime: "5y", Bytes: 32}
		}, "material replicationCA: bytes does not apply to an x509-ca"},
		{"lifetime of a signing-key", func(d *Declarations) {
			d.Materials["signer"] = Material{Type: SigningKey, Algorithm: "ed25519", Lifetime: "1y"}
		}, "material signer: lifetime does not apply to a signing-key"},
		{"crossSign of a signing-key", func(d *Declarations) {
			d.Materials["signer"] = Material{Type: SigningKey, Algorithm: "ed25519", CrossSign: true}
		}, "material signer: crossSign does not apply to a signing-key"},
		{"name template of a random", func(d *Declarations) {
			d.Materials["clusterToken"] = Material{Type: Random, Bytes: 32, NameTemplate: "x-{time}"}
		}, "material clusterToken: nameTemplate does not apply to a random"},
		{"algorithm of a random", func(d *Declarations) {
			d.Materials["clusterToken"] = Material{Type: Random, Bytes: 32, Algorithm: "ed25519"}
		}, "material clusterToken: algorithm does not apply to a random"},
		{"leaf from a random", func(d *Declarations) {
			l := d.Leaves["replication"]
			l.From = "clusterToken"
			d.Leaves["replication"] = l
		}, "leaf replication: from names clusterToken, which is no x509-ca material"},
		{"leaf from nothing", func(d *Declarations) {
			l := d.Leaves["replication"]
			l.From = "nope"
			d.Leaves["replication"] = l
		}, "leaf replication: from names nope, which is no x509-ca material"},
		{"leaf without usages", func(d *Declarations) {
			l := d.Leaves["replication"]
			l.Usages = nil
			d.Leaves["replication"] = l
		}, "leaf replication: usages name server, client or both"},
		{"leaf usage", func(d *Declarations) {
			l := d.Leaves["replication"]
			l.Usages = []string{"signing"}
			d.Leaves["replication"] = l
		}, `leaf replication: usage "signing" is neither server nor client`},
		{"leaf without a common name", func(d *Declarations) {
			l := d.Leaves["replication"]
			l.Subject.CommonName = ""
			d.Leaves["replication"] = l
		}, "leaf replication: subject.commonName is empty"},
		{"leaf lifetime", func(d *Declarations) {
			l := d.Leaves["replication"]
			l.Lifetime = "1w"
			d.Leaves["replication"] = l
		}, `leaf replication: lifetime "1w": want a number and y, d, h or m, such as 90d`},
		{"leaf renewBefore", func(d *Declarations) {
			l := d.Leaves["replication"]
			l.RenewBefore = "90d"
			d.Leaves["replication"] = l
		}, "leaf replication: renewBefore 90d is not below lifetime 90d"},
		{"share without to", func(d *Declarations) { d.Shares[0].To = "" },
			"shares[0]: to names no nodes"},
		{"share of an undeclared material", func(d *Declarations) { d.Shares[0].Key = []string{"nope"} },
			"shares[0]: nope is declared neither as a material nor as a leaf"},
		{"nodeIssuer in trust", func(d *Declarations) { d.Shares[0].Trust = []string{NodeIssuer} },
			"shares[0]: nodeIssuer is core material a flavor shares only with key"},
		{"nodeIssuer in leaves", func(d *Declarations) { d.Shares[0].Leaves = []string{NodeIssuer} },
			"shares[0]: nodeIssuer is core material a flavor shares only with key"},
		{"leaf in key", func(d *Declarations) { d.Shares[0].Key = []string{"replication"} },
			"shares[0]: replication is a leaf, which goes in leaves"},
		{"leaf in trust", func(d *Declarations) { d.Shares[0].Trust = []string{"replication"} },
			"shares[0]: replication is a leaf, which goes in leaves"},
		{"material in leaves", func(d *Declarations) { d.Shares[0].Leaves = []string{"clusterToken"} },
			"shares[0]: clusterToken is a material, which goes in key or trust"},
		{"random in trust", func(d *Declarations) { d.Shares[0].Trust = []string{"clusterToken"} },
			"shares[0]: a random has nothing to trust; share clusterToken with key"},
		{"named key in trust", func(d *Declarations) { d.Shares[0].Trust = []string{"encryption"} },
			"shares[0]: a named-symmetric-key has nothing to trust; share encryption with key"},
		{"grant of an undeclared material", func(d *Declarations) { d.GrantTo["acmedb.service"] = []string{"nope"} },
			"grantTo acmedb.service: nope is declared neither as a material nor as a leaf"},
		{"grant to a unit that is no service", func(d *Declarations) { d.GrantTo["acmedb.socket"] = []string{"clusterToken"} },
			"grantTo acmedb.socket: a unit name ends in .service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := valid()
			tc.change(&d)
			err := d.Validate()
			if err == nil || err.Error() != tc.want {
				t.Fatalf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDigestIgnoresGroup(t *testing.T) {
	a := Material{Type: X509CA, Subject: &Subject{CommonName: "chalktest"}, Algorithm: "ecdsa-p256", Lifetime: "10y", Group: "ca-group"}
	b := a
	b.Group = ""
	if a.Digest() != b.Digest() {
		t.Fatalf("digests differ by group alone: %s, %s", a.Digest(), b.Digest())
	}
	c := a
	c.Subject = &Subject{CommonName: "chalktest-ca"}
	if a.Digest() == c.Digest() {
		t.Fatal("digests equal for different common names")
	}
	if !strings.HasPrefix(a.Digest(), "sha256:") {
		t.Fatalf("Digest = %s, want sha256:…", a.Digest())
	}
}

func TestParseLifetime(t *testing.T) {
	day := 24 * time.Hour
	for in, want := range map[string]time.Duration{"10y": 3650 * day, "90d": 90 * day, "12h": 12 * time.Hour, "30m": 30 * time.Minute} {
		got, err := ParseLifetime(in)
		if err != nil || got != want {
			t.Errorf("ParseLifetime(%q) = %v, %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"1w", "", "d", "0d", "-1d", "1.5d"} {
		_, err := ParseLifetime(in)
		want := `lifetime "` + in + `": want a number and y, d, h or m, such as 90d`
		if err == nil || err.Error() != want {
			t.Errorf("ParseLifetime(%q) = %v, want %q", in, err, want)
		}
	}
	for _, in := range []string{"300y", "106752d", "99999999999m", "99999999999999999999y"} {
		_, err := ParseLifetime(in)
		want := `lifetime "` + in + `" is too long; the longest is 292y`
		if err == nil || err.Error() != want {
			t.Errorf("ParseLifetime(%q) = %v, want %q", in, err, want)
		}
	}
}

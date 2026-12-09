package clustersecrets

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chalkos-dev/chalkos/pkg/materials"
)

func TestGenerateValue(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 30, 0, 0, time.UTC)
	t.Run("x509-ca", func(t *testing.T) {
		v, err := GenerateValue(materials.Material{Type: materials.X509CA, Subject: &materials.Subject{CommonName: "acmedb replication"}, Algorithm: "ecdsa-p256", Lifetime: "5y"}, at)
		if err != nil {
			t.Fatal(err)
		}
		cert, _, err := v.CertKey().Parse()
		if err != nil {
			t.Fatal(err)
		}
		if cert.Subject.CommonName != "acmedb replication" || cert.NotAfter.Sub(at) != 5*365*24*time.Hour {
			t.Errorf("CA = %s until %s", cert.Subject, cert.NotAfter)
		}
	})
	for algorithm, check := range map[string]func(any) bool{
		"ecdsa-p256": func(k any) bool { _, ok := k.(*ecdsa.PrivateKey); return ok },
		"ed25519":    func(k any) bool { _, ok := k.(ed25519.PrivateKey); return ok },
		"rsa-3072":   func(k any) bool { k2, ok := k.(*rsa.PrivateKey); return ok && k2.N.BitLen() == 3072 },
	} {
		t.Run("signing-key "+algorithm, func(t *testing.T) {
			v, err := GenerateValue(materials.Material{Type: materials.SigningKey, Algorithm: algorithm}, at)
			if err != nil {
				t.Fatal(err)
			}
			block, _ := pem.Decode([]byte(v.Key))
			if block == nil || block.Type != "PRIVATE KEY" {
				t.Fatalf("key is no PEM PRIVATE KEY")
			}
			key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				t.Fatal(err)
			}
			if !check(key) {
				t.Errorf("key is %T", key)
			}
		})
	}
	t.Run("named-symmetric-key", func(t *testing.T) {
		v, err := GenerateValue(materials.Material{Type: materials.NamedSymmetricKey, Bytes: 32, NameTemplate: "chalkos-{time}"}, at)
		if err != nil {
			t.Fatal(err)
		}
		key, err := base64.StdEncoding.DecodeString(v.Key)
		if err != nil || len(key) != 32 {
			t.Errorf("key = %d bytes, %v, want 32", len(key), err)
		}
		if v.Name != "chalkos-20261204t093000z" {
			t.Errorf("name = %s", v.Name)
		}
	})
	t.Run("random", func(t *testing.T) {
		v, err := GenerateValue(materials.Material{Type: materials.Random, Bytes: 24}, at)
		if err != nil || len(v.Value) != 24 {
			t.Errorf("value = %d bytes, %v, want 24", len(v.Value), err)
		}
	})
}

func TestValueStringRedacts(t *testing.T) {
	ca, err := GenerateValue(materials.Material{Type: materials.X509CA, Subject: &materials.Subject{CommonName: "x"}, Algorithm: "ecdsa-p256", Lifetime: "1y"}, now)
	if err != nil {
		t.Fatal(err)
	}
	named := Value{Name: "k-1", Key: base64.StdEncoding.EncodeToString([]byte("sixteen byte key"))}
	random := Value{Value: []byte("a random value of its own")}
	for _, v := range []Value{ca, named, random} {
		out := fmt.Sprintf("%v %+v %#v %s", v, v, v, v)
		for _, secret := range []string{"PRIVATE KEY", named.Key, string(random.Value)} {
			if strings.Contains(out, secret) {
				t.Errorf("%s holds %q", out, secret)
			}
		}
	}
}

// A CA of a material that asks to be cross-signed can have one CA below it, the cross
// certificate; another issues leaves alone.
func TestGeneratedPathLength(t *testing.T) {
	for _, crossSign := range []bool{false, true} {
		v, err := GenerateValue(materials.Material{Type: materials.X509CA, Subject: &materials.Subject{CommonName: "k"}, Algorithm: "ecdsa-p256", Lifetime: "1y", CrossSign: crossSign}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		cert, _, err := v.CertKey().Parse()
		if err != nil {
			t.Fatal(err)
		}
		if want := map[bool]int{false: 0, true: 1}[crossSign]; cert.MaxPathLen != want || (want == 0) != cert.MaxPathLenZero {
			t.Errorf("crossSign %t: path length %d (zero %t), want %d", crossSign, cert.MaxPathLen, cert.MaxPathLenZero, want)
		}
	}
}

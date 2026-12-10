package chalkctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/chalkos-dev/chalkos/pkg/chalkctl/flavor"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets"
	"github.com/chalkos-dev/chalkos/pkg/clustersecrets/secretstest"
)

// only returns the identities given, as the age keys a reader of the secrets file holds.
func only(ids ...age.Identity) func() ([]age.Identity, error) {
	return func() ([]age.Identity, error) { return ids, nil }
}

// TestSecretsEncryptedToTheRecipientsInside encrypts changed secrets to the recipients the file
// records, not the public half's, and --recipient replaces them.
func TestSecretsEncryptedToTheRecipientsInside(t *testing.T) {
	ta := newTestApp(t)
	id, _ := age.GenerateX25519Identity()
	other, _ := age.GenerateX25519Identity()
	writeFile(t, filepath.Join(ta.dir, ".config", "sops", "age", "keys.txt"), id.String()+"\n"+other.String()+"\n")
	dir := filepath.Join(ta.dir, "cluster")
	os.Mkdir(dir, 0o755)
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--recipient", id.Recipient().String(), "--out", dir}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "lab.age")
	before, _ := os.ReadFile(path)
	generated, err := clustersecrets.Read(before, only(id))
	if err != nil || !slices.Equal(generated.Recipients, []string{id.Recipient().String()}) {
		t.Fatalf("the secrets file records the recipients %v, %v", generated.Recipients, err)
	}
	publicPath := filepath.Join(dir, "lab.pub.json")
	pubData, _ := os.ReadFile(publicPath)
	if strings.Contains(string(pubData), "recipients") {
		t.Errorf("lab.pub.json records recipients:\n%s", pubData)
	}
	// Anyone who can write lab.pub.json cannot add a recipient of theirs.
	writeFile(t, publicPath, strings.Replace(string(pubData), "{", `{"recipients": ["`+other.Recipient().String()+`"],`, 1))

	ta.stdout.Reset()
	f, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{})
	if err != nil {
		t.Fatal(err)
	}
	changed := f.secrets
	if err := changed.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetCA}, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := ta.writeSecretsFile(f, changed); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	read, err := clustersecrets.Read(after, only(id))
	if err != nil || !read.Rotating() {
		t.Fatalf("the changed file does not decrypt to the change: %v", err)
	}
	if prev, _ := os.ReadFile(path + ".prev"); !bytes.Equal(prev, before) {
		t.Error("lab.age.prev is not the previous file")
	}
	if _, err := clustersecrets.Read(after, only(other)); err == nil {
		t.Error("a recipient from lab.pub.json decrypts the changed file")
	}
	if !strings.Contains(ta.stdout.String(), id.Recipient().String()) {
		t.Errorf("the write does not name the recipients: %q", ta.stdout.String())
	}

	// --recipient replaces the recipients, inside the file too.
	f, err = ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{recipients: []string{other.Recipient().String()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ta.writeSecretsFile(f, f.secrets); err != nil {
		t.Fatal(err)
	}
	after, _ = os.ReadFile(path)
	if _, err := clustersecrets.Read(after, only(id)); err == nil {
		t.Error("a replaced recipient still decrypts")
	}
	read, err = clustersecrets.Read(after, only(other))
	if err != nil || !slices.Equal(read.Recipients, []string{other.Recipient().String()}) {
		t.Errorf("the new recipient: %v, recorded %v", err, read.Recipients)
	}
}

// TestSecretsKeepTheirFormat checks that an armored file stays armored and a plaintext one
// plaintext.
func TestSecretsKeepTheirFormat(t *testing.T) {
	ta := newTestApp(t)
	id, _ := age.GenerateX25519Identity()
	writeFile(t, filepath.Join(ta.dir, ".config", "sops", "age", "keys.txt"), id.String()+"\n")
	secrets := ta.secrets
	secrets.Recipients = []string{id.Recipient().String()}
	armored, err := secrets.EncodeAs(clustersecrets.FormatArmoredAge, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(ta.dir, "armored")
	writeFile(t, filepath.Join(dir, "secrets.age"), string(armored))
	for _, path := range []string{filepath.Join(dir, "secrets.age"), filepath.Join(ta.dir, "secrets.json")} {
		f, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{})
		if err != nil {
			t.Fatal(err)
		}
		want := f.format
		if err := ta.writeSecretsFile(f, f.secrets); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(path)
		if got, _ := clustersecrets.DetectFormat(data); got != want {
			t.Errorf("%s: written as %d, read as %d", path, got, want)
		}
	}
}

// TestChangedSecretsNeedTheirRecipients checks that an encrypted file that records no recipients
// is not changed, whatever the public half records, and that standard input needs --out.
func TestChangedSecretsNeedTheirRecipients(t *testing.T) {
	ta := newTestApp(t)
	id, _ := age.GenerateX25519Identity()
	writeFile(t, filepath.Join(ta.dir, ".config", "sops", "age", "keys.txt"), id.String()+"\n")
	encrypted, _ := ta.secrets.Encrypt(id.Recipient())
	path := filepath.Join(ta.dir, "enc", "secrets.age")
	writeFile(t, path, string(encrypted))
	public, _ := json.Marshal(map[string]any{"version": clustersecrets.Version, "cluster": "lab", "ca": ta.secrets.Public().CA, "recipients": []string{id.Recipient().String()}})
	writeFile(t, filepath.Join(ta.dir, "enc", "lab.pub.json"), string(public))
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{}); err == nil || !strings.Contains(err.Error(), "--recipient") {
		t.Errorf("err = %v, want a refusal naming --recipient", err)
	}
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: "-"}, changeFlags{}); err == nil || !strings.Contains(err.Error(), "--out") {
		t.Errorf("err = %v, want a refusal naming --out", err)
	}
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{recipients: []string{"AGE-SECRET-KEY-1QQQ"}}); err == nil || strings.Contains(err.Error(), "AGE-SECRET") {
		t.Errorf("err = %v, want a refusal that does not echo the key", err)
	}
}

// TestPlaintextSecretsEncryptedOnlyOnRequest encrypts a plaintext secrets file only into a new .age
// file, and never writes a .age file in plaintext.
func TestPlaintextSecretsEncryptedOnlyOnRequest(t *testing.T) {
	ta := newTestApp(t)
	id, _ := age.GenerateX25519Identity()
	path := filepath.Join(ta.dir, "secrets.json")
	recipient := []string{id.Recipient().String()}
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{recipients: recipient}); err == nil || !strings.Contains(err.Error(), ".age") {
		t.Errorf("--recipient on a plaintext file in place: %v, want a refusal naming .age", err)
	}
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{recipients: recipient, out: filepath.Join(ta.dir, "new.json")}); err == nil {
		t.Error("--recipient on a plaintext file written to a .json file is accepted")
	}
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{out: filepath.Join(ta.dir, "plain.age")}); err == nil || !strings.Contains(err.Error(), "--recipient") {
		t.Errorf("a plaintext file to a .age file without recipients: %v, want a refusal naming --recipient", err)
	}

	out := filepath.Join(ta.dir, "secrets.age")
	f, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{recipients: recipient, out: out})
	if err != nil {
		t.Fatal(err)
	}
	if err := ta.writeSecretsFile(f, f.secrets); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(out)
	if format, _ := clustersecrets.DetectFormat(data); format != clustersecrets.FormatAge {
		t.Fatalf("%s is written as format %d", out, format)
	}
	if read, err := clustersecrets.Read(data, only(id)); err != nil || !slices.Equal(read.Recipients, []string(recipient)) {
		t.Errorf("%s: %v, recipients %v", out, err, read.Recipients)
	}
	if !strings.Contains(ta.stdout.String(), "encrypted") {
		t.Errorf("nothing says the secrets file is encrypted from now on: %q", ta.stdout.String())
	}
}

// TestSecretsRefuseAnotherPublicFile checks that the secrets file is not changed in place beside
// a lab.pub.json of a cluster CA it does not hold, or of another cluster, and is beside one of a
// cluster CA it accepts.
func TestSecretsRefuseAnotherPublicFile(t *testing.T) {
	ta := newTestApp(t)
	path := filepath.Join(ta.dir, "secrets.json")
	publicPath := filepath.Join(ta.dir, "lab.pub.json")
	other, _ := clustersecrets.Generate("lab", "", time.Now())
	otherPublic, _ := encodePublic(other)
	writeFile(t, publicPath, string(otherPublic))
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{}); err == nil || !strings.Contains(err.Error(), "lab.pub.json holds a cluster CA") {
		t.Errorf("another lab.pub.json: %v, want a refusal naming it", err)
	}
	edge, _ := clustersecrets.Generate("edge", "", time.Now())
	edgePublic, _ := encodePublic(edge)
	writeFile(t, publicPath, string(edgePublic))
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{}); err == nil || !strings.Contains(err.Error(), "is the public half of cluster edge, not of lab") {
		t.Errorf("edge's public half: %v, want a refusal naming its cluster", err)
	}
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{out: filepath.Join(ta.dir, "new.json")}); err != nil {
		t.Errorf("--out leaves lab.pub.json alone, yet: %v", err)
	}

	// After the switch of a cluster CA rotation written with --out, lab.pub.json still holds the
	// old cluster CA, which the secrets accept.
	public, _ := encodePublic(ta.secrets)
	writeFile(t, publicPath, string(public))
	rotated := ta.secrets
	if err := rotated.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: clustersecrets.TargetCA}, secretstest.Declarations(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := rotated.RecordApplied(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := rotated.SwitchRotation(); err != nil {
		t.Fatal(err)
	}
	data, _ := rotated.Encode()
	writeFile(t, path, string(data))
	if _, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{}); err != nil {
		t.Errorf("a lab.pub.json of the accepted cluster CA: %v", err)
	}
}

// openUnlocked is openSecrets with the lock released at once, for tests that open one secrets
// file several times in turn.
func (ta *testApp) openUnlocked(ctx context.Context, s flavor.SecretsFlags, c changeFlags) (*secretsFile, error) {
	f, err := ta.openSecrets(ctx, s, c)
	if err == nil {
		f.Close()
	}
	return f, err
}

// TestGenSecretsToStandardOutput writes the secrets file to standard output with --out - and its
// public half to --public-out.
func TestGenSecretsToStandardOutput(t *testing.T) {
	ta := newTestApp(t)
	id, _ := age.GenerateX25519Identity()
	if got := ta.execute(context.Background(), "gen", "secrets", "--cluster", "lab", "--recipient", id.Recipient().String(), "--out", "-"); got != 2 || ta.stdout.Len() != 0 || !strings.Contains(ta.stderr.String(), "--public-out") {
		t.Errorf("gen secrets --out - without --public-out exits with %d, stdout %q, stderr %q", got, ta.stdout, ta.stderr)
	}
	ta.stderr.Reset()
	public := filepath.Join(ta.dir, "age.pub.json")
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--recipient", id.Recipient().String(), "--out", "-", "--public-out", public}); err != nil {
		t.Fatal(err)
	}
	secrets, err := clustersecrets.Read(ta.stdout.Bytes(), only(id))
	if err != nil || !slices.Equal(secrets.Recipients, []string{id.Recipient().String()}) {
		t.Errorf("standard output holds secrets of the recipients %v, %v", secrets.Recipients, err)
	}
	if !strings.Contains(ta.stderr.String(), "encrypted the secrets to "+id.Recipient().String()) || !strings.Contains(ta.stderr.String(), "wrote "+public) {
		t.Errorf("stderr = %q", ta.stderr)
	}
	data, err := os.ReadFile(public)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := clustersecrets.ReadPublic(data); err != nil || p.CA[0] != secrets.CA.Current.Certificate {
		t.Errorf("%s holds %+v, %v; want the public half of the secrets on standard output", public, p, err)
	}
	ta.stdout.Reset()
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--plaintext", "--out", "-", "--public-out", public}); err == nil || ta.stdout.Len() != 0 {
		t.Errorf("gen secrets over an existing public half: %v, stdout %q", err, ta.stdout)
	}
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--plaintext", "--out", "-", "--public-out", filepath.Join(ta.dir, "plain.pub.json")}); err != nil {
		t.Fatal(err)
	}
	if format, err := clustersecrets.DetectFormat(ta.stdout.Bytes()); err != nil || format != clustersecrets.FormatJSON {
		t.Errorf("plaintext secrets on standard output: %v, %v", format, err)
	}
	if _, err := os.Stat(filepath.Join(ta.dir, "-")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("gen secrets --out - wrote a file: %v", err)
	}
}

// TestGenSecretsPublicOut writes the public half to --public-out, readable by everyone, and refuses
// a missing directory before it writes any secret.
func TestGenSecretsPublicOut(t *testing.T) {
	ta := newTestApp(t)
	out := filepath.Join(ta.dir, "out")
	os.Mkdir(out, 0o700)
	missing := filepath.Join(ta.dir, "missing", "secrets.pub.json")
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--plaintext", "--out", out, "--public-out", missing}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("gen secrets with --public-out in a missing directory = %v", err)
	}
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--plaintext", "--out", "-", "--public-out", missing}); err == nil || ta.stdout.Len() != 0 {
		t.Errorf("gen secrets --out - with --public-out in a missing directory = %v, stdout %q", err, ta.stdout)
	}
	if entries, _ := os.ReadDir(out); len(entries) != 0 {
		t.Errorf("a refused gen secrets wrote %v", entries)
	}
	public := filepath.Join(ta.dir, "public.json")
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--plaintext", "--out", out, "--public-out", public}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(public)
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("%s: %v, %v; want mode 0644", public, info, err)
	}
	if _, err := os.Stat(filepath.Join(out, "lab.pub.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("lab.pub.json was written beside the secrets file as well: %v", err)
	}
	data, _ := os.ReadFile(public)
	if _, err := clustersecrets.ReadPublic(data); err != nil {
		t.Errorf("%s: %v", public, err)
	}
}

func TestGenSecretsPlaintext(t *testing.T) {
	ta := newTestApp(t)
	out := filepath.Join(ta.dir, "new")
	os.Mkdir(out, 0o755)
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--plaintext", "--out", out}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.stderr.String(), ".gitignore") {
		t.Errorf("no warning about the unencrypted file: %q", ta.stderr)
	}
	data, err := os.ReadFile(filepath.Join(out, "lab.json"))
	if err != nil {
		t.Fatal(err)
	}
	if s, err := clustersecrets.Read(data, nil); err != nil || s.Cluster != "lab" {
		t.Errorf("the secrets file does not read back as lab's: %v", err)
	}
	if info, _ := os.Stat(filepath.Join(out, "lab.json")); info.Mode().Perm() != 0o600 {
		t.Errorf("lab.json mode = %v", info.Mode())
	}
	var pub clustersecrets.Public
	pubData, _ := os.ReadFile(filepath.Join(out, "lab.pub.json"))
	if err := json.Unmarshal(pubData, &pub); err != nil || pub.Cluster != "lab" || len(pub.CA) != 1 || bytes.Contains(pubData, []byte("PRIVATE")) {
		t.Errorf("lab.pub.json = %s, %v", pubData, err)
	}
	err = ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--plaintext", "--out", out})
	if err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("err = %v, want a refusal to overwrite the secrets", err)
	}
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--out", out}); err == nil {
		t.Error("generated secrets without recipients or --plaintext")
	}
}

func TestGenSecretsAgeAndRecoveryKey(t *testing.T) {
	ta := newTestApp(t)
	id, _ := age.GenerateX25519Identity()
	writeFile(t, filepath.Join(ta.dir, ".config", "sops", "age", "keys.txt"), id.String()+"\n")
	out := filepath.Join(ta.dir, "cluster")
	os.Mkdir(out, 0o755)
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--recipient", id.Recipient().String(), "--out", out}); err != nil {
		t.Fatal(err)
	}
	encrypted, err := os.ReadFile(filepath.Join(out, "lab.age"))
	if err != nil || !bytes.HasPrefix(encrypted, []byte("age-encryption.org/")) {
		t.Fatalf("lab.age = %.20q, %v", encrypted, err)
	}

	// The encrypted file, decrypted with the default identity.
	fleetPath := writeFleet(t, out)
	ta.stdout.Reset()
	if err := ta.run(context.Background(), []string{"recovery-key", "n1", "--secrets", filepath.Join(out, "lab.age"), "--file", fleetPath}); err != nil {
		t.Fatal(err)
	}
	secrets, _ := clustersecrets.Read(encrypted, func() ([]age.Identity, error) { return []age.Identity{id}, nil })
	want, _ := clustersecrets.RecoveryKey(secrets.RecoverySecret, "n1")
	if got := strings.TrimSpace(ta.stdout.String()); got != want {
		t.Errorf("recovery key = %q, want %q", got, want)
	}

	// The same file from standard input, as a secret manager would supply it.
	ta.stdout.Reset()
	ta.stdin = bytes.NewReader(encrypted)
	if err := ta.run(context.Background(), []string{"recovery-key", "n1", "--secrets", "-", "--file", fleetPath}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(ta.stdout.String()); got != want {
		t.Errorf("recovery key from stdin = %q, want %q", got, want)
	}
}

func TestReadInterruptible(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	defer close(release)
	restored := false
	done := make(chan error)
	go func() {
		_, err := readInterruptible(ctx, func() ([]byte, error) { <-release; return []byte("late"), nil }, func() { restored = true })
		done <- err
	}()
	cancel()
	if err := <-done; !errors.Is(err, errInterrupted) || !restored {
		t.Errorf("err = %v, restored = %v, want an interruption that restores the terminal", err, restored)
	}

	got, err := readInterruptible(context.Background(), func() ([]byte, error) { return []byte("pw"), nil }, func() { t.Error("restored after a completed read") })
	if err != nil || string(got) != "pw" {
		t.Errorf("read = %q, %v", got, err)
	}
}

func TestDefaultIdentitiesSkipUnreadable(t *testing.T) {
	ta := newTestApp(t)
	id, _ := age.GenerateX25519Identity()
	writeFile(t, filepath.Join(ta.dir, ".config", "sops", "age", "keys.txt"), id.String()+"\n")
	// An encrypted old-format SSH key without its .pub cannot be used.
	broken := filepath.Join(ta.dir, ".ssh", "id_rsa")
	writeFile(t, broken, "-----BEGIN RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nsecret material\n-----END RSA PRIVATE KEY-----\n")
	ids, err := ta.ageIdentities(context.Background(), nil)
	if err != nil || len(ids) != 1 {
		t.Fatalf("identities = %v, %v, want the age key", ids, err)
	}
	warning := ta.stderr.String()
	if !strings.Contains(warning, broken) || strings.Contains(warning, "secret material") || strings.Count(warning, "\n") != 1 {
		t.Errorf("warning = %q, want one line naming the file", warning)
	}

	// No default identity loads.
	os.Remove(filepath.Join(ta.dir, ".config", "sops", "age", "keys.txt"))
	if _, err := ta.ageIdentities(context.Background(), nil); err == nil {
		t.Error("no error without a usable identity")
	}
	// An identity named on the command line must load.
	if _, err := ta.ageIdentities(context.Background(), []string{broken}); err == nil || !strings.Contains(err.Error(), broken) {
		t.Errorf("err = %v, want the named identity's failure", err)
	}
}

// TestDirectorySyncedAfterWrites syncs a new secrets file's directory, and a failing sync after an
// in-place write is a warning.
func TestDirectorySyncedAfterWrites(t *testing.T) {
	ta := newTestApp(t)
	var synced []string
	failing := false
	defer func(orig func(string) error) { clustersecrets.SyncDir = orig }(clustersecrets.SyncDir)
	clustersecrets.SyncDir = func(dir string) error {
		synced = append(synced, dir)
		if failing {
			return errors.New("sync failed")
		}
		return nil
	}
	outDir := filepath.Join(ta.dir, "out")
	os.Mkdir(outDir, 0o755)
	f, err := ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: filepath.Join(ta.dir, "secrets.json")}, changeFlags{out: filepath.Join(outDir, "secrets.json")})
	if err != nil {
		t.Fatal(err)
	}
	if err := ta.writeSecretsFile(f, f.secrets); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(synced, outDir) {
		t.Errorf("synced %v, not the directory of the new file", synced)
	}

	failing = true
	f, err = ta.openUnlocked(context.Background(), flavor.SecretsFlags{Path: filepath.Join(ta.dir, "secrets.json")}, changeFlags{})
	if err != nil {
		t.Fatal(err)
	}
	changed := f.secrets
	if err := changed.BeginRotation(clustersecrets.Target{Cluster: "lab", Name: "encryptionKey"}, secretstest.Declarations(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := ta.writeSecretsFile(f, changed); err != nil {
		t.Errorf("a failed sync after the rename failed the write: %v", err)
	}
	for _, name := range []string{"secrets.json", "lab.pub.json"} {
		if want := "warning: " + filepath.Join(ta.dir, name) + " is written"; !strings.Contains(ta.stderr.String(), want) {
			t.Errorf("no warning %q: %q", want, ta.stderr.String())
		}
	}
	data, _ := os.ReadFile(filepath.Join(ta.dir, "secrets.json"))
	if read, err := clustersecrets.Read(data, only()); err != nil || !read.Rotating() {
		t.Errorf("the file was not replaced: %v", err)
	}
}

// A command that opens the secrets file from standard input and then loads it reads the same
// secrets both times.
func TestOpenThenLoadSecretsFromStdin(t *testing.T) {
	ta := newTestApp(t)
	data, err := ta.secrets.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ta.stdin = bytes.NewReader(data)
	ctx := context.WithValue(t.Context(), secretSourcesKey{}, &secretSources{ctx: t.Context(), app: ta.app})
	f, err := ta.openSecrets(ctx, flavor.SecretsFlags{Path: "-"}, changeFlags{out: filepath.Join(ta.dir, "out.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	loaded, err := ta.loadSecrets(ctx, flavor.SecretsFlags{Path: "-"})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CA.Current.CertKey() != f.secrets.CA.Current.CertKey() || loaded.CA.Current.CertKey() != ta.secrets.CA.Current.CertKey() {
		t.Error("the secrets loaded after the open differ")
	}
}

// TestVersion4IsRefused refuses a secrets file of version 4 by its name and version, whichever
// command reads it, says what to do, and converts nothing.
func TestVersion4IsRefused(t *testing.T) {
	ta := newTestApp(t)
	path := filepath.Join(t.TempDir(), "secrets.json")
	writeFile(t, path, `{"version": 4, "osCA": {"certificate": ""}, "clusters": {}}`)
	want := "secrets.json is version 4; chalkos reads version 5 only, so generate new secrets with chalkctl gen secrets --cluster <name>"
	if _, err := ta.loadSecrets(context.Background(), flavor.SecretsFlags{Path: path}); err == nil || err.Error() != want {
		t.Errorf("loadSecrets = %v, want %q", err, want)
	}
	if _, err := ta.openSecrets(context.Background(), flavor.SecretsFlags{Path: path}, changeFlags{}); err == nil || err.Error() != want {
		t.Errorf("openSecrets = %v, want %q", err, want)
	}
}

// gen secrets --cluster writes the cluster's file and its public half, named after it, and says
// which cluster CA it made.
func TestGenSecretsWritesTheClustersFile(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "prod", "--plaintext", "--out", dir}); err != nil {
		t.Fatal(err)
	}
	if want := "wrote " + filepath.Join(dir, "prod.json") + ": cluster prod, cluster CA chalkos cluster CA prod "; !strings.Contains(ta.stdout.String(), want) {
		t.Errorf("stdout = %s, want %q", ta.stdout, want)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "prod.json"))
	s, err := clustersecrets.ReadJSON(data)
	if err != nil || s.Cluster != "prod" || s.Flavor != "" {
		t.Fatalf("prod.json: %v, %v", s, err)
	}
	pub, _ := os.ReadFile(filepath.Join(dir, "prod.pub.json"))
	if p, err := clustersecrets.ReadPublic(pub); err != nil || p.Cluster != "prod" {
		t.Errorf("prod.pub.json: %+v, %v", p, err)
	}
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--plaintext", "--out", dir}); err == nil || !strings.Contains(err.Error(), "--cluster") {
		t.Errorf("without --cluster: %v", err)
	}
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "edge", "--flavor", "acmedb", "--plaintext", "--out", dir}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "edge.json"))
	if s, err := clustersecrets.ReadJSON(data); err != nil || s.Flavor != "acmedb" {
		t.Errorf("edge.json of --flavor acmedb: %v, %v", s, err)
	}
}

// gen secrets takes the flavor of the Cluster the cluster files hold, none for the test's lab, and
// refuses another --flavor.
func TestGenSecretsTakesTheClustersFlavor(t *testing.T) {
	ta := newTestApp(t)
	dir := t.TempDir()
	if err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--file", ta.fleetFile, "--plaintext", "--out", dir}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "lab.json"))
	if s, err := clustersecrets.ReadJSON(data); err != nil || s.Cluster != "lab" || s.Flavor != "" {
		t.Errorf("lab.json: %v, %v; want lab of no flavor", s, err)
	}
	err := ta.run(context.Background(), []string{"gen", "secrets", "--cluster", "lab", "--file", ta.fleetFile, "--flavor", "acmedb", "--plaintext", "--out", t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "--flavor acmedb, but the Cluster lab is of no flavor") {
		t.Errorf("another --flavor: %v", err)
	}
}

// A secrets file of another cluster is refused for the Cluster that the command runs on.
func TestSecretsOfAnotherClusterAreRefused(t *testing.T) {
	ta := newTestApp(t)
	other := secretstest.Cluster(t, "other", time.Now())
	data, _ := other.Encode()
	path := filepath.Join(ta.dir, "other.json")
	writeFile(t, path, string(data))
	_, err := ta.loadSecrets(context.Background(), flavor.SecretsFlags{Path: path, Cluster: &flavor.ClusterFlags{File: ta.fleetFile}})
	if err == nil || err.Error() != "the secrets file is cluster other's, not lab's" {
		t.Errorf("err = %v", err)
	}
	if _, err := ta.openSecrets(context.Background(), flavor.SecretsFlags{Path: path, Cluster: &flavor.ClusterFlags{Cluster: "lab"}}, changeFlags{}); err == nil || err.Error() != "the secrets file is cluster other's, not lab's" {
		t.Errorf("openSecrets = %v", err)
	}
}

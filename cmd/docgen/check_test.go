package main

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCheck(t *testing.T) {
	err := check(programs, "testdata/docs")
	if err == nil {
		t.Fatal("check found no bad command")
	}
	want := []string{
		`testdata/docs/guides/bad.md:4: chalkctl instal cp1: chalkctl has no command "instal"`,
		`testdata/docs/guides/bad.md:5: chalkctl config aply: chalkctl config has no command "aply"`,
		`testdata/docs/guides/bad.md:6: chalkctl install cp1 --fingerprnt 00ff: chalkctl install has no flag --fingerprnt`,
		`testdata/docs/guides/bad.md:7: chalklab create --lab: --lab of chalklab create needs a value`,
		`testdata/docs/guides/bad.md:8: chalkctl install cp1 -insecure: chalkctl install has no flag -insecure; long flags start with --`,
		`testdata/docs/guides/bad.md:9: chalkctl logs cp1 -x: chalkctl logs has no flag -x`,
		`testdata/docs/guides/bad.md:10: chalklab destroy --force: chalklab destroy has no flag --force`,
		`testdata/docs/guides/bad.md:11: chalkctl recovery-ky w1: chalkctl has no command "recovery-ky"`,
		`testdata/docs/guides/bad.md:12: chalkctl statsu cp1: chalkctl has no command "statsu"`,
		`testdata/docs/guides/bad.md:13: chalkctl rebot w1: chalkctl has no command "rebot"`,
		`testdata/docs/guides/bad.md:14: chalkctl disks w1 --bogus: chalkctl disks has no flag --bogus`,
		`testdata/docs/guides/bad.md:15: chalklab strat: chalklab has no command "strat"`,
		`testdata/docs/guides/bad.md:16: chalkctl logs cp1 --unti chalkd.service: chalkctl logs has no flag --unti`,
		`testdata/docs/guides/bad.md:17: chalkctl logs cp1 -hx: chalkctl logs has no flag -x`,
		`testdata/docs/guides/bad.md:18: chalkctl install <node> --fingerprnt <fp>: chalkctl install has no flag --fingerprnt`,
		`testdata/docs/guides/bad.md:19: chalkctl instal <node>: chalkctl has no command "instal"`,
		`testdata/docs/guides/bad.md:23: chalkctl status cp1 --bogus: chalkctl status has no flag --bogus`,
		`testdata/docs/guides/bad.md:24: chalkctl install cp1 --fingerprnt 00ff: chalkctl install has no flag --fingerprnt`,
		`testdata/docs/guides/bad.md:29: chalkctl bogus: chalkctl has no command "bogus"`,
		`testdata/docs/guides/bad.md:33: chalkctl statuss cp1: chalkctl has no command "statuss"`,
		`testdata/docs/guides/bad.md:34: chalkctl instal cp1: chalkctl has no command "instal"`,
		`testdata/docs/guides/bad.md:35: chalklab creat: chalklab has no command "creat"`,
		`testdata/docs/guides/bad.md:36: chalkctl rebot w1: chalkctl has no command "rebot"`,
		`testdata/docs/guides/bad.md:37: chalkctl logs cp1 --bogus: chalkctl logs has no flag --bogus`,
		`testdata/docs/guides/bad.md:38: chalkctl statsu cp1: chalkctl has no command "statsu"`,
		`testdata/docs/guides/bad.md:39: chalklab statsu: chalklab has no command "statsu"`,
		`testdata/docs/guides/bad.md:40: chalkctl disk w1: chalkctl has no command "disk"`,
		`testdata/docs/guides/bad.md:41: chalkctl staus cp1: chalkctl has no command "staus"`,
		`testdata/docs/guides/bad.md:42: chalkctl recovery-ky w2: chalkctl has no command "recovery-ky"`,
		`testdata/docs/guides/bad.md:46: chalkctl install cp1 --fingerprnt 00ff: chalkctl install has no flag --fingerprnt`,
		`testdata/docs/guides/bad.md:47: chalkbuild sign --keys db.key in out: chalkbuild sign has no flag --keys`,
		`testdata/docs/guides/bad.md:48: chalkcfg get --outptu json: chalkcfg get has no flag --outptu`,
		`testdata/docs/guides/bad.md:52: chalkctl status cp1 --secrets=secrets.age: chalkctl status runs with a client file; pass --secrets only to a command that needs the secrets file`,
		`testdata/docs/guides/bad.md:53: chalkctl node diag w1 --secrets secrets.age: chalkctl node diag runs with a client file; pass --secrets only to a command that needs the secrets file`,
		`testdata/docs/guides/bad.md:54: chalkctl disks w1 --secrets=secrets.age: chalkctl disks runs with a client file; pass --secrets only to a command that needs the secrets file`,
	}
	got := strings.Split(err.Error(), "\n")[1:]
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The good page's commands are all found, so the check passing them means they were checked.
func TestInvocationsOfTheGoodPage(t *testing.T) {
	blocks, err := codeBlocks("testdata/docs/index.md", shellLanguages...)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, b := range blocks {
		for _, inv := range invocations(b) {
			got = append(got, strings.Join(inv.args, " "))
		}
	}
	want := []string{
		"chalkctl install cp1 --fingerprint 00ff --image ./image",
		"chalkctl gen secrets --plaintext",
		"chalkctl status cp1 --client=client.json",
		"chalklab create --lab lab.yaml --guest-forward 10.0.2.100:5000=127.0.0.1:5000",
		"chalkctl logs cp1 --follow --unit chalkd.service",
		"chalklab console cp1 --follow=false",
		"chalkctl config apply --help",
		"chalkctl upgrade --max-unavailable N",
		"chalkctl run acmedb rebalance --max-moves 10",
		"chalkctl recovery-key w1",
		"chalkctl recovery-key w2 --file $(pwd)",
		"chalkctl status cp1 --client client.json",
		"chalklab create --lab lab.yaml",
		"chalkctl status cp2",
		"chalkctl status cp3",
		"chalkctl status cp4",
		"chalkctl status cp5",
		"chalkctl status cp6",
		"chalkctl status cp7 --file $(…)",
		"chalkctl logs cp1 --unit chalkd.service",
		"chalkctl logs cp1 --follow",
		"chalkctl logs cp1 --follow -h",
		"chalkctl install <node> --fingerprint <fp> --image <image.raw>",
		"chalkctl status cp17",
		"chalklab status",
		"chalkctl install cp1 --fingerprint 00ff",
		"chalkctl completion bash",
		"chalkctl node reboot w1",
		"chalkctl status cp8",
		"chalkctl status cp9",
		"chalklab status",
		"chalkctl status cp10",
		"chalkctl status cp11",
		"chalkctl status cp12",
		"chalkctl status cp13",
		"chalkctl status cp14",
		"chalkctl status cp15",
		"chalkctl recovery-key w3",
		"chalkctl status cp16",
		"chalkcfg get Rack rack -o json",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("invocations:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if err := check(programs, "testdata/docs/index.md"); err != nil {
		t.Errorf("the good page fails the check: %v", err)
	}
}

// Short flags combine as pflag combines them: booleans in a row, a flag with a value last, its
// value the rest of the word or the next word.
func TestCombinedShortFlags(t *testing.T) {
	newRoot := func() *cobra.Command {
		root := &cobra.Command{Use: "chalkctl"}
		cmd := &cobra.Command{Use: "logs", Run: func(*cobra.Command, []string) {}}
		cmd.Flags().BoolP("follow", "f", false, "")
		cmd.Flags().StringP("unit", "u", "", "")
		root.AddCommand(cmd)
		return root
	}
	for args, want := range map[string]string{
		"chalkctl logs -fh":           "",
		"chalkctl logs -fuchalkd":     "",
		"chalkctl logs -fu chalkd":    "",
		"chalkctl logs -f=false -u x": "",
		"chalkctl logs -fu":           "-u of chalkctl logs needs a value",
		"chalkctl logs -fx":           "chalkctl logs has no flag -x",
		"chalkctl logs -unit x":       "chalkctl logs has no flag -unit; long flags start with --",
	} {
		err := checkInvocation([]*cobra.Command{newRoot()}, strings.Fields(args))
		if got := ""; err != nil {
			got = err.Error()
			if got != want {
				t.Errorf("%s: %q, want %q", args, got, want)
			}
		} else if want != "" {
			t.Errorf("%s passes, want %q", args, want)
		}
	}
}

// The commands that need the secrets file, and disks of a machine in maintenance mode, take
// --secrets.
func TestSecretsOutsideReaderCommands(t *testing.T) {
	for _, args := range []string{
		"chalkctl config apply w1 --secrets=secrets.age",
		"chalkctl install w1 --fingerprint=00ff --secrets secrets.age",
		"chalkctl disks --address=10.0.0.5 --fingerprint=00ff --secrets=secrets.age",
		"chalkctl status w1",
	} {
		if err := checkInvocation(programs(), strings.Fields(args)); err != nil {
			t.Errorf("%s: %v", args, err)
		}
	}
}

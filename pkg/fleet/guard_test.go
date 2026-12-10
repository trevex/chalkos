package fleet

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripGuard(t *testing.T) {
	for _, tc := range []struct {
		name, in, want, err string
		guarded             bool
	}{
		{name: "none", in: "kind: A\n", want: "kind: A\n"},
		{name: "blanked in place", in: "%CHALKOS 1\n---\nkind: A\n", want: "\n---\nkind: A\n", guarded: true},
		{name: "after comments", in: "# lab\n\n%CHALKOS 1\n--- # first\nkind: A\n", want: "# lab\n\n\n--- # first\nkind: A\n", guarded: true},
		{name: "carriage returns", in: "%CHALKOS 1\r\n---\r\nkind: A\r\n", want: "\r\n---\r\nkind: A\r\n", guarded: true},
		{name: "newer", in: "%CHALKOS 2\n---\n", err: "%CHALKOS 2 is a newer format than this chalkctl reads (1); update chalkctl"},
		{name: "no version", in: "%CHALKOS\n---\n", err: "%CHALKOS names the format version of the cluster files, as in %CHALKOS 1"},
		{name: "bad version", in: "%CHALKOS v1\n---\n", err: "%CHALKOS v1: the format version is a positive integer, as in %CHALKOS 1"},
		{name: "not followed", in: "%CHALKOS 1\nkind: A\n", err: "line 1: %CHALKOS must be followed by ---"},
		{name: "at the end", in: "# x\n%CHALKOS 1\n", err: "line 2: %CHALKOS must be followed by ---"},
		{name: "midstream", in: "kind: A\n---\n%CHALKOS 1\n---\nkind: B\n", err: "line 3: %CHALKOS belongs at the top of a cluster file; kubectl would apply the documents above it"},
		{name: "twice", in: "%CHALKOS 1\n---\nkind: A\n%CHALKOS 1\n", err: "line 4: %CHALKOS belongs at the top of a cluster file; kubectl would apply the documents above it"},
		{name: "another directive", in: "%CHALKOSX 1\n", want: "%CHALKOSX 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, guarded, err := StripGuard([]byte(tc.in))
			if tc.err != "" {
				if err == nil || err.Error() != tc.err {
					t.Fatalf("err %v, want %s", err, tc.err)
				}
				return
			}
			if err != nil || string(got) != tc.want || guarded != tc.guarded {
				t.Fatalf("got %q, %v, %v; want %q, %v", got, guarded, err, tc.want, tc.guarded)
			}
		})
	}
}

// A guarded cluster file loads, and its parse errors keep the file's line numbers.
func TestLoadStripsTheGuard(t *testing.T) {
	dir := smallest(t)
	write(t, dir, "chalkos.yaml", Guard+"\n---\n"+smallestCluster)
	if _, err := Load(context.Background(), filepath.Join(dir, "chalkos.yaml"), Options{}); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "chalkos.yaml", Guard+"\n---\nkind: [\n")
	_, err := Load(context.Background(), filepath.Join(dir, "chalkos.yaml"), Options{})
	// The parser reports the end of the flow sequence, line 4 of the file with its guard.
	if err == nil || !strings.Contains(err.Error(), "L4.") {
		t.Fatalf("err %v, want one at line 4", err)
	}
	write(t, dir, "chalkos.yaml", "%CHALKOS 2\n---\n"+smallestCluster)
	path := filepath.Join(dir, "chalkos.yaml")
	if _, err := Load(context.Background(), path, Options{}); err == nil || err.Error() != path+": %CHALKOS 2 is a newer format than this chalkctl reads (1); update chalkctl" {
		t.Fatalf("err %v", err)
	}
}

// A config file that files names refuses the guard: it marks cluster files.
func TestConfigFileRefusesTheGuard(t *testing.T) {
	dir := smallest(t)
	write(t, dir, "cluster/c.yaml", Guard+"\n---\n"+host)
	docs, err := Load(context.Background(), filepath.Join(dir, "chalkos.yaml"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := docs.Cluster("cluster")
	_, err = c.Node("cp1")
	if want := "node cp1: cluster/c.yaml starts with %CHALKOS, which marks cluster files; files names config files"; err == nil || err.Error() != want {
		t.Fatalf("err %v, want %s", err, want)
	}
}

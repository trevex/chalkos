package golden

import "testing"

// Diff shows the changed lines with three lines of context, and "..." for the lines between.
func TestDiff(t *testing.T) {
	want := "a\nb\nc\nd\ne\nf\ng\nh\ni\n"
	got := "a\nb\nc\nd\ne\nF\ng\nh\ni\nj\n"
	if d, w := Diff(want, got), "...\n c\n d\n e\n-f\n+F\n g\n h\n i\n+j\n"; d != w {
		t.Errorf("Diff:\n%s\nwant:\n%s", d, w)
	}
	if d, w := Diff("1\n2\n3\n4\n5\n6\n7\n8\n9\n", "0\n1\n2\n3\n4\n5\n6\n7\n8\n9\n"), "+0\n 1\n 2\n 3\n...\n"; d != w {
		t.Errorf("Diff:\n%s\nwant:\n%s", d, w)
	}
	if Diff(want, want) != "" {
		t.Error("a text differs from itself")
	}
}

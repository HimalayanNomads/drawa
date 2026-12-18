package share

import (
	"strings"
	"testing"
)

func TestApplyPatch(t *testing.T) {
	base := "one\ntwo\nthree\nfour\nfive\n"
	for _, c := range []struct {
		name, original, diff, want string
	}{
		{"replace", base, "@@ -2,3 +2,3 @@\n two\n-three\n+THREE\n four\n", "one\ntwo\nTHREE\nfour\nfive\n"},
		{"with headers", base, "diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n@@ -1,2 +1,3 @@\n one\n+one and a half\n two\n", "one\none and a half\ntwo\nthree\nfour\nfive\n"},
		{"miscounted header drifts", base, "@@ -1,3 +1,3 @@\n four\n-five\n+FIVE\n", "one\ntwo\nthree\nfour\nFIVE\n"},
		{"two hunks", base, "@@ -1,2 +1,2 @@\n-one\n+ONE\n two\n@@ -4,2 +4,2 @@\n four\n-five\n+FIVE\n", "ONE\ntwo\nthree\nfour\nFIVE\n"},
		{"new file", "", "--- /dev/null\n+++ b/n\n@@ -0,0 +1,2 @@\n+a\n+b\n", "a\nb\n"},
		{"drop final newline", "a\nb\n", "@@ -1,2 +1,2 @@\n a\n-b\n+c\n\\ No newline at end of file\n", "a\nc"},
		{"add final newline", "a\nb", "@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+b\n", "a\nb\n"},
		{"trailing whitespace in context", "x  \ny\n", "@@ -1,2 +1,2 @@\n x\n-y\n+z\n", "x  \nz\n"},
		{"blank context line stripped", "a\n\nb\n", "@@ -1,3 +1,3 @@\n a\n\n-b\n+c\n", "a\n\nc\n"},
		{"removed line looks like a header", "-- x\ny\n", "@@ -1,2 +1,1 @@\n--- x\n y\n", "y\n"},
		{"crlf diff", "a\nb\n", "@@ -1,2 +1,2 @@\r\n a\r\n-b\r\n+c\r\n", "a\nc\n"},
	} {
		got, err := ApplyPatch(c.original, c.diff)
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}

func TestApplyPatchRefuses(t *testing.T) {
	base := "one\ntwo\nthree\n"
	for name, diff := range map[string]string{
		"context that isn't there": "@@ -1,2 +1,2 @@\n one\n-TWO\n+2\n",
		"not a diff":               "please replace two with 2",
		"two files":                "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-one\n+1\n--- a/y\n+++ b/y\n@@ -1 +1 @@\n-a\n+b\n",
	} {
		if got, err := ApplyPatch(base, diff); err == nil {
			t.Errorf("%s: applied, got %q", name, got)
		}
	}
	if _, err := ApplyPatch(base, "@@ -1,2 +1,2 @@\n one\n-TWO\n+2\n"); err == nil || !strings.Contains(err.Error(), "read it again") {
		t.Errorf("mismatch message: %v", err)
	}
}

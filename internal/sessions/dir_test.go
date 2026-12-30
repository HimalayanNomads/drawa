package sessions

import (
	"os"
	"path/filepath"
	"testing"
)

// A card that works in another folder has its transcript under that folder's name.
func TestLoadFindsTranscriptsElsewhere(t *testing.T) {
	withTempSessions(t)
	other := t.TempDir()
	f, _ := os.Create(filepath.Join(other, "s2.jsonl"))
	writeLine(f, "user", "hi")
	f.Close()
	if got := Load("s2", ""); len(got) != 0 {
		t.Fatalf("found before it's known: %v", got)
	}
	Elsewhere = func() []string { return []string{other} }
	defer func() { Elsewhere = nil }()
	if got := Load("s2", ""); len(got) != 1 {
		t.Fatalf("messages: %v", got)
	}
}

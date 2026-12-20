package update

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v0.2.0", "v0.1.0", true},
		{"v0.1.0", "v0.2.0", false},
		{"v0.1.0", "v0.1.0", false},
		{"v0.10.0", "v0.9.0", true}, // component-wise, not lexicographic
		{"v1.0.0", "v0.99.99", true},
		{"v1.2.3", "dev", true}, // any real tag beats the dev sentinel
	}
	for _, c := range cases {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestResolveTag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/HimalayanNomads/drawa/releases/latest" {
			http.Redirect(w, r, "/HimalayanNomads/drawa/releases/tag/v1.2.3", http.StatusFound)
			return
		}
	}))
	defer srv.Close()

	tag, url, err := resolveTag(srv.URL + "/HimalayanNomads/drawa/releases/latest")
	if err != nil {
		t.Fatal(err)
	}
	if tag != "v1.2.3" {
		t.Errorf("tag = %q, want v1.2.3", tag)
	}
	if url == "" {
		t.Error("url is empty")
	}
}

func TestResolveTagNoRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	if _, _, err := resolveTag(srv.URL + "/x/releases/latest"); err == nil {
		t.Error("want an error when there's no release to redirect to")
	}
}

func TestFetchNotes(t *testing.T) {
	body := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(body))
	}))
	defer srv.Close()

	body = `{"tag_name":"v1.2.3","body":"  ## Fixes\n- one\n  "}`
	if n, err := fetchNotes(srv.URL); err != nil || n != "## Fixes\n- one" {
		t.Errorf("fetchNotes = %q, %v", n, err)
	}
	body = `{"body":"` + strings.Repeat("é", maxNotes) + `"}` // 2 bytes each, so the cap lands mid-rune half the time
	n, err := fetchNotes(srv.URL)
	if err != nil || len(n) > maxNotes+10 || !utf8.ValidString(n) || !strings.HasSuffix(n, "…") {
		t.Errorf("capped notes: len %d, valid %v, err %v", len(n), utf8.ValidString(n), err)
	}
	body = `not json`
	if _, err := fetchNotes(srv.URL); err == nil {
		t.Error("want an error for a body that isn't JSON")
	}
}

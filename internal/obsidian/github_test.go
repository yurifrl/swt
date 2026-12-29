package obsidian

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yurifrl/swt/internal/core"
)

func testGitHub(t *testing.T, h http.HandlerFunc) *GitHub {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	g, err := NewGitHub(srv.URL, "owner/Vault", "_Meta/Raw/Soundcore", "token", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGitHubCreatesOnceAndKeepsExistingNotes(t *testing.T) {
	files := map[string][]byte{}
	g := testGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/repos/owner/Vault/contents/_Meta/Raw/Soundcore/Soundcore "
		if r.Header.Get("Authorization") != "Bearer token" || !strings.HasPrefix(r.URL.Path, prefix) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		switch r.Method {
		case http.MethodPut:
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["sha"] != "" || body["message"] == "" {
				t.Error("expected a create without sha")
			}
			if _, ok := files[r.URL.Path]; ok {
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
			files[r.URL.Path], _ = base64.StdEncoding.DecodeString(body["content"])
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			if r.Header.Get("Accept") != "application/vnd.github.raw+json" {
				t.Error("expected the raw note")
			}
			w.Write(files[r.URL.Path])
		}
	})

	for range 2 { // the second delivery follows a lost response
		if err := g.Publish(t.Context(), testJob()); err != nil {
			t.Fatal(err)
		}
	}
	if len(files) != 1 {
		t.Fatalf("expected one note, got %d", len(files))
	}
	for p, doc := range files {
		if !strings.Contains(string(doc), "Olá, mundo!") {
			t.Error("note lost its transcript")
		}
		files[p] = []byte("someone else's note")
	}
	if err := g.Publish(t.Context(), testJob()); err == nil || !strings.Contains(err.Error(), "occupied") {
		t.Errorf("expected the other note to be kept, got %v", err)
	}
}

func TestGitHubReportsOtherRejectionsAndOutages(t *testing.T) {
	g := testGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, "no such note")
	})
	if err := g.Publish(t.Context(), testJob()); err == nil || errors.Is(err, core.ErrVaultOffline) {
		t.Errorf("expected the 422, got %v", err)
	}

	down, err := NewGitHub("http://127.0.0.1:1", "owner/Vault", "Notes", "token", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if err := down.Publish(t.Context(), testJob()); !errors.Is(err, core.ErrVaultOffline) {
		t.Errorf("expected offline, got %v", err)
	}
}

func TestGitHubReadyNeedsWriteAccessAndCaches(t *testing.T) {
	push, calls := false, 0
	g := testGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(map[string]any{"permissions": map[string]bool{"push": push}})
	})
	if g.Ready(t.Context()) {
		t.Error("ready without write access")
	}
	push = true
	first := g.Ready(t.Context())
	second := g.Ready(t.Context())
	if !first || !second || calls != 2 {
		t.Errorf("expected one cached success, calls=%d", calls)
	}
}

func TestNewGitHubRejectsBadSettings(t *testing.T) {
	for _, tc := range [][3]string{
		{"owner", "Notes", "token"}, {"owner/..", "Notes", "token"}, {"a/b/c", "Notes", "token"},
		{"owner/Vault", "../out", "token"}, {"owner/Vault", "Notes", ""},
	} {
		if _, err := NewGitHub("https://api.github.com", tc[0], tc[1], tc[2], time.UTC); err == nil {
			t.Errorf("accepted %q", tc)
		}
	}
}

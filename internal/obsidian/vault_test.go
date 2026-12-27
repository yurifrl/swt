package obsidian

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yurifrl/swt/internal/core"
)

func testJob() core.Job {
	return core.Job{
		Recording: core.Recording{ID: "a1", Title: "A meeting /../ \"quotes\"\n---\nstatus: fake", Created: 1_800_000_000, DurationMS: 91000},
		Text:      "Olá, mundo!\n\nAnother paragraph.", Model: "local/cohere/transcribe-2-nano",
	}
}

func TestReadyChecksAuthenticationWithoutOpeningNotes(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
		want bool
	}{
		{"authenticated", 200, `{"authenticated":true,"status":"OK"}`, true},
		{"wrong key", 200, `{"authenticated":false}`, false},
		{"missing field", 200, `{"status":"OK"}`, false},
		{"proxy page", 200, "<html>offline</html>", false},
		{"unavailable", 503, `{"authenticated":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/" ||
					r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("Accept") != "application/json" {
					t.Error("expected authenticated GET at the plugin root")
				}
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			v, err := New(srv.URL+"/api/", "Notes", "test", time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			if v.Ready(t.Context()) != tc.want {
				t.Errorf("expected ready=%v", tc.want)
			}
		})
	}
}

func TestCreateAndRecoverAfterMissedAck(t *testing.T) {
	var doc []byte
	var writes int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("Accept") != "text/markdown" {
			t.Error("missing credentials or markdown")
		}
		if !strings.HasPrefix(r.URL.Path, "/api/vault/Folder one/Subfolder/Soundcore 2027-01-15 05_00_00 - ") || !strings.HasSuffix(r.URL.Path, ".md") || r.URL.RawQuery != "" {
			t.Errorf("bad path %q", r.URL.Path)
		}
		switch r.Method {
		case "GET":
			if doc == nil {
				w.WriteHeader(404)
				return
			}
			w.Write(append(doc, []byte("\nuser edits")...))
		case "PUT":
			if r.Header.Get("Content-Type") != "text/markdown" || r.Header.Get("If-None-Match") != "*" {
				t.Error("missing create-only headers")
			}
			writes++
			doc, _ = io.ReadAll(r.Body)
			// Simulate a committed write whose acknowledgement was lost.
			w.WriteHeader(503)
		default:
			t.Error("unexpected method")
		}
	}))
	defer srv.Close()
	v, err := New(srv.URL+"/api", "Folder one/Subfolder", "test", time.FixedZone("-03", -3*3600))
	if err != nil {
		t.Fatal(err)
	}
	j := testJob()
	if err = v.Publish(t.Context(), j); err == nil || errors.Is(err, core.ErrVaultOffline) {
		t.Fatal("expected ordinary HTTP backoff after a 503 response")
	}
	j.Title = "changed"
	if err = v.Publish(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	if writes != 1 || !bytes.HasPrefix(doc, []byte("---\nsoundcore_id: \"a1\"\n")) || bytes.Count(doc, []byte("\n---\n")) != 1 || !bytes.Contains(doc, []byte("duration_ms: 91000")) || !bytes.Contains(doc, []byte(j.Text)) {
		t.Fatalf("unexpected output (%d writes): %s", writes, doc)
	}
}

func TestProxyDisconnectKeepsNotePending(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	defer srv.Close()
	v, err := New(srv.URL, "PrivateNotes", "secret", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	err = v.Publish(t.Context(), testJob())
	if !errors.Is(err, core.ErrVaultOffline) || !strings.Contains(err.Error(), "connection closed") ||
		strings.Contains(err.Error(), "PrivateNotes") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("expected safe, retryable vault outage, got %v", err)
	}
}

func TestConcurrentCreateAndOccupiedPath(t *testing.T) {
	for _, same := range []bool{true, false} {
		t.Run(map[bool]string{true: "same", false: "different"}[same], func(t *testing.T) {
			attempts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts++
				switch attempts {
				case 1:
					w.WriteHeader(404)
				case 2:
					if r.Method != "PUT" {
						t.Error("expected write")
					}
					w.WriteHeader(412)
				case 3:
					if r.Method != "GET" {
						t.Error("expected verification")
					}
					if same {
						io.WriteString(w, "---\nsoundcore_id: \"a1\"\n---\nold text")
					} else {
						io.WriteString(w, "unrelated file")
					}
				default:
					t.Error("unexpected retry")
				}
			}))
			defer srv.Close()
			v, err := New(srv.URL, "Notes", "test", time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			if err = v.Publish(t.Context(), testJob()); (err == nil) != same || attempts != 3 {
				t.Fatal(err, attempts)
			}
		})
	}
}

func TestRejectInvalidVaultConfig(t *testing.T) {
	for _, folder := range []string{"", ".", "..", "../B", "A/../B", "a\\b", "a/%2f/b", "a\nb"} {
		if _, err := New("https://vault", folder, "key", time.UTC); err == nil {
			t.Errorf("accepted %q", folder)
		}
	}
	for _, endpoint := range []string{"file:///tmp", "http://user:pw@vault", "https://vault?q=key"} {
		if _, err := New(endpoint, "Notes", "key", time.UTC); err == nil {
			t.Errorf("accepted %q", endpoint)
		}
	}
	if _, err := New("https://vault", "Notes", "", time.UTC); err == nil {
		t.Error("accepted missing key")
	}
}

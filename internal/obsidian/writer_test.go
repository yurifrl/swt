package obsidian

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yurifrl/swt/internal/httpx"
)

const testToken = "a synthetic 32 byte writer token for tests"

func testWriter(t *testing.T) (*Vault, string, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	if _, err := NewWriter(root, "", time.UTC); err == nil {
		t.Fatal("empty writer token accepted")
	}
	handler, err := NewWriter(root, testToken, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client, err := NewWriterClient(srv.URL, testToken)
	if err != nil {
		t.Fatal(err)
	}
	return client, dir, handler
}

func TestWriterDeliversOnceAndPreservesEdits(t *testing.T) {
	client, dir, _ := testWriter(t)
	if !client.Ready(t.Context()) {
		t.Fatal("authenticated status failed")
	}
	j := testJob()
	j.ID = "../unsafe/../recording"
	name, marker, body := note(j, time.UTC)
	if filepath.Base(name) != name || !strings.Contains(string(body), marker) {
		t.Fatal("unsafe generated filename or missing marker")
	}
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			if err := client.Publish(t.Context(), j); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != name {
		t.Fatal("expected exactly one note and no temporary file", err)
	}
	filename := filepath.Join(dir, name)
	got, err := os.ReadFile(filename)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatal("writer changed the original Markdown format", err)
	}
	edited := append(body, []byte("user edits")...)
	if err := os.WriteFile(filename, edited, 0600); err != nil {
		t.Fatal(err)
	}
	j.Text = "another attempt"
	if err := client.Publish(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filename); err != nil || !bytes.Equal(got, edited) {
		t.Fatal("retry overwrote an edit", err)
	}
}

func TestWriterRefusesOccupiedPathsAndSymlinks(t *testing.T) {
	client, dir, _ := testWriter(t)
	j := testJob()
	name, _, _ := note(j, time.UTC)
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := client.Publish(t.Context(), j); !httpx.IsStatus(err, http.StatusConflict) {
		t.Fatal("expected occupied path conflict", err)
	}
	other := filepath.Join(t.TempDir(), "other.md")
	if err := os.Rename(p, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, p); err != nil {
		t.Fatal(err)
	}
	if err := client.Publish(t.Context(), j); !httpx.IsStatus(err, http.StatusConflict) {
		t.Fatal("followed a symlink", err)
	}
	if got, err := os.ReadFile(other); err != nil || string(got) != "unrelated" {
		t.Fatal("changed an unrelated file", err)
	}
}

func TestWriterAuthenticationAndScope(t *testing.T) {
	client, dir, handler := testWriter(t)
	client.key = strings.Repeat("x", len(testToken))
	if client.Ready(t.Context()) || !httpx.IsStatus(client.Publish(t.Context(), testJob()), 401) {
		t.Fatal("incorrect key accepted")
	}
	if _, err := NewWriterClient(client.root, ""); err == nil {
		t.Fatal("accepted empty token")
	}
	j := testJob()
	data, _ := json.Marshal(j)
	j.Model = "model\n---"
	invalid, _ := json.Marshal(j)
	for _, tc := range []struct {
		method, path string
		body         []byte
		code         int
	}{
		{"GET", "/livez", nil, 204},
		{"GET", "/recordings", nil, 404},
		{"DELETE", "/recordings", nil, 404},
		{"POST", "/recordings?file=other", data, 404},
		{"POST", "/vault/elsewhere.md", data, 404},
		{"POST", "/recordings", invalid, 400},
		{"POST", "/recordings", append(append([]byte{}, data...), data...), 400},
		{"POST", "/recordings", append([]byte(`{"file":"../elsewhere",`), data[1:]...), 400},
		{"POST", "/recordings", append(bytes.Repeat([]byte{' '}, 8<<20), data...), 400},
	} {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader(tc.body))
		if tc.path != "/livez" {
			req.Header.Set("Authorization", "Bearer "+testToken)
		}
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.code || rec.Body.Len() != 0 {
			t.Fatalf("%s %s returned %d", tc.method, tc.path, rec.Code)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("invalid input created a file")
	}
}

func TestWriterRequiresExplicitAcknowledgement(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<html>unexpected proxy page</html>"))
	}))
	defer srv.Close()
	client, err := NewWriterClient(srv.URL, testToken)
	if err != nil {
		t.Fatal(err)
	}
	err = client.Publish(t.Context(), testJob())
	if err == nil || strings.Contains(err.Error(), "html") {
		t.Fatal("missing or unsafe response error")
	}
}

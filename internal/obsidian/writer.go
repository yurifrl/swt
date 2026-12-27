package obsidian

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/yurifrl/swt/internal/core"
)

var validModel = regexp.MustCompile(`^[a-zA-Z0-9._/-]{1,128}$`)

// NewWriter serves one mounted directory. Callers never supply paths, and
// there is no endpoint to list, read, edit or delete a note.
func NewWriter(dir *os.Root, token string, zone *time.Location) (http.Handler, error) {
	if len(token) < 32 {
		return nil, errors.New("invalid SWT_WRITER_TOKEN")
	}
	auth := []byte("Bearer " + token)
	slots := make(chan struct{}, 2)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodGet && r.URL.Path == "/livez" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), auth) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			io.WriteString(w, `{"authenticated":true}`)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/recordings" || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		var j core.Job
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&j) != nil || dec.Decode(new(struct{})) != io.EOF ||
			j.ID == "" || j.Recycled || j.Created <= 0 || j.DurationMS <= 0 ||
			!validModel.MatchString(j.Model) || strings.TrimSpace(j.Text) == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := save(dir, j, zone); err != nil {
			if errors.Is(err, os.ErrExist) {
				w.WriteHeader(http.StatusConflict)
			} else {
				w.WriteHeader(http.StatusInternalServerError)
			}
			return
		}
		io.WriteString(w, `{"saved":true}`)
	}), nil
}

// Link makes the entire note visible at once and never replaces an existing
// file. Concurrent retries and lost responses acknowledge only a matching ID.
func save(dir *os.Root, j core.Job, zone *time.Location) error {
	name, marker, body := note(j, zone)
	tmp := ".swt-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	if _, err = f.Write(body); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = dir.Link(tmp, name); errors.Is(err, os.ErrExist) {
		info, err := dir.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return os.ErrExist
		}
		existing, err := dir.Open(name)
		if err != nil {
			return err
		}
		defer existing.Close()
		want := []byte("---\n" + marker + "\n")
		got := make([]byte, len(want))
		if _, err := io.ReadFull(existing, got); err != nil || !bytes.Equal(got, want) {
			return os.ErrExist
		}
	} else if err != nil {
		return err
	}
	parent, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

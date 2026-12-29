// Package obsidian creates one Markdown file per recording in an Obsidian vault.
package obsidian

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/yurifrl/swt/internal/core"
	"github.com/yurifrl/swt/internal/httpx"
)

type Vault struct {
	root   string
	base   url.URL
	key    string
	zone   *time.Location
	writer bool
}

func endpointURL(endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("invalid Obsidian API URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	u.RawPath = ""
	return u, nil
}

func NewWriterClient(endpoint, token string) (*Vault, error) {
	u, err := endpointURL(endpoint)
	if err != nil {
		return nil, err
	}
	if len(token) < 32 {
		return nil, errors.New("invalid SWT_WRITER_TOKEN")
	}
	return &Vault{root: u.String(), key: token, writer: true}, nil
}

func New(endpoint, folder, key string, zone *time.Location) (*Vault, error) {
	u, err := endpointURL(endpoint)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, errors.New("missing OBSIDIAN_API_KEY")
	}
	folder, err = cleanFolder(folder)
	if err != nil {
		return nil, err
	}
	root := u.String()
	u.Path = path.Join(u.Path, "vault", folder)
	return &Vault{root: root, base: *u, key: key, zone: zone}, nil
}

func cleanFolder(folder string) (string, error) {
	folder = strings.Trim(folder, "/")
	if folder == "" || folder == "." || folder == ".." || strings.HasPrefix(folder, "../") || path.Clean(folder) != folder || strings.ContainsAny(folder, "\\%\r\n") {
		return "", errors.New("invalid vault folder")
	}
	return folder, nil
}

// do sends a vault request, marking connection failures so the worker retries soon.
func do(req *http.Request) ([]byte, error) {
	data, err := httpx.Do(req, 8<<20)
	var transport httpx.TransportError
	if errors.As(err, &transport) || errors.Is(err, context.DeadlineExceeded) {
		return nil, fmt.Errorf("%w: %w", core.ErrVaultOffline, err)
	}
	return data, err
}

// Ready checks the destination without opening any notes. The plugin
// also returns HTTP 200 when the supplied token is invalid.
func (v *Vault) Ready(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	data, err := v.request(ctx, v.root, http.MethodGet, nil)
	var status struct{ Authenticated bool }
	return err == nil && json.Unmarshal(data, &status) == nil && status.Authenticated
}

func note(j core.Job, zone *time.Location) (string, string, []byte) {
	when := time.Unix(j.Created, 0).In(zone)
	hash := sha256.Sum256([]byte(j.ID))
	name := fmt.Sprintf("Soundcore %s - %x.md", when.Format("2006-01-02 15_04_05"), hash[:8])
	// JSON strings also work in YAML. The recording title can contain quotes,
	// newlines or frontmatter delimiters. It never becomes part of the path.
	id, _ := json.Marshal(j.ID)
	title, _ := json.Marshal(j.Title)
	marker := "soundcore_id: " + string(id)
	body := fmt.Sprintf(`---
%s
title: %s
recorded: %s
duration_ms: %d
transcriber: %s
---

# %s

[Soundcore Work](https://ai.soundcore.com/file/%s) · %s · %s

%s
`, marker, title, when.Format(time.RFC3339), j.DurationMS, j.Model,
		strings.Join(strings.Fields(j.Title), " "), url.PathEscape(j.ID), when.Format("02 Jan 2006 15:04 MST"),
		time.Duration(j.DurationMS)*time.Millisecond, j.Text)
	return name, marker, []byte(body)
}

func (v *Vault) request(ctx context.Context, endpoint, method string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid Obsidian request")
	}
	req.Header.Set("Authorization", "Bearer "+v.key)
	if endpoint == v.root {
		req.Header.Set("Accept", "application/json")
		return httpx.Do(req, 64<<10)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set("Accept", "text/markdown")
	}
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "text/markdown")
		req.Header.Set("If-None-Match", "*")
	}
	return do(req)
}

func (v *Vault) Publish(ctx context.Context, j core.Job) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if v.writer {
		body, err := json.Marshal(j)
		if err != nil {
			return errors.New("cannot encode recording for the vault writer")
		}
		data, err := v.request(ctx, v.root+"recordings", http.MethodPost, body)
		if err != nil {
			return err
		}
		var ack struct{ Saved bool }
		if json.Unmarshal(data, &ack) != nil || !ack.Saved {
			return errors.New("missing vault writer acknowledgement")
		}
		return nil
	}
	name, marker, body := note(j, v.zone)
	u := v.base
	u.Path += "/" + name
	endpoint := u.String()
	// Check first for older plugins and ambiguous failures after a successful
	// write. Also use conditional creation to protect against a concurrent edit.
	existing, err := v.request(ctx, endpoint, http.MethodGet, nil)
	if httpx.IsStatus(err, 404) {
		_, err = v.request(ctx, endpoint, http.MethodPut, body)
		if err == nil {
			return nil
		}
		if !httpx.IsStatus(err, 412) {
			return err
		}
		existing, err = v.request(ctx, endpoint, http.MethodGet, nil)
	}
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(existing, []byte("---\n"+marker+"\n")) {
		return errors.New("vault path occupied by another note")
	}
	return nil
}

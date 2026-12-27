// Package soundcore implements the two read-only Soundcore Work operations.
// Authentication belongs to the isolated login process, never to the object store.
package soundcore

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/yurifrl/swt/internal/core"
	"github.com/yurifrl/swt/internal/httpx"
)

const (
	api      = "https://anka-api-us.soundcore.com/app/audio/note/"
	login    = "http://127.0.0.1:18788/session"
	maxAudio = 256 << 20
)

type Session struct {
	UID    string `json:"SWT_UID"`
	Token  string `json:"SWT_TOKEN"`
	GToken string `json:"SWT_GTOKEN"`
	Device string `json:"SWT_OPENUDID"`
}

func (s Session) valid() bool {
	return s.UID != "" && s.Token != "" && s.GToken != "" && s.Device != ""
}

type Client struct {
	mu             sync.Mutex
	current        Session
	base, loginURL string
}

func New() *Client { return &Client{base: api, loginURL: login} }

func (c *Client) session(ctx context.Context) (Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current.valid() {
		return c.current, nil
	}
	// Kubelet may still be pulling the login image when this process starts.
	// Wait only for a refused loopback connection. Once the sidecar accepts
	// the request its own login and rate-limit decisions must be respected.
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.loginURL, nil)
	if err != nil {
		return Session{}, errors.New("invalid login endpoint")
	}
	req.Header.Set("X-Swt-Login", "1")
	data, err := httpx.Do(req, 16<<10)
	if errors.Is(err, httpx.ConnectionRefused) {
		slog.Info("waiting for the local Soundcore login sidecar")
	}
	for errors.Is(err, httpx.ConnectionRefused) {
		select {
		case <-ctx.Done():
			return Session{}, fmt.Errorf("waiting for login sidecar: %w", ctx.Err())
		case <-time.After(time.Second):
			data, err = httpx.Do(req, 16<<10)
		}
	}
	if err != nil {
		return Session{}, fmt.Errorf("local Soundcore login sidecar: %w", err)
	}
	var s Session
	if json.Unmarshal(data, &s) != nil || !s.valid() {
		return Session{}, errors.New("incomplete login response")
	}
	c.current = s
	slog.Info("Soundcore session ready")
	return s, nil
}

func (c *Client) expire(s Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// An old in-flight download may finish after another request renewed.
	if c.current == s {
		c.current = Session{}
	}
}

func (c *Client) post(ctx context.Context, operation string, body any, out any) error {
	s, err := c.session(ctx)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+operation, bytes.NewReader(payload))
	if err != nil {
		return errors.New("invalid Soundcore endpoint")
	}
	for name, value := range map[string]string{
		"Content-Type": "application/json", "uid": s.UID, "token": s.Token,
		"X-Auth-Token": s.Token, "Anker-X-User-Id": s.UID, "X-Aiot-Auth": "soundcore",
		"App-name": "soundcore_app", "Model-type": "WEB", "Language": "", "Openudid": s.Device, "gtoken": s.GToken,
	} {
		req.Header.Set(name, value)
	}
	data, err := httpx.Do(req, 4<<20)
	if err != nil {
		if httpx.IsStatus(err, 401) || httpx.IsStatus(err, 403) {
			c.expire(s)
		}
		return fmt.Errorf("soundcore %s: %w", operation, err)
	}
	var reply struct {
		Code *int
		Msg  string
		Data json.RawMessage
	}
	if json.Unmarshal(data, &reply) != nil || reply.Code == nil {
		return errors.New("invalid Soundcore response")
	}
	if code := *reply.Code; code != 0 {
		msg := strings.ToLower(reply.Msg)
		if code == 401 || code == 403 || strings.Contains(msg, "token") || strings.Contains(msg, "login") || strings.Contains(msg, "auth") || strings.Contains(msg, "session") {
			c.expire(s)
		}
		return fmt.Errorf("soundcore %s: code %d", operation, code)
	}
	if len(reply.Data) == 0 || string(reply.Data) == "null" || json.Unmarshal(reply.Data, out) != nil {
		return fmt.Errorf("soundcore %s: invalid response data", operation)
	}
	return nil
}

func (c *Client) List(ctx context.Context, page int) (core.Page, error) {
	var out core.Page
	err := c.post(ctx, "list", map[string]any{"page": page, "page_size": 50, "sort_by": "updated_at", "order": "desc", "is_recycled": false}, &out)
	if err == nil && (out.Items == nil || out.Total < len(out.Items)) {
		err = errors.New("incomplete Soundcore list")
	}
	return out, err
}

func (c *Client) Download(ctx context.Context, id string) ([]byte, error) {
	var file struct {
		URL string `json:"download_url"`
		Key string `json:"audio_key"`
	}
	if err := c.post(ctx, "download_audio", map[string]string{"note_id": id}, &file); err != nil {
		return nil, err
	}
	u, err := url.Parse(file.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !strings.HasSuffix(u.Hostname(), ".amazonaws.com") {
		return nil, errors.New("invalid signed storage URL")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, file.URL, nil)
	if err != nil {
		return nil, errors.New("invalid audio request")
	}
	buf, err := httpx.Do(req, maxAudio)
	if err != nil {
		return nil, fmt.Errorf("audio download: %w", err)
	}
	return decrypt(file.Key, buf)
}

func decrypt(encodedKey string, buf []byte) ([]byte, error) {
	key, err := hex.DecodeString(encodedKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid audio key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	n := gcm.NonceSize()
	if len(buf) < n+gcm.Overhead() {
		return nil, errors.New("truncated audio")
	}
	plain, err := gcm.Open(buf[n:n], buf[:n], buf[n:], nil)
	if err != nil {
		return nil, errors.New("audio authentication failed")
	}
	if !bytes.HasPrefix(plain, []byte("OggS")) {
		return nil, errors.New("expected Ogg audio")
	}
	return plain, nil
}

package soundcore

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func testClient(t *testing.T, handler http.HandlerFunc) (*Client, *atomic.Int32) {
	t.Helper()
	var logins atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("unexpected method")
		}
		if r.URL.Path == "/session" {
			if r.Header.Get("X-Swt-Login") != "1" {
				t.Error("missing login header")
			}
			fmt.Fprintf(w, `{"SWT_UID":"user","SWT_TOKEN":"auth-%d","SWT_GTOKEN":"g","SWT_OPENUDID":"device"}`, logins.Add(1))
			return
		}
		if r.Header.Get("uid") != "user" || r.Header.Get("X-Auth-Token") != r.Header.Get("token") || r.Header.Get("gtoken") != "g" || r.Header.Get("Openudid") != "device" {
			t.Error("missing session headers")
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return &Client{base: srv.URL + "/", loginURL: srv.URL + "/session"}, &logins
}

const success = `{"code":0,"data":{"items":[{"note_id":"n","note_title":"title","audio_duration":2500,"audio_status":"completed","created_at":123}],"total":1}}`

func TestReadOnlyListAndSessionReuse(t *testing.T) {
	client, logins := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.URL.Path != "/list" || json.NewDecoder(r.Body).Decode(&body) != nil || body["page"] != float64(3) || body["page_size"] != float64(50) || body["is_recycled"] != false || body["order"] != "desc" || body["sort_by"] != "updated_at" {
			t.Error("unexpected listing")
		}
		io.WriteString(w, success)
	})
	var group sync.WaitGroup
	for range 5 {
		group.Go(func() {
			page, err := client.List(t.Context(), 3)
			if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != "n" || page.Items[0].DurationMS != 2500 || page.Items[0].Created != 123 || page.Items[0].Status != "completed" {
				t.Error("invalid metadata", err)
			}
		})
	}
	group.Wait()
	if logins.Load() != 1 {
		t.Error("concurrent requests should share the session")
	}
}

func TestRefreshExpiredSessionOnly(t *testing.T) {
	for _, tc := range []struct {
		name     string
		http     int
		response string
		renew    bool
	}{
		{"unauthorized", 401, "private", true},
		{"apiExpired", 200, `{"code":1234,"msg":"token expired private"}`, true},
		{"retry", 503, "private", false},
		{"noStatus", 200, `{"data":{"items":[]}}`, false},
		{"badPage", 200, `{"code":0,"data":{"total":1}}`, false},
		{"noPayload", 200, `{"code":0,"data":null}`, false},
		{"invalidPayload", 200, `{"code":0,"data":"private"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			c, logins := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				count++
				if count == 1 {
					w.WriteHeader(tc.http)
					io.WriteString(w, tc.response)
					return
				}
				io.WriteString(w, success)
			})
			if _, err := c.List(t.Context(), 1); err == nil || strings.Contains(err.Error(), "private") {
				t.Fatal(err)
			}
			if _, err := c.List(t.Context(), 1); err != nil {
				t.Fatal(err)
			}
			if (logins.Load() == 2) != tc.renew {
				t.Fatal(logins.Load())
			}
		})
	}
}

func seal(t *testing.T, data []byte) (string, []byte) {
	t.Helper()
	key := bytes.Repeat([]byte{7}, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := bytes.Repeat([]byte{1}, gcm.NonceSize())
	return hex.EncodeToString(key), gcm.Seal(nonce, nonce, data, nil)
}

func TestRejectInvalidAudio(t *testing.T) {
	key, body := seal(t, []byte("OggSfixture"))
	_, nonAudio := seal(t, []byte("text"))
	body[len(body)-1] ^= 1
	for _, tc := range []struct {
		key   string
		audio []byte
	}{
		{key, body}, {key, body[:5]}, {"bad", body}, {key, nonAudio},
	} {
		if _, err := decrypt(tc.key, tc.audio); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWaitOnlyForLoginSidecarStartup(t *testing.T) {
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	calls := 0
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, syscall.ECONNREFUSED
		}
		return &http.Response{
			StatusCode: 503,
			Header:     http.Header{"Retry-After": {"60"}},
			Body:       io.NopCloser(strings.NewReader("private")),
		}, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := New().session(ctx)
	if calls != 2 || err == nil || !strings.Contains(err.Error(), "HTTP 503") || strings.Contains(err.Error(), "private") {
		t.Fatalf("expected one startup retry and the actual login failure, got %d requests and %v", calls, err)
	}
}

func TestSignedObjectHasNoSessionHeaders(t *testing.T) {
	plain := []byte("OggSfixture")
	key, body := seal(t, plain)
	const signed = "https://example.s3.dualstack.us-east-2.amazonaws.com/file?signature=private"
	u := signed
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		if r.URL.Path != "/download_audio" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload["note_id"] != "n" {
			t.Error("unexpected download")
		}
		fmt.Fprintf(w, `{"code":0,"data":{"download_url":%q,"audio_key":%q}}`, u, key)
	})
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "127.0.0.1" || r.URL.Hostname() == "::1" {
			return original.RoundTrip(r)
		}
		if r.Method != "GET" || r.URL.String() != signed || len(r.Header) != 0 {
			t.Error("unexpected storage request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Header: make(http.Header)}, nil
	})
	got, err := c.Download(context.Background(), "n")
	if err != nil || !bytes.Equal(plain, got) {
		t.Fatal("audio did not round trip", err)
	}
	for _, u = range []string{"http://example.s3.amazonaws.com/x", "https://user@example.s3.amazonaws.com/x", "https://example.s3.amazonaws.com:1234/x", "https://example.s3.amazonaws.com.evil.example/x", "http://127.0.0.1:18788/session"} {
		if _, err := c.Download(t.Context(), "n"); err == nil {
			t.Errorf("accepted %q", u)
		}
	}
}

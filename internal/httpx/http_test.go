package httpx

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTransportErrorsNeverExposePrivateURLs(t *testing.T) {
	for _, tc := range []struct {
		cause error
		want  TransportError
	}{
		{io.EOF, "connection closed before HTTP response"},
		{syscall.ECONNRESET, "connection closed before HTTP response"},
		{syscall.ECONNREFUSED, ConnectionRefused},
		{&net.DNSError{Name: "private"}, "DNS lookup failed"},
		{errors.New("private"), "network request failed"},
	} {
		err := transportError(&url.Error{Op: "Get", URL: "https://private.example/?token=private", Err: tc.cause})
		if err != tc.want {
			t.Errorf("got %v, want %v", err, tc.want)
		}
	}
}

func TestBoundedRedirectFreeRequests(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rate":
			w.Header().Set("Retry-After", "73")
			http.Error(w, "private server message", http.StatusTooManyRequests)
		case "/redirect":
			http.Redirect(w, r, "/other", http.StatusFound)
		case "/other":
			t.Error("followed a redirect")
		case "/chunked":
			w.(http.Flusher).Flush()
			fmt.Fprint(w, "oversized")
		default:
			fmt.Fprint(w, "oversized")
		}
	}))
	defer s.Close()
	for _, path := range []string{"/rate", "/redirect", "/chunked", "/fixed"} {
		req, _ := http.NewRequestWithContext(t.Context(), "GET", s.URL+path+"?private=credential", nil)
		_, err := Do(req, 5)
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal(path, err)
		}
		if path == "/rate" {
			var status *StatusError
			if !errors.As(err, &status) || status.After != 73*time.Second || status.Code != 429 {
				t.Fatal(err)
			}
		}
		if path == "/redirect" && !IsStatus(err, 302) {
			t.Fatal(err)
		}
	}
}

package transcribe

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yurifrl/swt/internal/core"
	"github.com/yurifrl/swt/internal/queue"
)

func TestPCMChunks(t *testing.T) {
	const size = sampleRate * 2 * segmentSeconds
	data := bytes.Repeat([]byte{1, 2}, size/2+100)
	var decoded []byte
	sizes := []int{}
	err := splitPCM(bytes.NewReader(data), func(b []byte) {
		le := binary.LittleEndian
		if len(b) <= 44 || string(b[:4]) != "RIFF" || string(b[8:16]) != "WAVEfmt " || string(b[36:40]) != "data" || le.Uint32(b[4:]) != uint32(len(b)-8) || le.Uint32(b[40:]) != uint32(len(b)-44) || le.Uint32(b[24:]) != sampleRate || le.Uint16(b[22:]) != 1 || le.Uint16(b[34:]) != 16 {
			t.Fatal("bad WAV header")
		}
		sizes = append(sizes, len(b)-44)
		decoded = append(decoded, b[44:]...)
	})
	if err != nil || !bytes.Equal(data, decoded) || len(sizes) != 2 || sizes[0] != size || sizes[1] != 200 {
		t.Fatal(err, sizes)
	}
	for _, bad := range [][]byte{nil, {1}} {
		if err := splitPCM(bytes.NewReader(bad), func([]byte) { t.Error("emitted invalid audio") }); err == nil {
			t.Error("accepted malformed input")
		}
	}
}

func TestSplitInPausePreservesSamples(t *testing.T) {
	const size = 2 * sampleRate * segmentSeconds
	data := bytes.Repeat([]byte{0xff, 0x1f}, size/2+10)
	start, end := size-2*sampleRate, size-sampleRate
	clear(data[start:end])
	var parts [][]byte
	if err := splitPCM(bytes.NewReader(data), func(wav []byte) {
		parts = append(parts, wav[44:])
	}); err != nil {
		t.Fatal(err)
	}
	if len(parts) != 2 || len(parts[0]) <= start || len(parts[0]) >= end || !bytes.Equal(bytes.Join(parts, nil), data) {
		t.Fatal("missed the pause or changed the audio")
	}
}

func TestEngineSelection(t *testing.T) {
	for _, args := range [][3]string{{"other", "cohere", ""}, {"local", "other", ""}, {"openrouter", "cohere", ""}} {
		if _, err := New(args[0], args[1], args[2], nil); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	s, err := New("local", "cohere", "must-not-be-used", nil)
	if err != nil || s.key != "" || s.endpoint != localURL || s.Name() != "local/cohere/transcribe-2-nano" {
		t.Fatal("unexpected local settings", err)
	}
	for _, response := range []string{`{"model":"parakeet","text":"unexpected"}`, `{"model":"cohere"}`, `invalid`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				t.Error("sent credential to local service")
			}
			io.WriteString(w, response)
		}))
		s.endpoint = srv.URL
		if _, err = s.recognize(t.Context(), []byte("clip")); err == nil {
			t.Error("accepted malformed response", response)
		}
		srv.Close()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = s.Transcribe(ctx, core.Recording{}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestOpenRouterContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("Content-Type") != "application/json" || r.Method != "POST" {
			t.Error("bad provider headers")
		}
		var req struct {
			Model string
			Input struct {
				Data   []byte
				Format string
			} `json:"input_audio"`
			Provider struct {
				Collection string `json:"data_collection"`
				ZDR        bool
			}
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "nvidia/parakeet-tdt-0.6b-v3" || string(req.Input.Data) != "audio" || req.Input.Format != "wav" || req.Provider.Collection != "deny" || !req.Provider.ZDR {
			t.Error("bad provider request")
		}
		io.WriteString(w, `{"text":"  reunião  "}`)
	}))
	defer srv.Close()
	s, err := New("openrouter", "parakeet", "test", nil)
	if err != nil || s.endpoint != cloudURL || !s.Ready(t.Context()) {
		t.Fatal(err)
	}
	s.endpoint = srv.URL
	text, err := s.recognize(t.Context(), []byte("audio"))
	if err != nil || text != "reunião" {
		t.Fatal(text, err)
	}
}

func sampleOgg(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Fatal("FFmpeg is required")
	}
	// A little longer than one part, using generated silence only.
	data, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "anullsrc=r=16000:cl=mono", "-t", "181", "-c:a", "libopus", "-b:a", "12k", "-f", "ogg", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func checkpointStore(t *testing.T) (*queue.Store, core.Recording) {
	t.Helper()
	store, err := queue.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	rec := core.Recording{ID: "note", Created: time.Now().Unix(), DurationMS: 181000, Status: "completed"}
	if _, err = store.Discover(t.Context(), []core.Recording{rec}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return store, rec
}

func TestResumeDecodedRecording(t *testing.T) {
	data := sampleOgg(t)
	store, rec := checkpointStore(t)
	var large, small atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			io.WriteString(w, `{"model":"cohere"}`)
			return
		}
		if r.Header.Get("Content-Type") != "audio/wav" || r.Method != "POST" || r.URL.Path != "/transcribe" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected local request")
		}
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			t.Error(err)
		}
		if n > 1000000 {
			large.Add(1)
			io.WriteString(w, `{"text":"first","model":"cohere"}`)
			return
		}
		if small.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		io.WriteString(w, `{"text":"second","model":"cohere"}`)
	}))
	defer srv.Close()
	s, _ := New("local", "cohere", "unused", store)
	s.endpoint = srv.URL
	if text, err := s.Transcribe(t.Context(), rec, data); err == nil || text != "" || !strings.Contains(err.Error(), "part 2") {
		t.Fatal("published a partial result", err)
	}
	text, err := s.Transcribe(t.Context(), rec, data)
	if err != nil || text != "first\n\nsecond" || large.Load() != 1 || small.Load() != 2 {
		t.Fatal("failed to resume", text, err, large.Load(), small.Load())
	}
	if _, err = s.Transcribe(t.Context(), rec, []byte("malformed")); err == nil {
		t.Fatal("accepted malformed audio")
	}
	rec.DurationMS *= 2
	if _, err = s.Transcribe(t.Context(), rec, data); err == nil || !strings.Contains(err.Error(), "shorter") {
		t.Fatal("accepted truncated audio", err)
	}
}

func TestCloudKeepsChronologicalOrder(t *testing.T) {
	data := sampleOgg(t)
	store, rec := checkpointStore(t)
	second := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if r.ContentLength < 1000000 {
			io.WriteString(w, `{"text":"second"}`)
			close(second)
			return
		}
		select {
		case <-second:
		case <-time.After(5 * time.Second):
			t.Error("sections ran serially")
		}
		io.WriteString(w, `{"text":"first"}`)
	}))
	defer srv.Close()
	s, _ := New("openrouter", "cohere", "test", store)
	s.endpoint = srv.URL
	text, err := s.Transcribe(t.Context(), rec, data)
	if err != nil || text != "first\n\nsecond" {
		t.Fatal(text, err)
	}
}

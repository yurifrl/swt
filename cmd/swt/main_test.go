package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yurifrl/swt/internal/core"
	"github.com/yurifrl/swt/internal/queue"
)

func TestRestoreFromStdin(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "worker.db")
	t.Setenv("SWT_DB", path)
	store, err := queue.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Unix(200000, 0)
	if n, err := store.Discover(ctx, []core.Recording{{ID: "fixture", Created: 90000}}, now); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	const data = `{"note_id":"fixture","note_title":"private","created_at":90000,"audio_duration":1000,
		"audio_status":"completed","Seen":"1970-01-02T03:00:00Z","Model":"local/cohere/transcribe-2-nano","Text":"private"}`
	args := []string{"restore"}
	for _, bad := range []string{"", data + data, data + "!", `{"private":true}`, strings.Repeat(" ", 8<<20) + data} {
		if err := run(ctx, args, strings.NewReader(bad)); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("failed to reject invalid input safely")
		}
	}
	if err := run(ctx, []string{"restore", "private"}, nil); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("unexpected arguments accepted or exposed")
	}
	if err := run(ctx, args, strings.NewReader(data+"\n")); err != nil {
		t.Fatal(err)
	}
	job, err := store.Take(ctx, now)
	if err != nil || job == nil || job.ID != "fixture" || job.Text != "private" {
		t.Fatal("the running worker could not take the staged job")
	}
}

func TestInvalidConfigStopsBeforeSignIn(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	t.Setenv("SWT_HEALTH_ADDR", "127.0.0.1:0")
	t.Setenv("SWT_DB", ":memory:")
	t.Setenv("SWT_WRITER_URL", "")
	t.Setenv("SWT_POLL_INTERVAL", "2s")
	t.Setenv("TZ", "America/Sao_Paulo")
	t.Setenv("SWT_BACKEND", "local")
	t.Setenv("SWT_MODEL", "cohere")
	t.Setenv("SWT_FOLDER", "Inbox")
	t.Setenv("OBSIDIAN_API_URL", "http://obsidian.obsidian.svc:27124")
	t.Setenv("OBSIDIAN_API_KEY", "fixture")
	t.Setenv("OPENROUTER_API_KEY", "")
	for _, tc := range []struct{ key, value, want string }{
		{"SWT_POLL_INTERVAL", "10ms", "SWT_POLL_INTERVAL"},
		{"SWT_MODEL", "invalid", "SWT_MODEL"},
		{"SWT_BACKEND", "other", "SWT_BACKEND"},
		{"SWT_BACKEND", "openrouter", "OPENROUTER_API_KEY"},
		{"OBSIDIAN_API_KEY", "", "OBSIDIAN_API_KEY"},
		{"SWT_WRITER_URL", "file:///private", "invalid Obsidian API URL"},
		{"SWT_FOLDER", "../private", "invalid vault folder"},
		{"OBSIDIAN_API_URL", "file:///private", "invalid Obsidian API URL"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if err := run(ctx, nil, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error about %s, got %v", tc.key, err)
			}
		})
	}
}

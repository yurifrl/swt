package main

import (
	"context"
	"strings"
	"testing"
)

func TestInvalidConfigStopsBeforeSignIn(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	t.Setenv("SWT_HEALTH_ADDR", "127.0.0.1:0")
	t.Setenv("SWT_DB", ":memory:")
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
		{"SWT_FOLDER", "../private", "invalid vault folder"},
		{"OBSIDIAN_API_URL", "file:///private", "invalid Obsidian API URL"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if err := run(ctx); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error about %s, got %v", tc.key, err)
			}
		})
	}
}

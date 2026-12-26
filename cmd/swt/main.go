// Command swt continuously mirrors new Soundcore recordings to Obsidian as text.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/yurifrl/swt/internal/core"
	"github.com/yurifrl/swt/internal/obsidian"
	"github.com/yurifrl/swt/internal/queue"
	"github.com/yurifrl/swt/internal/soundcore"
	"github.com/yurifrl/swt/internal/transcribe"
	"golang.org/x/sync/errgroup"
)

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func run(ctx context.Context) error {
	interval, err := time.ParseDuration(env("SWT_POLL_INTERVAL", "2s"))
	if err != nil || interval < time.Second {
		return errors.New("SWT_POLL_INTERVAL must be at least 1s")
	}
	zone, err := time.LoadLocation(env("TZ", "America/Sao_Paulo"))
	if err != nil {
		return err
	}
	vault, err := obsidian.New(env("OBSIDIAN_API_URL", "http://obsidian.obsidian.svc:27124"), env("SWT_FOLDER", "_Meta/Raw/Transcriptions/Soundcore"), os.Getenv("OBSIDIAN_API_KEY"), zone)
	if err != nil {
		return err
	}
	store, err := queue.Open(env("SWT_DB", "/data/swt.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	asr, err := transcribe.New(env("SWT_BACKEND", "local"), env("SWT_MODEL", "cohere"), os.Getenv("OPENROUTER_API_KEY"), store)
	if err != nil {
		return err
	}
	worker := &core.Worker{Source: soundcore.New(), Queue: store, Transcriber: asr, Vault: vault, PollInterval: interval}

	// Expose only booleans for kubelet. External failures must not cause
	// restart loops and repeated sign-ins.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if !worker.Ready() || !asr.Ready(r.Context()) || !store.Healthy(r.Context()) || !vault.Ready(r.Context()) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	srv := &http.Server{Addr: env("SWT_HEALTH_ADDR", ":18080"), Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error {
		err := srv.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
	group.Go(func() error {
		defer srv.Close()
		slog.Info("starting worker", "model", asr.Name(), "poll_interval", interval)
		return worker.Run(ctx)
	})
	return group.Wait()
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("worker stopped", "error", err)
		os.Exit(1)
	}
}

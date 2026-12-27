package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/yurifrl/swt/internal/obsidian"
)

func destination() (*obsidian.Vault, error) {
	if endpoint := os.Getenv("SWT_WRITER_URL"); endpoint != "" {
		return obsidian.NewWriterClient(endpoint, os.Getenv("SWT_WRITER_TOKEN"))
	}
	zone, err := time.LoadLocation(env("TZ", "America/Sao_Paulo"))
	if err != nil {
		return nil, err
	}
	return obsidian.New(env("OBSIDIAN_API_URL", "http://obsidian.obsidian.svc:27124"), env("SWT_FOLDER", "_Meta/Raw/Transcriptions/Soundcore"), os.Getenv("OBSIDIAN_API_KEY"), zone)
}

// The writer runs next to Obsidian. Only the Soundcore directory is mounted.
func runWriter(ctx context.Context) error {
	zone, err := time.LoadLocation(env("TZ", "America/Sao_Paulo"))
	if err != nil {
		return err
	}
	dir, err := os.OpenRoot(env("SWT_WRITER_DIR", "/notes"))
	if err != nil {
		return err
	}
	defer dir.Close()
	handler, err := obsidian.NewWriter(dir, os.Getenv("SWT_WRITER_TOKEN"), zone)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr: env("SWT_WRITER_ADDR", ":27126"), Handler: handler,
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 12 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 16 << 10,
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	slog.Info("starting Soundcore folder writer")
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		deadline, cancel := context.WithTimeout(context.Background(), 16*time.Second)
		defer cancel()
		return srv.Shutdown(deadline)
	}
}

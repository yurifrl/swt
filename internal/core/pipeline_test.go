package core_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yurifrl/swt/internal/core"
	"github.com/yurifrl/swt/internal/queue"
)

type pipeline struct {
	lists, downloads, transcriptions atomic.Int32
	hold                             chan struct{}
	entered                          chan struct{}
	published                        chan core.Job
	offline                          bool
}

func (p *pipeline) List(_ context.Context, _ int) (core.Page, error) {
	now := time.Now().Unix()
	items := []core.Recording{{ID: "first", Created: now, Status: "completed"}}
	p.lists.Add(1)
	select {
	case <-p.entered:
		items = append(items, core.Recording{ID: "late", Created: now - 100000, Status: "completed"})
	default:
	}
	return core.Page{Total: len(items), Items: items}, nil
}

func (p *pipeline) Download(_ context.Context, id string) ([]byte, error) {
	p.downloads.Add(1)
	return []byte(id), nil
}

func (p *pipeline) Name() string { return "test" }
func (p *pipeline) Transcribe(ctx context.Context, n core.Recording, data []byte) (string, error) {
	p.transcriptions.Add(1)
	if p.hold != nil && n.ID == "first" {
		close(p.entered)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-p.hold:
		}
	}
	return "text " + string(data), nil
}

func (p *pipeline) Publish(ctx context.Context, j core.Job) error {
	select {
	case p.published <- j:
	case <-ctx.Done():
		return ctx.Err()
	}
	if p.offline {
		return errors.New("vault offline")
	}
	return nil
}

func runWorker(t *testing.T, p *pipeline, path string) func() {
	t.Helper()
	store, err := queue.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	worker := core.Worker{Source: p, Transcriber: p, Queue: store, Vault: p, PollInterval: 100 * time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	return func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}
}

func receive(t *testing.T, p *pipeline) core.Job {
	t.Helper()
	select {
	case job := <-p.published:
		return job
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for a delivered job")
	}
	return core.Job{}
}

func TestLongJobDoesNotBlockNextRecording(t *testing.T) {
	p := &pipeline{hold: make(chan struct{}), entered: make(chan struct{}), published: make(chan core.Job, 2)}
	stop := runWorker(t, p, ":memory:")
	defer stop()
	if j := receive(t, p); j.ID != "late" || j.Text != "text late" {
		t.Fatal(j)
	}
	close(p.hold)
	if j := receive(t, p); j.ID != "first" {
		t.Fatal(j)
	}
	if p.lists.Load() < 2 || p.transcriptions.Load() != 2 {
		t.Fatal("unexpected polling or duplicate work")
	}
}

func TestRetryStagedTranscriptAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "swt.db")
	p := &pipeline{published: make(chan core.Job, 1), offline: true}
	stop := runWorker(t, p, path)
	j := receive(t, p)
	stop()
	p.offline = false
	stop = runWorker(t, p, path)
	defer stop()
	again := receive(t, p)
	if j.ID != again.ID || again.Text != "text first" || again.Model != "test" || p.downloads.Load() != 1 || p.transcriptions.Load() != 1 {
		t.Fatal("restart repeated completed work")
	}
}

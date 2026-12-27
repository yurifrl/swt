package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
)

// ErrVaultOffline is reserved for a transport failure on the internal vault.
// HTTP responses (including rate limits) use the normal retry policy.
var ErrVaultOffline = errors.New("vault REST API unavailable")

type Worker struct {
	Source       Source
	Queue        Queue
	Transcriber  Transcriber
	Vault        Vault
	PollInterval time.Duration

	pollOK atomic.Bool
}

func (w *Worker) Ready() bool { return w.pollOK.Load() }

// Scan the entire library at startup and periodically. The hot path needs
// only page one. Reject page drift during a full scan so the initial list
// cannot accidentally omit older recordings from the baseline.
func (w *Worker) scan(ctx context.Context, full bool) (int, error) {
	first, err := w.Source.List(ctx, 1)
	if err != nil {
		return 0, err
	}
	notes := first.Items
	if full {
		if len(notes) == 0 && first.Total != 0 {
			return 0, errors.New("empty page in Soundcore listing")
		}
		for page := 2; len(notes) < first.Total; page++ {
			next, err := w.Source.List(ctx, page)
			if err != nil {
				return 0, err
			}
			if len(next.Items) == 0 || next.Total != first.Total {
				return 0, errors.New("listing changed during scan")
			}
			notes = append(notes, next.Items...)
		}
		ids := make(map[string]struct{}, len(notes))
		for _, n := range notes {
			if n.ID == "" {
				return 0, errors.New("missing Soundcore recording ID")
			}
			ids[n.ID] = struct{}{}
		}
		if len(ids) != first.Total {
			return 0, errors.New("incomplete Soundcore listing")
		}
	}
	return w.Queue.Discover(ctx, notes, time.Now())
}

func backoff(err error, failures int) time.Duration {
	delay := min(5*time.Minute, 2*time.Second<<min(failures, 8))
	if errors.Is(err, ErrVaultOffline) {
		delay = min(delay, 10*time.Second)
	}
	var retry interface{ RetryAfter() time.Duration }
	if errors.As(err, &retry) {
		delay = max(delay, retry.RetryAfter())
	}
	return delay
}

func (w *Worker) poll(ctx context.Context, wake chan<- struct{}) error {
	var nextFull time.Time
	failures := 0
	for ctx.Err() == nil {
		start := time.Now()
		full := start.After(nextFull)
		added, err := w.scan(ctx, full)
		w.pollOK.Store(err == nil)
		// Count the network round trip toward the interval. Never overlap polls.
		wait := max(100*time.Millisecond, w.PollInterval-time.Since(start))
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failures++
			wait = max(w.PollInterval, backoff(err, failures))
			slog.Warn("poll failed", "error", err, "retry_in", wait)
		} else {
			if full {
				nextFull = time.Now().Add(5 * time.Minute)
				slog.Info("library reconciled", "added", added)
			} else if added > 0 {
				slog.Info("recordings discovered", "added", added)
			}
			failures = 0
			for range min(added, cap(wake)) {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return ctx.Err()
}

func (w *Worker) process(ctx context.Context, j *Job) error {
	if j.Text == "" {
		start := time.Now()
		audio, err := w.Source.Download(ctx, j.ID)
		if err != nil {
			return fmt.Errorf("download: %w", err)
		}
		downloaded := time.Now()
		j.Model = w.Transcriber.Name()
		j.Text, err = w.Transcriber.Transcribe(ctx, j.Recording, audio)
		if err != nil {
			return fmt.Errorf("transcribe: %w", err)
		}
		if err = w.Queue.Stage(ctx, *j); err != nil {
			return fmt.Errorf("stage: %w", err)
		}
		j.Attempts = 0
		slog.Info("transcribed", "model", j.Model, "download_ms", downloaded.Sub(start).Milliseconds(), "asr_ms", time.Since(downloaded).Milliseconds())
	}
	if err := w.Vault.Publish(ctx, *j); err != nil {
		return fmt.Errorf("publish to Obsidian: %w", err)
	}
	if err := w.Queue.Done(ctx, j.ID); err != nil {
		return fmt.Errorf("acknowledge: %w", err)
	}
	slog.Info("note delivered", "model", j.Model, "seen_to_vault_ms", time.Since(j.Seen).Milliseconds())
	return nil
}

func (w *Worker) consume(ctx context.Context, wake <-chan struct{}) error {
	for ctx.Err() == nil {
		j, err := w.Queue.Take(ctx, time.Now())
		if err != nil {
			return fmt.Errorf("take job: %w", err)
		}
		if j == nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-wake:
			case <-time.After(time.Second):
			}
			continue
		}
		if err = w.process(ctx, j); err != nil && ctx.Err() == nil {
			delay := backoff(err, j.Attempts)
			attempt := j.Attempts + 1
			if errors.Is(err, ErrVaultOffline) {
				// Keep retrying promptly without flooding logs during an outage.
				if attempt == 1 || attempt == 5 || attempt%30 == 0 {
					slog.Warn("transcript queued, check the Obsidian REST plugin and proxy", "error", err, "retry_in", delay, "attempt", attempt)
				}
			} else {
				slog.Warn("job failed", "error", err, "retry_in", delay, "attempt", attempt)
			}
			if err = w.Queue.Retry(ctx, j.ID, time.Now().Add(delay)); err != nil {
				return fmt.Errorf("reschedule: %w", err)
			}
		}
	}
	return ctx.Err()
}

func (w *Worker) Run(ctx context.Context) error {
	// Keep discovery responsive during recognition. A second slot lets a
	// short recording progress alongside a long meeting.
	const workers = 2
	wake := make(chan struct{}, workers)
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error { return w.poll(ctx, wake) })
	for range workers {
		group.Go(func() error { return w.consume(ctx, wake) })
	}
	return group.Wait()
}

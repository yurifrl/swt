package queue

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yurifrl/swt/internal/core"
)

func TestRestoreOnlySkippedJobsWhileWorkerIsRunning(t *testing.T) {
	ctx := t.Context()
	now := time.UnixMilli(1_800_000_000_456)
	path := filepath.Join(t.TempDir(), "work queue.db")
	job := core.Job{
		Recording: core.Recording{
			ID: "skipped", Title: "Prior run", Created: now.Add(-30 * time.Hour).Unix(),
			DurationMS: 12000, Status: "completed",
		},
		Seen: now.Add(-6 * time.Hour), Model: "local/cohere/transcribe-2-nano", Text: "Saved transcript",
	}
	if err := Restore(ctx, path, job); err == nil {
		t.Fatal("missing queue accepted")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("restore created a new database")
	}
	s := openStore(t, path)
	entries := []core.Recording{
		job.Recording,
		{ID: "other", Created: job.Created, Status: "completed"},
		{ID: "busy", Created: now.Unix(), Status: "completed"},
	}
	if n, err := s.Discover(ctx, entries, now); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	take(t, s, now, "busy")
	for _, change := range []func(*core.Job){
		func(j *core.Job) { j.ID = "missing" },
		func(j *core.Job) { j.ID = "busy" },
		func(j *core.Job) { j.Recycled = true },
		func(j *core.Job) { j.Status = "uploading" },
		func(j *core.Job) { j.Text = " " },
		func(j *core.Job) { j.Model = "bad\n---" },
		func(j *core.Job) { j.Created-- }, // Older than 24 h at the original scan.
		func(j *core.Job) { j.Created = j.Seen.Unix() + 1 },
		func(j *core.Job) { j.Created = now.Add(-24 * time.Hour).Unix() },
	} {
		invalid := job
		change(&invalid)
		if err := Restore(ctx, path, invalid); err == nil {
			t.Fatal("invalid restore accepted")
		}
	}
	take(t, s, now, "")
	if err := Restore(ctx, path, job); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, path, job); err == nil {
		t.Fatal("duplicate restore accepted")
	}
	got := take(t, s, now, job.ID)
	if got.Title != job.Title || got.Created != job.Created || got.DurationMS != job.DurationMS ||
		!got.Seen.Equal(job.Seen) || got.Text != job.Text || got.Model != job.Model {
		t.Fatal("staged job did not round-trip")
	}
	if err := s.Done(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, path, job); err == nil {
		t.Fatal("restored an acknowledged recording")
	}
	take(t, s, now, "") // No unrelated skipped or in-flight job was released.
}

func openStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func take(t *testing.T, s *Store, now time.Time, id string) *core.Job {
	t.Helper()
	j, err := s.Take(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	if id == "" && j == nil {
		return nil
	}
	if j == nil || j.ID != id {
		t.Fatalf("want %q, got %+v", id, j)
	}
	return j
}

func TestFirstScanAndDelayedUpload(t *testing.T) {
	ctx := t.Context()
	s := openStore(t, ":memory:")
	now := time.Unix(1_800_000_000, 0)
	cutoff := now.Add(-24 * time.Hour).Unix()
	entries := []core.Recording{
		{ID: "old", Status: "completed", Created: cutoff - 1},
		{ID: "recent", Status: "completed", Created: cutoff},
		{ID: "late", Status: "uploading", Created: now.Unix()},
		{ID: "trashed", Status: "completed", Created: now.Unix(), Recycled: true},
	}
	n, err := s.Discover(ctx, entries, now)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	take(t, s, now, "recent")
	take(t, s, now, "")
	if err = s.Done(ctx, "recent"); err != nil {
		t.Fatal(err)
	}
	entries[0].Title = "edited"
	entries[2].Status = "completed"
	entries = append(entries, core.Recording{ID: "offline", Status: "completed", Created: cutoff - 1000})
	n, err = s.Discover(ctx, entries, now.Add(72*time.Hour))
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	take(t, s, now, "late")
	take(t, s, now, "offline")
	take(t, s, now, "")
}

func TestResumeAndPurge(t *testing.T) {
	ctx, now := t.Context(), time.Now().Truncate(time.Millisecond)
	file := filepath.Join(t.TempDir(), "state.db")
	s := openStore(t, file)
	items := []core.Recording{{ID: "a", Status: "completed", Title: "Private", Created: now.Unix(), DurationMS: 12000}}
	if _, err := s.Discover(ctx, items, now); err != nil {
		t.Fatal(err)
	}
	j := take(t, s, now, "a")
	if err := s.SavePart(ctx, j.ID, "version", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, file)
	if _, ok, err := s.Part(ctx, j.ID, "other", 0); ok || err != nil {
		t.Fatal("reused stale chunk", err)
	}
	if v, ok, err := s.Part(ctx, j.ID, "version", 0); !ok || v != "" || err != nil {
		t.Fatal("lost checkpoint", err)
	}
	j = take(t, s, now, "a")
	j.Text = "protected transcript"
	j.Model = "local/cohere"
	if err := s.Stage(ctx, *j); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Part(ctx, j.ID, "version", 0); ok || err != nil {
		t.Fatal("checkpoint persisted after staging", err)
	}
	if err := s.Retry(ctx, j.ID, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	take(t, s, now, "")
	s.Close()
	s = openStore(t, file)
	recovered := take(t, s, now.Add(time.Second), "a")
	if recovered.Attempts != 1 || recovered.Text != j.Text || recovered.Model != j.Model || !recovered.Seen.Equal(now) {
		t.Fatalf("bad recovery: %+v", recovered)
	}
	if err := s.Done(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Discover(ctx, items, now); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	take(t, s, now, "")
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM jobs WHERE title!='' OR transcript!=''").Scan(&count); err != nil || count != 0 {
		t.Fatal("retained text", count, err)
	}
}

func TestTwoConsumersNeverTakeSameJob(t *testing.T) {
	s := openStore(t, ":memory:")
	now := time.Now()
	if _, err := s.Discover(t.Context(), []core.Recording{{ID: "only", Status: "completed", Created: now.Unix()}}, now); err != nil {
		t.Fatal(err)
	}
	out := make(chan *core.Job, 2)
	for range 2 {
		go func() {
			j, err := s.Take(t.Context(), now)
			if err != nil {
				t.Error(err)
			}
			out <- j
		}()
	}
	a, b := <-out, <-out
	if (a == nil) == (b == nil) {
		t.Fatalf("expected one claim, got %v %v", a, b)
	}
}

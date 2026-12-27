package core

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/yurifrl/swt/internal/httpx"
)

type pages []Page

func (p pages) List(_ context.Context, index int) (Page, error) {
	if index > len(p) {
		return Page{}, errors.New("unexpected page")
	}
	return p[index-1], nil
}
func (pages) Download(context.Context, string) ([]byte, error) { panic("unexpected download") }

type observed struct {
	Queue
	notes []Recording
}

func (o *observed) Discover(_ context.Context, notes []Recording, _ time.Time) (int, error) {
	o.notes = notes
	return len(notes), nil
}

func TestScanRequiresConsistentBaseline(t *testing.T) {
	first := Page{Items: []Recording{{ID: "a"}}, Total: 2}
	last := Page{Items: []Recording{{ID: "b"}}, Total: 2}
	for _, tc := range []struct {
		name    string
		listing pages
		full    bool
		want    int
	}{
		{"complete", pages{first, last}, true, 2},
		{"fastPath", pages{first}, false, 1},
		{"missingPage", pages{first}, true, 0},
		{"pageShift", pages{first, first}, true, 0},
		{"empty", pages{{Total: 2}}, true, 0},
		{"inconsistent", pages{first, {Items: last.Items, Total: 3}}, true, 0},
		{"emptyID", pages{{Items: []Recording{{}}, Total: 1}}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &observed{}
			worker := Worker{Source: tc.listing, Queue: q}
			n, err := worker.scan(t.Context(), tc.full)
			if n != tc.want || len(q.notes) != tc.want || (err == nil) != (tc.want > 0) {
				t.Fatalf("n=%d err=%v discovered=%d", n, err, len(q.notes))
			}
		})
	}
}

func TestBackoffHonorsRateLimit(t *testing.T) {
	if d := backoff(errors.New("timeout"), 0); d != 2*time.Second {
		t.Fatal(d)
	}
	if d := backoff(errors.New("timeout"), 100); d != 5*time.Minute {
		t.Fatal(d)
	}
	offline := fmt.Errorf("publish: %w", ErrVaultOffline)
	for attempts, want := range []int{2, 4, 8, 10, 10} {
		if got := backoff(offline, attempts); got != time.Duration(want)*time.Second {
			t.Fatalf("offline retry %d: %v", attempts, got)
		}
	}
	limited := fmt.Errorf("wrapped: %w", &httpx.StatusError{Code: 429, After: 9 * time.Minute})
	if d := backoff(limited, 1); d != 9*time.Minute {
		t.Fatal(d)
	}
}

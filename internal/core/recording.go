// Package core owns the recording pipeline and its adapter contracts.
package core

import (
	"context"
	"time"
)

type Recording struct {
	ID         string `json:"note_id"`
	Title      string `json:"note_title"`
	Created    int64  `json:"created_at"`
	DurationMS int64  `json:"audio_duration"`
	Status     string `json:"audio_status"`
	Recycled   bool   `json:"is_recycled"`
}

type Page struct {
	Items []Recording `json:"items"`
	Total int         `json:"total"`
}

type Job struct {
	Recording
	Seen        time.Time
	Attempts    int
	Model, Text string
}

type Source interface {
	List(context.Context, int) (Page, error)
	Download(context.Context, string) ([]byte, error)
}

type Transcriber interface {
	Transcribe(context.Context, Recording, []byte) (string, error)
	Name() string
}

type Vault interface {
	Publish(context.Context, Job) error
}

type Queue interface {
	Discover(context.Context, []Recording, time.Time) (int, error)
	Take(context.Context, time.Time) (*Job, error)
	Stage(context.Context, Job) error
	Retry(context.Context, string, time.Time) error
	Done(context.Context, string) error
}

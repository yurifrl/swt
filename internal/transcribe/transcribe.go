// Package transcribe routes each recording to exactly one configured engine.
// A local failure must never cause a remote upload.
package transcribe

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/yurifrl/swt/internal/core"
	"github.com/yurifrl/swt/internal/httpx"
	"golang.org/x/sync/errgroup"
)

const (
	localURL       = "http://127.0.0.1:18787"
	cloudURL       = "https://openrouter.ai/api/v1/audio/transcriptions"
	maxPart        = 18 << 20 // Leave room for base64 within the 25 MB HTTP limit.
	segmentSeconds = 180
)

var models = map[string]string{
	"cohere":   "cohere/transcribe-2-nano",
	"parakeet": "nvidia/parakeet-tdt-0.6b-v3",
}

type Checkpoints interface {
	Part(context.Context, string, string, int) (string, bool, error)
	SavePart(context.Context, string, string, int, string) error
}

type Service struct {
	model, endpoint, key string
	cache                Checkpoints
}

func New(backend, model, key string, cache Checkpoints) (*Service, error) {
	if _, ok := models[model]; !ok {
		return nil, errors.New("SWT_MODEL must be cohere or parakeet")
	}
	s := &Service{model: model, cache: cache}
	switch backend {
	case "local":
		s.endpoint = localURL
	case "openrouter":
		if key == "" {
			return nil, errors.New("OPENROUTER_API_KEY is required for OpenRouter")
		}
		s.endpoint, s.key = cloudURL, key
	default:
		return nil, errors.New("SWT_BACKEND must be local or openrouter")
	}
	return s, nil
}

func (s *Service) Name() string {
	if s.key != "" {
		return "openrouter/" + models[s.model]
	}
	return "local/" + models[s.model]
}

func (s *Service) Ready(ctx context.Context) bool {
	if s.key != "" {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint+"/readyz", nil)
	if err != nil {
		return false
	}
	data, err := httpx.Do(req, 4096)
	var health struct{ Model string }
	return err == nil && json.Unmarshal(data, &health) == nil && health.Model == s.model
}

func (s *Service) recognize(ctx context.Context, audio []byte) (string, error) {
	if len(audio) == 0 || len(audio) > maxPart {
		return "", errors.New("invalid segment size")
	}
	endpoint, kind, body := s.endpoint+"/transcribe", "audio/wav", audio
	if s.key != "" {
		endpoint, kind = s.endpoint, "application/json"
		// encoding/json serializes []byte as the raw base64 required by OpenRouter.
		var err error
		body, err = json.Marshal(map[string]any{
			"model":       models[s.model],
			"input_audio": map[string]any{"format": "wav", "data": audio},
			"provider":    map[string]any{"data_collection": "deny", "zdr": true},
		})
		if err != nil {
			return "", err
		}
	}
	timeout := 10 * time.Minute
	if s.key != "" {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("invalid transcriber endpoint")
	}
	req.Header.Set("Content-Type", kind)
	if s.key != "" {
		req.Header.Set("Authorization", "Bearer "+s.key)
	}
	data, err := httpx.Do(req, 2<<20)
	if err != nil {
		return "", err
	}
	var result struct {
		Text  *string
		Model string
	}
	if json.Unmarshal(data, &result) != nil || result.Text == nil {
		return "", errors.New("missing transcript")
	}
	if s.key == "" && result.Model != s.model {
		return "", errors.New("local model mismatch")
	}
	return strings.TrimSpace(*result.Text), nil
}

// Transcribe starts recognition while FFmpeg is still decoding. Keep order
// across concurrent replies and retain successful chunks until delivery staging.
func (s *Service) Transcribe(ctx context.Context, n core.Recording, audio []byte) (string, error) {
	// Let model loading overlap the download on a cold pod. Holding the
	// bounded input in memory avoids repeatedly fetching the same object.
	for !s.Ready(ctx) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
	}
	source := fmt.Sprintf("%s/pcm-v2-%d/%x", s.Name(), segmentSeconds, sha256.Sum256(audio))
	group, work := errgroup.WithContext(ctx)
	parallel := 1
	if s.key != "" {
		parallel = 3
	}
	group.SetLimit(parallel)
	var results []*string
	var samples int64
	decodeErr := decode(work, audio, func(wav []byte) {
		samples += int64(len(wav)-44) / 2
		i := len(results)
		result := new(string)
		results = append(results, result)
		group.Go(func() error {
			text, ok, err := s.cache.Part(work, n.ID, source, i)
			if err != nil {
				return err
			}
			if !ok {
				text, err = s.recognize(work, wav)
				if err != nil {
					return fmt.Errorf("part %d: %w", i+1, err)
				}
				if err = s.cache.SavePart(work, n.ID, source, i, text); err != nil {
					return err
				}
			}
			*result = text
			return nil
		})
	})
	if err := group.Wait(); err != nil {
		return "", err
	}
	if decodeErr != nil {
		return "", decodeErr
	}
	// FFmpeg may exit successfully after reading a damaged file. A few
	// dropped packets are normal, but a missing tail must not be published.
	if n.DurationMS-samples*1000/sampleRate > max(int64(3000), n.DurationMS/50) {
		return "", errors.New("decoded audio shorter than recording")
	}
	var parts []string
	for _, text := range results {
		if *text != "" {
			parts = append(parts, *text)
		}
	}
	if len(parts) == 0 {
		return "*No speech detected.*", nil
	}
	return strings.Join(parts, "\n\n"), nil
}

// Package httpx keeps private HTTP bodies and signed URLs out of errors.
package httpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

type StatusError struct {
	Code  int
	After time.Duration
}

func (e *StatusError) Error() string             { return fmt.Sprintf("HTTP %d", e.Code) }
func (e *StatusError) RetryAfter() time.Duration { return e.After }

func IsStatus(err error, code int) bool {
	var status *StatusError
	return errors.As(err, &status) && status.Code == code
}

var client = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func Do(req *http.Request, limit int64) ([]byte, error) {
	res, err := client.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, context.DeadlineExceeded
		}
		return nil, errors.New("network request failed")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var delay time.Duration
		header := res.Header.Get("Retry-After")
		if seconds, err := strconv.ParseUint(header, 10, 32); err == nil {
			delay = time.Duration(seconds) * time.Second
		} else if until, err := http.ParseTime(header); err == nil {
			delay = time.Until(until)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, &StatusError{res.StatusCode, delay}
	}
	if res.ContentLength > limit {
		return nil, errors.New("response too large")
	}
	// Avoid a second recording-sized buffer while downloading a large object.
	if res.ContentLength >= 0 {
		buf := make([]byte, res.ContentLength)
		if _, err := io.ReadFull(res.Body, buf); err != nil {
			return nil, errors.New("incomplete response")
		}
		return buf, nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, errors.New("incomplete response")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("response too large")
	}
	return data, nil
}

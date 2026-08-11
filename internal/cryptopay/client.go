package cryptopay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxResponseBytes = 256 << 10
	maxErrorBody     = 512
	retryBaseDelay   = 300 * time.Millisecond
)

type apiError struct {
	Method  string
	Path    string
	Status  int
	Message string
}

func (e *apiError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("cryptopay: %s %s: http %d", e.Method, e.Path, e.Status)
	}
	return fmt.Sprintf("cryptopay: %s %s: http %d: %s", e.Method, e.Path, e.Status, e.Message)
}

func (e *apiError) Unwrap() error {
	switch {
	case e.Status == http.StatusNotFound:
		return ErrNotFound
	case e.Status >= 500, e.Status == http.StatusTooManyRequests:
		return ErrUnavailable
	default:
		return ErrRejected
	}
}

type client struct {
	baseURL string
	apiKey  string
	http    *http.Client
	retries int
}

func (c *client) get(ctx context.Context, path string, out any) error {
	return c.call(ctx, http.MethodGet, path, nil, out)
}

func (c *client) post(ctx context.Context, path string, body, out any) error {
	return c.call(ctx, http.MethodPost, path, body, out)
}

func (c *client) call(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("cryptopay: encode request: %w", err)
		}
		payload = encoded
	}

	var last error
	for attempt := range c.retries {
		if attempt > 0 {
			if err := sleep(ctx, retryBaseDelay<<(attempt-1)); err != nil {
				return err
			}
		}

		err := c.attempt(ctx, method, path, payload, out)
		if err == nil {
			return nil
		}
		last = err

		if !errors.Is(err, ErrUnavailable) || ctx.Err() != nil || attempt == c.retries-1 {
			return err
		}
		slog.Warn("nowpayments call failed, retrying",
			"method", method, "path", path, "attempt", attempt+1, "error", err)
	}
	return last
}

func (c *client) attempt(ctx context.Context, method, path string, payload []byte, out any) error {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("cryptopay: build request: %w", err)
	}

	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cryptopay: %s %s: %w: %v", method, path, ErrUnavailable, networkReason(err))
	}
	defer drainAndClose(res.Body)

	if res.StatusCode >= 400 {
		return c.errorFrom(method, path, res)
	}
	if out == nil {
		return nil
	}

	decoded, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("cryptopay: %s %s: read response: %w", method, path, err)
	}
	if err := json.Unmarshal(decoded, out); err != nil {
		return fmt.Errorf("cryptopay: %s %s: decode response: %w", method, path, err)
	}
	return nil
}

func (c *client) errorFrom(method, path string, res *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBody*4))

	err := &apiError{
		Method:  method,
		Path:    path,
		Status:  res.StatusCode,
		Message: messageFrom(body),
	}
	slog.Warn("nowpayments returned an error",
		"method", method, "path", path, "status", res.StatusCode, "message", err.Message)
	return err
}

func messageFrom(body []byte) string {
	if len(bytes.TrimSpace(body)) == 0 {
		return ""
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return truncate(string(body))
	}
	for _, key := range []string{"message", "error", "code"} {
		if text, ok := payload[key].(string); ok && text != "" {
			return text
		}
	}
	return truncate(string(body))
}

func networkReason(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}
	return err
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func drainAndClose(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxErrorBody))
	_ = body.Close()
}

func truncate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= maxErrorBody {
		return value
	}
	return value[:maxErrorBody] + "…"
}

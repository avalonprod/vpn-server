package cardpay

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
	retryBaseDelay   = 400 * time.Millisecond
)

type apiError struct {
	Path    string
	Status  int
	Message string
}

func (e *apiError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("cardpay: POST %s: http %d", e.Path, e.Status)
	}
	return fmt.Sprintf("cardpay: POST %s: http %d: %s", e.Path, e.Status, e.Message)
}

func (e *apiError) Unwrap() error {
	switch {
	case e.Status >= 500, e.Status == http.StatusTooManyRequests:
		return ErrUnavailable
	default:
		return ErrRejected
	}
}

type refusal struct {
	Path    string
	Message string
}

func (e *refusal) Error() string {
	return fmt.Sprintf("cardpay: POST %s: %s", e.Path, e.Message)
}

func (e *refusal) Unwrap() error { return ErrRejected }

type envelope struct {
	Success bool            `json:"Success"`
	Message string          `json:"Message"`
	Model   json.RawMessage `json:"Model"`
}

type client struct {
	baseURL  string
	publicID string
	secret   string
	http     *http.Client
	retries  int
}

func (c *client) read(ctx context.Context, path string, body any) (*envelope, error) {
	return c.call(ctx, path, "", body, true)
}

func (c *client) write(ctx context.Context, path, requestID string, body any) (*envelope, error) {
	return c.call(ctx, path, requestID, body, requestID != "")
}

func (c *client) call(ctx context.Context, path, requestID string, body any, retryable bool) (*envelope, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("cardpay: encode request: %w", err)
	}

	var last error
	for attempt := range c.retries {
		if attempt > 0 {
			if err := sleep(ctx, retryBaseDelay<<(attempt-1)); err != nil {
				return nil, err
			}
		}

		out, err := c.attempt(ctx, path, requestID, payload)
		if err == nil {
			return out, nil
		}
		last = err

		if !retryable || !errors.Is(err, ErrUnavailable) || ctx.Err() != nil || attempt == c.retries-1 {
			return nil, err
		}
		slog.Warn("cloudpayments call failed, retrying",
			"path", path, "attempt", attempt+1, "error", err)
	}
	return nil, last
}

func (c *client) attempt(ctx context.Context, path, requestID string, payload []byte) (*envelope, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("cardpay: build request: %w", err)
	}

	req.SetBasicAuth(c.publicID, c.secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if requestID != "" {
		req.Header.Set("X-Request-ID", requestID)
	}

	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cardpay: POST %s: %w: %v", path, ErrUnavailable, networkReason(err))
	}
	defer drainAndClose(res.Body)

	if res.StatusCode >= 400 {
		return nil, c.errorFrom(path, res)
	}

	decoded, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("cardpay: POST %s: read response: %w", path, err)
	}

	var out envelope
	if err := json.Unmarshal(decoded, &out); err != nil {
		return nil, fmt.Errorf("cardpay: POST %s: decode response: %w", path, err)
	}
	return &out, nil
}

func (c *client) errorFrom(path string, res *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBody*4))

	err := &apiError{Path: path, Status: res.StatusCode, Message: messageFrom(body)}
	slog.Warn("cloudpayments returned an error",
		"path", path, "status", res.StatusCode, "message", err.Message)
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
	for _, key := range []string{"Message", "message", "error"} {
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

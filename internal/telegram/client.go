package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

type Client struct {
	token string
	http  *http.Client
}

type SendError struct {
	Code       int
	RetryAfter time.Duration
}

func (e *SendError) Error() string { return fmt.Sprintf("telegram: send failed (code %d)", e.Code) }

func NewClient(token string, transport http.RoundTripper) *Client {
	return &Client{token: token, http: &http.Client{
		Timeout: 10 * time.Second, Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *Client) Send(ctx context.Context, id int64, text string) error {
	if id <= 0 || c.token == "" {
		return errors.New("telegram: private recipient and bot token required")
	}
	body, err := json.Marshal(map[string]any{"chat_id": id, "text": text, "protect_content": true, "link_preview_options": map[string]bool{"is_disabled": true}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+c.token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return errors.New("telegram: invalid request")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return errors.New("telegram: transport unavailable")
	}
	defer res.Body.Close()
	var result struct {
		OK         bool `json:"ok"`
		ErrorCode  int  `json:"error_code"`
		Parameters struct {
			RetryAfter int64 `json:"retry_after"`
		} `json:"parameters"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&result) != nil {
		return &SendError{Code: res.StatusCode}
	}
	if res.StatusCode != http.StatusOK || !result.OK {
		code := result.ErrorCode
		if code == 0 {
			code = res.StatusCode
		}
		return &SendError{Code: code, RetryAfter: time.Duration(min(max(result.Parameters.RetryAfter, 0), 86400)) * time.Second}
	}
	return nil
}

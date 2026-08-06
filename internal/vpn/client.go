package vpn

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
	// Сколько тела ответа читать при ошибке: достаточно, чтобы увидеть
	// сообщение панели, и мало, чтобы не забить лог.
	maxErrorBody = 512
	// Потолок на тело подписки: приходит от внешней системы, и незакрытый
	// поток не должен съесть память процесса.
	maxSubscriptionBytes = 4 << 20
	retryBaseDelay       = 200 * time.Millisecond
)

// apiError — ответ панели с кодом ошибки. Сообщение вытаскивается по мере
// возможности: разные версии кладут его в разные поля, и полагаться на
// конкретную форму нельзя.
type apiError struct {
	Method  string
	Path    string
	Status  int
	Message string
}

func (e *apiError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("vpn: %s %s: http %d", e.Method, e.Path, e.Status)
	}
	return fmt.Sprintf("vpn: %s %s: http %d: %s", e.Method, e.Path, e.Status, e.Message)
}

// Ошибки 5xx и сетевые считаем временными: сверка их переживёт и повторит.
func (e *apiError) Unwrap() error {
	switch {
	case e.Status == http.StatusNotFound:
		return ErrNotFound
	case e.Status >= 500, e.Status == http.StatusTooManyRequests:
		return ErrUnavailable
	default:
		return nil
	}
}

// client — тонкий слой поверх net/http: авторизация, таймауты, повторы и
// разбор ошибок. Ничего про предметную область не знает.
type client struct {
	baseURL string
	token   string
	http    *http.Client
	retries int
}

func newClient(cfg Config) *client {
	return &client{
		baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		token:   cfg.Token,
		http:    &http.Client{Timeout: cfg.Timeout},
		retries: cfg.Retries,
	}
}

// get разбирает ответ в out, разворачивая конверт {"response": ...}.
func (c *client) get(ctx context.Context, path string, out any) error {
	return c.call(ctx, http.MethodGet, path, nil, out)
}

func (c *client) post(ctx context.Context, path string, body, out any) error {
	return c.call(ctx, http.MethodPost, path, body, out)
}

func (c *client) patch(ctx context.Context, path string, body, out any) error {
	return c.call(ctx, http.MethodPatch, path, body, out)
}

func (c *client) delete(ctx context.Context, path string) error {
	return c.call(ctx, http.MethodDelete, path, nil, nil)
}

// call выполняет запрос с повторами. Повторяются только те отказы, которые
// могут пройти со второй попытки: сеть и 5xx. Ошибка 4xx сама не исправится,
// и повторять её значит впустую задерживать сверку.
func (c *client) call(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("vpn: encode request: %w", err)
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

		if !retryable(err) || ctx.Err() != nil {
			return err
		}
		slog.Warn("remnawave call failed, retrying",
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
		return fmt.Errorf("vpn: build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("vpn: %s %s: %w: %v", method, path, ErrUnavailable, err)
	}
	defer drainAndClose(res.Body)

	if res.StatusCode >= 400 {
		return c.errorFrom(method, path, res)
	}
	if out == nil {
		return nil
	}

	// Конверт разворачивается здесь: наружу уходит только полезная часть.
	var wrapper json.RawMessage
	if err := json.NewDecoder(res.Body).Decode(&envelope[*json.RawMessage]{Response: &wrapper}); err != nil {
		return fmt.Errorf("vpn: %s %s: decode response: %w", method, path, err)
	}
	if len(wrapper) == 0 {
		return fmt.Errorf("vpn: %s %s: response is empty", method, path)
	}

	if err := json.Unmarshal(wrapper, out); err != nil {
		return fmt.Errorf("vpn: %s %s: decode response: %w", method, path, err)
	}
	return nil
}

// raw отдаёт тело как есть — для подписки, которая приходит не в JSON.
func (c *client) raw(ctx context.Context, path string) ([]byte, string, error) {
	var (
		body        []byte
		contentType string
		last        error
	)

	for attempt := range c.retries {
		if attempt > 0 {
			if err := sleep(ctx, retryBaseDelay<<(attempt-1)); err != nil {
				return nil, "", err
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
		if err != nil {
			return nil, "", fmt.Errorf("vpn: build request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+c.token)

		res, err := c.http.Do(req)
		if err != nil {
			last = fmt.Errorf("vpn: GET %s: %w: %v", path, ErrUnavailable, err)
			if ctx.Err() != nil {
				return nil, "", last
			}
			continue
		}

		if res.StatusCode >= 400 {
			last = c.errorFrom(http.MethodGet, path, res)
			drainAndClose(res.Body)
			if !retryable(last) {
				return nil, "", last
			}
			continue
		}

		body, err = io.ReadAll(io.LimitReader(res.Body, maxSubscriptionBytes))
		contentType = res.Header.Get("Content-Type")
		drainAndClose(res.Body)

		if err != nil {
			return nil, "", fmt.Errorf("vpn: GET %s: read body: %w", path, err)
		}
		return body, contentType, nil
	}
	return nil, "", last
}

// errorFrom печатает настоящий ответ панели и превращает его в ошибку.
// Тело в лог попадает целиком (в пределах лимита): по коду и сообщению
// панели видно, что именно ей не понравилось.
func (c *client) errorFrom(method, path string, res *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBody*4))

	err := &apiError{
		Method:  method,
		Path:    path,
		Status:  res.StatusCode,
		Message: messageFrom(body),
	}

	slog.Warn("remnawave returned an error",
		"method", method, "path", path, "status", res.StatusCode,
		"body", truncate(string(body)))
	return err
}

// messageFrom достаёт человекочитаемое сообщение из тела ошибки. Форма конверта
// у разных версий панели разная, поэтому пробуем несколько известных полей
// и откатываемся к сырому тексту.
func messageFrom(body []byte) string {
	if len(bytes.TrimSpace(body)) == 0 {
		return ""
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return truncate(string(body))
	}

	for _, key := range []string{"message", "error", "detail", "title"} {
		switch value := payload[key].(type) {
		case string:
			if value != "" {
				return value
			}
		case []any:
			if joined := joinStrings(value); joined != "" {
				return joined
			}
		}
	}
	return truncate(string(body))
}

func joinStrings(values []any) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		if text, ok := value.(string); ok && text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "; ")
}

func retryable(err error) bool {
	return errors.Is(err, ErrUnavailable)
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

// drainAndClose дочитывает остаток тела, чтобы соединение вернулось в пул,
// а не закрывалось после каждого запроса.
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

// pathEscape экранирует значение, попадающее в путь: имя пользователя и
// короткий идентификатор приходят из базы, но пришли туда снаружи.
func pathEscape(value string) string { return url.PathEscape(value) }

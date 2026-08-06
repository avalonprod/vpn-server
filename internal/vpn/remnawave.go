package vpn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	remapi "github.com/Jolymmiles/remnawave-api-go/v2/api"
)

const (
	defaultTimeout    = 15 * time.Second
	defaultRetries    = 3
	maxSubscriptionKB = 4096
)

type Config struct {
	BaseURL string
	Token   string
	Timeout time.Duration
	Retries int
}

func (c Config) Enabled() bool { return strings.TrimSpace(c.BaseURL) != "" }

// Remnawave — реализация Provider поверх community-SDK. Версия SDK
// зафиксирована под версию панели: несовпадение ломает типы ответов.
type Remnawave struct {
	client *remapi.ClientExt
	cfg    Config
}

func New(cfg Config) (*Remnawave, error) {
	if !cfg.Enabled() {
		return nil, errors.New("vpn: base url is required")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("vpn: token is required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.Retries <= 0 {
		cfg.Retries = defaultRetries
	}

	base, err := remapi.NewClient(strings.TrimRight(cfg.BaseURL, "/"),
		remapi.StaticToken{Token: cfg.Token})
	if err != nil {
		return nil, fmt.Errorf("vpn: client: %w", err)
	}

	return &Remnawave{client: remapi.NewClientExt(base), cfg: cfg}, nil
}

func (r *Remnawave) EnsureSquad(ctx context.Context, name string, inboundTags []string) (string, error) {
	inbounds, err := r.resolveInbounds(ctx, inboundTags)
	if err != nil {
		return "", err
	}

	existing, err := r.findSquad(ctx, name)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}

	if errors.Is(err, ErrNotFound) {
		return r.createSquad(ctx, name, inbounds)
	}

	// Сквад есть. Обновляем, только если набор инбаундов действительно другой:
	// лишний вызов панели ничего не меняет, но нагружает её на каждом проходе.
	if sameUUIDs(squadInboundUUIDs(existing), inbounds) {
		return existing.UUID.String(), nil
	}

	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.InternalSquadUpdateInternalSquadRes, error) {
		return r.client.InternalSquad().UpdateInternalSquad(ctx, &remapi.UpdateInternalSquadRequest{
			UUID:     existing.UUID,
			Inbounds: inbounds,
		})
	})
	if err != nil {
		return "", err
	}

	switch v := res.(type) {
	case *remapi.InternalSquadResponseResponse:
		return v.Response.UUID.String(), nil
	default:
		return "", responseError("update squad", res)
	}
}

func (r *Remnawave) createSquad(ctx context.Context, name string, inbounds []uuid.UUID) (string, error) {
	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.InternalSquadCreateInternalSquadRes, error) {
		return r.client.InternalSquad().CreateInternalSquad(ctx, &remapi.CreateInternalSquadRequest{
			Name:     name,
			Inbounds: inbounds,
		})
	})
	if err != nil {
		return "", err
	}

	switch v := res.(type) {
	case *remapi.InternalSquadResponseResponse:
		return v.Response.UUID.String(), nil
	case *remapi.InternalSquadCreateInternalSquadConflict:
		// Сквад успели создать между чтением и записью. Это не ошибка:
		// перечитываем и берём существующий.
		squad, err := r.findSquad(ctx, name)
		if err != nil {
			return "", err
		}
		return squad.UUID.String(), nil
	default:
		return "", responseError("create squad", res)
	}
}

func (r *Remnawave) findSquad(ctx context.Context, name string) (*remapi.InternalSquad, error) {
	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.InternalSquadGetInternalSquadsRes, error) {
		return r.client.InternalSquad().GetInternalSquads(ctx)
	})
	if err != nil {
		return nil, err
	}

	switch v := res.(type) {
	case *remapi.InternalSquadsResponse:
		for i := range v.Response.InternalSquads {
			if v.Response.InternalSquads[i].Name == name {
				return &v.Response.InternalSquads[i], nil
			}
		}
		return nil, ErrNotFound
	default:
		return nil, responseError("list squads", res)
	}
}

// resolveInbounds переводит теги в UUID: сквад принимает идентификаторы, а
// в нашей базе локации описаны тегами — они читаемы и не меняются при
// пересоздании профиля конфигурации.
func (r *Remnawave) resolveInbounds(ctx context.Context, tags []string) ([]uuid.UUID, error) {
	if len(tags) == 0 {
		return []uuid.UUID{}, nil
	}

	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.ConfigProfileGetAllInboundsRes, error) {
		return r.client.ConfigProfile().GetAllInbounds(ctx)
	})
	if err != nil {
		return nil, err
	}

	byTag := map[string]uuid.UUID{}
	switch v := res.(type) {
	case *remapi.InboundsResponse:
		for _, inbound := range v.Response.Inbounds {
			byTag[inbound.Tag] = inbound.UUID
		}
	default:
		return nil, responseError("list inbounds", res)
	}

	out := make([]uuid.UUID, 0, len(tags))
	var unknown []string
	for _, tag := range tags {
		id, ok := byTag[tag]
		if !ok {
			unknown = append(unknown, tag)
			continue
		}
		out = append(out, id)
	}

	// Неизвестный тег — ошибка данных, а не повод молча выдать урезанный
	// доступ: сотрудники остались бы без локации, и никто бы не заметил.
	if len(unknown) > 0 {
		return nil, fmt.Errorf("vpn: unknown inbound tags: %s", strings.Join(unknown, ", "))
	}
	return out, nil
}

func (r *Remnawave) ListInbounds(ctx context.Context) ([]Inbound, error) {
	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.ConfigProfileGetAllInboundsRes, error) {
		return r.client.ConfigProfile().GetAllInbounds(ctx)
	})
	if err != nil {
		return nil, err
	}

	switch v := res.(type) {
	case *remapi.InboundsResponse:
		out := make([]Inbound, 0, len(v.Response.Inbounds))
		for _, inbound := range v.Response.Inbounds {
			out = append(out, Inbound{
				Tag:     inbound.Tag,
				Type:    inbound.Type,
				Port:    int(inbound.Port.Or(0)),
				Profile: inbound.ProfileUuid.String(),
				UsedBy:  []string{},
			})
		}
		return out, nil
	default:
		return nil, responseError("list inbounds", res)
	}
}

func (r *Remnawave) EnsureUser(ctx context.Context, spec UserSpec) (string, error) {
	squads, err := parseUUIDs(spec.SquadUUIDs)
	if err != nil {
		return "", err
	}

	existing, err := r.findUser(ctx, spec.Username)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}

	if errors.Is(err, ErrNotFound) {
		return r.createUser(ctx, spec, squads)
	}
	return r.updateUser(ctx, existing, spec, squads)
}

func (r *Remnawave) createUser(ctx context.Context, spec UserSpec, squads []uuid.UUID) (string, error) {
	req := &remapi.CreateUserRequest{
		Username:             spec.Username,
		Status:               remapi.NewOptCreateUserRequestStatus(createStatus(spec.Enabled)),
		TrafficLimitBytes:    remapi.NewOptFloat64(float64(spec.TrafficLimit)),
		ExpireAt:             spec.ExpiresAt,
		ActiveInternalSquads: squads,
	}
	if spec.DeviceLimit > 0 {
		req.HwidDeviceLimit = remapi.NewOptInt(spec.DeviceLimit)
	}

	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.UsersCreateUserRes, error) {
		return r.client.Users().CreateUser(ctx, req)
	})
	if err != nil {
		return "", err
	}

	switch v := res.(type) {
	case *remapi.UserResponse:
		return v.Response.UUID.String(), nil
	default:
		return "", responseError("create user", res)
	}
}

func (r *Remnawave) updateUser(ctx context.Context, existing *remapi.UserItemInfo, spec UserSpec, squads []uuid.UUID) (string, error) {
	if userMatches(existing, spec, squads) {
		return existing.UUID.String(), nil
	}

	req := &remapi.UpdateUserRequest{
		UUID:                 remapi.NewOptUUID(existing.UUID),
		Status:               remapi.NewOptUpdateUserRequestStatus(updateStatus(spec.Enabled)),
		TrafficLimitBytes:    remapi.NewOptFloat64(float64(spec.TrafficLimit)),
		ExpireAt:             remapi.NewOptDateTime(spec.ExpiresAt),
		ActiveInternalSquads: squads,
	}
	if spec.DeviceLimit > 0 {
		req.HwidDeviceLimit = remapi.NewOptNilInt(spec.DeviceLimit)
	}

	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.UsersUpdateUserRes, error) {
		return r.client.Users().UpdateUser(ctx, req)
	})
	if err != nil {
		return "", err
	}

	switch v := res.(type) {
	case *remapi.UserResponse:
		return v.Response.UUID.String(), nil
	default:
		return "", responseError("update user", res)
	}
}

func (r *Remnawave) findUser(ctx context.Context, username string) (*remapi.UserItemInfo, error) {
	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.UsersGetUserByUsernameRes, error) {
		return r.client.Users().GetUserByUsername(ctx, username)
	})
	if err != nil {
		return nil, err
	}

	switch v := res.(type) {
	case *remapi.UserResponse:
		return &v.Response, nil
	case *remapi.NotFoundError:
		return nil, ErrNotFound
	default:
		return nil, responseError("get user by username", res)
	}
}

func (r *Remnawave) DeleteUser(ctx context.Context, id string) error {
	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.UsersDeleteUserRes, error) {
		return r.client.Users().DeleteUser(ctx, id)
	})
	if err != nil {
		return err
	}

	switch res.(type) {
	case *remapi.DeleteResponse:
		return nil
	case *remapi.NotFoundError:
		// Уже удалён — это желаемое состояние, а не ошибка.
		return nil
	default:
		return responseError("delete user", res)
	}
}

func (r *Remnawave) GetUsage(ctx context.Context, id string) (Usage, error) {
	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.UsersGetUserByUuidRes, error) {
		return r.client.Users().GetUserByUuid(ctx, id)
	})
	if err != nil {
		return Usage{}, err
	}

	switch v := res.(type) {
	case *remapi.UserResponse:
		return Usage{
			CounterBytes: int64(v.Response.UserTraffic.UsedTrafficBytes),
			Online:       !v.Response.UserTraffic.OnlineAt.Null,
			Status:       string(v.Response.Status.Or(remapi.UserItemInfoStatusACTIVE)),
		}, nil
	case *remapi.NotFoundError:
		return Usage{}, ErrNotFound
	default:
		return Usage{}, responseError("get user", res)
	}
}

func (r *Remnawave) GetSubscription(ctx context.Context, shortUUID, userAgent string) (Subscription, error) {
	clientType, byType := clientTypeFor(userAgent)

	if byType {
		res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.SubscriptionGetSubscriptionByClientTypeOK, error) {
			return r.client.Subscription().GetSubscriptionByClientType(ctx,
				remapi.SubscriptionGetSubscriptionByClientTypeParams{
					ClientType: clientType,
					ShortUuid:  shortUUID,
				})
		})
		if err != nil {
			return Subscription{}, err
		}
		return readSubscription(res.Data, contentTypeFor(clientType))
	}

	res, err := call(ctx, r.cfg, func(ctx context.Context) (remapi.SubscriptionGetSubscriptionOK, error) {
		return r.client.Subscription().GetSubscription(ctx, shortUUID)
	})
	if err != nil {
		return Subscription{}, err
	}
	return readSubscription(res.Data, "text/plain; charset=utf-8")
}

func readSubscription(body io.Reader, contentType string) (Subscription, error) {
	if body == nil {
		return Subscription{}, fmt.Errorf("vpn: empty subscription body")
	}

	// Размер ограничен: тело приходит от внешней системы, и незакрытый поток
	// не должен съесть память процесса.
	data, err := io.ReadAll(io.LimitReader(body, maxSubscriptionKB*1024))
	if err != nil {
		return Subscription{}, fmt.Errorf("vpn: read subscription: %w", err)
	}
	return Subscription{Body: data, ContentType: contentType}, nil
}

func createStatus(enabled bool) remapi.CreateUserRequestStatus {
	if enabled {
		return remapi.CreateUserRequestStatusACTIVE
	}
	return remapi.CreateUserRequestStatusDISABLED
}

func updateStatus(enabled bool) remapi.UpdateUserRequestStatus {
	if enabled {
		return remapi.UpdateUserRequestStatusACTIVE
	}
	return remapi.UpdateUserRequestStatusDISABLED
}

// userMatches — сравнение желаемого состояния с текущим. Нужно ради
// идемпотентности: без него каждый проход сверки писал бы в панель.
func userMatches(existing *remapi.UserItemInfo, spec UserSpec, squads []uuid.UUID) bool {
	wantStatus := remapi.UserItemInfoStatusACTIVE
	if !spec.Enabled {
		wantStatus = remapi.UserItemInfoStatusDISABLED
	}

	// Панель сама переводит исчерпавшего лимит в LIMITED, а просроченного —
	// в EXPIRED. Возвращать его в ACTIVE не нужно: это не наше расхождение.
	current := existing.Status.Or(remapi.UserItemInfoStatusACTIVE)
	statusOK := current == wantStatus ||
		(wantStatus == remapi.UserItemInfoStatusACTIVE &&
			(current == remapi.UserItemInfoStatusLIMITED || current == remapi.UserItemInfoStatusEXPIRED))

	if !statusOK {
		return false
	}
	if int64(existing.TrafficLimitBytes.Or(0)) != spec.TrafficLimit {
		return false
	}
	if !existing.ExpireAt.Truncate(time.Second).Equal(spec.ExpiresAt.Truncate(time.Second)) {
		return false
	}
	if spec.DeviceLimit > 0 && existing.HwidDeviceLimit.Or(0) != spec.DeviceLimit {
		return false
	}

	current2 := make([]uuid.UUID, 0, len(existing.ActiveInternalSquads))
	for _, squad := range existing.ActiveInternalSquads {
		current2 = append(current2, squad.UUID)
	}
	return sameUUIDs(current2, squads)
}

func squadInboundUUIDs(squad *remapi.InternalSquad) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(squad.Inbounds))
	for _, inbound := range squad.Inbounds {
		out = append(out, inbound.UUID)
	}
	return out
}

func sameUUIDs(a, b []uuid.UUID) bool {
	if len(a) != len(b) {
		return false
	}

	seen := make(map[uuid.UUID]int, len(a))
	for _, id := range a {
		seen[id]++
	}
	for _, id := range b {
		seen[id]--
		if seen[id] < 0 {
			return false
		}
	}
	return true
}

func parseUUIDs(values []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		parsed, err := uuid.Parse(value)
		if err != nil {
			return nil, fmt.Errorf("vpn: bad uuid %q: %w", value, err)
		}
		out = append(out, parsed)
	}
	return out, nil
}

// responseError разбирает варианты ответа SDK. Ошибка приходит не только через
// err: панель отвечает типом-вариантом, и приведение без проверки даст панику.
func responseError(what string, res any) error {
	switch v := res.(type) {
	case *remapi.NotFoundError:
		return ErrNotFound
	case *remapi.BadRequestError:
		return fmt.Errorf("vpn: %s: bad request: %s", what, v.Message)
	case *remapi.InternalServerError:
		return fmt.Errorf("vpn: %s: %w", what, ErrUnavailable)
	case nil:
		return fmt.Errorf("vpn: %s: empty response", what)
	default:
		return fmt.Errorf("vpn: %s: unexpected response %T", what, res)
	}
}

// call выполняет запрос с таймаутом и повторами: панель может быть недоступна,
// а сверка обязана это пережить и повторить позже.
func call[T any](ctx context.Context, cfg Config, fn func(context.Context) (T, error)) (T, error) {
	var (
		zero T
		last error
	)

	for attempt := range cfg.Retries {
		if attempt > 0 {
			// Backoff: 200 мс, 400 мс, 800 мс — не заваливаем поднимающуюся панель.
			delay := time.Duration(200<<(attempt-1)) * time.Millisecond
			select {
			case <-ctx.Done():
				return zero, ctx.Err()
			case <-time.After(delay):
			}
		}

		attemptCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
		result, err := fn(attemptCtx)
		cancel()

		if err == nil {
			return result, nil
		}
		last = err

		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		slog.Warn("remnawave call failed, retrying", "attempt", attempt+1, "error", err)
	}
	return zero, fmt.Errorf("vpn: %w: %v", ErrUnavailable, last)
}

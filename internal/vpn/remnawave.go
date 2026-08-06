package vpn

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	defaultTimeout = 15 * time.Second
	defaultRetries = 3
)

type Config struct {
	BaseURL string
	Token   string
	Timeout time.Duration
	Retries int
}

func (c Config) Enabled() bool { return strings.TrimSpace(c.BaseURL) != "" }

// Remnawave — клиент панели поверх её HTTP API.
//
// Сгенерированный SDK здесь не используется намеренно: он разбирает только
// те формы ответа, что описаны в спецификации его версии, и на панели другой
// версии падает с невнятным «statusCode (field required)» ещё до того, как
// доберётся до нужных нам полей. Свой разбор берёт из ответа ровно то, что
// требуется, и терпим к остальному.
type Remnawave struct {
	api *client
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

	return &Remnawave{api: newClient(cfg)}, nil
}

func (r *Remnawave) ListInbounds(ctx context.Context) ([]Inbound, error) {
	var payload inboundListDTO
	if err := r.api.get(ctx, "/api/config-profiles/inbounds", &payload); err != nil {
		return nil, err
	}

	inbounds := make([]Inbound, 0, len(payload.Inbounds))
	for _, item := range payload.Inbounds {
		if item.Tag == "" {
			continue
		}
		inbounds = append(inbounds, Inbound{
			Tag:     item.Tag,
			Type:    item.Type,
			Port:    item.Port.Int(),
			Profile: item.ProfileUUID,
			UsedBy:  []string{},
		})
	}
	return inbounds, nil
}

func (r *Remnawave) EnsureSquad(ctx context.Context, name string, inboundTags []string) (string, error) {
	inbounds, err := r.resolveInbounds(ctx, inboundTags)
	if err != nil {
		return "", err
	}

	existing, err := r.findSquad(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return r.createSquad(ctx, name, inbounds)
	}
	if err != nil {
		return "", err
	}

	// Обновляем, только если набор инбаундов действительно другой: иначе
	// каждый проход сверки писал бы в панель без всякой причины.
	if sameSet(squadInbounds(existing), inbounds) {
		return existing.UUID, nil
	}

	var updated squadDTO
	err = r.api.patch(ctx, "/api/internal-squads", updateSquadReq{
		UUID:     existing.UUID,
		Inbounds: inbounds,
	}, &updated)
	if err != nil {
		return "", err
	}
	return updated.UUID, nil
}

func (r *Remnawave) createSquad(ctx context.Context, name string, inbounds []string) (string, error) {
	var created squadDTO

	err := r.api.post(ctx, "/api/internal-squads", createSquadReq{
		Name:     name,
		Inbounds: inbounds,
	}, &created)

	// Сквад успели создать между чтением и записью — не ошибка: перечитываем.
	if isConflict(err) {
		existing, findErr := r.findSquad(ctx, name)
		if findErr != nil {
			return "", findErr
		}
		return existing.UUID, nil
	}
	if err != nil {
		return "", err
	}
	return created.UUID, nil
}

func (r *Remnawave) findSquad(ctx context.Context, name string) (*squadDTO, error) {
	var payload squadListDTO
	if err := r.api.get(ctx, "/api/internal-squads", &payload); err != nil {
		return nil, err
	}

	for i := range payload.InternalSquads {
		if payload.InternalSquads[i].Name == name {
			return &payload.InternalSquads[i], nil
		}
	}
	return nil, ErrNotFound
}

// resolveInbounds переводит теги в идентификаторы: сквад принимает UUID, а
// локации у нас описаны тегами — они читаемы и переживают пересоздание
// профиля конфигурации.
func (r *Remnawave) resolveInbounds(ctx context.Context, tags []string) ([]string, error) {
	if len(tags) == 0 {
		return []string{}, nil
	}

	var payload inboundListDTO
	if err := r.api.get(ctx, "/api/config-profiles/inbounds", &payload); err != nil {
		return nil, err
	}

	ids := make(map[string]string, len(payload.Inbounds))
	for _, inbound := range payload.Inbounds {
		ids[inbound.Tag] = inbound.UUID
	}

	out := make([]string, 0, len(tags))
	var unknown []string
	for _, tag := range tags {
		id, ok := ids[tag]
		if !ok || id == "" {
			unknown = append(unknown, tag)
			continue
		}
		out = append(out, id)
	}

	// Неизвестный тег — ошибка данных, а не повод молча выдать урезанный
	// доступ: сотрудники остались бы без локации, и никто бы не заметил.
	if len(unknown) > 0 {
		return nil, fmt.Errorf("vpn: panel has no inbounds with tags: %s", strings.Join(unknown, ", "))
	}
	return out, nil
}

func (r *Remnawave) EnsureUser(ctx context.Context, spec UserSpec) (User, error) {
	existing, err := r.findUser(ctx, spec.Username)
	if errors.Is(err, ErrNotFound) {
		return r.createUser(ctx, spec)
	}
	if err != nil {
		return User{}, err
	}

	if userMatches(existing, spec) {
		return User{UUID: existing.UUID, ShortUUID: existing.ShortUUID}, nil
	}

	var updated userDTO
	err = r.api.patch(ctx, "/api/users", updateUserReq{
		UUID:         existing.UUID,
		Status:       statusFor(spec.Enabled),
		TrafficLimit: spec.TrafficLimit,
		ExpireAt:     formatTime(spec.ExpiresAt),
		DeviceLimit:  deviceLimit(spec.DeviceLimit),
		Squads:       spec.SquadUUIDs,
	}, &updated)
	if err != nil {
		return User{}, err
	}
	return User{UUID: updated.UUID, ShortUUID: updated.ShortUUID}, nil
}

func (r *Remnawave) createUser(ctx context.Context, spec UserSpec) (User, error) {
	var created userDTO

	err := r.api.post(ctx, "/api/users", createUserReq{
		Username:     spec.Username,
		Status:       statusFor(spec.Enabled),
		TrafficLimit: spec.TrafficLimit,
		ExpireAt:     formatTime(spec.ExpiresAt),
		DeviceLimit:  deviceLimit(spec.DeviceLimit),
		Squads:       spec.SquadUUIDs,
	}, &created)

	// Пользователя успели создать параллельно — перечитываем существующего.
	if isConflict(err) {
		existing, findErr := r.findUser(ctx, spec.Username)
		if findErr != nil {
			return User{}, findErr
		}
		return User{UUID: existing.UUID, ShortUUID: existing.ShortUUID}, nil
	}
	if err != nil {
		return User{}, err
	}
	return User{UUID: created.UUID, ShortUUID: created.ShortUUID}, nil
}

func (r *Remnawave) findUser(ctx context.Context, username string) (*userDTO, error) {
	var user userDTO
	if err := r.api.get(ctx, "/api/users/by-username/"+pathEscape(username), &user); err != nil {
		return nil, err
	}
	if user.UUID == "" {
		return nil, ErrNotFound
	}
	return &user, nil
}

func (r *Remnawave) DeleteUser(ctx context.Context, uuid string) error {
	err := r.api.delete(ctx, "/api/users/"+pathEscape(uuid))
	if errors.Is(err, ErrNotFound) {
		// Уже удалён — это желаемое состояние, а не ошибка.
		return nil
	}
	return err
}

func (r *Remnawave) GetUsage(ctx context.Context, uuid string) (Usage, error) {
	var user userDTO
	if err := r.api.get(ctx, "/api/users/"+pathEscape(uuid), &user); err != nil {
		return Usage{}, err
	}

	return Usage{
		CounterBytes: user.Traffic.UsedTrafficBytes.Int64(),
		Online:       user.Traffic.OnlineAt != nil && *user.Traffic.OnlineAt != "",
		Status:       user.Status,
	}, nil
}

func (r *Remnawave) GetSubscription(ctx context.Context, shortUUID, userAgent string) (Subscription, error) {
	path := "/api/sub/" + pathEscape(shortUUID)

	// Клиентам, которым нужен особый формат, панель отдаёт его отдельной
	// ручкой. Остальным подходит базовый список.
	if format, ok := clientFormatFor(userAgent); ok {
		path += "/" + format
	}

	body, contentType, err := r.api.raw(ctx, path)
	if err != nil {
		return Subscription{}, err
	}
	if len(body) == 0 {
		return Subscription{}, fmt.Errorf("vpn: subscription %s: empty body", shortUUID)
	}

	// Тип содержимого берём у панели, но не пробрасываем ничего сверх него:
	// служебные заголовки выдали бы источник.
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	return Subscription{Body: body, ContentType: contentType}, nil
}

// userMatches сравнивает желаемое состояние с текущим. Нужно ради
// идемпотентности: без него каждый проход сверки писал бы в панель.
func userMatches(existing *userDTO, spec UserSpec) bool {
	if !statusMatches(existing.Status, spec.Enabled) {
		return false
	}
	if existing.TrafficLimitBytes.Int64() != spec.TrafficLimit {
		return false
	}
	if !existing.ExpireAt.Truncate(time.Second).Equal(spec.ExpiresAt.UTC().Truncate(time.Second)) {
		return false
	}
	if spec.DeviceLimit > 0 && existing.HwidDeviceLimit.Int() != spec.DeviceLimit {
		return false
	}

	current := make([]string, 0, len(existing.Squads))
	for _, squad := range existing.Squads {
		current = append(current, squad.UUID)
	}
	return sameSet(current, spec.SquadUUIDs)
}

// statusMatches: панель сама переводит исчерпавшего лимит в LIMITED, а
// просроченного — в EXPIRED. Возвращать таких в ACTIVE не нужно, это не наше
// расхождение, и попытка «починить» его гоняла бы запросы по кругу.
func statusMatches(current string, enabled bool) bool {
	if enabled {
		return current == statusActive || current == statusLimited || current == statusExpired
	}
	return current == statusDisabled
}

func squadInbounds(squad *squadDTO) []string {
	out := make([]string, 0, len(squad.Inbounds))
	for _, inbound := range squad.Inbounds {
		out = append(out, inbound.UUID)
	}
	return out
}

func deviceLimit(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}

func isConflict(err error) bool {
	var apiErr *apiError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict
}

// sameSet сравнивает наборы без учёта порядка и повторов.
func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	seen := make(map[string]int, len(a))
	for _, value := range a {
		seen[value]++
	}
	for _, value := range b {
		seen[value]--
		if seen[value] < 0 {
			return false
		}
	}
	return true
}

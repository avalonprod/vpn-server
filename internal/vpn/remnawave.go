package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	defaultTimeout = 15 * time.Second
	defaultRetries = 3

	userScanPageSize = 500
	maxUserScanPages = 20
)

var neverExpires = time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)

type Config struct {
	BaseURL string
	Token   string
	Timeout time.Duration
	Retries int
}

func (c Config) Enabled() bool { return strings.TrimSpace(c.BaseURL) != "" }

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
		})
	}
	return inbounds, nil
}

func (r *Remnawave) ListNodes(ctx context.Context) ([]Node, error) {
	var payload []nodeDTO
	if err := r.api.get(ctx, "/api/nodes", &payload); err != nil {
		return nil, err
	}

	nodes := make([]Node, 0, len(payload))
	for _, item := range payload {
		if item.UUID == "" {
			continue
		}

		message := ""
		if item.LastStatusMessage != nil {
			message = strings.TrimSpace(*item.LastStatusMessage)
		}

		nodes = append(nodes, Node{
			UUID:        item.UUID,
			Name:        item.Name,
			Disabled:    item.IsDisabled.value() != nil && *item.IsDisabled.value(),
			Connected:   item.IsConnected.value(),
			XrayRunning: item.IsXrayRunning.value(),
			Message:     message,
		})
	}
	return nodes, nil
}

func (r *Remnawave) ResolveSquad(ctx context.Context, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", errors.New("vpn: squad is not configured")
	}

	var payload squadListDTO
	if err := r.api.get(ctx, "/api/internal-squads", &payload); err != nil {
		return "", err
	}

	names := make([]string, 0, len(payload.InternalSquads))
	for i := range payload.InternalSquads {
		squad := &payload.InternalSquads[i]
		if squad.UUID == ref || strings.EqualFold(squad.Name, ref) {
			return squad.UUID, nil
		}
		names = append(names, squad.Name)
	}

	if len(names) == 0 {
		return "", fmt.Errorf("vpn: panel has no internal squads, create one and put its name into REMNAWAVE_SQUAD")
	}
	return "", fmt.Errorf("vpn: panel has no squad %q, available: %s", ref, strings.Join(names, ", "))
}

func accountOf(user *userDTO, path string, raw []byte) (User, error) {
	key := user.key()
	if key == "" || user.ShortUUID == "" {
		return User{}, fmt.Errorf(
			"vpn: %s returned user %q without an id or shortUuid, fields: %s, answer: %s",
			path, user.Username, fieldNames(raw), truncate(string(raw)))
	}
	return User{UUID: key, ShortUUID: user.ShortUUID}, nil
}

func fieldNames(raw []byte) string {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "(не разобрать)"
	}

	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, " ")
}

func (r *Remnawave) EnsureUser(ctx context.Context, spec UserSpec) (User, error) {
	existing, existingRaw, err := r.findUser(ctx, spec.Username)
	if errors.Is(err, ErrNotFound) {
		return r.createUser(ctx, spec)
	}
	if err != nil {
		return User{}, err
	}

	return r.syncUser(ctx, existing, existingRaw, spec, "GET /api/users/by-username")
}

func (r *Remnawave) syncUser(ctx context.Context, existing *userDTO,
	existingRaw []byte, spec UserSpec, path string) (User, error) {

	if userMatches(existing, spec) {
		return accountOf(existing, path, existingRaw)
	}

	var updatedRaw json.RawMessage
	err := r.api.patch(ctx, "/api/users", updateUserReq{
		UUID:         existing.UUID,
		ID:           existing.ID.Int64(),
		Status:       statusFor(spec.Enabled),
		TrafficLimit: spec.TrafficLimit,
		ExpireAt:     formatTime(neverExpires),
		DeviceLimit:  deviceLimit(spec.DeviceLimit),
		Squads:       spec.SquadUUIDs,
	}, &updatedRaw)
	if err != nil {
		return User{}, err
	}

	var updated userDTO
	if err := json.Unmarshal(updatedRaw, &updated); err != nil {
		return User{}, fmt.Errorf("vpn: PATCH /api/users: decode: %w", err)
	}
	return accountOf(&updated, "PATCH /api/users", updatedRaw)
}

func (r *Remnawave) createUser(ctx context.Context, spec UserSpec) (User, error) {
	var raw json.RawMessage

	err := r.api.post(ctx, "/api/users", createUserReq{
		Username:     spec.Username,
		Status:       statusFor(spec.Enabled),
		TrafficLimit: spec.TrafficLimit,
		ExpireAt:     formatTime(neverExpires),
		DeviceLimit:  deviceLimit(spec.DeviceLimit),
		Squads:       spec.SquadUUIDs,
	}, &raw)

	if isConflict(err) {
		existing, findErr := r.lookupUser(ctx, spec.Username)
		if findErr != nil {
			return User{}, fmt.Errorf(
				"vpn: panel says user %s already exists but does not return it: %w", spec.Username, findErr)
		}
		return r.syncUser(ctx, existing.dto, existing.raw, spec, "lookup after conflict")
	}
	if err != nil {
		return User{}, err
	}

	var created userDTO
	if err := json.Unmarshal(raw, &created); err != nil {
		return User{}, fmt.Errorf("vpn: POST /api/users: decode: %w", err)
	}
	return accountOf(&created, "POST /api/users", raw)
}

type foundUser struct {
	dto *userDTO
	raw []byte
}

func (r *Remnawave) lookupUser(ctx context.Context, username string) (*foundUser, error) {
	found, raw, err := r.findUser(ctx, username)
	if err == nil {
		return &foundUser{dto: found, raw: raw}, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return r.scanUsers(ctx, username)
}

func (r *Remnawave) scanUsers(ctx context.Context, username string) (*foundUser, error) {
	for page := range maxUserScanPages {
		path := fmt.Sprintf("/api/users?size=%d&start=%d", userScanPageSize, page*userScanPageSize)

		var raw json.RawMessage
		if err := r.api.get(ctx, path, &raw); err != nil {
			return nil, fmt.Errorf("vpn: scan users: %w", err)
		}

		var payload userListDTO
		if err := json.Unmarshal(raw, &payload); err != nil {
			return nil, fmt.Errorf("vpn: scan users: decode: %w", err)
		}

		for i := range payload.Users {
			if strings.EqualFold(payload.Users[i].Username, username) && payload.Users[i].key() != "" {
				return &foundUser{dto: &payload.Users[i], raw: raw}, nil
			}
		}
		if len(payload.Users) < userScanPageSize {
			break
		}
	}
	return nil, ErrNotFound
}

func (r *Remnawave) findUser(ctx context.Context, username string) (*userDTO, []byte, error) {
	var raw json.RawMessage
	if err := r.api.get(ctx, "/api/users/by-username/"+pathEscape(username), &raw); err != nil {
		return nil, nil, err
	}

	var user userDTO
	if err := json.Unmarshal(raw, &user); err != nil {
		return nil, raw, fmt.Errorf("vpn: by-username: decode: %w", err)
	}
	if user.key() == "" {
		return nil, raw, ErrNotFound
	}
	return &user, raw, nil
}

func (r *Remnawave) DeleteUser(ctx context.Context, key, shortUUID string) error {
	var last error
	for _, id := range userKeys(key, shortUUID) {
		err := r.api.delete(ctx, "/api/users/"+pathEscape(id))
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		last = err
	}
	if last == nil {
		return errors.New("vpn: delete user: no identifier")
	}
	return nil
}

func userKeys(key, shortUUID string) []string {
	keys := make([]string, 0, 2)
	if key != "" {
		keys = append(keys, key)
	}
	if shortUUID != "" && shortUUID != key {
		keys = append(keys, shortUUID)
	}
	return keys
}

func (r *Remnawave) GetUsage(ctx context.Context, key, shortUUID string) (Usage, error) {
	keys := userKeys(key, shortUUID)
	if len(keys) == 0 {
		return Usage{}, ErrNotFound
	}

	var last error
	for _, id := range keys {
		var user userDTO
		err := r.api.get(ctx, "/api/users/"+pathEscape(id), &user)
		if err == nil {
			return Usage{CounterBytes: user.Traffic.UsedTrafficBytes.Int64()}, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return Usage{}, err
		}
		last = err
	}
	return Usage{}, last
}

func (r *Remnawave) GetSubscription(ctx context.Context, shortUUID, userAgent string) (Subscription, error) {
	path := "/api/sub/" + pathEscape(shortUUID)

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

	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	return Subscription{Body: body, ContentType: contentType}, nil
}

func userMatches(existing *userDTO, spec UserSpec) bool {
	if !statusMatches(existing.Status, spec.Enabled) {
		return false
	}
	if existing.TrafficLimitBytes.Int64() != spec.TrafficLimit {
		return false
	}
	if !existing.ExpireAt.Truncate(time.Second).Equal(neverExpires) {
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

func statusMatches(current string, enabled bool) bool {
	if enabled {
		return current == statusActive || current == statusLimited || current == statusExpired
	}
	return current == statusDisabled
}

func deviceLimit(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}

func isConflict(err error) bool {
	var apiErr *apiError
	if !errors.As(err, &apiErr) {
		return false
	}
	if apiErr.Status == http.StatusConflict {
		return true
	}
	return apiErr.Status == http.StatusBadRequest && alreadyExists(apiErr.Message)
}

func alreadyExists(message string) bool {
	return strings.Contains(strings.ToLower(message), "already exists")
}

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

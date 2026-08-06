package vpn

import (
	"context"
	"fmt"
	"sync"

	"github.com/google/uuid"
)

// Fake — провайдер в памяти. Нужен там, где панели нет: в тестах и в режиме
// разработки без Remnawave. Ведёт себя как настоящий в том, что важно для
// сверки: идемпотентность, ошибка «не найдено», счётчик вызовов.
type Fake struct {
	mu       sync.Mutex
	squads   map[string]fakeSquad
	users    map[string]fakeUser
	inbounds []Inbound

	// Calls считает обращения по видам — по нему видно, что повторный проход
	// сверки не пишет в панель.
	Calls map[string]int

	// FailWith, если задано, возвращается вместо результата: так проверяется
	// поведение при недоступной панели.
	FailWith error
}

type fakeSquad struct {
	UUID string
	Tags []string
}

type fakeUser struct {
	UUID         string
	ShortUUID    string
	Username     string
	Squads       []string
	TrafficLimit int64
	DeviceLimit  int
	Enabled      bool
	Counter      int64
}

func NewFake() *Fake {
	return &Fake{
		squads: map[string]fakeSquad{},
		users:  map[string]fakeUser{},
		Calls:  map[string]int{},
	}
}

func (f *Fake) EnsureSquad(_ context.Context, name string, inboundTags []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.FailWith != nil {
		return "", f.FailWith
	}
	f.Calls["EnsureSquad"]++

	squad, ok := f.squads[name]
	if !ok {
		squad = fakeSquad{UUID: uuid.NewString(), Tags: append([]string(nil), inboundTags...)}
		f.squads[name] = squad
		f.Calls["CreateSquad"]++
		return squad.UUID, nil
	}

	if !sameStrings(squad.Tags, inboundTags) {
		squad.Tags = append([]string(nil), inboundTags...)
		f.squads[name] = squad
		f.Calls["UpdateSquad"]++
	}
	return squad.UUID, nil
}

func (f *Fake) EnsureUser(_ context.Context, spec UserSpec) (User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.FailWith != nil {
		return User{}, f.FailWith
	}
	f.Calls["EnsureUser"]++

	user, ok := f.users[spec.Username]
	if !ok {
		user = fakeUser{
			UUID:         uuid.NewString(),
			ShortUUID:    uuid.NewString()[:16],
			Username:     spec.Username,
			Squads:       append([]string(nil), spec.SquadUUIDs...),
			TrafficLimit: spec.TrafficLimit,
			DeviceLimit:  spec.DeviceLimit,
			Enabled:      spec.Enabled,
		}
		f.users[spec.Username] = user
		f.Calls["CreateUser"]++
		return User{UUID: user.UUID, ShortUUID: user.ShortUUID}, nil
	}

	changed := user.Enabled != spec.Enabled ||
		user.TrafficLimit != spec.TrafficLimit ||
		user.DeviceLimit != spec.DeviceLimit ||
		!sameStrings(user.Squads, spec.SquadUUIDs)

	if changed {
		user.Enabled = spec.Enabled
		user.TrafficLimit = spec.TrafficLimit
		user.DeviceLimit = spec.DeviceLimit
		user.Squads = append([]string(nil), spec.SquadUUIDs...)
		f.users[spec.Username] = user
		f.Calls["UpdateUser"]++
	}
	return User{UUID: user.UUID, ShortUUID: user.ShortUUID}, nil
}

func (f *Fake) DeleteUser(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.FailWith != nil {
		return f.FailWith
	}
	f.Calls["DeleteUser"]++

	for username, user := range f.users {
		if user.UUID == id {
			delete(f.users, username)
			return nil
		}
	}
	return nil
}

// Inbounds — что «есть в панели». Задаётся тестом через SetInbounds.
func (f *Fake) ListInbounds(_ context.Context) ([]Inbound, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.FailWith != nil {
		return nil, f.FailWith
	}
	f.Calls["ListInbounds"]++

	return append([]Inbound(nil), f.inbounds...), nil
}

func (f *Fake) SetInbounds(inbounds []Inbound) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.inbounds = append([]Inbound(nil), inbounds...)
}

func (f *Fake) GetUsage(_ context.Context, id string) (Usage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.FailWith != nil {
		return Usage{}, f.FailWith
	}
	f.Calls["GetUsage"]++

	for _, user := range f.users {
		if user.UUID == id {
			return Usage{CounterBytes: user.Counter, Status: "ACTIVE"}, nil
		}
	}
	return Usage{}, ErrNotFound
}

// GetSubscription ищет по короткому идентификатору — как настоящая панель.
// Раньше заглушка принимала любую строку, и подмена UUID вместо ShortUUID
// оставалась незамеченной.
func (f *Fake) GetSubscription(_ context.Context, shortUUID, userAgent string) (Subscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.FailWith != nil {
		return Subscription{}, f.FailWith
	}
	f.Calls["GetSubscription"]++

	for _, user := range f.users {
		if user.ShortUUID == shortUUID {
			return Subscription{
				Body:        []byte(fmt.Sprintf("subscription for %s, ua=%s", user.Username, userAgent)),
				ContentType: "text/plain; charset=utf-8",
			}, nil
		}
	}
	return Subscription{}, ErrNotFound
}

// SetCounter задаёт значение счётчика трафика — так проверяется расчёт дельты,
// включая сброс счётчика панелью.
func (f *Fake) SetCounter(id string, value int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for username, user := range f.users {
		if user.UUID == id {
			user.Counter = value
			f.users[username] = user
			return
		}
	}
}

func (f *Fake) UserEnabled(username string) (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	user, ok := f.users[username]
	return user.Enabled, ok
}

// SquadTags — какие теги оказались в скваде. Нужно тестам, проверяющим,
// что организация получила именно те регионы, что должна.
func (f *Fake) SquadTags(name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.squads[name].Tags...)
}

func (f *Fake) CallCount(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.Calls[name]
}

func (f *Fake) ResetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.Calls = map[string]int{}
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	seen := make(map[string]int, len(a))
	for _, v := range a {
		seen[v]++
	}
	for _, v := range b {
		seen[v]--
		if seen[v] < 0 {
			return false
		}
	}
	return true
}

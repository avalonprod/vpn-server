package vpn

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound — объекта нет в панели. Отличать его важно: для Ensure* это
// сигнал «создавай», а не сбой.
var ErrNotFound = errors.New("vpn: not found")

// ErrUnavailable — панель недоступна или ответила ошибкой сервера. Сверка
// такие ошибки переживает и повторяет позже.
var ErrUnavailable = errors.New("vpn: provider unavailable")

type Usage struct {
	CounterBytes int64
	Online       bool
	Status       string
}

type UserSpec struct {
	Username     string
	SquadUUIDs   []string
	TrafficLimit int64
	ExpiresAt    time.Time
	DeviceLimit  int
	Enabled      bool
}

// Subscription — то, что отдаётся клиенту VPN.
type Subscription struct {
	Body        []byte
	ContentType string
}

// Provider прячет SDK панели за своим интерфейсом: замена или отказ от него
// затрагивает один пакет. Вызывается только из воркера сверки и из выдачи
// подписки — прямых вызовов из хендлеров управления быть не должно.
type Provider interface {
	// EnsureSquad создаёт или обновляет внутренний сквад под набор тегов
	// инбаундов. Идемпотентен: сначала читает, потом решает.
	EnsureSquad(ctx context.Context, name string, inboundTags []string) (uuid string, err error)

	// EnsureUser создаёт или обновляет пользователя. Опознаёт существующего по
	// детерминированному имени, поэтому переживает потерю UUID на нашей стороне.
	EnsureUser(ctx context.Context, spec UserSpec) (uuid string, err error)

	DeleteUser(ctx context.Context, uuid string) error
	GetUsage(ctx context.Context, uuid string) (Usage, error)

	// GetSubscription отдаёт содержимое подписки в формате, подходящем клиенту.
	GetSubscription(ctx context.Context, uuid, userAgent string) (Subscription, error)
}

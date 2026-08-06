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

// User — то, что панель знает о заведённом пользователе.
//
// ShortUUID нужен отдельно от UUID: ссылка подписки строится именно по нему,
// а не по идентификатору пользователя. Раньше сюда попадал UUID, и подписка
// не открывалась бы ни у кого — на стенде это не всплывало, потому что
// заглушка принимала любую строку.
type User struct {
	UUID      string
	ShortUUID string
}

// Subscription — то, что отдаётся клиенту VPN.
type Subscription struct {
	Body        []byte
	ContentType string
}

// Inbound — точка входа в панели. Тег отличает локацию: `VLESS_PL` на нодах
// Польши, `VLESS_KZ` на нодах Казахстана. По тегам собирается сквад.
type Inbound struct {
	Tag     string `json:"tag"`
	Type    string `json:"type"`
	Port    int    `json:"port,omitempty"`
	Profile string `json:"profile,omitempty"`
	// UsedBy — коды локаций нашего каталога, где этот тег уже прописан.
	// Заполняется не провайдером, а сервисом: так видно, что ещё не заведено.
	UsedBy []string `json:"used_by"`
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
	EnsureUser(ctx context.Context, spec UserSpec) (User, error)

	DeleteUser(ctx context.Context, uuid string) error
	GetUsage(ctx context.Context, uuid string) (Usage, error)

	// ListInbounds перечисляет точки входа, заведённые в панели. Чтение, а не
	// управление: по нему администратор видит, какие регионы вообще есть,
	// и заводит локации по настоящим тегам, а не по памяти.
	ListInbounds(ctx context.Context) ([]Inbound, error)

	// GetSubscription отдаёт содержимое подписки в формате, подходящем клиенту.
	// Идентификатор — короткий (ShortUUID), а не UUID пользователя.
	GetSubscription(ctx context.Context, shortUUID, userAgent string) (Subscription, error)
}

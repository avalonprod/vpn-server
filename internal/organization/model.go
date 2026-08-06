package organization

import "time"

type Status string

const (
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
	StatusClosed    Status = "closed"
)

func (s Status) Valid() bool {
	switch s {
	case StatusActive, StatusSuspended, StatusClosed:
		return true
	}
	return false
}

type Organization struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	OwnerID  string `json:"owner_id"`
	TeamSize int    `json:"team_size"`
	Status   Status `json:"status"`

	// Locations — коды локаций из каталога. Встроены массивом, а не отдельной
	// коллекцией: организация и её локации пишутся одним атомарным документом,
	// поэтому транзакция при регистрации не нужна.
	Locations []string `json:"locations"`

	SeatsLimit int `json:"seats_limit"`
	// SeatsUsed меняется атомарным инкрементом с условием, а не пересчётом:
	// подсчёт с последующей вставкой даёт гонку на границе лимита.
	SeatsUsed int `json:"seats_used"`

	TrafficLimitBytes int64      `json:"traffic_limit_bytes"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`

	// SquadUUID — внутренний сквад в Remnawave. Пустой, пока сверка не создала.
	SquadUUID string `json:"-"`

	// Dirty означает «состояние в панели могло отстать». Снимается сверкой.
	Dirty   bool       `json:"-"`
	DirtyAt *time.Time `json:"-"`

	// SyncError — почему последняя попытка сверки не удалась. Живёт здесь,
	// а не только в логе: иначе «сквад не создался» приходится выяснять
	// раскопками по journalctl.
	SyncError   string     `json:"-"`
	SyncErrorAt *time.Time `json:"-"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Active — можно ли сейчас пользоваться доступом: организация не приостановлена
// и срок не истёк.
func (o *Organization) Active(now time.Time) bool {
	if o.Status != StatusActive {
		return false
	}
	return o.ExpiresAt == nil || o.ExpiresAt.After(now)
}

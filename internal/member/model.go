package member

import "time"

type Status string

const (
	StatusInvited   Status = "invited"
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
	StatusRemoved   Status = "removed"
)

func (s Status) Valid() bool {
	switch s {
	case StatusInvited, StatusActive, StatusSuspended, StatusRemoved:
		return true
	}
	return false
}

// Занимает ли сотрудник место в организации.
func (s Status) HoldsSeat() bool { return s != StatusRemoved }

// Member — сотрудник компании, которому выдаётся доступ к VPN. Это не админ
// панели: те живут в коллекции admins и управляют этими сотрудниками.
type Member struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organization_id"`

	// Email хранится как ввёл админ, EmailLC — нормализованный для поиска и
	// уникальности. Аналога citext в MongoDB нет, а индекс с collation
	// требует указывать ту же collation в каждом запросе — источник тихих
	// полных сканов. Отдельное поле надёжнее.
	Email    string `json:"email"`
	EmailLC  string `json:"-"`
	FullName string `json:"full_name"`

	Status      Status `json:"status"`
	DeviceLimit int    `json:"device_limit"`

	// Состояние в панели. Заполняет только воркер сверки.
	RemnawaveUUID     string `json:"-"`
	RemnawaveUsername string `json:"-"`
	// RemnawaveShortUUID — по нему панель отдаёт подписку. Это не UUID
	// пользователя: перепутать их значит получить 404 на каждой ссылке.
	RemnawaveShortUUID string `json:"-"`

	// SubToken — секрет ссылки подписки, наш собственный. Смена мгновенно
	// обрывает доступ по старой ссылке, не трогая панель.
	SubToken   string     `json:"-"`
	SubTokenAt *time.Time `json:"-"`

	// Курсор счётчика трафика: последнее сырое значение из панели и когда оно
	// снято. Держится на сотруднике, чтобы не читать time series на каждого
	// человека в каждом цикле опроса.
	LastCounterBytes int64      `json:"-"`
	LastSampledAt    *time.Time `json:"-"`

	Dirty   bool       `json:"-"`
	DirtyAt *time.Time `json:"-"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Response — то, что уходит наружу. Секреты и состояние панели сюда не входят.
type Response struct {
	ID             string     `json:"id"`
	OrganizationID string     `json:"organization_id"`
	Email          string     `json:"email"`
	FullName       string     `json:"full_name"`
	Status         Status     `json:"status"`
	DeviceLimit    int        `json:"device_limit"`
	Provisioned    bool       `json:"provisioned"`
	LastSampledAt  *time.Time `json:"last_sampled_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (m *Member) Response() Response {
	return Response{
		ID:             m.ID,
		OrganizationID: m.OrganizationID,
		Email:          m.Email,
		FullName:       m.FullName,
		Status:         m.Status,
		DeviceLimit:    m.DeviceLimit,
		// Заведён ли уже в панели. Пока сверка не дошла, доступ ещё не выдан,
		// и админу полезно это видеть.
		Provisioned:   m.RemnawaveUUID != "",
		LastSampledAt: m.LastSampledAt,
		CreatedAt:     m.CreatedAt,
		UpdatedAt:     m.UpdatedAt,
	}
}

func Responses(members []Member) []Response {
	out := make([]Response, 0, len(members))
	for i := range members {
		out = append(out, members[i].Response())
	}
	return out
}

// Invite — приглашение сотрудника. Отдельная коллекция от админских
// приглашений: те заводят администратора панели, эти — сотрудника с VPN.
type Invite struct {
	TokenHash string
	MemberID  string
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

type CreateReq struct {
	Email       string `json:"email"`
	FullName    string `json:"full_name"`
	DeviceLimit int    `json:"device_limit"`
}

type UpdateReq struct {
	FullName    *string `json:"full_name"`
	DeviceLimit *int    `json:"device_limit"`
	Status      *Status `json:"status"`
}

type ListParams struct {
	OrganizationID string
	Query          string
	Status         Status
	Page           int
	PerPage        int
}

type Page struct {
	Items      []Response `json:"items"`
	Page       int        `json:"page"`
	PerPage    int        `json:"per_page"`
	Total      int64      `json:"total"`
	TotalPages int        `json:"total_pages"`
}

// JoinInfo — что показывает страница подключения после перехода по инвайту.
type JoinInfo struct {
	FullName         string `json:"full_name"`
	Email            string `json:"email"`
	OrganizationName string `json:"organization_name"`
	SubscriptionURL  string `json:"subscription_url"`
}

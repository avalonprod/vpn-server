package billing

import (
	"fmt"
	"time"
)

type Interval string

const IntervalMonth Interval = "month"

type PaymentMethod string

const (
	MethodCard   PaymentMethod = "card"
	MethodCrypto PaymentMethod = "crypto"
)

func ValidMethod(m PaymentMethod) bool { return m == MethodCard || m == MethodCrypto }

type MethodResponse struct {
	Method       PaymentMethod `json:"method"`
	Available    bool          `json:"available"`
	Reason       string        `json:"unavailable_reason,omitempty"`
	Currency     string        `json:"currency,omitempty"`
	CurrencyName string        `json:"currency_name,omitempty"`
	Network      string        `json:"network,omitempty"`
}

const (
	graceCard   = 72 * time.Hour
	graceCrypto = 120 * time.Hour
)

func nowUTC() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

func GraceFor(method PaymentMethod) time.Duration {
	if method == MethodCrypto {
		return graceCrypto
	}
	return graceCard
}

type Plan struct {
	ID         string
	Name       string
	Seats      int
	PriceCents int64
	Currency   string
	Interval   Interval
}

var catalog = []Plan{
	{ID: "team-10", Name: "Старт", Seats: 10, PriceCents: 4900, Currency: "USD", Interval: IntervalMonth},
	{ID: "team-15", Name: "Команда", Seats: 15, PriceCents: 6900, Currency: "USD", Interval: IntervalMonth},
	{ID: "team-20", Name: "Рост", Seats: 20, PriceCents: 8900, Currency: "USD", Interval: IntervalMonth},
	{ID: "team-30", Name: "Бизнес", Seats: 30, PriceCents: 12900, Currency: "USD", Interval: IntervalMonth},
}

func Plans() []Plan { return append([]Plan(nil), catalog...) }

func PlanByID(id string) (Plan, bool) {
	for _, plan := range catalog {
		if plan.ID == id {
			return plan, true
		}
	}
	return Plan{}, false
}

func validateCatalog() error {
	if len(catalog) == 0 {
		return fmt.Errorf("billing: plan catalog is empty")
	}

	seen := map[string]bool{}
	previousSeats := 0
	for _, plan := range catalog {
		switch {
		case plan.ID == "" || seen[plan.ID]:
			return fmt.Errorf("billing: plan id %q is empty or duplicated", plan.ID)
		case plan.Name == "":
			return fmt.Errorf("billing: plan %s has no name", plan.ID)
		case plan.Seats <= previousSeats:
			return fmt.Errorf("billing: plan %s: seats must grow along the catalog", plan.ID)
		case plan.PriceCents <= 0:
			return fmt.Errorf("billing: plan %s: price must be positive", plan.ID)
		case plan.Currency == "":
			return fmt.Errorf("billing: plan %s has no currency", plan.ID)
		case plan.Interval != IntervalMonth:
			return fmt.Errorf("billing: plan %s: unsupported interval %q", plan.ID, plan.Interval)
		}
		seen[plan.ID] = true
		previousSeats = plan.Seats
	}
	return nil
}

func addPeriod(from time.Time, interval Interval) time.Time {
	_ = interval
	return addMonths(from, 1)
}

func addMonths(t time.Time, months int) time.Time {
	year, month, day := t.Date()
	hour, minute, second := t.Clock()

	lastDay := time.Date(year, month+time.Month(months)+1, 0, 0, 0, 0, 0, t.Location()).Day()
	if day > lastDay {
		day = lastDay
	}
	return time.Date(year, month+time.Month(months), day, hour, minute, second, t.Nanosecond(), t.Location())
}

type SubscriptionStatus string

const (
	StatusPending  SubscriptionStatus = "pending"
	StatusActive   SubscriptionStatus = "active"
	StatusPastDue  SubscriptionStatus = "past_due"
	StatusCanceled SubscriptionStatus = "canceled"
	StatusExpired  SubscriptionStatus = "expired"
)

type Subscription struct {
	ID             string
	OrganizationID string
	PlanID         string
	NextPlanID     string
	PaymentMethod  PaymentMethod
	Status         SubscriptionStatus

	CancelAtPeriodEnd  bool
	CurrentPeriodStart time.Time
	CurrentPeriodEnd   time.Time
	AccessUntil        time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (s *Subscription) Entitled(now time.Time) bool {
	if s.Status != StatusActive && s.Status != StatusPastDue {
		return false
	}
	return now.Before(s.AccessUntil)
}

type InvoiceStatus string

const (
	InvoiceOpen InvoiceStatus = "open"
	InvoicePaid InvoiceStatus = "paid"
	InvoiceVoid InvoiceStatus = "void"
)

type Invoice struct {
	ID             string
	OrganizationID string
	SubscriptionID string
	PlanID         string
	AmountCents    int64
	Currency       string
	Status         InvoiceStatus

	PeriodStart time.Time
	PeriodEnd   time.Time
	DueAt       time.Time

	CreatedAt time.Time
	PaidAt    *time.Time
	AppliedAt *time.Time
}

type PaymentStatus string

const (
	PaymentSucceeded PaymentStatus = "succeeded"
	PaymentFailed    PaymentStatus = "failed"
)

type Payment struct {
	ID                string
	InvoiceID         string
	OrganizationID    string
	Provider          string
	ProviderPaymentID string
	Status            PaymentStatus
	AmountCents       int64
	Currency          string

	CreatedAt time.Time
	PaidAt    *time.Time
}

type PlanResponse struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Seats      int      `json:"seats"`
	PriceCents int64    `json:"price_cents"`
	Currency   string   `json:"currency"`
	Interval   Interval `json:"interval"`
}

func (p Plan) Response() PlanResponse {
	return PlanResponse{
		ID:         p.ID,
		Name:       p.Name,
		Seats:      p.Seats,
		PriceCents: p.PriceCents,
		Currency:   p.Currency,
		Interval:   p.Interval,
	}
}

type SubscriptionResponse struct {
	ID                 string             `json:"id"`
	PlanID             string             `json:"plan_id"`
	NextPlanID         string             `json:"next_plan_id,omitempty"`
	PaymentMethod      PaymentMethod      `json:"payment_method"`
	Status             SubscriptionStatus `json:"status"`
	CancelAtPeriodEnd  bool               `json:"cancel_at_period_end"`
	CurrentPeriodStart *time.Time         `json:"current_period_start,omitempty"`
	CurrentPeriodEnd   *time.Time         `json:"current_period_end,omitempty"`
	AccessUntil        *time.Time         `json:"access_until,omitempty"`
	CreatedAt          time.Time          `json:"created_at"`
}

func (s *Subscription) Response() SubscriptionResponse {
	res := SubscriptionResponse{
		ID:                s.ID,
		PlanID:            s.PlanID,
		NextPlanID:        s.NextPlanID,
		PaymentMethod:     s.PaymentMethod,
		Status:            s.Status,
		CancelAtPeriodEnd: s.CancelAtPeriodEnd,
		CreatedAt:         s.CreatedAt,
	}
	if !s.CurrentPeriodStart.IsZero() {
		start, end, access := s.CurrentPeriodStart, s.CurrentPeriodEnd, s.AccessUntil
		res.CurrentPeriodStart, res.CurrentPeriodEnd, res.AccessUntil = &start, &end, &access
	}
	return res
}

type PaymentResponse struct {
	ID          string        `json:"id"`
	Provider    string        `json:"provider"`
	Status      PaymentStatus `json:"status"`
	AmountCents int64         `json:"amount_cents"`
	Currency    string        `json:"currency"`
	PaidAt      *time.Time    `json:"paid_at,omitempty"`
	CreatedAt   time.Time     `json:"created_at"`
}

func (p *Payment) Response() PaymentResponse {
	return PaymentResponse{
		ID:          p.ID,
		Provider:    p.Provider,
		Status:      p.Status,
		AmountCents: p.AmountCents,
		Currency:    p.Currency,
		PaidAt:      p.PaidAt,
		CreatedAt:   p.CreatedAt,
	}
}

type InvoiceResponse struct {
	ID          string            `json:"id"`
	PlanID      string            `json:"plan_id"`
	AmountCents int64             `json:"amount_cents"`
	Currency    string            `json:"currency"`
	Status      InvoiceStatus     `json:"status"`
	PeriodStart time.Time         `json:"period_start"`
	PeriodEnd   time.Time         `json:"period_end"`
	DueAt       time.Time         `json:"due_at"`
	PaidAt      *time.Time        `json:"paid_at,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	Payments    []PaymentResponse `json:"payments,omitempty"`
}

func (i *Invoice) Response(payments []Payment) InvoiceResponse {
	res := InvoiceResponse{
		ID:          i.ID,
		PlanID:      i.PlanID,
		AmountCents: i.AmountCents,
		Currency:    i.Currency,
		Status:      i.Status,
		PeriodStart: i.PeriodStart,
		PeriodEnd:   i.PeriodEnd,
		DueAt:       i.DueAt,
		PaidAt:      i.PaidAt,
		CreatedAt:   i.CreatedAt,
	}
	for idx := range payments {
		res.Payments = append(res.Payments, payments[idx].Response())
	}
	return res
}

package billing

import (
	"fmt"
	"regexp"
	"time"
)

type Interval string

const IntervalMonth Interval = "month"

const (
	maxPlanNameLength = 64
	maxPlanSeats      = 100000
	maxPlanPriceCents = 100000000
)

var (
	planIDPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,31}$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
)

type Plan struct {
	ID         string
	Name       string
	Seats      int
	PriceCents int64
	Currency   string
	Interval   Interval
	Archived   bool

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (p *Plan) Problems() []string {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	if !planIDPattern.MatchString(p.ID) {
		add("_id %q: 2-32 символа из строчных букв, цифр и дефисов", p.ID)
	}
	if p.Name == "" || len([]rune(p.Name)) > maxPlanNameLength {
		add("name пуст или длиннее %d символов", maxPlanNameLength)
	}
	if p.Seats <= 0 || p.Seats > maxPlanSeats {
		add("seats %d: целое число мест от 1 до %d", p.Seats, maxPlanSeats)
	}
	if p.PriceCents <= 0 || p.PriceCents > maxPlanPriceCents {
		add("price_cents %d: целое число центов от 1 до %d", p.PriceCents, maxPlanPriceCents)
	}
	if !currencyPattern.MatchString(p.Currency) {
		add("currency %q: три заглавные буквы, например USD", p.Currency)
	}
	if p.Interval != IntervalMonth {
		add("interval %q: поддерживается только month", p.Interval)
	}
	return problems
}

func (p *Plan) Sellable() bool { return !p.Archived && len(p.Problems()) == 0 }

type PlanResponse struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Seats      int      `json:"seats"`
	PriceCents int64    `json:"price_cents"`
	Currency   string   `json:"currency"`
	Interval   Interval `json:"interval"`
}

func (p *Plan) Response() PlanResponse {
	return PlanResponse{
		ID:         p.ID,
		Name:       p.Name,
		Seats:      p.Seats,
		PriceCents: p.PriceCents,
		Currency:   p.Currency,
		Interval:   p.Interval,
	}
}

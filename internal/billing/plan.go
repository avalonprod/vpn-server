package billing

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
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

func CryptoCurrency() string { return strings.ToUpper(cryptopay.PriceCurrency) }

type Plan struct {
	ID       string
	Name     string
	Seats    int
	Prices   map[string]int64
	Currency string
	Interval Interval
	Archived bool
}

func (p *Plan) HomePrice() int64 { return p.Prices[p.Currency] }

func (p *Plan) Currencies() []string {
	codes := make([]string, 0, len(p.Prices))
	for code := range p.Prices {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}

func (p *Plan) PriceIn(currency string) (int64, bool) {
	cents, ok := p.Prices[strings.ToUpper(strings.TrimSpace(currency))]
	return cents, ok && cents > 0
}

func (p *Plan) CurrencyFor(method PaymentMethod) string {
	if method == MethodCrypto {
		return CryptoCurrency()
	}
	return p.Currency
}

func (p *Plan) PriceFor(method PaymentMethod) (int64, string, error) {
	currency := p.CurrencyFor(method)
	cents, ok := p.PriceIn(currency)
	if !ok {
		return 0, "", apperr.Invalid(
			"plan %s has no price in %s, so it cannot be paid with %s: it is priced in %s",
			p.ID, currency, method, strings.Join(p.Currencies(), ", "))
	}
	return cents, currency, nil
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
	if len(p.Prices) == 0 {
		add("prices пуст: задайте цены по валютам, например {RUB: 1300000, USD: 13000}")
	}
	for _, code := range p.Currencies() {
		if !currencyPattern.MatchString(code) {
			add("prices.%s: валюта из трёх заглавных букв, например USD", code)
		}
		if cents := p.Prices[code]; cents <= 0 || cents > maxPlanPriceCents {
			add("prices.%s %d: целое число центов от 1 до %d", code, cents, maxPlanPriceCents)
		}
	}
	switch {
	case !currencyPattern.MatchString(p.Currency):
		add("currency %q: три заглавные буквы, например RUB — это основная валюта тарифа", p.Currency)
	case len(p.Prices) > 0 && p.Prices[p.Currency] == 0:
		add("currency %q: цены в этой валюте нет в prices (есть %s)",
			p.Currency, strings.Join(p.Currencies(), ", "))
	}
	if p.Interval != IntervalMonth {
		add("interval %q: поддерживается только month", p.Interval)
	}
	return problems
}

func (p *Plan) Sellable() bool { return !p.Archived && len(p.Problems()) == 0 }

func (p *Plan) SellableWith(method PaymentMethod) bool {
	if !p.Sellable() {
		return false
	}
	_, ok := p.PriceIn(p.CurrencyFor(method))
	return ok
}

type PlanResponse struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Seats      int              `json:"seats"`
	PriceCents int64            `json:"price_cents"`
	Currency   string           `json:"currency"`
	Prices     map[string]int64 `json:"prices"`
	Interval   Interval         `json:"interval"`
}

func (p *Plan) Response() PlanResponse {
	prices := make(map[string]int64, len(p.Prices))
	for code, cents := range p.Prices {
		prices[code] = cents
	}
	return PlanResponse{
		ID:         p.ID,
		Name:       p.Name,
		Seats:      p.Seats,
		PriceCents: p.HomePrice(),
		Currency:   p.Currency,
		Prices:     prices,
		Interval:   p.Interval,
	}
}

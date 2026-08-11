package cryptopay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Config struct {
	BaseURL   string
	APIKey    string
	IPNSecret string
	Timeout   time.Duration
	Retries   int
}

type Remote struct {
	client    *client
	ipnSecret string
}

func New(cfg Config) (*Remote, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	switch {
	case base == "":
		return nil, fmt.Errorf("cryptopay: base url is required")
	case cfg.APIKey == "":
		return nil, fmt.Errorf("cryptopay: api key is required")
	case cfg.IPNSecret == "":
		return nil, fmt.Errorf("cryptopay: ipn secret is required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.Retries <= 0 {
		cfg.Retries = 1
	}

	return &Remote{
		client: &client{
			baseURL: base,
			apiKey:  cfg.APIKey,
			http:    &http.Client{Timeout: cfg.Timeout},
			retries: cfg.Retries,
		},
		ipnSecret: cfg.IPNSecret,
	}, nil
}

func (r *Remote) Ping(ctx context.Context) error {
	var out struct {
		Message string `json:"message"`
	}
	if err := r.client.get(ctx, "/status", &out); err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(out.Message), "OK") {
		return fmt.Errorf("cryptopay: api status is %q", out.Message)
	}
	return nil
}

func (r *Remote) Limits(ctx context.Context) (Limits, error) {
	query := url.Values{
		"currency_from":   {Currency},
		"currency_to":     {Currency},
		"fiat_equivalent": {PriceCurrency},
	}

	var out struct {
		MinAmount      looseString `json:"min_amount"`
		FiatEquivalent looseString `json:"fiat_equivalent"`
	}
	if err := r.client.get(ctx, "/min-amount?"+query.Encode(), &out); err != nil {
		return Limits{}, err
	}
	return Limits{MinAmount: string(out.MinAmount), FiatEquivalent: string(out.FiatEquivalent)}, nil
}

type createChargeRequest struct {
	PriceAmount      json.Number `json:"price_amount"`
	PriceCurrency    string      `json:"price_currency"`
	PayCurrency      string      `json:"pay_currency"`
	OrderID          string      `json:"order_id"`
	OrderDescription string      `json:"order_description"`
	IPNCallbackURL   string      `json:"ipn_callback_url,omitempty"`
	IsFixedRate      bool        `json:"is_fixed_rate"`
	IsFeePaidByUser  bool        `json:"is_fee_paid_by_user"`
}

func (r *Remote) CreateCharge(ctx context.Context, req ChargeRequest) (*Charge, error) {
	if req.AmountCents <= 0 {
		return nil, fmt.Errorf("cryptopay: amount must be positive")
	}
	if strings.TrimSpace(req.OrderID) == "" {
		return nil, fmt.Errorf("cryptopay: order id is required")
	}

	var dto chargeDTO
	err := r.client.post(ctx, "/payment", createChargeRequest{
		PriceAmount:      json.Number(FormatCents(req.AmountCents)),
		PriceCurrency:    PriceCurrency,
		PayCurrency:      Currency,
		OrderID:          req.OrderID,
		OrderDescription: safeDescription(req.Description),
		IPNCallbackURL:   req.CallbackURL,
		IsFixedRate:      false,
		IsFeePaidByUser:  false,
	}, &dto)
	if err != nil {
		return nil, err
	}

	charge, err := dto.toCharge()
	if err != nil {
		return nil, err
	}
	switch {
	case charge.OrderID != req.OrderID:
		return nil, fmt.Errorf("cryptopay: provider answered for order %q, asked for %q",
			charge.OrderID, req.OrderID)
	case charge.PayAddress == "":
		return nil, fmt.Errorf("cryptopay: payment %s has no address to pay to", charge.PaymentID)
	case charge.PayAmount == "":
		return nil, fmt.Errorf("cryptopay: payment %s has no amount to pay", charge.PaymentID)
	}
	return charge, nil
}

func (r *Remote) Charge(ctx context.Context, paymentID string) (*Charge, error) {
	if strings.TrimSpace(paymentID) == "" {
		return nil, fmt.Errorf("cryptopay: payment id is required")
	}

	var dto chargeDTO
	if err := r.client.get(ctx, "/payment/"+url.PathEscape(paymentID), &dto); err != nil {
		return nil, err
	}
	return dto.toCharge()
}

func (r *Remote) ParseCharge(body []byte) (*Charge, error) {
	var dto chargeDTO
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&dto); err != nil {
		return nil, fmt.Errorf("cryptopay: decode ipn: %w", err)
	}
	return dto.toCharge()
}

type chargeDTO struct {
	PaymentID              looseString `json:"payment_id"`
	ParentPaymentID        looseString `json:"parent_payment_id"`
	PaymentStatus          string      `json:"payment_status"`
	PayAddress             string      `json:"pay_address"`
	PayAmount              looseString `json:"pay_amount"`
	ActuallyPaid           looseString `json:"actually_paid"`
	PayCurrency            string      `json:"pay_currency"`
	PriceAmount            looseString `json:"price_amount"`
	PriceCurrency          string      `json:"price_currency"`
	OrderID                looseString `json:"order_id"`
	Network                string      `json:"network"`
	ValidUntil             looseString `json:"valid_until"`
	ExpirationEstimateDate looseString `json:"expiration_estimate_date"`
	CreatedAt              looseString `json:"created_at"`
	UpdatedAt              looseString `json:"updated_at"`
}

func (d chargeDTO) toCharge() (*Charge, error) {
	if string(d.PaymentID) == "" {
		return nil, fmt.Errorf("cryptopay: response has no payment_id")
	}

	charge := &Charge{
		PaymentID:       string(d.PaymentID),
		ParentPaymentID: string(d.ParentPaymentID),
		Status:          Status(strings.ToLower(strings.TrimSpace(d.PaymentStatus))),
		PayAddress:      strings.TrimSpace(d.PayAddress),
		PayAmount:       string(d.PayAmount),
		PayCurrency:     strings.ToLower(strings.TrimSpace(d.PayCurrency)),
		ActuallyPaid:    string(d.ActuallyPaid),
		PriceAmount:     string(d.PriceAmount),
		PriceCurrency:   strings.ToLower(strings.TrimSpace(d.PriceCurrency)),
		OrderID:         string(d.OrderID),
		Network:         strings.ToLower(strings.TrimSpace(d.Network)),
		ExpiresAt:       firstTime(string(d.ValidUntil), string(d.ExpirationEstimateDate)),
		CreatedAt:       firstTime(string(d.CreatedAt)),
		UpdatedAt:       firstTime(string(d.UpdatedAt)),
	}
	if charge.Status == "" {
		return nil, fmt.Errorf("cryptopay: payment %s has no status", charge.PaymentID)
	}
	if charge.ActuallyPaid == "" {
		charge.ActuallyPaid = "0"
	}
	return charge, nil
}

type looseString string

func (s *looseString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*s = ""
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		*s = looseString(strings.TrimSpace(text))
		return nil
	}
	*s = looseString(trimmed)
	return nil
}

func firstTime(values ...string) time.Time {
	for _, value := range values {
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(value)); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func FormatCents(cents int64) string {
	if cents < 0 {
		cents = 0
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

func safeDescription(value string) string {
	const limit = 120

	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(value))

	if len(cleaned) > limit {
		cleaned = strings.ToValidUTF8(cleaned[:limit], "")
	}
	return cleaned
}

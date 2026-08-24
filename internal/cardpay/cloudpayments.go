package cardpay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	BaseURL  string
	PublicID string
	Secret   string
	Timeout  time.Duration
	Retries  int
}

type Remote struct {
	client *client
	secret string
}

func New(cfg Config) (*Remote, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	switch {
	case base == "":
		return nil, fmt.Errorf("cardpay: base url is required")
	case strings.TrimSpace(cfg.PublicID) == "":
		return nil, fmt.Errorf("cardpay: public id is required")
	case strings.TrimSpace(cfg.Secret) == "":
		return nil, fmt.Errorf("cardpay: api secret is required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.Retries <= 0 {
		cfg.Retries = 1
	}

	return &Remote{
		client: &client{
			baseURL:  base,
			publicID: strings.TrimSpace(cfg.PublicID),
			secret:   cfg.Secret,
			http:     &http.Client{Timeout: cfg.Timeout},
			retries:  cfg.Retries,
		},
		secret: cfg.Secret,
	}, nil
}

func (r *Remote) Ping(ctx context.Context) error {
	out, err := r.client.read(ctx, "/test", struct{}{})
	if err != nil {
		return err
	}
	if !out.Success {
		return &refusal{Path: "/test", Message: out.Message}
	}
	return nil
}

type payerDTO struct {
	Phone string `json:"Phone,omitempty"`
}

type chargeDTO struct {
	Amount               json.Number `json:"Amount"`
	Currency             string      `json:"Currency"`
	IpAddress            string      `json:"IpAddress,omitempty"`
	CardCryptogramPacket string      `json:"CardCryptogramPacket"`
	Name                 string      `json:"Name,omitempty"`
	InvoiceId            string      `json:"InvoiceId,omitempty"`
	Description          string      `json:"Description,omitempty"`
	AccountId            string      `json:"AccountId,omitempty"`
	Email                string      `json:"Email,omitempty"`
	SaveCard             bool        `json:"SaveCard"`
	Payer                *payerDTO   `json:"Payer,omitempty"`
}

func (r *Remote) Charge(ctx context.Context, req ChargeRequest) (*Result, error) {
	if err := checkAmount(req.AmountCents, req.Currency); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Cryptogram) == "" {
		return nil, fmt.Errorf("cardpay: cryptogram is required")
	}
	if strings.TrimSpace(req.IPAddress) == "" {
		return nil, fmt.Errorf("cardpay: payer ip address is required")
	}

	path := "/payments/cards/charge"
	if req.Hold {
		path = "/payments/cards/auth"
	}

	out, err := r.client.write(ctx, path, req.RequestID, chargeDTO{
		Amount:               json.Number(FormatCents(req.AmountCents)),
		Currency:             strings.ToUpper(req.Currency),
		IpAddress:            req.IPAddress,
		CardCryptogramPacket: req.Cryptogram,
		Name:                 safeText(req.CardHolder, 60),
		InvoiceId:            req.InvoiceID,
		Description:          safeText(req.Description, 120),
		AccountId:            req.AccountID,
		Email:                req.Payer.Email,
		SaveCard:             req.SaveCard,
		Payer:                payerOf(req.Payer),
	})
	if err != nil {
		return nil, err
	}
	return resultFrom(path, out)
}

type tokenChargeDTO struct {
	Amount           json.Number `json:"Amount"`
	Currency         string      `json:"Currency"`
	AccountId        string      `json:"AccountId"`
	Token            string      `json:"Token"`
	TrInitiatorCode  int         `json:"TrInitiatorCode"`
	PaymentScheduled int         `json:"PaymentScheduled"`
	InvoiceId        string      `json:"InvoiceId,omitempty"`
	Description      string      `json:"Description,omitempty"`
	IpAddress        string      `json:"IpAddress,omitempty"`
	Email            string      `json:"Email,omitempty"`
	Payer            *payerDTO   `json:"Payer,omitempty"`
}

func (r *Remote) ChargeToken(ctx context.Context, req TokenRequest) (*Result, error) {
	if err := checkAmount(req.AmountCents, req.Currency); err != nil {
		return nil, err
	}
	switch {
	case strings.TrimSpace(req.Token) == "":
		return nil, fmt.Errorf("cardpay: card token is required")
	case strings.TrimSpace(req.AccountID) == "":
		return nil, fmt.Errorf("cardpay: account id is required")
	}

	initiator, scheduled := 0, 1
	if req.ByCustomer {
		initiator, scheduled = 1, 0
	}

	const path = "/payments/tokens/charge"
	out, err := r.client.write(ctx, path, req.RequestID, tokenChargeDTO{
		Amount:           json.Number(FormatCents(req.AmountCents)),
		Currency:         strings.ToUpper(req.Currency),
		AccountId:        req.AccountID,
		Token:            req.Token,
		TrInitiatorCode:  initiator,
		PaymentScheduled: scheduled,
		InvoiceId:        req.InvoiceID,
		Description:      safeText(req.Description, 120),
		IpAddress:        req.IPAddress,
		Email:            req.Payer.Email,
		Payer:            payerOf(req.Payer),
	})
	if err != nil {
		return nil, err
	}
	return resultFrom(path, out)
}

type post3dsDTO struct {
	TransactionId int64  `json:"TransactionId"`
	PaRes         string `json:"PaRes"`
}

func (r *Remote) Complete3DS(ctx context.Context, req Confirm3DSRequest) (*Result, error) {
	switch {
	case req.TransactionID <= 0:
		return nil, fmt.Errorf("cardpay: transaction id is required")
	case strings.TrimSpace(req.PaRes) == "":
		return nil, fmt.Errorf("cardpay: pares is required")
	}

	const path = "/payments/cards/post3ds"
	out, err := r.client.write(ctx, path, req.RequestID, post3dsDTO{
		TransactionId: req.TransactionID,
		PaRes:         req.PaRes,
	})
	if err != nil {
		return nil, err
	}
	return resultFrom(path, out)
}

func (r *Remote) Void(ctx context.Context, requestID string, transactionID int64) error {
	if transactionID <= 0 {
		return fmt.Errorf("cardpay: transaction id is required")
	}

	const path = "/payments/void"
	out, err := r.client.write(ctx, path, requestID, map[string]int64{"TransactionId": transactionID})
	if err != nil {
		return err
	}
	if !out.Success {
		return &refusal{Path: path, Message: out.Message}
	}
	return nil
}

func (r *Remote) Transaction(ctx context.Context, transactionID int64) (*Transaction, error) {
	if transactionID <= 0 {
		return nil, fmt.Errorf("cardpay: transaction id is required")
	}

	const path = "/payments/get"
	out, err := r.client.read(ctx, path, map[string]int64{"TransactionId": transactionID})
	if err != nil {
		return nil, err
	}
	if len(out.Model) == 0 {
		return nil, fmt.Errorf("cardpay: transaction %d: %w", transactionID, ErrNotFound)
	}
	return transactionFrom(out.Model)
}

func (r *Remote) FindByInvoice(ctx context.Context, invoiceID string) (*Transaction, error) {
	if strings.TrimSpace(invoiceID) == "" {
		return nil, fmt.Errorf("cardpay: invoice id is required")
	}

	const path = "/v2/payments/find"
	out, err := r.client.read(ctx, path, map[string]string{"InvoiceId": invoiceID})
	if err != nil {
		return nil, err
	}
	if len(out.Model) == 0 {
		return nil, fmt.Errorf("cardpay: invoice %s: %w", invoiceID, ErrNotFound)
	}
	return transactionFrom(out.Model)
}

func resultFrom(path string, out *envelope) (*Result, error) {
	if len(out.Model) == 0 {
		if out.Success {
			return nil, fmt.Errorf("cardpay: POST %s: provider answered without a transaction", path)
		}
		return nil, &refusal{Path: path, Message: messageOr(out.Message, "request refused")}
	}

	var model modelDTO
	if err := json.Unmarshal(out.Model, &model); err != nil {
		return nil, fmt.Errorf("cardpay: POST %s: decode model: %w", path, err)
	}

	if model.AcsUrl != "" {
		if model.TransactionId <= 0 {
			return nil, fmt.Errorf("cardpay: POST %s: 3-d secure without a transaction id", path)
		}
		return &Result{Challenge: &Challenge{
			TransactionID: model.TransactionId,
			AcsURL:        model.AcsUrl,
			PaReq:         model.PaReq,
			IFrameAllowed: bool(model.IFrameIsAllowed),
		}}, nil
	}

	if model.TransactionId <= 0 {
		return nil, &refusal{Path: path, Message: messageOr(out.Message, "request refused")}
	}

	transaction, err := model.toTransaction()
	if err != nil {
		return nil, err
	}
	return &Result{Transaction: transaction}, nil
}

func transactionFrom(raw json.RawMessage) (*Transaction, error) {
	var model modelDTO
	if err := json.Unmarshal(raw, &model); err != nil {
		return nil, fmt.Errorf("cardpay: decode transaction: %w", err)
	}
	if model.TransactionId <= 0 {
		return nil, fmt.Errorf("cardpay: transaction has no id: %w", ErrNotFound)
	}
	return model.toTransaction()
}

type modelDTO struct {
	TransactionId  int64       `json:"TransactionId"`
	InvoiceId      looseString `json:"InvoiceId"`
	AccountId      looseString `json:"AccountId"`
	Status         string      `json:"Status"`
	Amount         looseString `json:"Amount"`
	Currency       looseString `json:"Currency"`
	OperationType  looseString `json:"OperationType"`
	ReasonCode     looseInt    `json:"ReasonCode"`
	Reason         looseString `json:"Reason"`
	CardHolderText looseString `json:"CardHolderMessage"`
	AuthCode       looseString `json:"AuthCode"`
	TestMode       looseBool   `json:"TestMode"`
	Refunded       looseBool   `json:"Refunded"`
	Token          looseString `json:"Token"`
	CardFirstSix   looseString `json:"CardFirstSix"`
	CardLastFour   looseString `json:"CardLastFour"`
	CardType       looseString `json:"CardType"`
	CardExpDate    looseString `json:"CardExpDate"`

	AcsUrl          string    `json:"AcsUrl"`
	PaReq           string    `json:"PaReq"`
	IFrameIsAllowed looseBool `json:"IFrameIsAllowed"`
}

func (m modelDTO) toTransaction() (*Transaction, error) {
	status := Status(strings.TrimSpace(m.Status))
	if status == "" {
		return nil, fmt.Errorf("cardpay: transaction %d has no status", m.TransactionId)
	}

	month, year := expiry(string(m.CardExpDate))
	return &Transaction{
		ID:                m.TransactionId,
		InvoiceID:         strings.TrimSpace(string(m.InvoiceId)),
		AccountID:         strings.TrimSpace(string(m.AccountId)),
		Status:            status,
		Amount:            strings.TrimSpace(string(m.Amount)),
		Currency:          strings.ToUpper(strings.TrimSpace(string(m.Currency))),
		OperationType:     strings.TrimSpace(string(m.OperationType)),
		ReasonCode:        int(m.ReasonCode),
		Reason:            strings.TrimSpace(string(m.Reason)),
		CardHolderMessage: strings.TrimSpace(string(m.CardHolderText)),
		AuthCode:          strings.TrimSpace(string(m.AuthCode)),
		TestMode:          bool(m.TestMode),
		Refunded:          bool(m.Refunded),
		Card: Card{
			Token:    strings.TrimSpace(string(m.Token)),
			Mask:     mask(string(m.CardFirstSix), string(m.CardLastFour)),
			Type:     strings.TrimSpace(string(m.CardType)),
			ExpMonth: month,
			ExpYear:  year,
		},
	}, nil
}

func mask(firstSix, lastFour string) string {
	firstSix = strings.TrimSpace(firstSix)
	lastFour = strings.TrimSpace(lastFour)
	if lastFour == "" {
		return ""
	}
	if firstSix == "" {
		return "•••• " + lastFour
	}
	return firstSix + "••••••" + lastFour
}

func expiry(value string) (int, int) {
	parts := strings.Split(strings.TrimSpace(value), "/")
	if len(parts) != 2 {
		return 0, 0
	}

	month, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || month < 1 || month > 12 {
		return 0, 0
	}
	year, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || year < 0 {
		return 0, 0
	}
	if year < 100 {
		year += 2000
	}
	return month, year
}

func checkAmount(cents int64, currency string) error {
	if cents <= 0 {
		return fmt.Errorf("cardpay: amount must be positive")
	}
	if !SupportedCurrency(currency) {
		return fmt.Errorf("cardpay: currency %q is not accepted by cards, use one of %s",
			currency, strings.Join(supported, ", "))
	}
	return nil
}

func payerOf(payer Payer) *payerDTO {
	phone := digitsOnly(payer.Phone)
	if phone == "" {
		return nil
	}
	return &payerDTO{Phone: phone}
}

func digitsOnly(value string) string {
	var out strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			out.WriteRune(r)
		}
	}
	if out.Len() == 0 {
		return ""
	}
	return "+" + out.String()
}

func safeText(value string, limit int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(value))

	runes := []rune(cleaned)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return string(runes)
}

func messageOr(message, fallback string) string {
	if strings.TrimSpace(message) == "" {
		return fallback
	}
	return message
}

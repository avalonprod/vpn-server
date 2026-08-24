package billing

import (
	"time"

	"github.com/spaceszone/vpn-server/internal/cardpay"
)

const ProviderCloudPayments = cardpay.Name

type Card struct {
	ID             string
	OrganizationID string
	Provider       string
	Mask           string
	Type           string
	ExpMonth       int
	ExpYear        int
	Default        bool

	sealedToken string
	sealedPhone string

	CreatedAt  time.Time
	UpdatedAt  time.Time
	LastUsedAt time.Time
}

func (c *Card) Expired(now time.Time) bool {
	if c.ExpMonth <= 0 || c.ExpYear <= 0 {
		return false
	}
	dead := time.Date(c.ExpYear, time.Month(c.ExpMonth)+1, 1, 0, 0, 0, 0, time.UTC)
	return !now.Before(dead)
}

type CardResponse struct {
	ID        string     `json:"id"`
	Mask      string     `json:"mask"`
	Type      string     `json:"type,omitempty"`
	ExpMonth  int        `json:"exp_month,omitempty"`
	ExpYear   int        `json:"exp_year,omitempty"`
	Default   bool       `json:"default"`
	Expired   bool       `json:"expired"`
	CreatedAt time.Time  `json:"created_at"`
	LastUsed  *time.Time `json:"last_used_at,omitempty"`
}

func (c *Card) Response(now time.Time) CardResponse {
	res := CardResponse{
		ID:        c.ID,
		Mask:      c.Mask,
		Type:      c.Type,
		ExpMonth:  c.ExpMonth,
		ExpYear:   c.ExpYear,
		Default:   c.Default,
		Expired:   c.Expired(now),
		CreatedAt: c.CreatedAt,
	}
	if !c.LastUsedAt.IsZero() {
		used := c.LastUsedAt
		res.LastUsed = &used
	}
	return res
}

type CardPurpose string

const (
	PurposePayment CardPurpose = "payment"
	PurposeVerify  CardPurpose = "verify"
)

type CardInitiator string

const (
	ByCustomer CardInitiator = "customer"
	ByMerchant CardInitiator = "merchant"
)

type CardCharge struct {
	ID             string
	OrganizationID string
	InvoiceID      string
	CardID         string

	Provider      string
	TransactionID int64
	Status        cardpay.Status
	Purpose       CardPurpose
	Initiator     CardInitiator

	AmountCents  int64
	Currency     string
	AppliedCents int64

	ReasonCode int
	Reason     string
	Message    string

	Active       bool
	NeedsReview  bool
	ReviewReason string
	SaveCard     bool

	sealedPhone string

	CreatedAt time.Time
	UpdatedAt time.Time
	CheckedAt time.Time
}

func (c *CardCharge) Settled() bool { return c.Status.Final() }

type CardChargeResponse struct {
	ID          string        `json:"id"`
	Kind        string        `json:"kind"`
	Status      string        `json:"status"`
	AmountCents int64         `json:"amount_cents"`
	Currency    string        `json:"currency"`
	Purpose     CardPurpose   `json:"purpose"`
	Initiator   CardInitiator `json:"initiator"`
	Declined    bool          `json:"declined"`
	ReasonCode  int           `json:"reason_code,omitempty"`
	Message     string        `json:"message,omitempty"`
	NeedsReview bool          `json:"needs_review"`
	CreatedAt   time.Time     `json:"created_at"`
}

func (c *CardCharge) Response() CardChargeResponse {
	return CardChargeResponse{
		ID:          c.ID,
		Kind:        "card",
		Status:      string(c.Status),
		AmountCents: c.AmountCents,
		Currency:    c.Currency,
		Purpose:     c.Purpose,
		Initiator:   c.Initiator,
		Declined:    c.Status == cardpay.StatusDeclined,
		ReasonCode:  c.ReasonCode,
		Message:     c.Message,
		NeedsReview: c.NeedsReview,
		CreatedAt:   c.CreatedAt,
	}
}

type ThreeDSResponse struct {
	AcsURL        string `json:"acs_url"`
	PaReq         string `json:"pa_req"`
	MD            string `json:"md"`
	TermURL       string `json:"term_url"`
	IFrameAllowed bool   `json:"iframe_allowed"`
}

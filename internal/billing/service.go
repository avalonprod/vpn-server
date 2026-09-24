package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/pkg/mailer"
)

const (
	initialDueWindow   = 72 * time.Hour
	renewalLead        = 72 * time.Hour
	repairBatch        = 500
	detachedTimeout    = 10 * time.Second
	notifyTimeout      = time.Minute
	defaultVerifyCents = 100
)

type Mailer interface {
	Send(ctx context.Context, msg mailer.Message) error
}

type Config struct {
	Trial                         time.Duration
	CallbackURL                   string
	ThreeDSURL                    string
	ThreeDSReturnSecret           string
	CardCurrency                  string
	CardPublicID                  string
	CardVerifyCents               int64
	PlanRequestTo                 []string
	PlanRequestTelegramRecipients []int64
}

type Service struct {
	store    *Store
	orgs     *organization.Store
	activity *activity.Service
	crypto   cryptopay.Provider
	cards    cardpay.Provider
	vault    *cardpay.Vault
	mailer   Mailer
	cfg      Config

	background *sync.WaitGroup

	projectionCursor string
}

func NewService(store *Store, orgs *organization.Store, activityLog *activity.Service,
	crypto cryptopay.Provider, cards cardpay.Provider, vault *cardpay.Vault,
	mail Mailer, cfg Config) *Service {

	if cfg.CardCurrency == "" {
		cfg.CardCurrency = cardpay.DefaultCurrency
	}
	if cfg.CardVerifyCents <= 0 {
		cfg.CardVerifyCents = defaultVerifyCents
	}
	return &Service{
		store:      store,
		orgs:       orgs,
		activity:   activityLog,
		crypto:     crypto,
		cards:      cards,
		vault:      vault,
		mailer:     mail,
		cfg:        cfg,
		background: &sync.WaitGroup{},
	}
}

func (s *Service) WaitBackground() { s.background.Wait() }

func (s *Service) Plans(ctx context.Context) ([]Plan, error) {
	plans, err := s.store.ListPlans(ctx)
	if err != nil {
		return nil, err
	}

	sellable := make([]Plan, 0, len(plans))
	for i := range plans {
		if plans[i].Sellable() {
			sellable = append(sellable, plans[i])
		}
	}
	return sellable, nil
}

func (s *Service) PlanOf(ctx context.Context, planID string) (*Plan, error) {
	plan, err := s.store.Plan(ctx, planID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &plan, nil
}

func (s *Service) CheckCatalog(ctx context.Context) error {
	plans, err := s.store.ListPlans(ctx)
	if err != nil {
		return err
	}

	known := make(map[string]bool, len(plans))
	sellable := 0
	for i := range plans {
		known[plans[i].ID] = true
		if plans[i].Sellable() {
			sellable++
		}
		for _, problem := range plans[i].Problems() {
			slog.Error("plan document is broken, the plan is not sold",
				"plan", plans[i].ID, "problem", problem)
		}
		if s.crypto != nil && plans[i].Sellable() && !plans[i].SellableWith(MethodCrypto) {
			slog.Warn("plan has no price in the crypto currency, it cannot be paid with crypto",
				"plan", plans[i].ID, "needs", CryptoCurrency(), "has", plans[i].Currencies())
		}
		if s.CardsEnabled() && plans[i].Sellable() && !cardpay.SupportedCurrency(plans[i].Currency) {
			slog.Warn("plan is priced in a currency cards do not take, it cannot be paid by card",
				"plan", plans[i].ID, "currency", plans[i].Currency,
				"cards take", cardpay.SupportedCurrencies())
		}
	}
	if sellable == 0 {
		slog.Error("no plan can be sold: fill the plans collection, " +
			"nobody can subscribe until then")
	}

	inUse, err := s.store.PlanIDsInUse(ctx)
	if err != nil {
		return err
	}
	for _, id := range inUse {
		if !known[id] {
			slog.Error("subscriptions reference a plan that is not in the catalog: "+
				"their renewal invoices cannot be issued", "plan", id)
		}
	}
	return nil
}

type SubscribeReq struct {
	PlanID        string        `json:"plan_id"`
	PaymentMethod PaymentMethod `json:"payment_method"`
}

func (s *Service) Subscribe(ctx context.Context, orgID string, actor activity.Actor,
	inp SubscribeReq) (*Subscription, *Invoice, error) {

	plan, err := s.planFor(ctx, orgID, inp.PlanID)
	if err != nil {
		return nil, nil, err
	}
	if !ValidMethod(inp.PaymentMethod) {
		return nil, nil, apperr.Invalid("payment_method must be card or crypto")
	}

	now := nowUTC()

	sub, err := s.subscriptionForRestart(ctx, orgID, now)
	if err != nil {
		return nil, nil, err
	}

	if err := s.replaceOpenInvoice(ctx, sub.ID, now); err != nil {
		return nil, nil, err
	}

	sub, err = s.store.Restart(ctx, sub.ID, plan.ID, inp.PaymentMethod, now)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil, apperr.ErrAlreadySubscribed
	}
	if err != nil {
		return nil, nil, err
	}

	periodStart := now
	trial, err := s.startTrial(ctx, sub, plan, now)
	if err != nil {
		return nil, nil, err
	}
	if !trial.IsZero() {
		periodStart = trial
		sub, err = s.store.GetSubscriptionByID(ctx, sub.ID)
		if err != nil {
			return nil, nil, err
		}
	}

	invoice, err := s.issueInvoice(ctx, sub, plan, inp.PaymentMethod,
		periodStart, addPeriod(periodStart, plan.Interval),
		periodStart.Add(initialDueWindow))
	if err != nil {
		return nil, nil, err
	}

	s.record(ctx, orgID, actor, activity.ActionBillingSubscribed, activity.TypeCreate,
		fmt.Sprintf("%s (%s)", plan.Name, inp.PaymentMethod))
	slog.Info("subscription started",
		"organization_id", orgID, "plan", plan.ID, "method", inp.PaymentMethod, "invoice_id", invoice.ID)
	return sub, invoice, nil
}

func (s *Service) startTrial(ctx context.Context, sub *Subscription, plan Plan,
	now time.Time) (time.Time, error) {

	if s.cfg.Trial <= 0 || sub.TrialUsed() {
		return time.Time{}, nil
	}

	trialEnd := now.Add(s.cfg.Trial)
	started, err := s.store.StartTrial(ctx, sub.ID, plan.Seats, trialEnd, now)
	if err != nil {
		return time.Time{}, err
	}
	if !started {
		return time.Time{}, nil
	}

	if err := s.syncOrganization(ctx, sub.ID); err != nil {
		return time.Time{}, err
	}

	slog.Info("trial started", "organization_id", sub.OrganizationID,
		"subscription_id", sub.ID, "plan", plan.ID, "seats", plan.Seats, "trial_ends_at", trialEnd)
	return trialEnd, nil
}

func (s *Service) subscriptionForRestart(ctx context.Context, orgID string, now time.Time) (*Subscription, error) {
	sub, err := s.store.GetSubscription(ctx, orgID)
	if err == nil {
		if sub.Status.Live() {
			return nil, apperr.ErrAlreadySubscribed
		}
		return sub, nil
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}

	created := &Subscription{
		ID:             storage.NewID(),
		OrganizationID: orgID,
		Status:         StatusPending,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err = s.store.CreateSubscription(ctx, created)
	if errors.Is(err, storage.ErrDuplicate) {
		return s.subscriptionForRestart(ctx, orgID, now)
	}
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (s *Service) issueInvoice(ctx context.Context, sub *Subscription, plan Plan,
	method PaymentMethod, periodStart, periodEnd, dueAt time.Time) (*Invoice, error) {

	cents, currency, err := plan.PriceFor(method)
	if err != nil {
		return nil, err
	}

	invoice := &Invoice{
		ID:             storage.NewID(),
		OrganizationID: sub.OrganizationID,
		SubscriptionID: sub.ID,
		PlanID:         plan.ID,
		Seats:          plan.Seats,
		AmountCents:    cents,
		Currency:       currency,
		Status:         InvoiceOpen,
		PeriodStart:    periodStart,
		PeriodEnd:      periodEnd,
		DueAt:          dueAt,
		CreatedAt:      nowUTC(),
	}

	err = s.store.CreateInvoice(ctx, invoice)
	if errors.Is(err, storage.ErrDuplicate) {
		return s.store.OpenInvoice(ctx, sub.ID)
	}
	if err != nil {
		return nil, err
	}
	return invoice, nil
}

func (s *Service) ChangePlan(ctx context.Context, orgID string, actor activity.Actor, planID string) (*Subscription, error) {
	plan, err := s.planFor(ctx, orgID, planID)
	if err != nil {
		return nil, err
	}

	sub, err := s.store.GetSubscription(ctx, orgID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	now := nowUTC()

	switch sub.Status {
	case StatusPending:
		if err := s.replaceOpenInvoice(ctx, sub.ID, now); err != nil {
			return nil, err
		}
		sub, err = s.store.Restart(ctx, sub.ID, plan.ID, sub.PaymentMethod, now)
		if err != nil {
			return nil, staleStateOr(err)
		}
		if _, err := s.issueInvoice(ctx, sub, plan, sub.PaymentMethod,
			now, addPeriod(now, plan.Interval), now.Add(initialDueWindow)); err != nil {
			return nil, err
		}

	case StatusActive, StatusPastDue:
		nextPlan := plan.ID
		if nextPlan == sub.PlanID {
			nextPlan = ""
		}
		if err := s.replaceOpenInvoice(ctx, sub.ID, now); err != nil {
			return nil, err
		}
		sub, err = s.store.SetNextPlan(ctx, sub.ID, nextPlan, now)
		if err != nil {
			return nil, staleStateOr(err)
		}

	default:
		return nil, apperr.Invalid("subscription is %s: choose a plan and subscribe again", sub.Status)
	}

	s.record(ctx, orgID, actor, activity.ActionBillingPlanChanged, activity.TypeUpdate, plan.Name)
	slog.Info("plan change requested", "organization_id", orgID, "plan", plan.ID, "status", sub.Status)
	return sub, nil
}

func (s *Service) replaceOpenInvoice(ctx context.Context, subID string, now time.Time) error {
	invoice, err := s.store.OpenInvoice(ctx, subID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	paid, err := s.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		return err
	}
	if paid > 0 {
		return apperr.Invalid("the current invoice already has a payment of %d cents: "+
			"pay the rest or wait for it to settle", paid)
	}
	return s.voidInvoices(ctx, subID, now)
}

func (s *Service) voidInvoices(ctx context.Context, subID string, now time.Time) error {
	voided, err := s.store.VoidOpenInvoices(ctx, subID)
	if err != nil {
		return err
	}
	if err := s.store.DeactivateCharges(ctx, voided, now); err != nil {
		return err
	}
	return s.store.DeactivateCardCharges(ctx, voided, now)
}

func (s *Service) abandonInvoices(ctx context.Context, subID string, now time.Time) error {
	invoice, err := s.store.OpenInvoice(ctx, subID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	paid, err := s.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		return err
	}
	if paid > 0 {
		slog.Error("voiding an invoice that already has payments, a refund is needed",
			"invoice_id", invoice.ID, "organization_id", invoice.OrganizationID, "paid_cents", paid)
	}
	return s.voidInvoices(ctx, subID, now)
}

func (s *Service) planFor(ctx context.Context, orgID, planID string) (Plan, error) {
	plan, err := s.sellablePlan(ctx, planID)
	if err != nil {
		return Plan{}, err
	}

	org, err := s.orgs.GetByID(ctx, orgID)
	if err != nil {
		return Plan{}, err
	}
	if org.SeatsUsed > plan.Seats {
		return Plan{}, apperr.Invalid("plan allows %d people, the organization already has %d: remove people first",
			plan.Seats, org.SeatsUsed)
	}
	return plan, nil
}

func (s *Service) sellablePlan(ctx context.Context, planID string) (Plan, error) {
	plan, err := s.store.Plan(ctx, strings.TrimSpace(planID))
	if errors.Is(err, storage.ErrNotFound) {
		return Plan{}, apperr.Invalid("unknown plan_id, see GET /api/v1/plans")
	}
	if err != nil {
		return Plan{}, err
	}
	if !plan.Sellable() {
		return Plan{}, apperr.Invalid("plan %s is not on sale, see GET /api/v1/plans", plan.ID)
	}
	return plan, nil
}

func (s *Service) renewalPlan(ctx context.Context, planID string) (Plan, error) {
	plan, err := s.store.Plan(ctx, planID)
	if errors.Is(err, storage.ErrNotFound) {
		return Plan{}, fmt.Errorf("billing: plan %s is gone from the catalog, "+
			"the renewal invoice cannot be issued", planID)
	}
	if err != nil {
		return Plan{}, err
	}
	if problems := plan.Problems(); len(problems) > 0 {
		return Plan{}, fmt.Errorf("billing: plan %s is broken (%s), "+
			"the renewal invoice cannot be issued", planID, strings.Join(problems, "; "))
	}
	return plan, nil
}

func (s *Service) seatsFor(ctx context.Context, planID string, recorded int) (int, error) {
	if recorded > 0 {
		return recorded, nil
	}

	plan, err := s.store.Plan(ctx, planID)
	if err != nil {
		return 0, fmt.Errorf("billing: seats of plan %s: %w", planID, err)
	}
	if plan.Seats <= 0 {
		return 0, fmt.Errorf("billing: plan %s has no seats", planID)
	}
	return plan.Seats, nil
}

func (s *Service) Cancel(ctx context.Context, orgID string, actor activity.Actor) (*Subscription, error) {
	sub, err := s.store.GetSubscription(ctx, orgID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	now := nowUTC()

	if sub.Status == StatusPending {
		sub, err = s.store.CancelPending(ctx, sub.ID, now)
		if err != nil {
			return nil, staleStateOr(err)
		}
		if err := s.abandonInvoices(ctx, sub.ID, now); err != nil {
			return nil, err
		}
	} else {
		sub, err = s.store.SetCancelByOrg(ctx, orgID, true, now)
		if errors.Is(err, storage.ErrNotFound) {
			return nil, apperr.Invalid("subscription is not active")
		}
		if err != nil {
			return nil, err
		}
	}

	s.record(ctx, orgID, actor, activity.ActionBillingCanceled, activity.TypeUpdate, sub.PlanID)
	slog.Info("subscription cancel requested", "organization_id", orgID, "status", sub.Status)
	return sub, nil
}

func (s *Service) Resume(ctx context.Context, orgID string, actor activity.Actor) (*Subscription, error) {
	sub, err := s.store.SetCancelByOrg(ctx, orgID, false, nowUTC())
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.Invalid("there is nothing to resume: subscription is not active")
	}
	if err != nil {
		return nil, err
	}

	s.record(ctx, orgID, actor, activity.ActionBillingResumed, activity.TypeUpdate, sub.PlanID)
	slog.Info("subscription resumed", "organization_id", orgID)
	return sub, nil
}

func (s *Service) Overview(ctx context.Context, orgID string) (*Subscription, *Invoice, error) {
	sub, err := s.store.GetSubscription(ctx, orgID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}

	invoice, err := s.store.OpenInvoice(ctx, sub.ID)
	if errors.Is(err, storage.ErrNotFound) {
		return sub, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return sub, invoice, nil
}

func (s *Service) EverActivated(ctx context.Context, orgID string) (bool, error) {
	sub, err := s.store.GetSubscription(ctx, orgID)
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !sub.CurrentPeriodEnd.IsZero() || sub.TrialUsed() || sub.Entitled(nowUTC()) {
		return true, nil
	}
	return s.store.EverPaidInvoice(ctx, orgID)
}

func (s *Service) Invoices(ctx context.Context, orgID string, limit int) ([]InvoiceResponse, error) {
	invoices, err := s.store.ListInvoices(ctx, orgID, limit)
	if err != nil {
		return nil, err
	}

	out := make([]InvoiceResponse, 0, len(invoices))
	for i := range invoices {
		payments, err := s.store.ListPayments(ctx, invoices[i].ID)
		if err != nil {
			return nil, err
		}
		out = append(out, invoices[i].Response(payments))
	}
	return out, nil
}

type PaymentEvent struct {
	Provider          string
	ProviderPaymentID string
	InvoiceID         string
	AmountCents       int64
	Currency          string
}

func (s *Service) ApplyPayment(ctx context.Context, ev PaymentEvent) error {
	switch {
	case strings.TrimSpace(ev.Provider) == "" || strings.TrimSpace(ev.ProviderPaymentID) == "":
		return apperr.Invalid("payment provider and provider_payment_id are required")
	case ev.AmountCents <= 0:
		return apperr.Invalid("payment amount must be positive")
	}

	invoice, err := s.store.GetInvoice(ctx, ev.InvoiceID)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return apperr.ErrNotFound
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(invoice.Currency, ev.Currency) {
		return apperr.Invalid("payment currency %s does not match invoice currency %s",
			ev.Currency, invoice.Currency)
	}

	now := nowUTC()

	recorded, err := s.store.UpsertPayment(ctx, &Payment{
		ID:                storage.NewID(),
		InvoiceID:         invoice.ID,
		OrganizationID:    invoice.OrganizationID,
		Provider:          ev.Provider,
		ProviderPaymentID: ev.ProviderPaymentID,
		Status:            PaymentSucceeded,
		AmountCents:       ev.AmountCents,
		Currency:          ev.Currency,
		CreatedAt:         now,
		PaidAt:            &now,
	})
	if err != nil {
		return err
	}
	if recorded {
		slog.Info("payment recorded", "invoice_id", invoice.ID,
			"provider", ev.Provider, "amount_cents", ev.AmountCents)
	} else {
		slog.Info("payment already recorded, converging",
			"provider", ev.Provider, "provider_payment_id", ev.ProviderPaymentID)
	}

	return s.settle(ctx, invoice.ID)
}

func (s *Service) recordRefund(ctx context.Context, provider, refundID, invoiceID,
	orgID, currency string, cents int64) error {

	if cents <= 0 || invoiceID == "" || refundID == "" {
		return nil
	}

	now := nowUTC()
	recorded, err := s.store.UpsertPayment(ctx, &Payment{
		ID:                storage.NewID(),
		InvoiceID:         invoiceID,
		OrganizationID:    orgID,
		Provider:          provider,
		ProviderPaymentID: refundID,
		Status:            PaymentRefunded,
		AmountCents:       cents,
		Currency:          currency,
		CreatedAt:         now,
		PaidAt:            &now,
	})
	if err != nil {
		return err
	}
	if recorded {
		slog.Error("money was refunded, the paid time is not taken away: decide by hand",
			"invoice_id", invoiceID, "organization_id", orgID,
			"refund_id", refundID, "amount_cents", cents, "currency", currency)
	} else {
		slog.Info("refund already recorded", "invoice_id", invoiceID, "refund_id", refundID)
	}
	return nil
}

func (s *Service) settle(ctx context.Context, invoiceID string) error {
	invoice, err := s.store.GetInvoice(ctx, invoiceID)
	if err != nil {
		return err
	}

	now := nowUTC()

	if invoice.Status == InvoiceOpen {
		total, err := s.store.PaidTotal(ctx, invoice.ID)
		if err != nil {
			return err
		}
		if total < invoice.AmountCents {
			if total > 0 {
				slog.Warn("invoice is underpaid, waiting for the rest",
					"invoice_id", invoice.ID, "paid_cents", total, "amount_cents", invoice.AmountCents)
			}
			return nil
		}

		paid, err := s.store.MarkInvoicePaid(ctx, invoice.ID, now)
		if err != nil {
			return err
		}
		if paid {
			slog.Info("invoice paid", "invoice_id", invoice.ID, "amount_cents", invoice.AmountCents)
		}

		invoice, err = s.store.GetInvoice(ctx, invoice.ID)
		if err != nil {
			return err
		}
	}

	if invoice.Status == InvoiceVoid {
		total, err := s.store.PaidTotal(ctx, invoice.ID)
		if err != nil {
			return err
		}
		if total > 0 {
			slog.Error("payment received for a void invoice, a refund is needed",
				"invoice_id", invoice.ID, "organization_id", invoice.OrganizationID, "paid_cents", total)
			return fmt.Errorf("billing: invoice %s is void, %d cents received need a refund",
				invoice.ID, total)
		}
		return nil
	}

	if invoice.Status != InvoicePaid {
		return nil
	}

	if err := s.store.DeactivateCharges(ctx, []string{invoice.ID}, now); err != nil {
		return err
	}
	if err := s.store.DeactivateCardCharges(ctx, []string{invoice.ID}, now); err != nil {
		return err
	}

	total, err := s.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		return err
	}
	if total > invoice.AmountCents {
		slog.Error("invoice is overpaid, a refund is needed",
			"invoice_id", invoice.ID, "organization_id", invoice.OrganizationID,
			"paid_cents", total, "amount_cents", invoice.AmountCents)
	}

	if invoice.AppliedAt != nil {
		return nil
	}
	return s.applyPaidInvoice(ctx, invoice, now)
}

func (s *Service) applyPaidInvoice(ctx context.Context, invoice *Invoice, now time.Time) error {
	sub, err := s.store.GetSubscription(ctx, invoice.OrganizationID)
	if err != nil {
		return err
	}

	seats, err := s.seatsFor(ctx, invoice.PlanID, invoice.Seats)
	if err != nil {
		return fmt.Errorf("billing: invoice %s: %w", invoice.ID, err)
	}

	accessUntil := invoice.PeriodEnd.Add(GraceFor(sub.PaymentMethod))
	extended, err := s.store.Activate(ctx, sub.ID, invoice.PlanID, seats,
		invoice.PeriodStart, invoice.PeriodEnd, accessUntil, now)
	if err != nil {
		return err
	}

	if err := s.syncOrganization(ctx, sub.ID); err != nil {
		return err
	}
	if err := s.store.MarkInvoiceApplied(ctx, invoice.ID, now); err != nil {
		return err
	}

	if extended {
		slog.Info("subscription extended", "organization_id", invoice.OrganizationID,
			"plan", invoice.PlanID, "seats", seats,
			"period_end", invoice.PeriodEnd, "access_until", accessUntil)
	}
	return nil
}

func (s *Service) syncOrganization(ctx context.Context, subID string) error {
	sub, err := s.store.GetSubscriptionByID(ctx, subID)
	if err != nil {
		return err
	}
	if sub.AccessUntil.IsZero() {
		return nil
	}

	seats, err := s.seatsFor(ctx, sub.PlanID, sub.Seats)
	if err != nil {
		return fmt.Errorf("billing: subscription %s: %w", sub.ID, err)
	}
	return s.orgs.SetEntitlement(ctx, sub.OrganizationID, seats, sub.AccessUntil, nowUTC())
}

func payableWith(method PaymentMethod, currency string) bool {
	if method == MethodCrypto {
		return strings.EqualFold(currency, CryptoCurrency())
	}
	return cardpay.SupportedCurrency(currency)
}

func (s *Service) invoiceForMethod(ctx context.Context, invoice *Invoice,
	method PaymentMethod) (*Invoice, error) {

	if payableWith(method, invoice.Currency) {
		return invoice, nil
	}

	plan, err := s.store.Plan(ctx, invoice.PlanID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, apperr.Invalid(
				"this invoice is in %s and plan %s is gone from the catalog, "+
					"so it cannot be repriced for %s", invoice.Currency, invoice.PlanID, method)
		}
		return nil, err
	}
	cents, currency, err := plan.PriceFor(method)
	if err != nil {
		return nil, err
	}

	paid, err := s.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		return nil, err
	}
	if paid > 0 {
		return nil, apperr.Invalid(
			"this invoice is in %s and already has %d %s paid, finish it with the same method",
			invoice.Currency, paid, invoice.Currency)
	}
	if err := s.noLiveCharge(ctx, invoice); err != nil {
		return nil, err
	}

	now := nowUTC()
	repriced, err := s.store.RepriceInvoice(ctx, invoice.ID, cents, currency, now)
	if err != nil {
		return nil, err
	}
	if !repriced {
		return nil, apperr.Invalid("invoice changed while switching the payment method, refresh and try again")
	}

	slog.Info("invoice repriced for another payment method",
		"invoice_id", invoice.ID, "method", method,
		"was_amount_cents", invoice.AmountCents, "was_currency", invoice.Currency,
		"amount_cents", cents, "currency", currency)

	fresh := *invoice
	fresh.AmountCents = cents
	fresh.Currency = currency
	return &fresh, nil
}

func (s *Service) noLiveCharge(ctx context.Context, invoice *Invoice) error {
	crypto, err := s.store.UnsettledCharges(ctx, invoice.ID)
	if err != nil {
		return err
	}
	if crypto > 0 {
		return apperr.Invalid(
			"a crypto payment for %s is not settled yet and its address can still take money, "+
				"pay it or wait until it expires before switching", invoice.Currency)
	}

	cards, err := s.store.UnsettledCardCharges(ctx, invoice.ID)
	if err != nil {
		return err
	}
	if cards > 0 {
		return apperr.Invalid(
			"a card payment for %s is not finished yet, finish it before switching", invoice.Currency)
	}
	return nil
}

func (s *Service) expiredInvoice(invoice *Invoice) error {
	if nowUTC().Before(invoice.PeriodEnd) {
		return nil
	}
	return apperr.Invalid(
		"this invoice covers a period that has already ended, subscribe again to get a current one")
}

func detach(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), detachedTimeout)
}

func staleStateOr(err error) error {
	if errors.Is(err, storage.ErrNotFound) {
		return apperr.Invalid("subscription state changed, refresh and try again")
	}
	return err
}

func (s *Service) record(ctx context.Context, orgID string, actor activity.Actor,
	action string, kind activity.Type, target string) {

	s.activity.Record(ctx, activity.Entry{
		OrganizationID: orgID,
		Actor:          actor,
		Action:         action,
		Type:           kind,
		Target:         target,
	})
}

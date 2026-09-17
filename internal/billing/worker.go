package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
)

const defaultInterval = time.Hour

func (s *Service) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = defaultInterval
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	slog.Info("billing worker started", "interval", interval)

	for {
		if err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Error("billing pass failed", "error", err)
		}

		select {
		case <-ctx.Done():
			slog.Info("billing worker stopped")
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) RunOnce(ctx context.Context) error {
	var failures []error

	if err := s.CheckCatalog(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.settleOpenInvoices(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.applyUnappliedInvoices(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.finishCancellations(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.markOverdue(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.expireOverdue(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.voidStaleInvoices(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.issueRenewals(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.chargeAutoRenewals(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.resyncOrganizations(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.notifyPlanRequests(ctx); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

func (s *Service) settleOpenInvoices(ctx context.Context) error {
	invoices, err := s.store.ListOpenInvoices(ctx, repairBatch)
	if err != nil {
		return err
	}

	var failures []error
	for i := range invoices {
		total, err := s.store.PaidTotal(ctx, invoices[i].ID)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if total < invoices[i].AmountCents {
			continue
		}
		if err := s.settle(ctx, invoices[i].ID); err != nil {
			failures = append(failures, fmt.Errorf("invoice %s: %w", invoices[i].ID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Service) applyUnappliedInvoices(ctx context.Context) error {
	invoices, err := s.store.ListUnappliedInvoices(ctx, repairBatch)
	if err != nil {
		return err
	}

	var failures []error
	for i := range invoices {
		if err := s.settle(ctx, invoices[i].ID); err != nil {
			failures = append(failures, fmt.Errorf("invoice %s: %w", invoices[i].ID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Service) voidStaleInvoices(ctx context.Context) error {
	now := nowUTC()

	invoices, err := s.store.ListOpenInvoices(ctx, repairBatch)
	if err != nil {
		return err
	}

	var failures []error
	for i := range invoices {
		stale, err := s.staleInvoice(ctx, &invoices[i], now)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if !stale {
			continue
		}

		slog.Warn("invoice was not paid in time, it is void now",
			"invoice_id", invoices[i].ID, "organization_id", invoices[i].OrganizationID,
			"due_at", invoices[i].DueAt)
		if err := s.abandonInvoices(ctx, invoices[i].SubscriptionID, now); err != nil {
			failures = append(failures, fmt.Errorf("invoice %s: %w", invoices[i].ID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Service) staleInvoice(ctx context.Context, invoice *Invoice, now time.Time) (bool, error) {
	if !now.After(invoice.DueAt) {
		return false, nil
	}

	sub, err := s.store.GetSubscriptionByID(ctx, invoice.SubscriptionID)
	if errors.Is(err, storage.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return !sub.Entitled(now), nil
}

func (s *Service) issueRenewals(ctx context.Context) error {
	now := nowUTC()

	subs, err := s.store.ListRenewable(ctx, now.Add(renewalLead))
	if err != nil {
		return err
	}

	var failures []error
	for i := range subs {
		if err := s.issueRenewal(ctx, &subs[i]); err != nil {
			failures = append(failures, fmt.Errorf("subscription %s: %w", subs[i].ID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Service) issueRenewal(ctx context.Context, sub *Subscription) error {
	_, err := s.store.InvoiceForPeriod(ctx, sub.ID, sub.CurrentPeriodEnd)
	if err == nil {
		return nil
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return err
	}

	planID := sub.PlanID
	if sub.NextPlanID != "" {
		planID = sub.NextPlanID
	}
	plan, err := s.renewalPlan(ctx, planID)
	if err != nil {
		return err
	}

	invoice, err := s.issueInvoice(ctx, sub, plan, sub.PaymentMethod,
		sub.CurrentPeriodEnd, addPeriod(sub.CurrentPeriodEnd, plan.Interval), sub.CurrentPeriodEnd)
	if err != nil {
		return err
	}

	slog.Info("renewal invoice issued", "organization_id", sub.OrganizationID,
		"invoice_id", invoice.ID, "plan", plan.ID, "due_at", invoice.DueAt)
	return nil
}

func (s *Service) finishCancellations(ctx context.Context) error {
	moved, err := s.store.MarkCanceledDue(ctx, nowUTC())
	if err != nil {
		return err
	}

	var failures []error
	for i := range moved {
		if err := s.abandonInvoices(ctx, moved[i].ID, nowUTC()); err != nil {
			failures = append(failures, err)
		}
		if err := s.syncOrganization(ctx, moved[i].ID); err != nil {
			failures = append(failures, err)
		}
		slog.Info("subscription canceled at period end",
			"organization_id", moved[i].OrganizationID, "period_end", moved[i].CurrentPeriodEnd)
	}
	return errors.Join(failures...)
}

func (s *Service) resyncOrganizations(ctx context.Context) error {
	subs, err := s.store.ListProjectable(ctx, s.projectionCursor, repairBatch)
	if err != nil {
		return err
	}
	if len(subs) < repairBatch {
		s.projectionCursor = ""
	} else {
		s.projectionCursor = subs[len(subs)-1].ID
	}

	var failures []error
	for i := range subs {
		sub := &subs[i]

		org, err := s.orgs.GetByID(ctx, sub.OrganizationID)
		if err != nil {
			failures = append(failures, fmt.Errorf("subscription %s: %w", sub.ID, err))
			continue
		}
		seats, err := s.seatsFor(ctx, sub.PlanID, sub.Seats)
		if err != nil {
			failures = append(failures, fmt.Errorf("subscription %s: %w", sub.ID, err))
			continue
		}
		if projectionMatches(org, sub, seats) {
			continue
		}

		slog.Warn("organization access does not match its subscription, resending",
			"organization_id", sub.OrganizationID, "subscription_id", sub.ID,
			"organization_expires_at", org.ExpiresAt, "subscription_access_until", sub.AccessUntil,
			"organization_seats", org.SeatsLimit, "subscription_seats", seats)

		if err := s.syncOrganization(ctx, sub.ID); err != nil {
			failures = append(failures, fmt.Errorf("subscription %s: %w", sub.ID, err))
		}
	}
	return errors.Join(failures...)
}

func projectionMatches(org *organization.Organization, sub *Subscription, seats int) bool {
	if sub.AccessUntil.IsZero() {
		return true
	}
	if org.ExpiresAt == nil || !org.ExpiresAt.Equal(sub.AccessUntil) {
		return false
	}
	return org.SeatsLimit == seats
}

func (s *Service) markOverdue(ctx context.Context) error {
	moved, err := s.store.MarkPastDue(ctx, nowUTC())
	if err != nil {
		return err
	}
	if moved > 0 {
		slog.Warn("subscriptions are past due", "count", moved)
	}
	return nil
}

func (s *Service) expireOverdue(ctx context.Context) error {
	moved, err := s.store.MarkExpired(ctx, nowUTC())
	if err != nil {
		return err
	}

	var failures []error
	for i := range moved {
		if moved[i].CurrentPeriodEnd.IsZero() {
			slog.Info("trial is over, the invoice is left standing so it can still be paid",
				"organization_id", moved[i].OrganizationID, "subscription_id", moved[i].ID)
			continue
		}
		if err := s.abandonInvoices(ctx, moved[i].ID, nowUTC()); err != nil {
			failures = append(failures, err)
		}
		slog.Warn("subscription expired, access is off",
			"organization_id", moved[i].OrganizationID, "access_until", moved[i].AccessUntil)
	}
	return errors.Join(failures...)
}

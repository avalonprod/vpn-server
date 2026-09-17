package tests

import (
	"context"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/reconcile"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

func TestPaidSubscriptionTurnsPanelAccessOn(t *testing.T) {
	ctx := context.Background()

	db := testDB(t)
	orgs := organization.NewStore(db)
	users := user.NewStore(db)
	store := billing.NewStore(db)
	logs := activity.NewStore(db, time.Hour)

	for _, s := range []interface{ EnsureIndexes(context.Context) error }{orgs, users, store, logs} {
		if err := s.EnsureIndexes(ctx); err != nil {
			t.Fatalf("indexes: %v", err)
		}
	}
	seedPlans(t, db)

	service := billing.NewService(store, orgs, activity.NewService(logs),
		cryptopay.NewFake(testIPNSecret), nil, nil, nil, billing.Config{})

	now := time.Now().UTC()
	org := &organization.Organization{
		ID: storage.NewID(), Name: "Acme", Slug: "acme", OwnerID: storage.NewID(),
		Status: organization.StatusActive, SeatsLimit: 1, SeatsUsed: 1,
		ExpiresAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	if err := orgs.Create(ctx, org); err != nil {
		t.Fatalf("организация: %v", err)
	}

	owner := &user.User{
		ID: org.OwnerID, OrganizationID: org.ID, Email: "own@acme.com", EmailLC: "own@acme.com",
		Name: "Владелец", Role: user.RoleOwner, Status: user.StatusActive, DeviceLimit: 3,
		Dirty: true, DirtyAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	if err := users.Create(ctx, owner); err != nil {
		t.Fatalf("владелец: %v", err)
	}

	provider := vpn.NewFake()
	provider.AddSquad("main")
	reconciler := reconcile.New(orgs, users, reconcile.NewStateStore(db), provider, nil,
		reconcile.Config{Squad: "main"})

	if err := reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход до оплаты: %v", err)
	}

	username := "acme-" + owner.ID[len(owner.ID)-8:]
	if enabled, ok := provider.UserEnabled(username); !ok || enabled {
		t.Fatalf("до оплаты доступа быть не должно: enabled=%v найден=%v", enabled, ok)
	}

	_, invoice, err := service.Subscribe(ctx, org.ID,
		activity.Actor{ID: org.OwnerID, Name: "Владелец", Email: "own@acme.com"},
		billing.SubscribeReq{PlanID: "team-10", PaymentMethod: billing.MethodCard})
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if err := service.ApplyPayment(ctx, billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "p-1", InvoiceID: invoice.ID,
		AmountCents: invoice.AmountCents, Currency: "USD",
	}); err != nil {
		t.Fatalf("оплата: %v", err)
	}

	if err := reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход после оплаты: %v", err)
	}

	enabled, ok := provider.UserEnabled(username)
	if !ok {
		t.Fatal("владелец пропал из панели")
	}
	if !enabled {
		t.Fatal("подписка оплачена, но панель не пускает владельца")
	}

}

func TestRenewedSubscriptionKeepsPanelAccessOn(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	users := user.NewStore(r.db)
	if err := users.EnsureIndexes(ctx); err != nil {
		t.Fatalf("indexes: %v", err)
	}

	now := time.Now().UTC()
	owner := &user.User{
		ID: r.org.OwnerID, OrganizationID: r.org.ID, Email: "own@acme.com", EmailLC: "own@acme.com",
		Name: "Владелец", Role: user.RoleOwner, Status: user.StatusActive, DeviceLimit: 3,
		Dirty: true, DirtyAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	if err := users.Create(ctx, owner); err != nil {
		t.Fatalf("владелец: %v", err)
	}

	provider := vpn.NewFake()
	provider.AddSquad("main")
	reconciler := reconcile.New(r.orgs, users, reconcile.NewStateStore(r.db), provider, nil,
		reconcile.Config{Squad: "main"})

	_, first := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, first.ID, "p-1", first.AmountCents)
	if err := reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход после первой оплаты: %v", err)
	}

	sub, err := r.store.GetSubscription(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}

	username := "acme-" + owner.ID[len(owner.ID)-8:]
	if enabled, ok := provider.UserEnabled(username); !ok || !enabled {
		t.Fatalf("после оплаты доступ должен быть: enabled=%v найден=%v", enabled, ok)
	}

	r.shift(t, "current_period_end", now.Add(time.Hour))
	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход биллинга: %v", err)
	}

	renewal, err := r.store.OpenInvoice(ctx, sub.ID)
	if err != nil {
		t.Fatalf("счёт продления: %v", err)
	}
	r.pay(t, renewal.ID, "p-2", renewal.AmountCents)

	if err := reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход после продления: %v", err)
	}

	extended, err := r.store.GetSubscription(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if !extended.AccessUntil.After(sub.AccessUntil) {
		t.Fatalf("продление не сдвинуло доступ: было %s, стало %s",
			sub.AccessUntil, extended.AccessUntil)
	}

	if enabled, _ := provider.UserEnabled(username); !enabled {
		t.Fatal("после продления доступ обязан остаться включённым")
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.ExpiresAt == nil || !org.ExpiresAt.Equal(extended.AccessUntil) {
		t.Fatalf("срок организации обязан совпадать с оплаченным: %v против %s",
			org.ExpiresAt, extended.AccessUntil)
	}

	if err := r.orgs.SetEntitlement(ctx, r.org.ID,
		org.SeatsLimit, now.Add(-time.Hour), now); err != nil {
		t.Fatalf("истечение: %v", err)
	}
	if err := reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход после истечения: %v", err)
	}
	if enabled, _ := provider.UserEnabled(username); enabled {
		t.Fatal("доступ истёк, бэкенд обязан выключить его в панели")
	}
}

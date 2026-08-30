package tests

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

func openCryptoCharge(t *testing.T, r *billingRig, invoiceID string) *billing.Charge {
	t.Helper()

	charge, err := r.service.CreateCharge(context.Background(), r.org.ID, invoiceID,
		billing.MethodCrypto, r.actor)
	if err != nil {
		t.Fatalf("крипто-платёж: %v", err)
	}
	return charge
}

func TestPaidButUncreditedCryptoChargeStaysInThePollQueue(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	charge := openCryptoCharge(t, r, invoice.ID)

	if _, err := r.db.Collection("charges").UpdateOne(ctx,
		bson.M{"_id": mustID(t, charge.ID)},
		bson.M{"$set": bson.M{"status": "finished", "active": false}}); err != nil {
		t.Fatalf("обрыв после записи статуса: %v", err)
	}

	pollable, err := r.store.ListPollableCharges(ctx, time.Now().UTC().Add(-time.Hour), 100)
	if err != nil {
		t.Fatalf("очередь опроса: %v", err)
	}
	if len(pollable) != 1 {
		t.Fatalf("деньги пришли, но не зачислены — платёж обязан остаться в очереди, "+
			"а в ней %d записей", len(pollable))
	}

	if _, err := r.db.Collection("charges").UpdateOne(ctx,
		bson.M{"_id": mustID(t, charge.ID)},
		bson.M{"$set": bson.M{"applied_cents": int64(4900)}}); err != nil {
		t.Fatalf("зачисление: %v", err)
	}
	pollable, err = r.store.ListPollableCharges(ctx, time.Now().UTC().Add(-time.Hour), 100)
	if err != nil {
		t.Fatalf("очередь опроса: %v", err)
	}
	if len(pollable) != 0 {
		t.Fatalf("зачисленный платёж не должен опрашиваться вечно, в очереди %d", len(pollable))
	}
}

func TestPaidButUncreditedCardChargeStaysInThePollQueue(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)
	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	charge := r.pay(t, invoice.ID)

	if _, err := r.db.Collection("card_charges").UpdateOne(ctx,
		bson.M{"_id": mustID(t, charge.ID)},
		bson.M{"$set": bson.M{"applied_cents": int64(0)}}); err != nil {
		t.Fatalf("обрыв до зачисления: %v", err)
	}

	pollable, err := r.store.ListPollableCardCharges(ctx, time.Now().UTC().Add(-time.Hour), 100)
	if err != nil {
		t.Fatalf("очередь опроса: %v", err)
	}
	if len(pollable) != 1 {
		t.Fatalf("списанные, но не зачисленные деньги обязаны остаться в очереди, "+
			"а в ней %d записей", len(pollable))
	}
}

func TestRepricingRefusesOverMoneyTakenButNotYetCredited(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)
	seedDualPlan(t, r.billingRig)

	if _, err := r.db.Collection("plans").UpdateOne(ctx, bson.M{"_id": "team-dual"},
		bson.M{"$unset": bson.M{"prices.USD": ""}}); err != nil {
		t.Fatalf("тариф: %v", err)
	}
	_, invoice := r.subscribe(t, "team-dual", billing.MethodCard)
	charge := r.pay(t, invoice.ID)

	if _, err := r.db.Collection("card_charges").UpdateOne(ctx,
		bson.M{"_id": mustID(t, charge.ID)},
		bson.M{"$set": bson.M{"applied_cents": int64(0)}}); err != nil {
		t.Fatalf("обрыв до зачисления: %v", err)
	}
	if _, err := r.db.Collection("payments").DeleteMany(ctx, bson.M{}); err != nil {
		t.Fatalf("убрать зачисление: %v", err)
	}
	if _, err := r.db.Collection("invoices").UpdateOne(ctx, bson.M{"_id": mustID(t, invoice.ID)},
		bson.M{"$set": bson.M{"status": "open"}, "$unset": bson.M{"paid_at": "", "applied_at": ""}}); err != nil {
		t.Fatalf("вернуть счёт в open: %v", err)
	}
	if _, err := r.db.Collection("plans").UpdateOne(ctx, bson.M{"_id": "team-dual"},
		bson.M{"$set": bson.M{"prices.USD": int64(13000)}}); err != nil {
		t.Fatalf("тариф: %v", err)
	}

	_, err := r.billingRig.service.CreateCharge(ctx, r.org.ID, invoice.ID,
		billing.MethodCrypto, r.actor)
	if err == nil {
		t.Fatal("нельзя переоценивать счёт, по которому банк уже списал деньги")
	}
	if !strings.Contains(err.Error(), "card payment") {
		t.Fatalf("отказ обязан называть незакрытый карточный платёж: %v", err)
	}

	fresh, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if fresh.Currency != "RUB" {
		t.Fatalf("отказ не должен был тронуть счёт, а он в %s", fresh.Currency)
	}
}

func TestRequeuedMemberIsPickedUpByTheSafetyPass(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	for range 3 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход: %v", err)
		}
	}

	stale, err := r.users.ListStale(ctx, 100)
	if err != nil {
		t.Fatalf("страховочный проход: %v", err)
	}
	if len(stale) != 0 {
		t.Fatalf("после успешной сверки страховке подбирать нечего, а она видит %d", len(stale))
	}

	if err := r.users.MarkDirty(ctx, m.ID, time.Now().UTC()); err != nil {
		t.Fatalf("возврат в очередь: %v", err)
	}

	stale, err = r.users.ListStale(ctx, 100)
	if err != nil {
		t.Fatalf("страховочный проход: %v", err)
	}
	if len(stale) != 1 {
		t.Fatalf("возвращённый в очередь сотрудник обязан быть виден страховке, "+
			"иначе потерянный захват не подберётся никогда: видно %d", len(stale))
	}
}

func TestExpiredAccessIsNamedInTheStatus(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	r.provider.SetInbounds([]vpn.Inbound{{Tag: "vless-main", Type: "vless"}})
	svc := user.NewService(r.users, nil, r.orgs, nil, r.provider, nil, nil,
		user.Config{Squad: "main"})

	if err := r.orgs.SetEntitlement(ctx, r.org.ID, 10,
		time.Now().UTC().Add(time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("права: %v", err)
	}
	live, err := svc.IntegrationStatus(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("статус: %v", err)
	}
	if !live.AccessActive {
		t.Fatal("организация с будущим сроком обязана считаться действующей")
	}

	if err := r.orgs.SetEntitlement(ctx, r.org.ID, 10,
		time.Now().UTC().Add(-time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("права: %v", err)
	}
	dead, err := svc.IntegrationStatus(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("статус: %v", err)
	}
	if dead.AccessActive {
		t.Fatal("истёкшая организация не может считаться действующей")
	}
	if !strings.Contains(dead.Hint, "доступ организации кончился") {
		t.Fatalf("самая частая причина «нет VPN» обязана быть названа, а подсказка: %q", dead.Hint)
	}
}

func TestOrganizationWithoutExpiryIsUnlimited(t *testing.T) {
	r := newRig(t, 10)

	org, err := r.orgs.GetByID(context.Background(), r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.ExpiresAt != nil {
		t.Fatalf("подготовка: ждали организацию без срока")
	}
	if !org.Active(time.Now().UTC().Add(87600 * time.Hour)) {
		t.Fatal("организация без expires_at не ограничена сроком: это операторский рычаг")
	}
	_ = organization.StatusActive
	_ = storage.NewID
}

func TestCancelledSubscriptionThatDidNotReachTheOrganizationIsRepaired(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	orgBefore, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if orgBefore.ExpiresAt == nil {
		t.Fatal("подготовка: после оплаты у организации обязан быть срок")
	}

	past := time.Now().UTC().Add(-time.Hour)
	if _, err := r.db.Collection("subscriptions").UpdateOne(ctx,
		bson.M{"organization_id": mustID(t, r.org.ID)},
		bson.M{"$set": bson.M{"status": "canceled", "access_until": past}}); err != nil {
		t.Fatalf("отмена, не доехавшая до организации: %v", err)
	}

	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход биллинга: %v", err)
	}

	orgAfter, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	sub, err := r.store.GetSubscription(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if orgAfter.ExpiresAt == nil || !orgAfter.ExpiresAt.Equal(sub.AccessUntil) {
		t.Fatalf("срок организации обязан догнать подписку: у подписки %s, у организации %v",
			sub.AccessUntil, orgAfter.ExpiresAt)
	}
	if orgAfter.Active(time.Now().UTC()) {
		t.Fatal("после отмены организация обязана перестать быть активной: сверка гасит VPN по этому признаку")
	}
}

func TestProjectionPassDoesNotWriteWhenNothingDrifted(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	before, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}

	for range 3 {
		if err := r.service.RunOnce(ctx); err != nil {
			t.Fatalf("проход: %v", err)
		}
	}

	after, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("сходящаяся проекция не должна переписываться каждый проход: "+
			"было %s, стало %s", before.UpdatedAt, after.UpdatedAt)
	}
}

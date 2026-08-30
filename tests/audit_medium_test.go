package tests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
)

func TestRefundLowersPaidTotalWithoutTakingAccessAway(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)
	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	charge := r.pay(t, invoice.ID)

	before, err := r.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("уплачено: %v", err)
	}
	if before != invoice.AmountCents {
		t.Fatalf("подготовка: ждали %d уплачено, получили %d", invoice.AmountCents, before)
	}

	if err := r.notify(t, "refund", map[string]any{
		"TransactionId":        999001,
		"PaymentTransactionId": charge.TransactionID,
		"InvoiceId":            invoice.ID,
		"AccountId":            r.org.ID,
		"Amount":               cardpay.FormatCents(invoice.AmountCents),
		"Currency":             invoice.Currency,
		"Status":               "Completed",
	}); err != nil {
		t.Fatalf("уведомление о возврате: %v", err)
	}

	after, err := r.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("уплачено: %v", err)
	}
	if after != 0 {
		t.Fatalf("возвращённые деньги не могут считаться полученными: осталось %d", after)
	}

	fresh, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if fresh.Status != billing.InvoicePaid {
		t.Fatalf("возврат не переоткрывает счёт: статус %s", fresh.Status)
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if !org.Active(time.Now().UTC()) {
		t.Fatal("оплаченное время не отбирается автоматически: решение о чужих деньгах принимает человек")
	}
}

func TestRefundIsRecordedOnlyOnce(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)
	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	charge := r.pay(t, invoice.ID)

	fields := map[string]any{
		"TransactionId":        999002,
		"PaymentTransactionId": charge.TransactionID,
		"InvoiceId":            invoice.ID,
		"AccountId":            r.org.ID,
		"Amount":               cardpay.FormatCents(invoice.AmountCents),
		"Currency":             invoice.Currency,
		"Status":               "Completed",
	}
	for range 3 {
		if err := r.notify(t, "refund", fields); err != nil {
			t.Fatalf("повтор уведомления обязан быть безвредным: %v", err)
		}
	}

	count, err := r.db.Collection("payments").CountDocuments(ctx,
		bson.M{"status": string(billing.PaymentRefunded)})
	if err != nil {
		t.Fatalf("платежи: %v", err)
	}
	if count != 1 {
		t.Fatalf("три одинаковых уведомления обязаны дать одну запись возврата, а их %d", count)
	}
}

func TestPlanUnderScheduledDowngradeCountsAsInUse(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	_, invoice := r.subscribe(t, "team-20", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	if _, err := r.service.ChangePlan(ctx, r.org.ID, r.actor, "team-10"); err != nil {
		t.Fatalf("смена тарифа: %v", err)
	}

	ids, err := r.store.PlanIDsInUse(ctx)
	if err != nil {
		t.Fatalf("тарифы в работе: %v", err)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	if !seen["team-10"] {
		t.Fatalf("тариф под запланированным понижением используется, его нельзя удалять молча: %v", ids)
	}
	if !seen["team-20"] {
		t.Fatalf("текущий тариф обязан считаться используемым: %v", ids)
	}
}

func TestGraceExpiryDoesNotIssueAnInvoiceItJustVoided(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	past := time.Now().UTC().Add(-time.Hour)
	if _, err := r.db.Collection("subscriptions").UpdateOne(ctx,
		bson.M{"organization_id": mustID(t, r.org.ID)},
		bson.M{"$set": bson.M{"current_period_end": past, "access_until": past}}); err != nil {
		t.Fatalf("истечение грейса: %v", err)
	}

	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	count, err := r.db.Collection("invoices").CountDocuments(ctx, bson.M{})
	if err != nil {
		t.Fatalf("счета: %v", err)
	}
	if count != 1 {
		t.Fatalf("проход не должен выставлять счёт подписке, которую сам же в этом проходе "+
			"переводит в expired: счетов %d", count)
	}

	sub, err := r.store.GetSubscription(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if sub.Status != billing.StatusExpired {
		t.Fatalf("подписка обязана стать expired: %s", sub.Status)
	}
}

func TestRepricingTwiceInARowDoesNotFail(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	seedDualPlan(t, r)

	_, invoice := r.subscribe(t, "team-dual", billing.MethodCard)
	if _, err := r.store.RepriceInvoice(ctx, invoice.ID, 13000, "USD", time.Now().UTC()); err != nil {
		t.Fatalf("первая переоценка: %v", err)
	}

	repriced, err := r.store.RepriceInvoice(ctx, invoice.ID, 13000, "USD", time.Now().UTC())
	if err != nil {
		t.Fatalf("вторая переоценка: %v", err)
	}
	if !repriced {
		t.Fatal("счёт всё ещё переоцениваем: проверка обязана смотреть на совпадение фильтра, " +
			"а не на то, изменились ли значения")
	}
}

func TestRepricingLeavesATrailOfThePreviousPrice(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	seedDualPlan(t, r)

	_, invoice := r.subscribe(t, "team-dual", billing.MethodCard)
	if _, err := r.store.RepriceInvoice(ctx, invoice.ID, 13000, "USD", time.Now().UTC()); err != nil {
		t.Fatalf("переоценка: %v", err)
	}

	var doc struct {
		PreviousAmount   int64  `bson:"previous_amount_cents"`
		PreviousCurrency string `bson:"previous_currency"`
	}
	if err := r.db.Collection("invoices").FindOne(ctx,
		bson.M{"_id": mustID(t, invoice.ID)}).Decode(&doc); err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if doc.PreviousAmount != 1300000 || doc.PreviousCurrency != "RUB" {
		t.Fatalf("прежняя цена обязана остаться следом для ручного разбора: %d %s",
			doc.PreviousAmount, doc.PreviousCurrency)
	}
}

func TestSamePaymentOnAnotherInvoiceIsNotSilentlySwallowed(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	_, first := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, first.ID, "pay-1", first.AmountCents)

	logs := captureLog(t)
	if err := r.service.ApplyPayment(ctx, billing.PaymentEvent{
		Provider:          "test",
		ProviderPaymentID: "pay-1",
		InvoiceID:         first.ID,
		AmountCents:       first.AmountCents,
		Currency:          "USD",
	}); err != nil {
		t.Fatalf("законный повтор по тому же счёту обязан быть безвредным: %v", err)
	}
	if strings.Contains(logs.String(), "another invoice") {
		t.Fatal("повтор по тому же счёту — не аномалия")
	}
}

func TestExpiredSubscriptionAndRemovedMemberAnswerDifferently(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	svc := user.NewService(r.users, nil, r.orgs, nil, r.provider, nil, nil, user.Config{})

	if err := r.orgs.SetEntitlement(ctx, r.org.ID, 10,
		time.Now().UTC().Add(-time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("права: %v", err)
	}
	_, err := svc.Connection(ctx, m)
	if err == nil {
		t.Fatal("у организации кончился доступ, конфигурацию выдавать нельзя")
	}
	if !errors.Is(err, apperr.ErrAccessExpired) {
		t.Fatalf("действующему сотруднику надо назвать причину, а не отвечать «нет прав»: %v", err)
	}

	if err := r.orgs.SetEntitlement(ctx, r.org.ID, 10,
		time.Now().UTC().Add(time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("права: %v", err)
	}
	if _, err := r.users.MarkRemoved(ctx, m.ID, time.Now().UTC()); err != nil {
		t.Fatalf("удаление: %v", err)
	}
	removed, err := r.users.GetByID(ctx, m.ID)
	if err != nil {
		t.Fatalf("сотрудник: %v", err)
	}
	_, err = svc.Connection(ctx, removed)
	if errors.Is(err, apperr.ErrAccessExpired) {
		t.Fatal("удалённому сотруднику незачем сообщать, что фирма не платит")
	}

	_ = organization.StatusActive
	_ = storage.NewID
}

func TestRefundNeverSubtractsMoneyThatWasNeverCredited(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)
	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)

	r.cards.Require3DS = true
	_, challenge, err := r.service.PayByCard(ctx, r.org.ID, r.actor, billing.CardPaymentReq{
		InvoiceID: invoice.ID, Cryptogram: "cryptogram", CardHolder: "IVAN IVANOV",
		IPAddress: "203.0.113.7",
	})
	if err != nil {
		t.Fatalf("оплата: %v", err)
	}
	if challenge == nil {
		t.Fatal("подготовка: ждали платёж, зависший на 3-D Secure")
	}

	charge, err := r.service.CardChargeFor(ctx, r.org.ID, invoice.ID)
	if err != nil {
		t.Fatalf("платёж: %v", err)
	}
	if charge.AppliedCents != 0 {
		t.Fatalf("подготовка: ждали незачисленный платёж, а зачтено %d", charge.AppliedCents)
	}

	if err := r.notify(t, "refund", map[string]any{
		"TransactionId":        999003,
		"PaymentTransactionId": charge.TransactionID,
		"InvoiceId":            invoice.ID,
		"AccountId":            r.org.ID,
		"Amount":               cardpay.FormatCents(invoice.AmountCents),
		"Currency":             invoice.Currency,
		"Status":               "Completed",
	}); err != nil {
		t.Fatalf("уведомление о возврате: %v", err)
	}

	count, err := r.db.Collection("payments").CountDocuments(ctx,
		bson.M{"status": string(billing.PaymentRefunded)})
	if err != nil {
		t.Fatalf("платежи: %v", err)
	}
	if count != 0 {
		t.Fatal("вычитать можно только то, что зачисляли: незачтённый возврат " +
			"уводит счёт в минус и съедает следующий законный платёж")
	}

	r.cards.Require3DS = false
	if _, err := r.db.Collection("card_charges").UpdateMany(ctx, bson.M{},
		bson.M{"$set": bson.M{"active": false, "needs_review": false},
			"$unset": bson.M{"review_reason": ""}}); err != nil {
		t.Fatalf("оператор разобрал платёж: %v", err)
	}
	r.pay(t, invoice.ID)

	paid, err := r.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("уплачено: %v", err)
	}
	if paid != invoice.AmountCents {
		t.Fatalf("клиент заплатил полную цену, а зачтено %d из %d", paid, invoice.AmountCents)
	}
}

func TestForeignPaymentGoesToReviewInsteadOfLookingCredited(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	_, first := r.subscribe(t, "team-10", billing.MethodCrypto)
	charge := openCryptoCharge(t, r, first.ID)

	other := storage.NewID()
	if _, err := r.db.Collection("invoices").InsertOne(ctx, bson.M{
		"_id": mustID(t, other), "organization_id": mustID(t, r.org.ID),
		"subscription_id": mustID(t, storage.NewID()), "plan_id": "team-10",
		"amount_cents": int64(4900), "currency": "USD", "status": "open",
		"period_start": time.Now().UTC(), "period_end": time.Now().UTC().Add(time.Hour),
		"due_at": time.Now().UTC().Add(time.Hour), "created_at": time.Now().UTC(),
	}); err != nil {
		t.Fatalf("чужой счёт: %v", err)
	}
	if _, err := r.store.UpsertPayment(ctx, &billing.Payment{
		ID: storage.NewID(), InvoiceID: other, OrganizationID: r.org.ID,
		Provider: "nowpayments", ProviderPaymentID: charge.ProviderPaymentID,
		Status: billing.PaymentSucceeded, AmountCents: 4900, Currency: "USD",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("платёж на чужом счёте: %v", err)
	}

	if err := r.crypto.Advance(charge.ProviderPaymentID, cryptopay.StatusFinished, "4900"); err != nil {
		t.Fatalf("провайдер: %v", err)
	}
	update, err := r.crypto.Charge(ctx, charge.ProviderPaymentID)
	if err != nil {
		t.Fatalf("состояние платежа: %v", err)
	}
	if err := r.service.ApplyChargeUpdate(ctx, update); err != nil {
		t.Fatalf("вызов провайдера: %v", err)
	}

	fresh, err := r.store.ChargeByPaymentID(ctx, "nowpayments", charge.ProviderPaymentID)
	if err != nil {
		t.Fatalf("платёж: %v", err)
	}
	if fresh.AppliedCents != 0 {
		t.Fatalf("ничего не зачислено, помечать зачисленным нельзя: applied=%d", fresh.AppliedCents)
	}
	if !fresh.NeedsReview {
		t.Fatal("платёж, известный под чужим счётом, обязан уйти на разбор, " +
			"иначе деньги не видны нигде")
	}
}

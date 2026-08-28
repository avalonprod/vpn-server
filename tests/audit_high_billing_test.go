package tests

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/storage"
)

func TestCryptoRefusesAPlanWithoutADollarPrice(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	if _, err := r.db.Collection("plans").InsertOne(ctx, bson.M{
		"_id": "team-10-rub", "name": "Старт", "seats": 10,
		"currency": "RUB", "prices": bson.M{"RUB": int64(490000)}, "interval": "month",
	}); err != nil {
		t.Fatalf("рублёвый тариф: %v", err)
	}

	_, _, err := r.service.Subscribe(ctx, r.org.ID, r.actor,
		billing.SubscribeReq{PlanID: "team-10-rub", PaymentMethod: billing.MethodCrypto})
	if err == nil {
		t.Fatal("рублёвый счёт нельзя выставлять провайдеру, который считает всё в долларах")
	}
	var invalid *apperr.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("отказ обязан быть понятным клиенту, а не внутренней ошибкой: %v", err)
	}
	if !strings.Contains(err.Error(), "USD") || !strings.Contains(err.Error(), "RUB") {
		t.Fatalf("ошибка обязана называть и нужную валюту, и имеющиеся: %v", err)
	}
}

func TestUnpaidInvoiceDoesNotOutliveItsDueDate(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)

	id, err := storage.ObjectID(invoice.ID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if _, err := r.db.Collection("invoices").UpdateOne(ctx, bson.M{"_id": id},
		bson.M{"$set": bson.M{"due_at": time.Now().UTC().Add(-time.Hour)}}); err != nil {
		t.Fatalf("просрочка: %v", err)
	}

	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	after, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if after.Status != billing.InvoiceVoid {
		t.Fatalf("неоплаченный счёт живёт вечно и продаёт прошедший период, статус: %s", after.Status)
	}
}

func TestGraceInvoiceSurvivesItsDueDate(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, first := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, first.ID, "p-1", first.AmountCents)

	sub, err := r.store.GetSubscription(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}

	r.shift(t, "current_period_end", time.Now().UTC().Add(time.Hour))
	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход выставления: %v", err)
	}

	renewal, err := r.store.OpenInvoice(ctx, sub.ID)
	if err != nil {
		t.Fatalf("счёт продления: %v", err)
	}

	r.shift(t, "current_period_end", time.Now().UTC().Add(-time.Hour))
	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход просрочки: %v", err)
	}

	after, err := r.store.GetInvoice(ctx, renewal.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if after.Status != billing.InvoiceOpen {
		t.Fatalf("счёт продления обязан оставаться оплачиваемым весь льготный срок, статус: %s",
			after.Status)
	}
}

func TestInvoiceForAPeriodThatEndedCannotBePaid(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)

	id, err := storage.ObjectID(invoice.ID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if _, err := r.db.Collection("invoices").UpdateOne(ctx, bson.M{"_id": id},
		bson.M{"$set": bson.M{"period_end": time.Now().UTC().Add(-time.Hour)}}); err != nil {
		t.Fatalf("прошедший период: %v", err)
	}

	_, err = r.service.CreateCharge(ctx, r.org.ID, invoice.ID, billing.MethodCrypto, r.actor)
	if err == nil {
		t.Fatal("нельзя брать полную цену за период, который уже кончился")
	}
	var invalid *apperr.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("отказ обязан быть понятным клиенту: %v", err)
	}
}

func TestOverpaymentOnAPaidInvoiceIsNotSilent(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "p-1", invoice.AmountCents)

	log := captureLog(t)
	r.pay(t, invoice.ID, "p-2", invoice.AmountCents)

	if !strings.Contains(log.String(), "invoice is overpaid") {
		t.Fatalf("деньги пришли по закрытому счёту и не сказано ни слова: %s", log.String())
	}

	total, err := r.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("сумма платежей: %v", err)
	}
	if total != 2*invoice.AmountCents {
		t.Fatalf("второй платёж обязан быть записан: получено %d", total)
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()

	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func TestOperatorApprovalCreditsACryptoPaymentUnderReview(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)

	charge, err := r.service.CreateCharge(ctx, r.org.ID, invoice.ID, billing.MethodCrypto, r.actor)
	if err != nil {
		t.Fatalf("платёж: %v", err)
	}
	if err := r.crypto.Advance(charge.ProviderPaymentID, cryptopay.StatusFinished, ""); err != nil {
		t.Fatalf("провайдер: %v", err)
	}

	if _, err := r.db.Collection("charges").UpdateOne(ctx,
		bson.M{"_id": mustID(t, charge.ID)},
		bson.M{"$set": bson.M{
			"status":        string(cryptopay.StatusFinished),
			"needs_review":  true,
			"review_reason": "repeated deposit on top of payment 5000",
			"active":        false,
		}}); err != nil {
		t.Fatalf("платёж на разборе: %v", err)
	}

	if err := r.service.PollCharges(ctx); err != nil {
		t.Fatalf("опрос при неснятой отметке: %v", err)
	}
	stillOpen, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if stillOpen.Status != billing.InvoiceOpen {
		t.Fatalf("пока отметка стоит, зачислять нельзя: счёт %s", stillOpen.Status)
	}

	if _, err := r.db.Collection("charges").UpdateOne(ctx,
		bson.M{"_id": mustID(t, charge.ID)},
		bson.M{"$set": bson.M{"needs_review": false}}); err != nil {
		t.Fatalf("оператор снял отметку: %v", err)
	}

	if err := r.service.PollCharges(ctx); err != nil {
		t.Fatalf("опрос: %v", err)
	}

	after, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if after.Status != billing.InvoicePaid {
		t.Fatalf("оператор снял needs_review, как обещает CLAUDE.md, а деньги не зачислены: счёт %s",
			after.Status)
	}
}

func TestSubscribingAgainWorksAfterAStaleInvoiceIsVoided(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, first := r.subscribe(t, "team-10", billing.MethodCrypto)

	if _, err := r.db.Collection("invoices").UpdateOne(ctx,
		bson.M{"_id": mustID(t, first.ID)},
		bson.M{"$set": bson.M{"due_at": time.Now().UTC().Add(-time.Hour)}}); err != nil {
		t.Fatalf("просрочка: %v", err)
	}
	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	_, second := r.subscribe(t, "team-10", billing.MethodCard)
	if second.ID == first.ID {
		t.Fatal("после гашения обязан выставляться новый счёт")
	}
	if !second.PeriodEnd.After(first.PeriodEnd) {
		t.Fatalf("новый счёт обязан покрывать свежий период: %s против %s",
			second.PeriodEnd, first.PeriodEnd)
	}

	r.pay(t, second.ID, "p-1", second.AmountCents)

	sub, err := r.store.GetSubscription(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if sub.Status != billing.StatusActive {
		t.Fatalf("оплата нового счёта обязана включать подписку, статус: %s", sub.Status)
	}
}

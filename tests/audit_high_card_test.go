package tests

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cardpay"
)

func TestPayingByCardRemembersTheCardAsThePaymentMethod(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	r.pay(t, invoice.ID)

	sub, err := r.store.GetSubscription(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if sub.PaymentMethod != billing.MethodCard {
		t.Fatalf("оплатили картой, а подписка помнит %q: автосписание никогда не сработает",
			sub.PaymentMethod)
	}
}

func TestLostAnswerDoesNotFreeTheInvoiceForASecondCharge(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)

	r.cards.LoseAnswer = true
	_, _, err := r.service.PayByCard(ctx, r.org.ID, r.actor, billing.CardPaymentReq{
		InvoiceID: invoice.ID, Cryptogram: "cryptogram", CardHolder: "IVAN IVANOV",
		IPAddress: "203.0.113.7",
	})
	if !errors.Is(err, apperr.ErrPaymentProviderDown) {
		t.Fatalf("оборванный ответ провайдера — это 503, а не %v", err)
	}
	r.cards.LoseAnswer = false

	_, _, err = r.service.PayByCard(ctx, r.org.ID, r.actor, billing.CardPaymentReq{
		InvoiceID: invoice.ID, Cryptogram: "cryptogram", CardHolder: "IVAN IVANOV",
		IPAddress: "203.0.113.7",
	})
	if !errors.Is(err, apperr.ErrCardPaymentPending) {
		t.Fatalf("пока судьба денег неизвестна, второе списание недопустимо: %v", err)
	}

	if len(r.cards.Charges()) != 1 {
		t.Fatalf("провайдеру ушло %d списаний вместо одного", len(r.cards.Charges()))
	}
}

func TestLostAnswerIsRecoveredFromTheProvider(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)

	r.cards.LoseAnswer = true
	if _, _, err := r.service.PayByCard(ctx, r.org.ID, r.actor, billing.CardPaymentReq{
		InvoiceID: invoice.ID, Cryptogram: "cryptogram", CardHolder: "IVAN IVANOV",
		IPAddress: "203.0.113.7",
	}); err == nil {
		t.Fatal("подготовка: ответ обязан был потеряться")
	}
	r.cards.LoseAnswer = false

	agePayments(t, r, invoice.ID)
	if err := r.service.PollCardCharges(ctx); err != nil {
		t.Fatalf("опрос: %v", err)
	}

	after, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if after.Status != billing.InvoicePaid {
		t.Fatalf("деньги списаны, а счёт остался %s: опрос обязан подобрать потерянный платёж",
			after.Status)
	}
}

func TestNeverStartedChargeIsClosedSoTheClientCanRetry(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)

	r.cards.Unavailable = true
	if _, _, err := r.service.PayByCard(ctx, r.org.ID, r.actor, billing.CardPaymentReq{
		InvoiceID: invoice.ID, Cryptogram: "cryptogram", CardHolder: "IVAN IVANOV",
		IPAddress: "203.0.113.7",
	}); err == nil {
		t.Fatal("подготовка: провайдер обязан был не ответить")
	}
	r.cards.Unavailable = false

	agePayments(t, r, invoice.ID)
	if err := r.service.PollCardCharges(ctx); err != nil {
		t.Fatalf("опрос: %v", err)
	}

	if _, _, err := r.service.PayByCard(ctx, r.org.ID, r.actor, billing.CardPaymentReq{
		InvoiceID: invoice.ID, Cryptogram: "cryptogram", CardHolder: "IVAN IVANOV",
		IPAddress: "203.0.113.7",
	}); err != nil {
		t.Fatalf("списания не было — клиент обязан суметь заплатить снова: %v", err)
	}
}

func TestFailedThreeDSDoesNotCancelALiveTransaction(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)

	r.cards.Require3DS = true
	charge, challenge, err := r.service.PayByCard(ctx, r.org.ID, r.actor, billing.CardPaymentReq{
		InvoiceID: invoice.ID, Cryptogram: "cryptogram", CardHolder: "IVAN IVANOV",
		IPAddress: "203.0.113.7",
	})
	if err != nil || challenge == nil {
		t.Fatalf("подготовка: ждали 3-D Secure, получили %v", err)
	}
	r.cards.Require3DS = false

	md := strconv.FormatInt(challenge.TransactionID, 10)
	if _, err := r.service.Complete3DS(ctx, charge.ID, md, ""); !errors.Is(err, apperr.ErrThreeDSInvalid) {
		t.Fatalf("пустой PaRes — это отказ формы, а не приговор платежу: %v", err)
	}

	after := r.reloadCardCharge(t, charge.ID)
	if after.Status != cardpay.StatusAwaitingAuthentication {
		t.Fatalf("платёж с живой транзакцией объявлен %s: опрос его больше не подберёт",
			after.Status)
	}

	if err := r.cards.Advance(challenge.TransactionID, cardpay.StatusCompleted); err != nil {
		t.Fatalf("банк подтвердил платёж: %v", err)
	}
	if err := r.service.PollCardCharges(ctx); err != nil {
		t.Fatalf("опрос: %v", err)
	}

	paid, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if paid.Status != billing.InvoicePaid {
		t.Fatalf("опрос обязан довести платёж, счёт остался %s", paid.Status)
	}
}

func TestOperatorApprovalCreditsACardPaymentUnderReview(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)

	charge := r.pay(t, invoice.ID)
	if _, err := r.db.Collection("invoices").UpdateOne(ctx,
		bson.M{"_id": mustID(t, invoice.ID)},
		bson.M{"$set": bson.M{"amount_cents": invoice.AmountCents}}); err != nil {
		t.Fatalf("счёт: %v", err)
	}

	if _, err := r.db.Collection("card_charges").UpdateOne(ctx,
		bson.M{"_id": mustID(t, charge.ID)},
		bson.M{"$set": bson.M{
			"needs_review":  true,
			"review_reason": "provider says 1 cents, we asked for 4900",
			"applied_cents": int64(0),
		}}); err != nil {
		t.Fatalf("платёж на разборе: %v", err)
	}
	if _, err := r.db.Collection("payments").DeleteMany(ctx, bson.M{}); err != nil {
		t.Fatalf("очистка платежей: %v", err)
	}
	if _, err := r.db.Collection("invoices").UpdateOne(ctx,
		bson.M{"_id": mustID(t, invoice.ID)},
		bson.M{"$set": bson.M{"status": string(billing.InvoiceOpen)}, "$unset": bson.M{"applied_at": ""}}); err != nil {
		t.Fatalf("возврат счёта в open: %v", err)
	}

	if _, err := r.db.Collection("card_charges").UpdateOne(ctx,
		bson.M{"_id": mustID(t, charge.ID)},
		bson.M{"$set": bson.M{"needs_review": false}}); err != nil {
		t.Fatalf("оператор снял отметку: %v", err)
	}

	if err := r.service.PollCardCharges(ctx); err != nil {
		t.Fatalf("опрос: %v", err)
	}

	after, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if after.Status != billing.InvoicePaid {
		t.Fatalf("оператор одобрил платёж, а деньги не зачислены: счёт %s", after.Status)
	}

	settled := r.reloadCardCharge(t, charge.ID)
	if settled.ReviewReason != "" {
		t.Fatalf("разобранный платёж обязан выйти из очереди разбора: %q", settled.ReviewReason)
	}
}

func mustID(t *testing.T, id string) bson.ObjectID {
	t.Helper()

	parsed, err := bson.ObjectIDFromHex(id)
	if err != nil {
		t.Fatalf("id %s: %v", id, err)
	}
	return parsed
}

func agePayments(t *testing.T, r *cardRig, invoiceID string) {
	t.Helper()

	res, err := r.db.Collection("card_charges").UpdateMany(context.Background(),
		bson.M{"invoice_id": mustID(t, invoiceID)},
		bson.M{"$set": bson.M{"created_at": time.Now().UTC().Add(-time.Hour)}})
	if err != nil {
		t.Fatalf("состаривание попыток: %v", err)
	}
	if res.ModifiedCount == 0 {
		t.Fatal("подготовка: ни одной попытки оплаты не найдено")
	}
}

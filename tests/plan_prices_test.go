package tests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/storage"
)

func seedDualPlan(t *testing.T, r *billingRig) {
	t.Helper()

	if _, err := r.db.Collection("plans").InsertOne(context.Background(), bson.M{
		"_id": "team-dual", "name": "Команда", "seats": 10, "interval": "month",
		"currency": "RUB",
		"prices":   bson.M{"RUB": int64(1300000), "USD": int64(13000)},
	}); err != nil {
		t.Fatalf("тариф с двумя ценами: %v", err)
	}
}

func TestInvoiceCurrencyFollowsThePaymentMethod(t *testing.T) {
	r := newBillingRig(t)
	seedDualPlan(t, r)

	_, invoice := r.subscribe(t, "team-dual", billing.MethodCard)
	if invoice.Currency != "RUB" || invoice.AmountCents != 1300000 {
		t.Fatalf("картой платят рублями, а счёт на %d %s", invoice.AmountCents, invoice.Currency)
	}
}

func TestSubscribingWithCryptoPricesTheInvoiceInDollars(t *testing.T) {
	r := newBillingRig(t)
	seedDualPlan(t, r)

	_, invoice := r.subscribe(t, "team-dual", billing.MethodCrypto)
	if invoice.Currency != "USD" || invoice.AmountCents != 13000 {
		t.Fatalf("криптой платят долларами, а счёт на %d %s", invoice.AmountCents, invoice.Currency)
	}
}

func TestSwitchingToCryptoRepricesTheInvoice(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	seedDualPlan(t, r)

	_, invoice := r.subscribe(t, "team-dual", billing.MethodCard)
	if invoice.Currency != "RUB" {
		t.Fatalf("счёт должен быть рублёвым, а он %s", invoice.Currency)
	}

	charge, err := r.service.CreateCharge(ctx, r.org.ID, invoice.ID, billing.MethodCrypto, r.actor)
	if err != nil {
		t.Fatalf("смена способа на крипту обязана работать, пока денег не пришло: %v", err)
	}
	if charge.PriceCents != 13000 || !strings.EqualFold(charge.PriceCurrency, "USD") {
		t.Fatalf("платёж на %d %s, ждали 13000 USD", charge.PriceCents, charge.PriceCurrency)
	}

	fresh, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if fresh.Currency != "USD" || fresh.AmountCents != 13000 {
		t.Fatalf("счёт обязан переехать в доллары, а он на %d %s", fresh.AmountCents, fresh.Currency)
	}
}

func TestRepricingRefusesOnceMoneyArrived(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	seedDualPlan(t, r)

	_, invoice := r.subscribe(t, "team-dual", billing.MethodCard)
	if err := r.service.ApplyPayment(ctx, billing.PaymentEvent{
		Provider:          "test",
		ProviderPaymentID: "part-1",
		InvoiceID:         invoice.ID,
		AmountCents:       100000,
		Currency:          "RUB",
	}); err != nil {
		t.Fatalf("частичная оплата: %v", err)
	}

	_, err := r.service.CreateCharge(ctx, r.org.ID, invoice.ID, billing.MethodCrypto, r.actor)
	if err == nil {
		t.Fatal("нельзя менять валюту счёта, по которому уже прошли деньги")
	}
	var invalid *apperr.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("отказ обязан быть понятным клиенту: %v", err)
	}

	fresh, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if fresh.Currency != "RUB" || fresh.AmountCents != 1300000 {
		t.Fatalf("отказ не должен был тронуть счёт, а он на %d %s", fresh.AmountCents, fresh.Currency)
	}
}

func TestRepricingRefusesWhileACardPaymentIsOpen(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)
	seedDualPlan(t, r.billingRig)
	r.cards.Require3DS = true

	_, invoice := r.subscribe(t, "team-dual", billing.MethodCard)
	if invoice.Currency != "RUB" {
		t.Fatalf("счёт должен быть рублёвым, а он %s", invoice.Currency)
	}

	_, challenge, err := r.service.PayByCard(ctx, r.org.ID, r.actor, billing.CardPaymentReq{
		InvoiceID: invoice.ID, Cryptogram: "cryptogram", CardHolder: "IVAN IVANOV",
		IPAddress: "203.0.113.7",
	})
	if err != nil {
		t.Fatalf("оплата картой: %v", err)
	}
	if challenge == nil {
		t.Fatal("платёж обязан был встать на 3-D Secure и остаться живым")
	}

	_, err = r.billingRig.service.CreateCharge(ctx, r.org.ID, invoice.ID,
		billing.MethodCrypto, r.actor)
	if err == nil {
		t.Fatal("пока карточный платёж не закончен, переоценивать счёт нельзя")
	}
	if !strings.Contains(err.Error(), "card payment") {
		t.Fatalf("отказ обязан называть причину — незакрытый карточный платёж: %v", err)
	}

	fresh, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if fresh.Currency != "RUB" {
		t.Fatalf("отказ не должен был тронуть счёт, а он в %s", fresh.Currency)
	}
}

func TestDollarInvoiceIsPaidByCardWithoutRepricing(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)
	seedDualPlan(t, r.billingRig)

	_, invoice := r.subscribe(t, "team-dual", billing.MethodCrypto)
	if invoice.Currency != "USD" {
		t.Fatalf("счёт должен быть долларовым, а он %s", invoice.Currency)
	}

	charge := r.pay(t, invoice.ID)
	if charge.Currency != "USD" || charge.AmountCents != 13000 {
		t.Fatalf("карта принимает доллары, счёт менять незачем: %d %s",
			charge.AmountCents, charge.Currency)
	}

	fresh, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if fresh.Currency != "USD" || fresh.AmountCents != 13000 {
		t.Fatalf("счёт, который карта тянет как есть, трогать нельзя: %d %s",
			fresh.AmountCents, fresh.Currency)
	}
}

func TestLegacyPlanDocumentKeepsWorking(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	plan, err := r.store.Plan(ctx, "team-10")
	if err != nil {
		t.Fatalf("тариф прежней схемы: %v", err)
	}
	if plan.Currency != "USD" || plan.HomePrice() != 4900 {
		t.Fatalf("price_cents и currency обязаны читаться как прежде: %d %s",
			plan.HomePrice(), plan.Currency)
	}
	if len(plan.Problems()) != 0 {
		t.Fatalf("документ прежней схемы обязан оставаться исправным: %v", plan.Problems())
	}

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	if invoice.Currency != "USD" || invoice.AmountCents != 4900 {
		t.Fatalf("счёт по старому тарифу: %d %s", invoice.AmountCents, invoice.Currency)
	}
}

func TestBrokenPricesKeepThePlanOffTheShelf(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	if _, err := r.db.Collection("plans").InsertOne(ctx, bson.M{
		"_id": "team-bad", "name": "Кривой", "seats": 10, "interval": "month",
		"currency": "EUR",
		"prices":   bson.M{"RUB": int64(1300000), "USD": int64(13000)},
	}); err != nil {
		t.Fatalf("кривой тариф: %v", err)
	}

	plan, err := r.store.Plan(ctx, "team-bad")
	if err != nil {
		t.Fatalf("тариф: %v", err)
	}
	if plan.Sellable() {
		t.Fatal("основная валюта, которой нет в prices, обязана снимать тариф с продажи")
	}
	if len(plan.Problems()) == 0 {
		t.Fatal("проблема обязана быть названа, иначе оператор её не найдёт")
	}
}

func TestUnsettledChargesSeesAnAddressThatIsNoLongerActive(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)
	seedDualPlan(t, r)

	_, invoice := r.subscribe(t, "team-dual", billing.MethodCrypto)
	charge, err := r.service.CreateCharge(ctx, r.org.ID, invoice.ID, billing.MethodCrypto, r.actor)
	if err != nil {
		t.Fatalf("крипто-платёж: %v", err)
	}

	id, err := storage.ObjectID(charge.ID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if _, err := r.db.Collection("charges").UpdateOne(ctx, bson.M{"_id": id},
		bson.M{"$set": bson.M{"active": false}}); err != nil {
		t.Fatalf("снять active: %v", err)
	}

	count, err := r.store.UnsettledCharges(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт незакрытых: %v", err)
	}
	if count != 1 {
		t.Fatalf("адрес без active всё ещё принимает деньги семь суток и обязан считаться "+
			"незакрытым, а насчитали %d", count)
	}

	if _, err := r.db.Collection("charges").UpdateOne(ctx, bson.M{"_id": id},
		bson.M{"$set": bson.M{"status": "expired"}}); err != nil {
		t.Fatalf("погасить: %v", err)
	}
	count, err = r.store.UnsettledCharges(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт незакрытых: %v", err)
	}
	if count != 0 {
		t.Fatalf("погашенный платёж не должен запирать счёт навсегда, а насчитали %d", count)
	}
}

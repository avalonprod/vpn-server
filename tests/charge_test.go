package tests

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
)

func (r *billingRig) charge(t *testing.T, invoiceID string) *billing.Charge {
	t.Helper()

	charge, err := r.service.CreateCharge(context.Background(), r.org.ID, invoiceID, billing.MethodCrypto, r.actor)
	if err != nil {
		t.Fatalf("создание платежа: %v", err)
	}
	return charge
}

func ipn(charge *billing.Charge, status cryptopay.Status, actuallyPaid string) map[string]any {
	return map[string]any{
		"payment_id":     charge.ProviderPaymentID,
		"payment_status": string(status),
		"pay_address":    charge.Address,
		"pay_amount":     charge.Amount,
		"actually_paid":  actuallyPaid,
		"pay_currency":   charge.Currency,
		"price_amount":   cryptopay.FormatCents(charge.PriceCents),
		"price_currency": charge.PriceCurrency,
		"order_id":       charge.InvoiceID,
	}
}

func (r *billingRig) callback(t *testing.T, payload map[string]any) error {
	t.Helper()

	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("тело вызова: %v", err)
	}
	signature, err := cryptopay.Sign(testIPNSecret, body)
	if err != nil {
		t.Fatalf("подпись: %v", err)
	}
	return r.service.HandleCallback(context.Background(), body, signature)
}

func (r *billingRig) mustCallback(t *testing.T, payload map[string]any) {
	t.Helper()

	if err := r.callback(t, payload); err != nil {
		t.Fatalf("обратный вызов: %v", err)
	}
}

func (r *billingRig) reloadInvoice(t *testing.T, id string) *billing.Invoice {
	t.Helper()

	invoice, err := r.store.GetInvoice(context.Background(), id)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	return invoice
}

func (r *billingRig) reloadSubscription(t *testing.T) *billing.Subscription {
	t.Helper()

	sub, err := r.store.GetSubscription(context.Background(), r.org.ID)
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	return sub
}

func (r *billingRig) reloadCharge(t *testing.T, paymentID string) *billing.Charge {
	t.Helper()

	charge, err := r.store.ChargeByPaymentID(context.Background(),
		billing.ProviderNowPayments, paymentID)
	if err != nil {
		t.Fatalf("платёж: %v", err)
	}
	return charge
}

func (r *billingRig) withoutCrypto(t *testing.T) *billing.Service {
	t.Helper()

	return billing.NewService(r.store, r.orgs,
		activity.NewService(activity.NewStore(r.db, time.Hour)), nil, nil, nil, nil, billing.Config{})
}

func TestPaidCryptoInvoiceTurnsTheSubscriptionOn(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)
	if charge.PriceCents != invoice.AmountCents {
		t.Fatalf("платёж на %d центов, счёт на %d", charge.PriceCents, invoice.AmountCents)
	}
	if charge.Address == "" || charge.Amount == "" {
		t.Fatalf("платить некуда или нечем: %+v", charge)
	}
	if charge.Currency != cryptopay.Currency {
		t.Fatalf("валюта платежа %q, ждали %q", charge.Currency, cryptopay.Currency)
	}

	rig.mustCallback(t, ipn(charge, cryptopay.StatusFinished, charge.Amount))

	if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoicePaid {
		t.Fatalf("счёт %s, ждали paid", got.Status)
	}
	sub := rig.reloadSubscription(t)
	if sub.Status != billing.StatusActive {
		t.Fatalf("подписка %s, ждали active", sub.Status)
	}
	if !sub.Entitled(time.Now().UTC()) {
		t.Fatal("подписка активна, но доступа нет")
	}

	org, err := rig.orgs.GetByID(context.Background(), rig.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsLimit != 10 {
		t.Fatalf("мест %d, ждали 10 по тарифу", org.SeatsLimit)
	}

	stored := rig.reloadCharge(t, charge.ProviderPaymentID)
	if stored.Active {
		t.Fatal("законченный платёж остался активным")
	}
	if stored.AppliedCents != invoice.AmountCents {
		t.Fatalf("зачтено %d, ждали %d", stored.AppliedCents, invoice.AmountCents)
	}
}

func TestSecondRequestReturnsTheSameAddress(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	first := rig.charge(t, invoice.ID)
	second := rig.charge(t, invoice.ID)

	if first.ID != second.ID || first.Address != second.Address {
		t.Fatalf("на один счёт завелись два платежа: %s и %s", first.Address, second.Address)
	}
	if created := rig.crypto.Created(); len(created) != 1 {
		t.Fatalf("провайдера дёрнули %d раз, ждали один", len(created))
	}
}

func TestConcurrentRequestsLeaveOneActivePayment(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	const attempts = 8

	var (
		wait      sync.WaitGroup
		mu        sync.Mutex
		addresses = map[string]bool{}
	)
	for range attempts {
		wait.Add(1)
		go func() {
			defer wait.Done()

			charge, err := rig.service.CreateCharge(context.Background(), rig.org.ID, invoice.ID, billing.MethodCrypto, rig.actor)
			if err != nil {
				return
			}
			mu.Lock()
			addresses[charge.Address] = true
			mu.Unlock()
		}()
	}
	wait.Wait()

	if len(addresses) != 1 {
		t.Fatalf("клиенту показали %d разных адресов: %v", len(addresses), addresses)
	}

	active, err := rig.store.ActiveCharge(context.Background(), invoice.ID)
	if err != nil {
		t.Fatalf("активный платёж: %v", err)
	}
	if !addresses[active.Address] {
		t.Fatalf("активным остался адрес %s, а клиенту показывали другие", active.Address)
	}
}

func TestRepeatedCallbackCreditsTheMoneyOnce(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)
	payload := ipn(charge, cryptopay.StatusFinished, charge.Amount)

	rig.mustCallback(t, payload)
	first := rig.reloadSubscription(t)

	for range 3 {
		rig.mustCallback(t, payload)
	}

	payments, err := rig.store.ListPayments(context.Background(), invoice.ID)
	if err != nil {
		t.Fatalf("платежи: %v", err)
	}
	if len(payments) != 1 {
		t.Fatalf("платежей %d, ждали один: повторный вызов списал дважды", len(payments))
	}

	again := rig.reloadSubscription(t)
	if !again.CurrentPeriodEnd.Equal(first.CurrentPeriodEnd) {
		t.Fatalf("период уехал с %s на %s: повтор продлил подписку второй раз",
			first.CurrentPeriodEnd, again.CurrentPeriodEnd)
	}
}

func TestUnderpaymentDoesNotTurnTheSubscriptionOn(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	rig.crypto.PayAmount = "49.00"
	charge := rig.charge(t, invoice.ID)

	rig.mustCallback(t, ipn(charge, cryptopay.StatusPartiallyPaid, "30.00"))

	if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoiceOpen {
		t.Fatalf("счёт %s, недоплата не должна его закрывать", got.Status)
	}
	if sub := rig.reloadSubscription(t); sub.Status != billing.StatusPending {
		t.Fatalf("подписка %s, ждали pending", sub.Status)
	}

	paid, err := rig.store.PaidTotal(context.Background(), invoice.ID)
	if err != nil {
		t.Fatalf("сумма платежей: %v", err)
	}
	if paid != 3000 {
		t.Fatalf("зачтено %d центов, ждали 3000: доля от 30 из 49 USDT по счёту в 4900", paid)
	}
}

func TestTheRestOfAnUnderpaidInvoiceIsAskedForSeparately(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	rig.crypto.PayAmount = "49.00"
	first := rig.charge(t, invoice.ID)
	rig.mustCallback(t, ipn(first, cryptopay.StatusPartiallyPaid, "30.00"))

	second := rig.charge(t, invoice.ID)
	if second.ID == first.ID {
		t.Fatal("после недоплаты нужен новый платёж, а вернулся прежний")
	}
	if second.PriceCents != 1900 {
		t.Fatalf("доплатить просят %d центов, ждали 1900 — остаток счёта", second.PriceCents)
	}

	rig.mustCallback(t, ipn(second, cryptopay.StatusFinished, second.Amount))

	if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoicePaid {
		t.Fatalf("счёт %s, доплата должна его закрыть", got.Status)
	}
	if sub := rig.reloadSubscription(t); sub.Status != billing.StatusActive {
		t.Fatalf("подписка %s, ждали active", sub.Status)
	}

	paid, err := rig.store.PaidTotal(context.Background(), invoice.ID)
	if err != nil {
		t.Fatalf("сумма платежей: %v", err)
	}
	if paid != invoice.AmountCents {
		t.Fatalf("получено %d центов, счёт на %d", paid, invoice.AmountCents)
	}
}

func TestPaymentsThatNeedAHumanAreNeverCredited(t *testing.T) {
	cases := []struct {
		name  string
		spoil func(payload map[string]any)
	}{
		{"повторный перевод на тот же адрес", func(p map[string]any) {
			p["parent_payment_id"] = "5700000001"
		}},
		{"прислали другую монету", func(p map[string]any) {
			p["pay_currency"] = "usdterc20"
		}},
		{"неизвестное состояние", func(p map[string]any) {
			p["payment_status"] = "quantum_superposition"
		}},
		{"сумма не та, о которой договорились", func(p map[string]any) {
			p["price_amount"] = "9900.00"
		}},
		{"счёт не тот", func(p map[string]any) {
			p["order_id"] = storage.NewID()
		}},
		{"цена не в долларах", func(p map[string]any) {
			p["price_currency"] = "eur"
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rig := newBillingRig(t)
			_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

			charge := rig.charge(t, invoice.ID)
			payload := ipn(charge, cryptopay.StatusFinished, charge.Amount)
			c.spoil(payload)

			rig.mustCallback(t, payload)

			if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoiceOpen {
				t.Fatalf("счёт %s, ждали open: такой платёж нельзя зачислять сам собой", got.Status)
			}
			if sub := rig.reloadSubscription(t); sub.Status != billing.StatusPending {
				t.Fatalf("подписка %s, ждали pending", sub.Status)
			}

			stored := rig.reloadCharge(t, charge.ProviderPaymentID)
			if !stored.NeedsReview || stored.ReviewReason == "" {
				t.Fatalf("платёж не помечен на разбор: %+v", stored)
			}
			if stored.AppliedCents != 0 {
				t.Fatalf("зачтено %d центов, ждали ноль", stored.AppliedCents)
			}

			review, err := rig.store.ListChargesForReview(context.Background(), 10)
			if err != nil {
				t.Fatalf("список на разбор: %v", err)
			}
			if len(review) != 1 {
				t.Fatalf("в списке на разбор %d платежей, ждали один", len(review))
			}
		})
	}
}

func TestPaymentWaitingForAHumanStaysVisibleAndBlocksTheNextOne(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)
	payload := ipn(charge, cryptopay.StatusFinished, charge.Amount)
	payload["parent_payment_id"] = "5700000001"
	rig.mustCallback(t, payload)

	shown, err := rig.service.ChargeFor(context.Background(), rig.org.ID, invoice.ID)
	if err != nil {
		t.Fatalf("платёж на разборе пропал из выдачи: %v", err)
	}
	if !shown.NeedsReview || shown.ID != charge.ID {
		t.Fatalf("показали не тот платёж или без пометки: %+v", shown)
	}

	_, err = rig.service.CreateCharge(context.Background(), rig.org.ID, invoice.ID, billing.MethodCrypto, rig.actor)
	if !errors.Is(err, apperr.ErrPaymentUnderReview) {
		t.Fatalf("ошибка %v: пока прежний платёж на разборе, второй раз платить нельзя", err)
	}
}

func TestFinishedPaymentIsStillVisible(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)
	rig.mustCallback(t, ipn(charge, cryptopay.StatusFinished, charge.Amount))

	shown, err := rig.service.ChargeFor(context.Background(), rig.org.ID, invoice.ID)
	if err != nil {
		t.Fatalf("оплаченный платёж пропал из выдачи: %v", err)
	}
	if shown.Status != cryptopay.StatusFinished || shown.AppliedCents != invoice.AmountCents {
		t.Fatalf("выдача не показывает исход платежа: %+v", shown)
	}
}

func TestRefundAfterCreditIsRecordedAndLeavesAccessAlone(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)
	rig.mustCallback(t, ipn(charge, cryptopay.StatusFinished, charge.Amount))
	rig.mustCallback(t, ipn(charge, cryptopay.StatusRefunded, charge.Amount))

	stored := rig.reloadCharge(t, charge.ProviderPaymentID)
	if stored.Status != cryptopay.StatusRefunded {
		t.Fatalf("состояние платежа %s, ждали refunded", stored.Status)
	}
	if stored.AppliedCents != invoice.AmountCents {
		t.Fatalf("зачтено %d, ждали %d: возврат не отменяет факт зачисления",
			stored.AppliedCents, invoice.AmountCents)
	}
	if sub := rig.reloadSubscription(t); sub.Status != billing.StatusActive {
		t.Fatalf("подписка %s: оплаченное время не отбирается автоматически", sub.Status)
	}
}

func TestExpiredPaymentIsReplacedByANewOne(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	first := rig.charge(t, invoice.ID)
	if err := rig.crypto.Advance(first.ProviderPaymentID, cryptopay.StatusExpired, "0"); err != nil {
		t.Fatalf("истечение у провайдера: %v", err)
	}
	rig.expireCharge(t, first.ID)

	second := rig.charge(t, invoice.ID)
	if second.ID == first.ID {
		t.Fatal("истёкший платёж выдан снова: платить по нему уже нельзя")
	}
	if second.PriceCents != invoice.AmountCents {
		t.Fatalf("новый платёж на %d центов, счёт на %d", second.PriceCents, invoice.AmountCents)
	}

	rig.mustCallback(t, ipn(second, cryptopay.StatusFinished, second.Amount))
	if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoicePaid {
		t.Fatalf("счёт %s, ждали paid", got.Status)
	}
}

func TestExpiredPaymentSurvivesAnUnreachableProvider(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	first := rig.charge(t, invoice.ID)
	rig.expireCharge(t, first.ID)
	rig.crypto.Unavailable = true

	second, err := rig.service.CreateCharge(context.Background(), rig.org.ID, invoice.ID, billing.MethodCrypto, rig.actor)
	if err != nil {
		t.Fatalf("платёж: %v", err)
	}
	if second.ID != first.ID {
		t.Fatal("завели второй платёж, не сумев спросить провайдера про первый: так платят дважды")
	}
}

func (r *billingRig) expireCharge(t *testing.T, chargeID string) {
	t.Helper()

	id, err := storage.ObjectID(chargeID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if _, err := r.db.Collection("charges").UpdateOne(context.Background(),
		bson.M{"_id": id},
		bson.M{"$set": bson.M{"expires_at": time.Now().UTC().Add(-time.Hour)}}); err != nil {
		t.Fatalf("сдвиг срока: %v", err)
	}
}

func TestPollerFinishesWhatTheLostCallbackDidNot(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)
	if err := rig.crypto.Advance(charge.ProviderPaymentID, cryptopay.StatusFinished, charge.Amount); err != nil {
		t.Fatalf("оплата у провайдера: %v", err)
	}

	if err := rig.service.PollCharges(context.Background()); err != nil {
		t.Fatalf("проход опроса: %v", err)
	}

	if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoicePaid {
		t.Fatalf("счёт %s: опрос не заменил потерянный вызов", got.Status)
	}
	if sub := rig.reloadSubscription(t); sub.Status != billing.StatusActive {
		t.Fatalf("подписка %s, ждали active", sub.Status)
	}
}

func TestPollerKeepsGoingWhenOnePaymentFails(t *testing.T) {
	rig := newBillingRig(t)

	broken := rig.anotherOrganization(t, "beta")
	_, brokenInvoice := rig.subscribeAs(t, broken, "team-10", billing.MethodCrypto)
	brokenCharge := rig.chargeAs(t, broken, brokenInvoice.ID)
	rig.crypto.GoSilentOn(brokenCharge.ProviderPaymentID)

	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)
	healthy := rig.charge(t, invoice.ID)
	if err := rig.crypto.Advance(healthy.ProviderPaymentID, cryptopay.StatusFinished, healthy.Amount); err != nil {
		t.Fatalf("оплата у провайдера: %v", err)
	}

	err := rig.service.PollCharges(context.Background())
	if err == nil {
		t.Fatal("сломанный платёж должен попасть в ошибки прохода")
	}

	if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoicePaid {
		t.Fatalf("счёт %s: сбой на чужом платеже оборвал проход и оплаченный счёт остался незакрытым", got.Status)
	}
	if got := rig.reloadInvoice(t, brokenInvoice.ID); got.Status != billing.InvoiceOpen {
		t.Fatalf("сломанный счёт %s, ждали open", got.Status)
	}
}

func TestFailingPaymentDoesNotHogTheFrontOfTheQueue(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)
	rig.crypto.GoSilentOn(charge.ProviderPaymentID)

	if err := rig.service.PollCharges(context.Background()); err == nil {
		t.Fatal("ждали ошибку прохода")
	}

	stored := rig.reloadCharge(t, charge.ProviderPaymentID)
	if stored.CheckedAt.IsZero() {
		t.Fatal("после неудачной проверки время не отмечено: такой платёж вечно первый в очереди опроса")
	}
}

func TestPaymentTheProviderForgotStopsBlockingTheInvoice(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	first := rig.charge(t, invoice.ID)
	rig.breakChargeAtProvider(t, first.ProviderPaymentID)

	if err := rig.service.PollCharges(context.Background()); err != nil {
		t.Fatalf("проход опроса: %v", err)
	}

	closed := rig.reloadCharge(t, "9999999999")
	if closed.Active {
		t.Fatal("платёж, которого у провайдера нет, остался активным и запер счёт навсегда")
	}

	second := rig.charge(t, invoice.ID)
	if second.ID == first.ID {
		t.Fatal("после потери платежа у провайдера должен создаваться новый")
	}

	rig.mustCallback(t, ipn(second, cryptopay.StatusFinished, second.Amount))
	if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoicePaid {
		t.Fatalf("счёт %s, ждали paid", got.Status)
	}
}

func TestRepeatedDepositWithoutAnOrderStillFindsItsInvoice(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	first := rig.charge(t, invoice.ID)

	rig.mustCallback(t, map[string]any{
		"payment_id":        "5700007777",
		"parent_payment_id": first.ProviderPaymentID,
		"invoice_id":        nil,
		"payment_status":    "finished",
		"pay_address":       first.Address,
		"pay_amount":        first.Amount,
		"actually_paid":     first.Amount,
		"pay_currency":      first.Currency,
		"price_amount":      cryptopay.FormatCents(first.PriceCents),
		"price_currency":    first.PriceCurrency,
		"order_id":          nil,
		"order_description": nil,
	})

	adopted := rig.reloadCharge(t, "5700007777")
	if adopted.InvoiceID != invoice.ID {
		t.Fatalf("повторный перевод привязан к счёту %s, ждали %s", adopted.InvoiceID, invoice.ID)
	}
	if !adopted.NeedsReview {
		t.Fatal("повторный перевод обязан ждать человека, а не зачисляться сам")
	}
	if adopted.AppliedCents != 0 {
		t.Fatalf("зачтено %d центов, ждали ноль", adopted.AppliedCents)
	}

	review, err := rig.store.ListChargesForReview(context.Background(), 10)
	if err != nil {
		t.Fatalf("список на разбор: %v", err)
	}
	if len(review) != 1 {
		t.Fatalf("в списке на разбор %d платежей, ждали один: деньги не должны исчезать", len(review))
	}
}

func TestLateUpdateDoesNotResurrectAnOldPayment(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	first := rig.charge(t, invoice.ID)
	if err := rig.crypto.Advance(first.ProviderPaymentID, cryptopay.StatusExpired, "0"); err != nil {
		t.Fatalf("истечение у провайдера: %v", err)
	}
	rig.expireCharge(t, first.ID)

	second := rig.charge(t, invoice.ID)
	if second.ID == first.ID {
		t.Fatal("после истечения нужен новый платёж")
	}

	if err := rig.callback(t, ipn(first, cryptopay.StatusWaiting, "0")); err != nil {
		t.Fatalf("запоздавший вызов по старому платежу уронил обработку: %v", err)
	}

	revived := rig.reloadCharge(t, first.ProviderPaymentID)
	if revived.Active {
		t.Fatal("старый платёж ожил и теперь их два активных на один счёт")
	}
	if active, err := rig.store.ActiveCharge(context.Background(), invoice.ID); err != nil || active.ID != second.ID {
		t.Fatalf("активным должен остаться новый платёж: %v %+v", err, active)
	}
}

func TestPaidInvoiceLeavesNoLivePaymentBehind(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	rig.crypto.PayAmount = "49.00"
	first := rig.charge(t, invoice.ID)
	rig.mustCallback(t, ipn(first, cryptopay.StatusPartiallyPaid, "30.00"))

	second := rig.charge(t, invoice.ID)
	rig.mustCallback(t, ipn(first, cryptopay.StatusFinished, "49.00"))

	if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoicePaid {
		t.Fatalf("счёт %s, ждали paid", got.Status)
	}
	if _, err := rig.store.ActiveCharge(context.Background(), invoice.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("после оплаты счёта остался живой адрес — клиент заплатит второй раз: %v", err)
	}
	if stored := rig.reloadCharge(t, second.ProviderPaymentID); stored.Active {
		t.Fatal("второй платёж остался активным по оплаченному счёту")
	}
}

func (r *billingRig) breakChargeAtProvider(t *testing.T, paymentID string) {
	t.Helper()

	id, err := storage.ObjectID(r.reloadCharge(t, paymentID).ID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if _, err := r.db.Collection("charges").UpdateOne(context.Background(),
		bson.M{"_id": id},
		bson.M{"$set": bson.M{"provider_payment_id": "9999999999"}}); err != nil {
		t.Fatalf("подмена идентификатора: %v", err)
	}
}

func (r *billingRig) anotherOrganization(t *testing.T, slug string) *organization.Organization {
	t.Helper()

	now := time.Now().UTC()
	org := &organization.Organization{
		ID: storage.NewID(), Name: slug, Slug: slug, OwnerID: storage.NewID(),
		Status: organization.StatusActive, SeatsLimit: 1, SeatsUsed: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := r.orgs.Create(context.Background(), org); err != nil {
		t.Fatalf("организация %s: %v", slug, err)
	}
	return org
}

func (r *billingRig) subscribeAs(t *testing.T, org *organization.Organization,
	planID string, method billing.PaymentMethod) (*billing.Subscription, *billing.Invoice) {

	t.Helper()

	sub, invoice, err := r.service.Subscribe(context.Background(), org.ID, r.actor,
		billing.SubscribeReq{PlanID: planID, PaymentMethod: method})
	if err != nil {
		t.Fatalf("подписка %s: %v", org.Slug, err)
	}
	return sub, invoice
}

func (r *billingRig) chargeAs(t *testing.T, org *organization.Organization, invoiceID string) *billing.Charge {
	t.Helper()

	charge, err := r.service.CreateCharge(context.Background(), org.ID, invoiceID, billing.MethodCrypto, r.actor)
	if err != nil {
		t.Fatalf("создание платежа для %s: %v", org.Slug, err)
	}
	return charge
}

func TestCallbackRestoresAPaymentWeNeverStored(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	rig.mustCallback(t, map[string]any{
		"payment_id":     "5700009999",
		"payment_status": "finished",
		"pay_address":    "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		"pay_amount":     "49.02",
		"actually_paid":  "49.02",
		"pay_currency":   cryptopay.Currency,
		"price_amount":   "49.00",
		"price_currency": "usd",
		"order_id":       invoice.ID,
	})

	if got := rig.reloadInvoice(t, invoice.ID); got.Status != billing.InvoicePaid {
		t.Fatalf("счёт %s: деньги пришли по платежу, которого не было в базе, и потерялись", got.Status)
	}
	restored := rig.reloadCharge(t, "5700009999")
	if restored.InvoiceID != invoice.ID || restored.OrganizationID != rig.org.ID {
		t.Fatalf("восстановленный платёж привязан не туда: %+v", restored)
	}
}

func TestCallbackAboutAnUnknownOrderIsAnError(t *testing.T) {
	rig := newBillingRig(t)
	rig.subscribe(t, "team-10", billing.MethodCrypto)

	err := rig.callback(t, map[string]any{
		"payment_id":     "5700008888",
		"payment_status": "finished",
		"pay_amount":     "49.02",
		"actually_paid":  "49.02",
		"pay_currency":   cryptopay.Currency,
		"price_amount":   "49.00",
		"price_currency": "usd",
		"order_id":       storage.NewID(),
	})
	if err == nil {
		t.Fatal("деньги по неизвестному счёту приняты молча")
	}
}

func TestPaymentOfAnotherOrganizationLooksMissing(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	stranger := storage.NewID()

	if _, err := rig.service.CreateCharge(context.Background(), stranger, invoice.ID, billing.MethodCrypto, rig.actor); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("чужой счёт ответил %v, ждали «не найдено»", err)
	}
	if _, err := rig.service.ChargeFor(context.Background(), stranger, invoice.ID); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("чужой платёж ответил %v, ждали «не найдено»", err)
	}
}

func TestVoidedInvoiceHasNothingToPay(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)

	if _, err := rig.service.ChangePlan(context.Background(), rig.org.ID, rig.actor, "team-20"); err != nil {
		t.Fatalf("смена тарифа: %v", err)
	}

	if _, err := rig.store.ActiveCharge(context.Background(), invoice.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("платёж по погашенному счёту остался активным: %v", err)
	}
	if got := rig.reloadCharge(t, charge.ProviderPaymentID); got.Active {
		t.Fatal("платёж активен, хотя счёт погашен: клиент заплатит в никуда")
	}

	if _, err := rig.service.CreateCharge(context.Background(), rig.org.ID, invoice.ID, billing.MethodCrypto, rig.actor); err == nil {
		t.Fatal("по погашенному счёту завели новый платёж")
	}
}

func TestPaidInvoiceRefusesANewPayment(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)
	rig.mustCallback(t, ipn(charge, cryptopay.StatusFinished, charge.Amount))

	if _, err := rig.service.CreateCharge(context.Background(), rig.org.ID, invoice.ID, billing.MethodCrypto, rig.actor); err == nil {
		t.Fatal("по оплаченному счёту завели ещё один платёж")
	}
}

func TestUnreachableProviderSaysSoInsteadOfLosingTheInvoice(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	rig.crypto.Unavailable = true

	_, err := rig.service.CreateCharge(context.Background(), rig.org.ID, invoice.ID, billing.MethodCrypto, rig.actor)
	if !errors.Is(err, apperr.ErrPaymentProviderDown) {
		t.Fatalf("ошибка %v, ждали «провайдер недоступен»", err)
	}

	rig.crypto.Unavailable = false
	if charge := rig.charge(t, invoice.ID); charge.Address == "" {
		t.Fatal("после восстановления провайдера платёж не создался")
	}
}

func TestBothMethodsAreOfferedAndOnlyOneOfThemWorks(t *testing.T) {
	rig := newBillingRig(t)

	methods := rig.service.Methods()
	if len(methods) != 2 {
		t.Fatalf("методов %d, ждали два: карта и крипта", len(methods))
	}

	byName := map[billing.PaymentMethod]billing.MethodResponse{}
	for _, method := range methods {
		byName[method.Method] = method
	}

	crypto, ok := byName[billing.MethodCrypto]
	if !ok || !crypto.Available {
		t.Fatalf("крипта должна быть доступна: %+v", crypto)
	}
	if crypto.Currency != cryptopay.Currency || crypto.Network != cryptopay.Network {
		t.Fatalf("крипта описана неверно: %+v", crypto)
	}

	card, ok := byName[billing.MethodCard]
	if !ok {
		t.Fatal("карта пропала из списка методов: интерфейсу нечего показать")
	}
	if card.Available {
		t.Fatal("карта помечена доступной, хотя платить ею нечем")
	}
	if card.Reason == "" {
		t.Fatal("карта недоступна без объяснения: клиент не поймёт, почему кнопка не работает")
	}
}

func TestPayingByCardSaysItIsNotConnected(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	_, _, err := rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})
	if !errors.Is(err, apperr.ErrCardUnavailable) {
		t.Fatalf("ошибка %v, ждали «карты не настроены»", err)
	}

	if _, err := rig.store.LatestCardCharge(context.Background(), invoice.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("неудачная попытка оплатить картой оставила платёж: %v", err)
	}
	if _, err := rig.store.ActiveCharge(context.Background(), invoice.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("попытка оплатить картой завела крипто-платёж: %v", err)
	}
}

func TestCardSubscriptionCanStillBePaidWithCrypto(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	charge, err := rig.service.CreateCharge(context.Background(), rig.org.ID, invoice.ID,
		billing.MethodCrypto, rig.actor)
	if err != nil {
		t.Fatalf("оплата криптой по карточной подписке: %v", err)
	}

	if sub := rig.reloadSubscription(t); sub.PaymentMethod != billing.MethodCrypto {
		t.Fatalf("метод подписки %s: выбранный при оплате способ задаёт и льготный срок", sub.PaymentMethod)
	}

	rig.mustCallback(t, ipn(charge, cryptopay.StatusFinished, charge.Amount))

	sub := rig.reloadSubscription(t)
	if sub.Status != billing.StatusActive {
		t.Fatalf("подписка %s, ждали active", sub.Status)
	}
	grace := sub.AccessUntil.Sub(sub.CurrentPeriodEnd)
	if grace != billing.GraceFor(billing.MethodCrypto) {
		t.Fatalf("льготный срок %s, ждали крипто-срок %s", grace, billing.GraceFor(billing.MethodCrypto))
	}
}

func TestUnknownMethodIsRefused(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	_, err := rig.service.CreateCharge(context.Background(), rig.org.ID, invoice.ID,
		billing.PaymentMethod("bitcoin-by-post"), rig.actor)

	var invalid *apperr.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("ошибка %v, ждали отказ по значению метода", err)
	}
}

func TestMethodDefaultsToTheOneChosenForTheSubscription(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge, err := rig.service.CreateCharge(context.Background(), rig.org.ID, invoice.ID, "", rig.actor)
	if err != nil {
		t.Fatalf("платёж без указания метода: %v", err)
	}
	if charge.Currency != cryptopay.Currency {
		t.Fatalf("валюта %q, ждали %q", charge.Currency, cryptopay.Currency)
	}
}

func TestCryptoOffIsSaidOutLoud(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	offline := rig.withoutCrypto(t)
	if offline.CryptoEnabled() {
		t.Fatal("сервис без провайдера считает, что крипта включена")
	}

	_, err := offline.CreateCharge(context.Background(), rig.org.ID, invoice.ID, billing.MethodCrypto, rig.actor)
	if !errors.Is(err, apperr.ErrCryptoDisabled) {
		t.Fatalf("ошибка %v, ждали «крипта выключена»", err)
	}
}

func TestRenewalInvoiceIsPaidTheSameWay(t *testing.T) {
	rig := newBillingRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCrypto)

	charge := rig.charge(t, invoice.ID)
	rig.mustCallback(t, ipn(charge, cryptopay.StatusFinished, charge.Amount))

	first := rig.reloadSubscription(t)
	rig.shift(t, "current_period_end", time.Now().UTC().Add(time.Hour))

	if err := rig.service.RunOnce(context.Background()); err != nil {
		t.Fatalf("проход биллинга: %v", err)
	}

	renewal, err := rig.store.OpenInvoice(context.Background(), first.ID)
	if err != nil {
		t.Fatalf("счёт продления: %v", err)
	}

	renewalCharge := rig.charge(t, renewal.ID)
	rig.mustCallback(t, ipn(renewalCharge, cryptopay.StatusFinished, renewalCharge.Amount))

	second := rig.reloadSubscription(t)
	if !second.CurrentPeriodEnd.After(first.CurrentPeriodEnd) {
		t.Fatalf("период не сдвинулся: было %s, стало %s",
			first.CurrentPeriodEnd, second.CurrentPeriodEnd)
	}
	if second.Status != billing.StatusActive {
		t.Fatalf("подписка %s, ждали active", second.Status)
	}
}

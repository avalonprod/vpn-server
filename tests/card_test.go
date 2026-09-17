package tests

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/storage"
)

type cardRig struct {
	*billingRig
	cards   *cardpay.Fake
	service *billing.Service
}

func newCardRig(t *testing.T) *cardRig {
	t.Helper()

	base := newBillingRig(t)
	cards := cardpay.NewFake(testCardSecret)

	vault, err := cardpay.NewVault(testVaultSecret)
	if err != nil {
		t.Fatalf("хранилище токенов: %v", err)
	}

	service := billing.NewService(base.store, base.orgs,
		activity.NewService(activity.NewStore(base.db, time.Hour)),
		base.crypto, cards, vault, nil, billing.Config{
			ThreeDSURL:      "https://vpn.example.com/api/v1/billing/3ds",
			CardCurrency:    "RUB",
			CardVerifyCents: 100,
		})

	return &cardRig{billingRig: base, cards: cards, service: service}
}

func (r *cardRig) pay(t *testing.T, invoiceID string) *billing.CardCharge {
	t.Helper()

	charge, challenge, err := r.service.PayByCard(context.Background(), r.org.ID, r.actor,
		billing.CardPaymentReq{
			InvoiceID: invoiceID, Cryptogram: "cryptogram", CardHolder: "IVAN IVANOV",
			IPAddress: "203.0.113.7",
		})
	if err != nil {
		t.Fatalf("оплата картой: %v", err)
	}
	if challenge != nil {
		t.Fatalf("банк неожиданно потребовал 3-D Secure")
	}
	return charge
}

func (r *cardRig) attach(t *testing.T) *billing.Card {
	t.Helper()

	if _, _, err := r.service.AttachCard(context.Background(), r.org.ID, r.actor,
		billing.AttachCardReq{Cryptogram: "cryptogram", Phone: "+71234567890",
			IPAddress: "203.0.113.7"}); err != nil {
		t.Fatalf("привязка карты: %v", err)
	}

	cards, err := r.service.Cards(context.Background(), r.org.ID)
	if err != nil {
		t.Fatalf("карты: %v", err)
	}
	if len(cards) != 1 {
		t.Fatalf("карт после привязки %d, ждали одну", len(cards))
	}
	return &cards[0]
}

func (r *cardRig) notify(t *testing.T, event string, fields map[string]any) error {
	t.Helper()

	body, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("тело уведомления: %v", err)
	}

	code, err := r.service.HandleCardNotification(context.Background(), event,
		"application/json", body, []string{r.cards.Sign(body)})
	if err != nil {
		return err
	}
	if event != "check" && code != billing.CheckAccepted {
		t.Fatalf("уведомление %s ответило кодом %d", event, code)
	}
	return nil
}

func (r *cardRig) checkCode(t *testing.T, fields map[string]any) int {
	t.Helper()

	body, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("тело уведомления: %v", err)
	}

	code, err := r.service.HandleCardNotification(context.Background(), "check",
		"application/json", body, []string{r.cards.Sign(body)})
	if err != nil {
		t.Fatalf("проверка платежа: %v", err)
	}
	return code
}

func payNotification(charge *billing.CardCharge, invoiceID, orgID string) map[string]any {
	return map[string]any{
		"TransactionId": charge.TransactionID,
		"InvoiceId":     invoiceID,
		"AccountId":     orgID,
		"Amount":        cardpay.FormatCents(charge.AmountCents),
		"Currency":      charge.Currency,
		"Status":        string(cardpay.StatusCompleted),
		"OperationType": "Payment",
		"CardLastFour":  "4242",
		"CardType":      "Visa",
	}
}

func (r *cardRig) reloadCardCharge(t *testing.T, id string) *billing.CardCharge {
	t.Helper()

	charge, err := r.store.CardChargeByID(context.Background(), id)
	if err != nil {
		t.Fatalf("платёж: %v", err)
	}
	return charge
}

func TestPaidCardInvoiceTurnsTheSubscriptionOn(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	charge := rig.pay(t, invoice.ID)
	if charge.AmountCents != invoice.AmountCents {
		t.Fatalf("списали %d центов, счёт на %d", charge.AmountCents, invoice.AmountCents)
	}
	if charge.Status != cardpay.StatusCompleted {
		t.Fatalf("состояние платежа %q", charge.Status)
	}

	if paid := rig.reloadInvoice(t, invoice.ID); paid.Status != billing.InvoicePaid {
		t.Fatalf("счёт остался %s", paid.Status)
	}

	sub := rig.reloadSubscription(t)
	if sub.Status != billing.StatusActive {
		t.Fatalf("подписка осталась %s", sub.Status)
	}
	if sub.Seats != rig.plan(t, "team-10").Seats {
		t.Fatalf("мест на подписке %d", sub.Seats)
	}

	org, err := rig.orgs.GetByID(context.Background(), rig.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsLimit != sub.Seats {
		t.Fatalf("лимит мест организации %d, у подписки %d", org.SeatsLimit, sub.Seats)
	}
}

func TestDeclinedCardChangesNothing(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	rig.cards.DeclineWith = 5051
	rig.cards.DeclineReason = "InsufficientFunds"

	_, _, err := rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})

	var declined *apperr.PaymentDeclinedError
	if !errors.As(err, &declined) {
		t.Fatalf("ошибка %v, ждали отказ банка", err)
	}
	if declined.ReasonCode != 5051 || declined.Message == "" {
		t.Fatalf("отказ без причины для плательщика: %+v", declined)
	}

	if paid := rig.reloadInvoice(t, invoice.ID); paid.Status != billing.InvoiceOpen {
		t.Fatalf("отказ закрыл счёт: %s", paid.Status)
	}
	if total, _ := rig.store.PaidTotal(context.Background(), invoice.ID); total != 0 {
		t.Fatalf("отказ зачёл %d центов", total)
	}
	if rig.reloadSubscription(t).Status != billing.StatusPending {
		t.Fatalf("отказ активировал подписку")
	}

	rig.cards.DeclineWith = 0
	if _, _, err := rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"}); err != nil {
		t.Fatalf("вторая карта после отказа не сработала: %v", err)
	}
	if rig.reloadInvoice(t, invoice.ID).Status != billing.InvoicePaid {
		t.Fatalf("оплата со второй попытки не прошла")
	}
}

func TestSecondCardPaymentWaitsForTheFirst(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	rig.cards.Require3DS = true

	_, challenge, err := rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})
	if err != nil {
		t.Fatalf("первая попытка: %v", err)
	}
	if challenge == nil {
		t.Fatalf("банк не потребовал 3-D Secure")
	}

	_, _, err = rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})
	if !errors.Is(err, apperr.ErrCardPaymentPending) {
		t.Fatalf("вторая попытка вернула %v — так списывают дважды", err)
	}
}

func TestThreeDSFinishesThePayment(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	rig.cards.Require3DS = true

	charge, challenge, err := rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})
	if err != nil {
		t.Fatalf("оплата: %v", err)
	}

	answer := rig.service.ThreeDSResponse(charge, challenge)
	if answer.AcsURL == "" || answer.PaReq == "" || answer.MD == "" {
		t.Fatalf("плательщику нечем идти в банк: %+v", answer)
	}
	if answer.TermURL != "https://vpn.example.com/api/v1/billing/3ds/"+charge.ID {
		t.Fatalf("адрес возврата %q", answer.TermURL)
	}

	rig.cards.Require3DS = false

	if _, err := rig.service.Complete3DS(context.Background(), charge.ID, "0", "pares"); !errors.Is(err, apperr.ErrThreeDSInvalid) {
		t.Fatalf("чужой номер транзакции принят: %v", err)
	}

	done, err := rig.service.Complete3DS(context.Background(), charge.ID, answer.MD, "pares")
	if err != nil {
		t.Fatalf("возврат из банка: %v", err)
	}
	if done.Status != cardpay.StatusCompleted {
		t.Fatalf("после 3-D Secure платёж %s", done.Status)
	}
	if rig.reloadInvoice(t, invoice.ID).Status != billing.InvoicePaid {
		t.Fatalf("счёт не оплачен")
	}

	again, err := rig.service.Complete3DS(context.Background(), charge.ID, answer.MD, "pares")
	if err != nil {
		t.Fatalf("повторный возврат из банка: %v", err)
	}
	if again.Status != cardpay.StatusCompleted {
		t.Fatalf("повтор испортил платёж: %s", again.Status)
	}
	if total, _ := rig.store.PaidTotal(context.Background(), invoice.ID); total != invoice.AmountCents {
		t.Fatalf("повтор зачёл ещё раз: %d центов вместо %d", total, invoice.AmountCents)
	}
}

func TestUnreachableProviderDoesNotKillAPendingPayment(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	rig.cards.Require3DS = true

	charge, challenge, err := rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})
	if err != nil {
		t.Fatalf("оплата: %v", err)
	}

	answer := rig.service.ThreeDSResponse(charge, challenge)
	rig.cards.Unavailable = true

	if _, err := rig.service.Complete3DS(context.Background(), charge.ID, answer.MD, "pares"); !errors.Is(err, apperr.ErrPaymentProviderDown) {
		t.Fatalf("недоступность провайдера вернула %v", err)
	}

	kept := rig.reloadCardCharge(t, charge.ID)
	if kept.Status != cardpay.StatusAwaitingAuthentication || !kept.Active {
		t.Fatalf("сбой связи закрыл живой платёж: %s, active=%v", kept.Status, kept.Active)
	}

	rig.cards.Unavailable = false
	if err := rig.cards.Advance(charge.TransactionID, cardpay.StatusCompleted); err != nil {
		t.Fatalf("состояние в банке: %v", err)
	}

	if err := rig.service.PollCardCharges(context.Background()); err != nil {
		t.Fatalf("опрос: %v", err)
	}
	if rig.reloadInvoice(t, invoice.ID).Status != billing.InvoicePaid {
		t.Fatalf("опрос не довёл оплату после сбоя связи")
	}
}

func TestRepeatedPayNotificationCreditsOnce(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	charge := rig.pay(t, invoice.ID)
	note := payNotification(charge, invoice.ID, rig.org.ID)

	for range 3 {
		if err := rig.notify(t, "pay", note); err != nil {
			t.Fatalf("уведомление: %v", err)
		}
	}

	total, err := rig.store.PaidTotal(context.Background(), invoice.ID)
	if err != nil {
		t.Fatalf("сумма оплат: %v", err)
	}
	if total != invoice.AmountCents {
		t.Fatalf("зачтено %d центов вместо %d", total, invoice.AmountCents)
	}

	payments, err := rig.store.ListPayments(context.Background(), invoice.ID)
	if err != nil {
		t.Fatalf("платежи: %v", err)
	}
	if len(payments) != 1 {
		t.Fatalf("на счёте %d платежей вместо одного", len(payments))
	}
	if payments[0].ProviderPaymentID != strconv.FormatInt(charge.TransactionID, 10) {
		t.Fatalf("платёж записан под чужим номером: %q", payments[0].ProviderPaymentID)
	}
}

func TestLostNotificationIsRecoveredByThePoller(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	rig.cards.Require3DS = true

	charge, _, err := rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})
	if err != nil {
		t.Fatalf("оплата: %v", err)
	}

	if err := rig.cards.Advance(charge.TransactionID, cardpay.StatusCompleted); err != nil {
		t.Fatalf("состояние в банке: %v", err)
	}
	if err := rig.service.PollCardCharges(context.Background()); err != nil {
		t.Fatalf("опрос: %v", err)
	}

	if rig.reloadInvoice(t, invoice.ID).Status != billing.InvoicePaid {
		t.Fatalf("опрос не довёл оплату до счёта")
	}
	if rig.reloadSubscription(t).Status != billing.StatusActive {
		t.Fatalf("опрос не включил подписку")
	}
}

func TestCardPaymentWithAWrongAmountGoesToAHuman(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	rig.cards.Require3DS = true

	charge, _, err := rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})
	if err != nil {
		t.Fatalf("оплата: %v", err)
	}

	note := payNotification(charge, invoice.ID, rig.org.ID)
	note["Amount"] = "1.00"

	if err := rig.notify(t, "pay", note); err != nil {
		t.Fatalf("уведомление: %v", err)
	}

	stored := rig.reloadCardCharge(t, charge.ID)
	if !stored.NeedsReview || stored.ReviewReason == "" {
		t.Fatalf("платёж на чужую сумму не отправлен на разбор: %+v", stored)
	}
	if total, _ := rig.store.PaidTotal(context.Background(), invoice.ID); total != 0 {
		t.Fatalf("зачтено %d центов по платежу на разборе", total)
	}
	if rig.reloadInvoice(t, invoice.ID).Status != billing.InvoiceOpen {
		t.Fatalf("счёт закрыт платежом на разборе")
	}

	_, _, err = rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})
	if !errors.Is(err, apperr.ErrPaymentUnderReview) {
		t.Fatalf("пока платёж на разборе, новый вернул %v", err)
	}
}

func TestForeignInvoiceIsNotVisibleToCards(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	stranger := storage.NewID()

	_, _, err := rig.service.PayByCard(context.Background(), stranger, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7"})
	if !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("чужой счёт ответил %v вместо 404", err)
	}
	if _, err := rig.service.CardChargeFor(context.Background(), stranger, invoice.ID); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("чужой платёж виден: %v", err)
	}
}

func TestCheckNotificationGuardsTheInvoice(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	base := map[string]any{
		"TransactionId": 555,
		"InvoiceId":     invoice.ID,
		"AccountId":     rig.org.ID,
		"Amount":        cardpay.FormatCents(invoice.AmountCents),
		"Currency":      invoice.Currency,
	}

	if code := rig.checkCode(t, base); code != billing.CheckAccepted {
		t.Fatalf("свой счёт на свою сумму отклонён кодом %d", code)
	}

	unknown := map[string]any{}
	for key, value := range base {
		unknown[key] = value
	}
	unknown["InvoiceId"] = storage.NewID()
	if code := rig.checkCode(t, unknown); code != billing.CheckUnknownOrder {
		t.Fatalf("несуществующий счёт принят кодом %d", code)
	}

	foreign := map[string]any{}
	for key, value := range base {
		foreign[key] = value
	}
	foreign["AccountId"] = storage.NewID()
	if code := rig.checkCode(t, foreign); code != billing.CheckWrongAccount {
		t.Fatalf("чужой аккаунт принят кодом %d", code)
	}

	cheap := map[string]any{}
	for key, value := range base {
		cheap[key] = value
	}
	cheap["Amount"] = "1.00"
	if code := rig.checkCode(t, cheap); code != billing.CheckWrongAmount {
		t.Fatalf("чужая сумма принята кодом %d", code)
	}

	rig.pay(t, invoice.ID)
	if code := rig.checkCode(t, base); code != billing.CheckRefused {
		t.Fatalf("оплаченный счёт принял ещё один платёж кодом %d", code)
	}
}

func TestRefundNotificationCallsAHuman(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	charge := rig.pay(t, invoice.ID)

	if err := rig.notify(t, "refund", map[string]any{
		"TransactionId":        999,
		"PaymentTransactionId": charge.TransactionID,
		"InvoiceId":            invoice.ID,
		"Amount":               cardpay.FormatCents(charge.AmountCents),
	}); err != nil {
		t.Fatalf("возврат: %v", err)
	}

	stored := rig.reloadCardCharge(t, charge.ID)
	if !stored.NeedsReview {
		t.Fatalf("возврат денег прошёл молча: %+v", stored)
	}

	review, err := rig.service.CardsForReview(context.Background(), 10)
	if err != nil {
		t.Fatalf("список на разбор: %v", err)
	}
	if len(review) != 1 {
		t.Fatalf("на разборе %d платежей, ждали один", len(review))
	}
}

func TestSavedCardIsEncryptedAtRest(t *testing.T) {
	rig := newCardRig(t)
	rig.subscribe(t, "team-10", billing.MethodCard)

	card := rig.attach(t)
	if card.Mask == "" || !card.Default {
		t.Fatalf("первая карта не стала основной: %+v", card)
	}

	if len(rig.cards.Voided()) != 1 {
		t.Fatalf("холд при проверке карты не снят: %v", rig.cards.Voided())
	}

	var doc bson.M
	err := rig.db.Collection("cards").FindOne(context.Background(), bson.M{}).Decode(&doc)
	if err != nil {
		t.Fatalf("документ карты: %v", err)
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("документ: %v", err)
	}
	for _, forbidden := range []string{rig.cards.Token, "+71234567890"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("в базе лежит открытым %q: %s", forbidden, raw)
		}
	}
	if doc["token_sealed"] == nil || doc["phone_sealed"] == nil {
		t.Fatalf("зашифрованных полей нет: %s", raw)
	}
}

func TestFinishedCardCheckIsNotDoneTwice(t *testing.T) {
	rig := newCardRig(t)
	rig.subscribe(t, "team-10", billing.MethodCard)

	rig.attach(t)

	for range 3 {
		if err := rig.service.PollCardCharges(context.Background()); err != nil {
			t.Fatalf("опрос: %v", err)
		}
	}

	if voided := rig.cards.Voided(); len(voided) != 1 {
		t.Fatalf("холд снимали %d раз: проверка карты повторяется проходом", len(voided))
	}

	cards, err := rig.service.Cards(context.Background(), rig.org.ID)
	if err != nil {
		t.Fatalf("карты: %v", err)
	}
	if len(cards) != 1 {
		t.Fatalf("карт стало %d", len(cards))
	}

	var doc bson.M
	if err := rig.db.Collection("cards").FindOne(context.Background(), bson.M{}).Decode(&doc); err != nil {
		t.Fatalf("документ карты: %v", err)
	}
	if doc["phone_sealed"] == nil || doc["phone_sealed"] == "" {
		t.Fatalf("проход стёр сохранённый телефон: %v", doc["phone_sealed"])
	}
}

func TestSavedCardPaysWithoutACryptogram(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	card := rig.attach(t)

	charge, challenge, err := rig.service.PayByCard(context.Background(), rig.org.ID, rig.actor,
		billing.CardPaymentReq{InvoiceID: invoice.ID, CardID: card.ID, IPAddress: "203.0.113.7"})
	if err != nil {
		t.Fatalf("оплата сохранённой картой: %v", err)
	}
	if challenge != nil {
		t.Fatalf("сохранённая карта потребовала 3-D Secure")
	}
	if charge.CardID != card.ID {
		t.Fatalf("платёж не привязан к карте: %+v", charge)
	}

	charges := rig.cards.TokenCharges()
	if len(charges) != 1 {
		t.Fatalf("списаний по токену %d", len(charges))
	}
	if !charges[0].ByCustomer {
		t.Fatalf("оплата по кнопке помечена как автосписание")
	}
	if charges[0].Token != rig.cards.Token {
		t.Fatalf("списание ушло с чужим токеном")
	}
	if rig.reloadInvoice(t, invoice.ID).Status != billing.InvoicePaid {
		t.Fatalf("счёт не оплачен")
	}
}

func TestAutoRenewNeedsACardAndThenChargesIt(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	if _, err := rig.service.SetAutoRenew(context.Background(), rig.org.ID, rig.actor, true); !errors.Is(err, apperr.ErrAutoRenewNeedsCard) {
		t.Fatalf("автопродление включилось без карты: %v", err)
	}

	rig.attach(t)
	rig.pay(t, invoice.ID)

	sub, err := rig.service.SetAutoRenew(context.Background(), rig.org.ID, rig.actor, true)
	if err != nil {
		t.Fatalf("автопродление: %v", err)
	}
	if !sub.AutoRenew {
		t.Fatalf("флаг автопродления не встал")
	}

	deadline := time.Now().UTC().Add(2 * time.Hour)
	rig.movePeriodEnd(t, deadline)

	if err := rig.service.RunOnce(context.Background()); err != nil {
		t.Fatalf("проход биллинга: %v", err)
	}

	renewed := rig.reloadSubscription(t)
	if renewed.Status != billing.StatusActive {
		t.Fatalf("подписка после автосписания %s", renewed.Status)
	}
	if !renewed.CurrentPeriodEnd.After(deadline) {
		t.Fatalf("период не сдвинулся: конец %s, было %s", renewed.CurrentPeriodEnd, deadline)
	}
	if _, err := rig.store.OpenInvoice(context.Background(), sub.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("счёт продления остался неоплаченным: %v", err)
	}

	charges := rig.cards.TokenCharges()
	if len(charges) == 0 {
		t.Fatalf("автосписание не пошло")
	}
	last := charges[len(charges)-1]
	if last.ByCustomer {
		t.Fatalf("автосписание помечено как оплата по кнопке — банк отклонит его")
	}
}

func TestRemovingTheLastCardTurnsAutoRenewOff(t *testing.T) {
	rig := newCardRig(t)
	_, invoice := rig.subscribe(t, "team-10", billing.MethodCard)

	card := rig.attach(t)
	rig.pay(t, invoice.ID)

	if _, err := rig.service.SetAutoRenew(context.Background(), rig.org.ID, rig.actor, true); err != nil {
		t.Fatalf("автопродление: %v", err)
	}
	if err := rig.service.RemoveCard(context.Background(), rig.org.ID, rig.actor, card.ID); err != nil {
		t.Fatalf("отвязка карты: %v", err)
	}

	if rig.reloadSubscription(t).AutoRenew {
		t.Fatalf("автопродление осталось включённым без единой карты")
	}
	cards, err := rig.service.Cards(context.Background(), rig.org.ID)
	if err != nil {
		t.Fatalf("карты: %v", err)
	}
	if len(cards) != 0 {
		t.Fatalf("карта осталась: %+v", cards)
	}

	if err := rig.service.RemoveCard(context.Background(), rig.org.ID, rig.actor, card.ID); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("повторная отвязка ответила %v", err)
	}
}

func TestForeignCardIsInvisible(t *testing.T) {
	rig := newCardRig(t)
	rig.subscribe(t, "team-10", billing.MethodCard)

	card := rig.attach(t)
	stranger := storage.NewID()

	if err := rig.service.RemoveCard(context.Background(), stranger, rig.actor, card.ID); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("чужую карту удалили: %v", err)
	}
	if _, err := rig.service.MakeCardDefault(context.Background(), stranger, rig.actor, card.ID); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("чужую карту сделали основной: %v", err)
	}
}

func (r *cardRig) movePeriodEnd(t *testing.T, to time.Time) {
	t.Helper()

	sub := r.reloadSubscription(t)
	id, err := bson.ObjectIDFromHex(sub.ID)
	if err != nil {
		t.Fatalf("идентификатор подписки: %v", err)
	}

	_, err = r.db.Collection("subscriptions").UpdateOne(context.Background(),
		bson.M{"_id": id},
		bson.M{"$set": bson.M{"current_period_end": to, "access_until": to.Add(72 * time.Hour)}})
	if err != nil {
		t.Fatalf("перенос конца периода: %v", err)
	}
}

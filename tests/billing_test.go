package tests

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

const testIPNSecret = "ipn-secret-for-tests"

type billingRig struct {
	db      *mongo.Database
	store   *billing.Store
	service *billing.Service
	orgs    *organization.Store
	org     *organization.Organization
	actor   activity.Actor
	crypto  *cryptopay.Fake
}

func newBillingRig(t *testing.T) *billingRig {
	t.Helper()
	ctx := context.Background()

	db := testDB(t)
	store := billing.NewStore(db)
	orgs := organization.NewStore(db)
	logs := activity.NewStore(db, time.Hour)

	for _, s := range []interface{ EnsureIndexes(context.Context) error }{store, orgs, logs} {
		if err := s.EnsureIndexes(ctx); err != nil {
			t.Fatalf("indexes: %v", err)
		}
	}

	crypto := cryptopay.NewFake(testIPNSecret)
	service := billing.NewService(store, orgs, activity.NewService(logs), crypto, nil, nil,
		billing.Config{CallbackURL: "https://vpn.example.com" + api.CallbackPath})

	seedPlans(t, db)

	now := time.Now().UTC()
	org := &organization.Organization{
		ID: storage.NewID(), Name: "Acme", Slug: "acme", OwnerID: storage.NewID(),
		Status: organization.StatusActive, SeatsLimit: 1, SeatsUsed: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := orgs.Create(ctx, org); err != nil {
		t.Fatalf("организация: %v", err)
	}

	return &billingRig{
		db: db, store: store, service: service, orgs: orgs, org: org, crypto: crypto,
		actor: activity.Actor{ID: org.OwnerID, Name: "Владелец", Email: "own@acme.com"},
	}
}

func seedPlans(t *testing.T, db *mongo.Database) {
	t.Helper()

	now := time.Now().UTC()
	catalog := []struct {
		id    string
		name  string
		seats int
		cents int64
	}{
		{"team-10", "Старт", 10, 4900},
		{"team-15", "Команда", 15, 6900},
		{"team-20", "Рост", 20, 8900},
		{"team-30", "Бизнес", 30, 12900},
	}

	docs := make([]any, 0, len(catalog))
	for _, plan := range catalog {
		docs = append(docs, bson.M{
			"_id": plan.id, "name": plan.name, "seats": plan.seats,
			"price_cents": plan.cents, "currency": "USD", "interval": "month",
			"created_at": now, "updated_at": now,
		})
	}
	if _, err := db.Collection("plans").InsertMany(context.Background(), docs); err != nil {
		t.Fatalf("тарифы: %v", err)
	}
}

func (r *billingRig) plan(t *testing.T, id string) billing.Plan {
	t.Helper()

	plan, err := r.store.Plan(context.Background(), id)
	if err != nil {
		t.Fatalf("тариф %s: %v", id, err)
	}
	return plan
}

func (r *billingRig) subscribe(t *testing.T, planID string, method billing.PaymentMethod) (*billing.Subscription, *billing.Invoice) {
	t.Helper()

	sub, invoice, err := r.service.Subscribe(context.Background(), r.org.ID, r.actor,
		billing.SubscribeReq{PlanID: planID, PaymentMethod: method})
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	return sub, invoice
}

func (r *billingRig) pay(t *testing.T, invoiceID, paymentID string, cents int64) {
	t.Helper()

	if err := r.service.ApplyPayment(context.Background(), billing.PaymentEvent{
		Provider:          "test",
		ProviderPaymentID: paymentID,
		InvoiceID:         invoiceID,
		AmountCents:       cents,
		Currency:          "USD",
	}); err != nil {
		t.Fatalf("оплата: %v", err)
	}
}

func (r *billingRig) shift(t *testing.T, field string, to time.Time) {
	t.Helper()

	orgID, err := storage.ObjectID(r.org.ID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if _, err := r.db.Collection("subscriptions").UpdateOne(context.Background(),
		bson.M{"organization_id": orgID},
		bson.M{"$set": bson.M{field: to}}); err != nil {
		t.Fatalf("сдвиг %s: %v", field, err)
	}
}

func TestCatalogComesFromTheDatabase(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	plans, err := r.service.Plans(ctx)
	if err != nil {
		t.Fatalf("тарифы: %v", err)
	}
	if len(plans) != 4 {
		t.Fatalf("тарифов %d, ждали 4 вставленных в коллекцию plans", len(plans))
	}

	wantSeats := []int{10, 15, 20, 30}
	for i := range plans {
		if plans[i].Seats != wantSeats[i] {
			t.Fatalf("тариф %s: %d мест, ждали %d: каталог сортируется по местам",
				plans[i].ID, plans[i].Seats, wantSeats[i])
		}
	}

	if _, err := r.db.Collection("plans").InsertOne(ctx, bson.M{
		"_id": "team-50", "name": "Корпорация", "seats": 50,
		"price_cents": int64(19900), "currency": "USD", "interval": "month",
	}); err != nil {
		t.Fatalf("вставка тарифа: %v", err)
	}

	plans, err = r.service.Plans(ctx)
	if err != nil {
		t.Fatalf("тарифы: %v", err)
	}
	if len(plans) != 5 || plans[4].ID != "team-50" {
		t.Fatal("новый тариф обязан появиться без перезапуска: каталог живёт в базе")
	}

	sub, invoice, err := r.service.Subscribe(ctx, r.org.ID, r.actor,
		billing.SubscribeReq{PlanID: "team-50", PaymentMethod: billing.MethodCrypto})
	if err != nil {
		t.Fatalf("подписка на новый тариф: %v", err)
	}
	if sub.PlanID != "team-50" || invoice.AmountCents != 19900 || invoice.Seats != 50 {
		t.Fatalf("счёт %d центов на %d мест, ждали 19900 и 50", invoice.AmountCents, invoice.Seats)
	}
}

func TestBrokenPlanDocumentIsNotSold(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	broken := []bson.M{
		{"_id": "no-price", "name": "Без цены", "seats": 10, "price_cents": int64(0),
			"currency": "USD", "interval": "month"},
		{"_id": "no-seats", "name": "Без мест", "seats": 0, "price_cents": int64(4900),
			"currency": "USD", "interval": "month"},
		{"_id": "bad-currency", "name": "Валюта", "seats": 10, "price_cents": int64(4900),
			"currency": "доллар", "interval": "month"},
		{"_id": "bad-interval", "name": "Интервал", "seats": 10, "price_cents": int64(4900),
			"currency": "USD", "interval": "year"},
		{"_id": "fractional", "name": "Дробная цена", "seats": 10, "price_cents": 49.5,
			"currency": "USD", "interval": "month"},
		{"_id": "ЗАГЛАВНЫЙ", "name": "Идентификатор", "seats": 10, "price_cents": int64(4900),
			"currency": "USD", "interval": "month"},
	}
	for _, doc := range broken {
		if _, err := r.db.Collection("plans").InsertOne(ctx, doc); err != nil {
			t.Fatalf("вставка: %v", err)
		}
	}

	plans, err := r.service.Plans(ctx)
	if err != nil {
		t.Fatalf("тарифы: %v", err)
	}
	if len(plans) != 4 {
		t.Fatalf("в продаже %d тарифов, ждали 4: сломанный документ продаваться не должен", len(plans))
	}

	for _, doc := range broken {
		id := doc["_id"].(string)
		_, _, err := r.service.Subscribe(ctx, r.org.ID, r.actor,
			billing.SubscribeReq{PlanID: id, PaymentMethod: billing.MethodCrypto})

		var invalid *apperr.ValidationError
		if !errors.As(err, &invalid) {
			t.Fatalf("тариф %s: ошибка %v, ждали отказ 400", id, err)
		}
	}
}

func TestArchivedPlanIsHiddenButKeepsRenewing(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	if _, err := r.db.Collection("plans").UpdateOne(ctx,
		bson.M{"_id": "team-10"}, bson.M{"$set": bson.M{"archived": true}}); err != nil {
		t.Fatalf("архивация: %v", err)
	}

	plans, err := r.service.Plans(ctx)
	if err != nil {
		t.Fatalf("тарифы: %v", err)
	}
	for i := range plans {
		if plans[i].ID == "team-10" {
			t.Fatal("архивный тариф не должен предлагаться новым подписчикам")
		}
	}

	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	r.shift(t, "current_period_end", sub.CurrentPeriodEnd.Add(-30*24*time.Hour))

	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	_, renewal, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if renewal == nil || renewal.PlanID != "team-10" {
		t.Fatal("архив снимает тариф с витрины, но не отбирает его у тех, кто уже платит")
	}
}

func TestPlanEditDoesNotTouchThePaidPeriod(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	if _, err := r.db.Collection("plans").UpdateOne(ctx, bson.M{"_id": "team-10"},
		bson.M{"$set": bson.M{"seats": 3, "price_cents": int64(9900)}}); err != nil {
		t.Fatalf("правка тарифа: %v", err)
	}
	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsLimit != 10 {
		t.Fatalf("мест %d, ждали 10: оплаченный период держит места, записанные в счёте", org.SeatsLimit)
	}

	paid, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if paid.AmountCents != 4900 {
		t.Fatalf("сумма счёта %d, ждали 4900: выставленный счёт не переписывается", paid.AmountCents)
	}
}

func TestDeletedPlanKeepsSeatsAndIsLoud(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-20", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	if _, err := r.db.Collection("plans").DeleteOne(ctx, bson.M{"_id": "team-20"}); err != nil {
		t.Fatalf("удаление тарифа: %v", err)
	}

	if err := r.service.CheckCatalog(ctx); err != nil {
		t.Fatalf("проверка каталога: %v", err)
	}

	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Seats != 20 {
		t.Fatalf("мест в подписке %d, ждали 20: они записаны при активации", sub.Seats)
	}

	r.shift(t, "current_period_end", sub.CurrentPeriodEnd.Add(-30*24*time.Hour))
	if err := r.service.RunOnce(ctx); err == nil {
		t.Fatal("пропавший тариф обязан кричать: счёт продления выставить не из чего")
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsLimit != 20 {
		t.Fatalf("мест %d, ждали 20: удаление тарифа не отбирает оплаченное", org.SeatsLimit)
	}
}

func TestSubscribeCreatesPendingWithOpenInvoice(t *testing.T) {
	r := newBillingRig(t)

	sub, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)

	if sub.Status != billing.StatusPending {
		t.Fatalf("статус %s, ждали pending: до оплаты подписка не действует", sub.Status)
	}
	if sub.Entitled(time.Now().UTC()) {
		t.Fatal("неоплаченная подписка не должна давать доступ")
	}
	if invoice.Status != billing.InvoiceOpen {
		t.Fatalf("счёт %s, ждали open", invoice.Status)
	}
	plan := r.plan(t, "team-10")
	if invoice.AmountCents != plan.HomePrice() || invoice.Currency != plan.Currency {
		t.Fatalf("счёт на %d %s, ждали %d %s: сумма снимается с тарифа в момент выставления",
			invoice.AmountCents, invoice.Currency, plan.HomePrice(), plan.Currency)
	}
	if !invoice.PeriodEnd.After(invoice.PeriodStart) {
		t.Fatal("период счёта пуст")
	}
}

func TestPaymentActivatesSubscriptionAndOrganization(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusActive {
		t.Fatalf("статус %s, ждали active", sub.Status)
	}
	if !sub.Entitled(time.Now().UTC()) {
		t.Fatal("оплаченная подписка обязана давать доступ")
	}
	wantAccess := sub.CurrentPeriodEnd.Add(billing.GraceFor(billing.MethodCrypto))
	if !sub.AccessUntil.Equal(wantAccess) {
		t.Fatalf("access_until %v, ждали конец периода плюс льготные 5 дней (%v)", sub.AccessUntil, wantAccess)
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsLimit != 10 {
		t.Fatalf("мест %d, ждали 10: тариф должен применяться к организации", org.SeatsLimit)
	}
	if org.ExpiresAt == nil || !org.ExpiresAt.Equal(sub.AccessUntil) {
		t.Fatal("срок организации должен совпадать с access_until: от него живёт VPN")
	}

	paid, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if paid.Status != billing.InvoicePaid || paid.AppliedAt == nil {
		t.Fatalf("счёт %s applied=%v: оплата обязана дойти до конца", paid.Status, paid.AppliedAt)
	}
}

func TestDuplicateWebhookDoesNothingTwice(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	before, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}

	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	after, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if !after.CurrentPeriodEnd.Equal(before.CurrentPeriodEnd) {
		t.Fatal("повторный вебхук продлил подписку второй раз")
	}

	payments, err := r.store.ListPayments(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("платежи: %v", err)
	}
	if len(payments) != 1 {
		t.Fatalf("платежей %d, ждали 1: тот же provider_payment_id не записывается дважды", len(payments))
	}
}

func TestConcurrentPaymentsExtendOnce(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = r.service.ApplyPayment(ctx, billing.PaymentEvent{
				Provider:          "test",
				ProviderPaymentID: fmt.Sprintf("pay-%d", i%2),
				InvoiceID:         invoice.ID,
				AmountCents:       invoice.AmountCents,
				Currency:          "USD",
			})
		}()
	}
	close(start)
	wg.Wait()

	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusActive {
		t.Fatalf("статус %s", sub.Status)
	}

	payments, err := r.store.ListPayments(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("платежи: %v", err)
	}
	if len(payments) != 2 {
		t.Fatalf("платежей %d, ждали 2: восемь гонок свелись к двум уникальным id", len(payments))
	}
	if !sub.CurrentPeriodEnd.Equal(invoice.PeriodEnd) {
		t.Fatal("период подписки должен совпадать с периодом счёта, сколько бы платежей ни пришло")
	}
}

func TestUnderpaymentKeepsInvoiceOpen(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents-100)

	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusPending {
		t.Fatalf("статус %s: недоплата не должна активировать подписку", sub.Status)
	}

	current, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if current.Status != billing.InvoiceOpen {
		t.Fatalf("счёт %s, ждали open", current.Status)
	}

	r.pay(t, invoice.ID, "pay-2", 100)

	sub, _, err = r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusActive {
		t.Fatalf("статус %s: доплата вторым платежом обязана закрывать счёт", sub.Status)
	}
}

func TestCrashBetweenStepsIsRepairedByWorker(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)

	now := time.Now().UTC()
	invoiceID, err := storage.ObjectID(invoice.ID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	orgID, err := storage.ObjectID(r.org.ID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	paymentID, err := storage.ObjectID(storage.NewID())
	if err != nil {
		t.Fatalf("id: %v", err)
	}

	if _, err := r.db.Collection("payments").InsertOne(ctx, bson.M{
		"_id": paymentID, "invoice_id": invoiceID, "organization_id": orgID,
		"provider": "test", "provider_payment_id": "pay-crash",
		"status": "succeeded", "amount_cents": invoice.AmountCents, "currency": "USD",
		"created_at": now, "paid_at": now,
	}); err != nil {
		t.Fatalf("платёж: %v", err)
	}

	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusActive {
		t.Fatalf("статус %s: воркер обязан доводить оборванную оплату до конца", sub.Status)
	}

	repaired, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if repaired.Status != billing.InvoicePaid || repaired.AppliedAt == nil {
		t.Fatalf("счёт %s applied=%v после ремонта", repaired.Status, repaired.AppliedAt)
	}
}

func TestRenewalIssuesSingleInvoicePerPeriod(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	r.shift(t, "current_period_end", time.Now().UTC().Add(time.Hour))

	for range 3 {
		if err := r.service.RunOnce(ctx); err != nil {
			t.Fatalf("проход: %v", err)
		}
	}

	invoices, err := r.store.ListInvoices(ctx, r.org.ID, 50)
	if err != nil {
		t.Fatalf("счета: %v", err)
	}
	open := 0
	for i := range invoices {
		if invoices[i].Status == billing.InvoiceOpen {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("открытых счетов %d, ждали 1: продление не должно плодить дубли", open)
	}
}

func TestPastDueKeepsAccessUntilGraceEnds(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	r.shift(t, "current_period_end", time.Now().UTC().Add(-time.Hour))

	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusPastDue {
		t.Fatalf("статус %s, ждали past_due", sub.Status)
	}
	if !sub.Entitled(time.Now().UTC()) {
		t.Fatal("в льготный срок доступ обязан сохраняться")
	}

	r.shift(t, "access_until", time.Now().UTC().Add(-time.Minute))

	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	sub, _, err = r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusExpired {
		t.Fatalf("статус %s, ждали expired", sub.Status)
	}
	if sub.Entitled(time.Now().UTC()) {
		t.Fatal("после льготного срока доступа быть не должно")
	}

	invoices, err := r.store.ListInvoices(ctx, r.org.ID, 50)
	if err != nil {
		t.Fatalf("счета: %v", err)
	}
	for i := range invoices {
		if invoices[i].Status == billing.InvoiceOpen {
			t.Fatal("счета истёкшей подписки должны гаситься")
		}
	}
}

func TestCancelAtPeriodEnd(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	sub, err := r.service.Cancel(ctx, r.org.ID, r.actor)
	if err != nil {
		t.Fatalf("отмена: %v", err)
	}
	if !sub.CancelAtPeriodEnd || sub.Status != billing.StatusActive {
		t.Fatalf("cancel=%v статус=%s: отмена не отбирает оплаченное время",
			sub.CancelAtPeriodEnd, sub.Status)
	}
	if !sub.Entitled(time.Now().UTC()) {
		t.Fatal("до конца периода доступ сохраняется")
	}

	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}
	invoices, err := r.store.ListInvoices(ctx, r.org.ID, 50)
	if err != nil {
		t.Fatalf("счета: %v", err)
	}
	for i := range invoices {
		if invoices[i].Status == billing.InvoiceOpen {
			t.Fatal("отменённой подписке не выставляется продление")
		}
	}

	r.shift(t, "current_period_end", time.Now().UTC().Add(-time.Minute))
	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	sub, _, err = r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusCanceled {
		t.Fatalf("статус %s, ждали canceled", sub.Status)
	}
	if sub.Entitled(time.Now().UTC()) {
		t.Fatal("после конца периода у отменённой подписки нет доступа")
	}
}

func TestResumeRestoresAutoRenew(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	if _, err := r.service.Cancel(ctx, r.org.ID, r.actor); err != nil {
		t.Fatalf("отмена: %v", err)
	}
	sub, err := r.service.Resume(ctx, r.org.ID, r.actor)
	if err != nil {
		t.Fatalf("возврат: %v", err)
	}
	if sub.CancelAtPeriodEnd {
		t.Fatal("флаг отмены должен сняться")
	}
}

func TestChangePlanOnPendingReissuesInvoice(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, first := r.subscribe(t, "team-10", billing.MethodCrypto)

	sub, err := r.service.ChangePlan(ctx, r.org.ID, r.actor, "team-30")
	if err != nil {
		t.Fatalf("смена тарифа: %v", err)
	}
	if sub.PlanID != "team-30" {
		t.Fatalf("тариф %s: на неоплаченной подписке смена немедленная", sub.PlanID)
	}

	voided, err := r.store.GetInvoice(ctx, first.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if voided.Status != billing.InvoiceVoid {
		t.Fatalf("старый счёт %s, ждали void", voided.Status)
	}

	_, invoice, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	plan := r.plan(t, "team-30")
	if invoice == nil || invoice.AmountCents != plan.HomePrice() {
		t.Fatal("новый счёт должен быть на цену нового тарифа")
	}
}

func TestChangePlanOnActiveAppliesNextPeriod(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	sub, err := r.service.ChangePlan(ctx, r.org.ID, r.actor, "team-20")
	if err != nil {
		t.Fatalf("смена тарифа: %v", err)
	}
	if sub.PlanID != "team-10" || sub.NextPlanID != "team-20" {
		t.Fatalf("тариф %s → %s: активная подписка меняет тариф со следующего периода",
			sub.PlanID, sub.NextPlanID)
	}

	r.shift(t, "current_period_end", time.Now().UTC().Add(time.Hour))
	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	_, renewal, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	plan := r.plan(t, "team-20")
	if renewal == nil || renewal.PlanID != "team-20" || renewal.AmountCents != plan.HomePrice() {
		t.Fatal("счёт продления должен быть на новый тариф")
	}

	r.pay(t, renewal.ID, "pay-2", renewal.AmountCents)

	sub, _, err = r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.PlanID != "team-20" || sub.NextPlanID != "" {
		t.Fatalf("после оплаты продления тариф %s (next %q), ждали team-20", sub.PlanID, sub.NextPlanID)
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsLimit != 20 {
		t.Fatalf("мест %d, ждали 20", org.SeatsLimit)
	}
}

func TestDowngradeBelowUsedSeatsIsRefused(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	if err := r.orgs.SetSeatsUsed(ctx, r.org.ID, 12, time.Now().UTC()); err != nil {
		t.Fatalf("места: %v", err)
	}

	var invalid *apperr.ValidationError
	if _, _, err := r.service.Subscribe(ctx, r.org.ID, r.actor,
		billing.SubscribeReq{PlanID: "team-10", PaymentMethod: billing.MethodCard}); !errors.As(err, &invalid) {
		t.Fatalf("тариф на 10 мест при 12 занятых обязан отвергаться, получили %v", err)
	}
}

func TestSecondSubscribeOnActiveIsRejected(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	_, _, err := r.service.Subscribe(ctx, r.org.ID, r.actor,
		billing.SubscribeReq{PlanID: "team-20", PaymentMethod: billing.MethodCard})
	if !errors.Is(err, apperr.ErrAlreadySubscribed) {
		t.Fatalf("повторная подписка поверх активной обязана отвергаться, получили %v", err)
	}
}

func TestResubscribeAfterExpiryRevivesSameDocument(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	first, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	r.shift(t, "current_period_end", time.Now().UTC().Add(-time.Hour))
	r.shift(t, "access_until", time.Now().UTC().Add(-time.Minute))
	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	revived, newInvoice := r.subscribe(t, "team-15", billing.MethodCard)
	if revived.ID != first.ID {
		t.Fatal("подписка организации — один документ навсегда, повторная подписка оживляет его")
	}
	if revived.Status != billing.StatusPending || revived.PlanID != "team-15" {
		t.Fatalf("оживление: %s/%s", revived.Status, revived.PlanID)
	}

	r.pay(t, newInvoice.ID, "pay-2", newInvoice.AmountCents)
	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusActive {
		t.Fatalf("статус %s после повторной оплаты", sub.Status)
	}
}

func TestWrongCurrencyIsRejected(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)

	var invalid *apperr.ValidationError
	err := r.service.ApplyPayment(ctx, billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "pay-eur", InvoiceID: invoice.ID,
		AmountCents: invoice.AmountCents, Currency: "EUR",
	})
	if !errors.As(err, &invalid) {
		t.Fatalf("чужая валюта обязана отвергаться, получили %v", err)
	}

	payments, err := r.store.ListPayments(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("платежи: %v", err)
	}
	if len(payments) != 0 {
		t.Fatal("платёж в чужой валюте не должен записываться")
	}
}

func TestSignupWithBillingRequiredGivesOneSeat(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)

	tokens, err := jwt.NewManager(testSecret)
	if err != nil {
		t.Fatalf("jwt: %v", err)
	}
	s.service = user.NewService(s.store, user.NewSessionStore(s.db), s.orgs,
		activity.NewService(activity.NewStore(s.db, time.Hour)), nil, s.mail, tokens,
		user.Config{BillingRequired: true})

	s.register(t, "own@acme.com")

	owner, err := s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	org, err := s.orgs.GetByID(ctx, owner.OrganizationID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsLimit != 1 {
		t.Fatalf("мест %d, ждали 1: до оплаты место только у владельца", org.SeatsLimit)
	}
	if org.ExpiresAt == nil {
		t.Fatal("организация без подписки не должна выглядеть бессрочной")
	}
	if org.Active(time.Now().UTC().Add(time.Minute)) {
		t.Fatal("без оплаты организация не активна: VPN не выдаётся")
	}
}

func TestBillingGateReturns402UntilPaid(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	entitled, err := r.service.Entitled(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("проверка: %v", err)
	}
	if entitled {
		t.Fatal("без подписки доступа нет")
	}

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	entitled, err = r.service.Entitled(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("проверка: %v", err)
	}
	if entitled {
		t.Fatal("неоплаченный счёт не открывает доступ")
	}

	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)
	entitled, err = r.service.Entitled(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("проверка: %v", err)
	}
	if !entitled {
		t.Fatal("после оплаты доступ обязан открыться")
	}
}

func TestMonthAdditionClampsDay(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	if got := invoice.PeriodEnd.Sub(invoice.PeriodStart); got < 28*24*time.Hour || got > 32*24*time.Hour {
		t.Fatalf("месячный период вышел %v", got)
	}
	_ = ctx
}

func TestPaymentOnVoidInvoiceIsLoudNotSilent(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, first := r.subscribe(t, "team-10", billing.MethodCrypto)
	if _, _, err := r.service.Subscribe(ctx, r.org.ID, r.actor,
		billing.SubscribeReq{PlanID: "team-20", PaymentMethod: billing.MethodCrypto}); err != nil {
		t.Fatalf("смена: %v", err)
	}

	err := r.service.ApplyPayment(ctx, billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "pay-late", InvoiceID: first.ID,
		AmountCents: first.AmountCents, Currency: "USD",
	})
	if err == nil {
		t.Fatal("платёж по погашенному счёту не должен приниматься молча: деньги пришли, услуги нет")
	}

	payments, listErr := r.store.ListPayments(ctx, first.ID)
	if listErr != nil {
		t.Fatalf("платежи: %v", listErr)
	}
	if len(payments) != 1 {
		t.Fatalf("платежей %d: факт получения денег обязан быть записан для возврата", len(payments))
	}

	sub, _, overviewErr := r.service.Overview(ctx, r.org.ID)
	if overviewErr != nil {
		t.Fatalf("состояние: %v", overviewErr)
	}
	if sub.Status != billing.StatusPending {
		t.Fatalf("статус %s: чужой счёт не должен ничего активировать", sub.Status)
	}

	if runErr := r.service.RunOnce(ctx); runErr != nil {
		t.Fatalf("проход не должен падать из-за денег на погашенном счёте: %v", runErr)
	}
}

func TestReplacingPartiallyPaidInvoiceIsRefused(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	r.pay(t, invoice.ID, "pay-part", invoice.AmountCents/2)

	var invalid *apperr.ValidationError
	if _, _, err := r.service.Subscribe(ctx, r.org.ID, r.actor,
		billing.SubscribeReq{PlanID: "team-20", PaymentMethod: billing.MethodCrypto}); !errors.As(err, &invalid) {
		t.Fatalf("частично оплаченный счёт нельзя молча гасить, получили %v", err)
	}
	if _, err := r.service.ChangePlan(ctx, r.org.ID, r.actor, "team-20"); !errors.As(err, &invalid) {
		t.Fatalf("смена тарифа поверх частичной оплаты, получили %v", err)
	}

	current, err := r.store.GetInvoice(ctx, invoice.ID)
	if err != nil {
		t.Fatalf("счёт: %v", err)
	}
	if current.Status != billing.InvoiceOpen {
		t.Fatalf("счёт %s: деньги на нём, он обязан остаться открытым", current.Status)
	}

	r.pay(t, invoice.ID, "pay-rest", invoice.AmountCents-invoice.AmountCents/2)
	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusActive {
		t.Fatalf("статус %s: доплата обязана довести оплату до конца", sub.Status)
	}
}

func TestPastDueEscapesTheTrapAfterPlanChange(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	_, invoice := r.subscribe(t, "team-10", billing.MethodCrypto)
	r.pay(t, invoice.ID, "pay-1", invoice.AmountCents)

	r.shift(t, "current_period_end", time.Now().UTC().Add(-time.Hour))
	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	if _, err := r.service.ChangePlan(ctx, r.org.ID, r.actor, "team-20"); err != nil {
		t.Fatalf("смена тарифа в past_due: %v", err)
	}

	if err := r.service.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	_, renewal, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if renewal == nil {
		t.Fatal("после смены тарифа в past_due счёт продления обязан перевыставиться: иначе платить не за что")
	}
	if renewal.PlanID != "team-20" {
		t.Fatalf("счёт на %s, ждали team-20", renewal.PlanID)
	}

	r.pay(t, renewal.ID, "pay-2", renewal.AmountCents)
	sub, _, err := r.service.Overview(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("состояние: %v", err)
	}
	if sub.Status != billing.StatusActive || sub.PlanID != "team-20" {
		t.Fatalf("после оплаты %s/%s, ждали active/team-20", sub.Status, sub.PlanID)
	}
}

func TestConcurrentSubscribeLeavesSingleOpenInvoice(t *testing.T) {
	ctx := context.Background()
	r := newBillingRig(t)

	for round := range 30 {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, plan := range []string{"team-10", "team-20"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, _, _ = r.service.Subscribe(ctx, r.org.ID, r.actor,
					billing.SubscribeReq{PlanID: plan, PaymentMethod: billing.MethodCard})
			}()
		}
		close(start)
		wg.Wait()

		invoices, err := r.store.ListInvoices(ctx, r.org.ID, 200)
		if err != nil {
			t.Fatalf("счета: %v", err)
		}
		open := 0
		for i := range invoices {
			if invoices[i].Status == billing.InvoiceOpen {
				open++
			}
		}
		if open > 1 {
			t.Fatalf("раунд %d: открытых счетов %d — гонка двух Subscribe создала лишний счёт к оплате",
				round, open)
		}
	}
}

package tests

import (
	"context"
	"net/http"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

const trialPeriod = 72 * time.Hour

type trialRig struct {
	*paywallRig
	billing *billing.Service
}

func newTrialRig(t *testing.T) *trialRig {
	t.Helper()
	ctx := context.Background()

	db := testDB(t)
	users := user.NewStore(db)
	sessions := user.NewSessionStore(db)
	orgs := organization.NewStore(db)
	logs := activity.NewStore(db, time.Hour)
	store := billing.NewStore(db)

	for _, s := range []interface{ EnsureIndexes(context.Context) error }{users, sessions, orgs, logs, store} {
		if err := s.EnsureIndexes(ctx); err != nil {
			t.Fatalf("indexes: %v", err)
		}
	}

	tokens, err := jwt.NewManager(testSecret)
	if err != nil {
		t.Fatalf("jwt: %v", err)
	}

	logService := activity.NewService(logs)
	userService := user.NewService(users, sessions, orgs, logService, nil, &letterbox{}, tokens,
		user.Config{VerificationTTL: time.Minute, ResendCooldown: time.Minute,
			FrontendURL: "http://localhost:3000"})
	billingService := billing.NewService(store, orgs, logService,
		cryptopay.NewFake(testIPNSecret), nil, nil, nil, billing.Config{Trial: trialPeriod})

	seedPlans(t, db)

	router := api.New(userService, server.NewService(nil), billingService, api.Config{}).Router()

	base := &paywallRig{router: router, db: db, users: users, orgs: orgs,
		billing: billingService, service: userService}
	return &trialRig{paywallRig: base, billing: billingService}
}

func (r *trialRig) subscribe(t *testing.T) *billing.Subscription {
	t.Helper()

	sub, _, err := r.billing.Subscribe(context.Background(), r.orgID, activity.Actor{},
		billing.SubscribeReq{PlanID: "team-20", PaymentMethod: billing.MethodCrypto})
	if err != nil {
		t.Fatalf("выбор тарифа: %v", err)
	}
	return sub
}

func TestChoosingAPlanOpensTheTrialWithoutPaying(t *testing.T) {
	r := newTrialRig(t)
	r.signUp(t, "trial@acme.com")

	for _, route := range panelRoutes {
		code, _ := r.call(t, route.method, route.path)
		if code != http.StatusPaymentRequired {
			t.Fatalf("подготовка: до выбора тарифа панель закрыта, а %s %s дал %d",
				route.method, route.path, code)
		}
	}

	sub := r.subscribe(t)
	if !sub.Trialing(time.Now().UTC()) {
		t.Fatal("выбор тарифа обязан открывать пробный период")
	}
	if sub.TrialEndsAt.IsZero() {
		t.Fatal("срок пробного периода обязан быть записан")
	}

	for _, route := range panelRoutes {
		code, body := r.call(t, route.method, route.path)
		if code == http.StatusPaymentRequired {
			t.Errorf("%s %s: в пробном периоде панель обязана работать: %v",
				route.method, route.path, body)
		}
	}
}

func TestTrialGivesTheWholePlanIncludingSeatsAndVPN(t *testing.T) {
	ctx := context.Background()
	r := newTrialRig(t)
	r.signUp(t, "seats@acme.com")
	r.subscribe(t)

	org, err := r.orgs.GetByID(ctx, r.orgID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.SeatsLimit != 20 {
		t.Fatalf("в пробном периоде мест столько же, сколько в тарифе: %d вместо 20", org.SeatsLimit)
	}
	if !org.Active(time.Now().UTC()) {
		t.Fatal("в пробном периоде VPN обязан работать: сверка смотрит на этот признак")
	}
	if org.ExpiresAt == nil || org.ExpiresAt.Before(time.Now().UTC().Add(time.Hour)) {
		t.Fatalf("срок доступа организации обязан дотянуться до конца пробного: %v", org.ExpiresAt)
	}

	code, body := r.callWith(t, http.MethodPost, "/api/v1/users",
		`{"name":"Сотрудник","email":"staff@trial.test","role":"user"}`)
	if code != http.StatusCreated {
		t.Fatalf("в пробном периоде сотрудников заводить можно: %d (%v)", code, body)
	}
}

func TestTrialEndsAndAsksForPayment(t *testing.T) {
	ctx := context.Background()
	r := newTrialRig(t)
	r.signUp(t, "ends@acme.com")
	r.subscribe(t)

	past := time.Now().UTC().Add(-time.Hour)
	if _, err := r.db.Collection("subscriptions").UpdateOne(ctx,
		bson.M{"organization_id": mustID(t, r.orgID)},
		bson.M{"$set": bson.M{"access_until": past, "trial_ends_at": past}}); err != nil {
		t.Fatalf("конец пробного периода: %v", err)
	}
	if err := r.billing.RunOnce(ctx); err != nil {
		t.Fatalf("проход биллинга: %v", err)
	}

	sub, _, err := r.billing.Overview(ctx, r.orgID)
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if sub.Status != billing.StatusExpired {
		t.Fatalf("кончившийся пробный период обязан переводить подписку в expired: %s", sub.Status)
	}

	org, err := r.orgs.GetByID(ctx, r.orgID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.Active(time.Now().UTC()) {
		t.Fatal("после пробного периода VPN обязан погаснуть")
	}

	for _, route := range panelRoutes {
		code, body := r.call(t, route.method, route.path)
		if code == http.StatusPaymentRequired {
			t.Errorf("%s %s: после пробного периода панель остаётся, гаснет только VPN: %v",
				route.method, route.path, body)
		}
	}

	code, b := r.call(t, http.MethodGet, "/api/v1/billing")
	if code != http.StatusOK {
		t.Fatalf("витрина оплаты обязана быть открыта: %d", code)
	}
	invoice, _ := b["open_invoice"].(map[string]any)
	if invoice == nil {
		t.Fatal("счёт для оплаты обязан оставаться на месте: платить нечем без него")
	}
}

func TestPayingAfterTheTrialTurnsTheVPNBackOn(t *testing.T) {
	ctx := context.Background()
	r := newTrialRig(t)
	r.signUp(t, "pays@acme.com")
	r.subscribe(t)

	past := time.Now().UTC().Add(-time.Hour)
	if _, err := r.db.Collection("subscriptions").UpdateOne(ctx,
		bson.M{"organization_id": mustID(t, r.orgID)},
		bson.M{"$set": bson.M{"access_until": past, "trial_ends_at": past}}); err != nil {
		t.Fatalf("конец пробного периода: %v", err)
	}
	if err := r.billing.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	_, b := r.call(t, http.MethodGet, "/api/v1/billing")
	invoice, _ := b["open_invoice"].(map[string]any)
	if invoice == nil {
		t.Fatal("подготовка: счёт обязан быть")
	}

	if err := r.billing.ApplyPayment(ctx, billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "pay-1", InvoiceID: invoice["id"].(string),
		AmountCents: int64(invoice["amount_cents"].(float64)), Currency: invoice["currency"].(string),
	}); err != nil {
		t.Fatalf("оплата: %v", err)
	}

	org, err := r.orgs.GetByID(ctx, r.orgID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if !org.Active(time.Now().UTC()) {
		t.Fatal("после оплаты VPN обязан включиться обратно")
	}
	if org.SeatsLimit != 20 {
		t.Fatalf("места из тарифа обязаны сохраниться: %d", org.SeatsLimit)
	}
}

func TestTrialIsGivenOnlyOnce(t *testing.T) {
	ctx := context.Background()
	r := newTrialRig(t)
	r.signUp(t, "once@acme.com")
	first := r.subscribe(t)

	past := time.Now().UTC().Add(-time.Hour)
	if _, err := r.db.Collection("subscriptions").UpdateOne(ctx,
		bson.M{"organization_id": mustID(t, r.orgID)},
		bson.M{"$set": bson.M{"status": "expired", "access_until": past, "trial_ends_at": past}}); err != nil {
		t.Fatalf("конец пробного периода: %v", err)
	}
	if err := r.billing.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	second := r.subscribe(t)
	if second.Trialing(time.Now().UTC()) {
		t.Fatal("пробный период даётся один раз: перезапуск подписки его не возобновляет")
	}
	if second.TrialEndsAt.After(time.Now().UTC()) {
		t.Fatalf("отметка пробного периода не должна сдвигаться в будущее: %v", second.TrialEndsAt)
	}
	_ = first

	org, err := r.orgs.GetByID(ctx, r.orgID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.Active(time.Now().UTC()) {
		t.Fatal("второй бесплатный период выдавать нельзя")
	}
}

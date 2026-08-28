package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

type paywallRig struct {
	router  http.Handler
	db      *mongo.Database
	users   *user.Store
	orgs    *organization.Store
	billing *billing.Service
	service *user.Service
	token   string
	orgID   string
}

func newPaywallRig(t *testing.T) *paywallRig {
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
		cryptopay.NewFake(testIPNSecret), nil, nil, billing.Config{})

	seedPlans(t, db)

	router := api.New(userService, server.NewService(nil), billingService, api.Config{}).Router()

	return &paywallRig{router: router, db: db, users: users, orgs: orgs,
		billing: billingService, service: userService}
}

func (r *paywallRig) signUp(t *testing.T, email string) {
	t.Helper()
	ctx := context.Background()

	if _, err := r.service.SignUp(ctx, user.SignUpUserReq{
		Name: "Роман", CompanyName: "Acme " + email, TeamSize: 5, Email: email,
		Password: "supersecret", PasswordConfirm: "supersecret", AcceptedTerms: true,
	}); err != nil {
		t.Fatalf("регистрация: %v", err)
	}
	r.service.WaitBackground()

	if _, err := r.db.Collection("users").UpdateOne(ctx, bson.M{"email_lc": email},
		bson.M{"$set": bson.M{"email_verified": true}}); err != nil {
		t.Fatalf("подтверждение почты: %v", err)
	}

	owner, err := r.users.GetByEmail(ctx, email)
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	r.orgID = owner.OrganizationID

	pair, err := r.service.SignIn(ctx,
		user.SignInUserReq{Email: email, Password: "supersecret"},
		user.SessionContext{IP: "203.0.113.9"})
	if err != nil {
		t.Fatalf("вход: %v", err)
	}
	r.token = pair.AccessToken
}

func (r *paywallRig) call(t *testing.T, method, path string) (int, map[string]any) {
	return r.callWith(t, method, path, "{}")
}

func (r *paywallRig) callWith(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.token)
	rec := httptest.NewRecorder()
	r.router.ServeHTTP(rec, req)

	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

var panelRoutes = []struct{ method, path string }{
	{http.MethodGet, "/api/v1/users"},
	{http.MethodGet, "/api/v1/servers"},
	{http.MethodGet, "/api/v1/vpn/status"},
	{http.MethodGet, "/api/v1/me/connection"},
	{http.MethodPatch, "/api/v1/organization"},
}

var payRoutes = []struct{ method, path string }{
	{http.MethodGet, "/api/v1/me"},
	{http.MethodGet, "/api/v1/plans"},
	{http.MethodGet, "/api/v1/billing"},
	{http.MethodGet, "/api/v1/billing/invoices"},
}

func TestFreshOrganizationCannotEnterThePanelBeforePaying(t *testing.T) {
	r := newPaywallRig(t)
	r.signUp(t, "fresh@acme.com")

	for _, route := range panelRoutes {
		code, body := r.call(t, route.method, route.path)
		if code != http.StatusPaymentRequired {
			t.Errorf("%s %s: ждали 402, получили %d (%v)", route.method, route.path, code, body)
			continue
		}
		if body["reason"] != "subscription_never_started" {
			t.Errorf("%s %s: причина обязана отличать «ни разу не платили»: %v",
				route.method, route.path, body)
		}
	}
}

func TestFreshOrganizationCanStillReachTheCheckout(t *testing.T) {
	r := newPaywallRig(t)
	r.signUp(t, "checkout@acme.com")

	for _, route := range payRoutes {
		code, body := r.call(t, route.method, route.path)
		if code != http.StatusOK {
			t.Errorf("%s %s: путь к оплате обязан быть открыт, получили %d (%v)",
				route.method, route.path, code, body)
		}
	}

	_, body := r.call(t, http.MethodGet, "/api/v1/billing")
	if body["activated"] != false {
		t.Fatalf("до первой оплаты activated обязан быть false: %v", body["activated"])
	}
}

func TestPayingOpensThePanel(t *testing.T) {
	ctx := context.Background()
	r := newPaywallRig(t)
	r.signUp(t, "paid@acme.com")

	sub, invoice, err := r.billing.Subscribe(ctx, r.orgID, activity.Actor{},
		billing.SubscribeReq{PlanID: "team-10", PaymentMethod: billing.MethodCrypto})
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if err := r.billing.ApplyPayment(ctx, billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "pay-1", InvoiceID: invoice.ID,
		AmountCents: invoice.AmountCents, Currency: invoice.Currency,
	}); err != nil {
		t.Fatalf("оплата: %v", err)
	}
	_ = sub

	for _, route := range panelRoutes {
		code, body := r.call(t, route.method, route.path)
		if code == http.StatusPaymentRequired {
			t.Errorf("%s %s: после оплаты панель обязана открыться, получили 402 (%v)",
				route.method, route.path, body)
		}
	}

	org, err := r.orgs.GetByID(ctx, r.orgID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if !org.EverActivated() {
		t.Fatal("оплата обязана оставить отметку activated_at")
	}
}

func TestLapsedSubscriptionOnlyTurnsTheVPNOff(t *testing.T) {
	ctx := context.Background()
	r := newPaywallRig(t)
	r.signUp(t, "lapsed@acme.com")

	_, invoice, err := r.billing.Subscribe(ctx, r.orgID, activity.Actor{},
		billing.SubscribeReq{PlanID: "team-10", PaymentMethod: billing.MethodCrypto})
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if err := r.billing.ApplyPayment(ctx, billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "pay-1", InvoiceID: invoice.ID,
		AmountCents: invoice.AmountCents, Currency: invoice.Currency,
	}); err != nil {
		t.Fatalf("оплата: %v", err)
	}

	past := time.Now().UTC().Add(-time.Hour)
	orgID, err := storage.ObjectID(r.orgID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if _, err := r.db.Collection("subscriptions").UpdateOne(ctx,
		bson.M{"organization_id": orgID},
		bson.M{"$set": bson.M{"status": "expired", "access_until": past}}); err != nil {
		t.Fatalf("истечение подписки: %v", err)
	}
	if err := r.orgs.SetEntitlement(ctx, r.orgID, 10, past, time.Now().UTC()); err != nil {
		t.Fatalf("права: %v", err)
	}

	for _, route := range panelRoutes {
		code, body := r.call(t, route.method, route.path)
		if code == http.StatusPaymentRequired {
			t.Errorf("%s %s: истёкшая подписка не отбирает панель, получили 402 (%v)",
				route.method, route.path, body)
		}
	}

	code, body := r.callWith(t, http.MethodPost, "/api/v1/users",
		`{"name":"Новый","email":"new@lapsed.test","role":"user"}`)
	if code != http.StatusCreated {
		t.Fatalf("истёкшая подписка гасит только VPN, заводить людей она не мешает: %d (%v)",
			code, body)
	}

	org, err := r.orgs.GetByID(ctx, r.orgID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.Active(time.Now().UTC()) {
		t.Fatal("истёкшая организация обязана быть неактивной: сверка гасит VPN по этому признаку")
	}

	count, err := r.db.Collection("users").CountDocuments(ctx, bson.M{"organization_id": orgID})
	if err != nil {
		t.Fatalf("люди: %v", err)
	}
	if count < 1 {
		t.Fatalf("истечение не должно никого удалять, осталось %d", count)
	}
}

func TestActivationStampDoesNotMoveOnRenewal(t *testing.T) {
	ctx := context.Background()
	r := newPaywallRig(t)
	r.signUp(t, "renew@acme.com")

	_, invoice, err := r.billing.Subscribe(ctx, r.orgID, activity.Actor{},
		billing.SubscribeReq{PlanID: "team-10", PaymentMethod: billing.MethodCrypto})
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if err := r.billing.ApplyPayment(ctx, billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "pay-1", InvoiceID: invoice.ID,
		AmountCents: invoice.AmountCents, Currency: invoice.Currency,
	}); err != nil {
		t.Fatalf("оплата: %v", err)
	}

	org, err := r.orgs.GetByID(ctx, r.orgID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	first := *org.ActivatedAt

	if err := r.orgs.MarkActivated(ctx, r.orgID, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("повторная отметка: %v", err)
	}

	org, err = r.orgs.GetByID(ctx, r.orgID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if !org.ActivatedAt.Equal(first) {
		t.Fatalf("отметка первой оплаты не должна сдвигаться: было %s, стало %s",
			first, *org.ActivatedAt)
	}
}

func TestSubscriptionMadeLiveByHandOpensThePanel(t *testing.T) {
	ctx := context.Background()
	r := newPaywallRig(t)
	r.signUp(t, "byhand@acme.com")

	orgID, err := storage.ObjectID(r.orgID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	now := time.Now().UTC()
	if _, err := r.db.Collection("subscriptions").InsertOne(ctx, bson.M{
		"organization_id": orgID, "plan_id": "team-10", "status": "active",
		"payment_method": "crypto", "seats": 10,
		"current_period_start": now.Add(-time.Hour), "current_period_end": now.Add(720 * time.Hour),
		"access_until": now.Add(720 * time.Hour),
		"created_at":   now, "updated_at": now,
	}); err != nil {
		t.Fatalf("подписка руками: %v", err)
	}

	for _, route := range panelRoutes {
		code, body := r.call(t, route.method, route.path)
		if code == http.StatusPaymentRequired {
			t.Errorf("%s %s: живая подписка обязана открывать панель, кто бы её ни поставил: %v",
				route.method, route.path, body)
		}
	}

	org, err := r.orgs.GetByID(ctx, r.orgID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if !org.EverActivated() {
		t.Fatal("отметка обязана залечиться сама, чтобы не считать это каждым запросом")
	}
}

func TestOrganizationThatPaidBeforeTheStampExistedKeepsThePanel(t *testing.T) {
	ctx := context.Background()
	r := newPaywallRig(t)
	r.signUp(t, "legacy@acme.com")

	_, invoice, err := r.billing.Subscribe(ctx, r.orgID, activity.Actor{},
		billing.SubscribeReq{PlanID: "team-10", PaymentMethod: billing.MethodCrypto})
	if err != nil {
		t.Fatalf("подписка: %v", err)
	}
	if err := r.billing.ApplyPayment(ctx, billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "pay-1", InvoiceID: invoice.ID,
		AmountCents: invoice.AmountCents, Currency: invoice.Currency,
	}); err != nil {
		t.Fatalf("оплата: %v", err)
	}

	orgID, err := storage.ObjectID(r.orgID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	past := time.Now().UTC().Add(-time.Hour)
	if _, err := r.db.Collection("organizations").UpdateOne(ctx, bson.M{"_id": orgID},
		bson.M{"$unset": bson.M{"activated_at": ""}}); err != nil {
		t.Fatalf("снять отметку: %v", err)
	}
	if _, err := r.db.Collection("subscriptions").UpdateOne(ctx, bson.M{"organization_id": orgID},
		bson.M{"$set": bson.M{"status": "expired", "access_until": past}}); err != nil {
		t.Fatalf("истечение: %v", err)
	}

	for _, route := range panelRoutes {
		code, body := r.call(t, route.method, route.path)
		if code == http.StatusPaymentRequired {
			t.Errorf("%s %s: организация с оплаченным счётом не должна терять панель "+
				"из-за отсутствия отметки: %v", route.method, route.path, body)
		}
	}
}

func TestNeverPaidStaysClosedEvenWithADeadSubscription(t *testing.T) {
	ctx := context.Background()
	r := newPaywallRig(t)
	r.signUp(t, "deadsub@acme.com")

	if _, _, err := r.billing.Subscribe(ctx, r.orgID, activity.Actor{},
		billing.SubscribeReq{PlanID: "team-10", PaymentMethod: billing.MethodCrypto}); err != nil {
		t.Fatalf("подписка: %v", err)
	}

	for _, route := range panelRoutes {
		code, body := r.call(t, route.method, route.path)
		if code != http.StatusPaymentRequired {
			t.Errorf("%s %s: выставленный, но неоплаченный счёт панель не открывает: %d (%v)",
				route.method, route.path, code, body)
		}
	}
}

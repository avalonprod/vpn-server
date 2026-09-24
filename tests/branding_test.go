package tests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
)

func setTestBranding(t *testing.T, db *mongo.Database, id string, brand any) {
	t.Helper()
	objectID, err := bson.ObjectIDFromHex(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Collection("organizations").UpdateOne(context.Background(), bson.M{"_id": objectID},
		bson.M{"$set": bson.M{"branding": brand}}); err != nil {
		t.Fatal(err)
	}
}

func brandingRequest(router http.Handler, method, path, host, origin, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == http.MethodOptions {
		req.Header.Set("Access-Control-Request-Method", "GET")
		req.Header.Set("Access-Control-Request-Headers", "authorization")
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestBrandingHTTPResolvesOriginAndHostWithoutLeakingOrganization(t *testing.T) {
	r := newPaywallRig(t)
	r.signUp(t, "branding@acme.com")
	setTestBranding(t, r.db, r.orgID, bson.M{
		"name": "Команда Альфа", "domain": "team.example", "logo_url": "https://cdn.example/logo.png",
		"theme": bson.M{"primary": "#123456"},
	})
	router := api.New(r.service, server.NewService(nil), r.billing, api.Config{
		AllowedOrigins: []string{"https://main.example"},
	}).Router()
	for _, tc := range []struct{ host, origin, name string }{
		{"team.example", "", "Команда Альфа"},
		{"TEAM.EXAMPLE.:443", "", "Команда Альфа"},
		{"api.example", "https://team.example", "Команда Альфа"},
		{"api.example", "https://TEAM.EXAMPLE:443", "Команда Альфа"},
		{"api.example", "", ""},
		{"team.example", "https://unknown.example", ""},
		{"team.example", "http://team.example", ""},
		{"team.example", "https://team.example:444", ""},
		{"team.example", "https://team.example.evil.example", ""},
	} {
		t.Run(tc.host+tc.origin, func(t *testing.T) {
			rec := brandingRequest(router, "GET", "/api/v1/branding", tc.host, tc.origin, "", "")
			if rec.Code != 200 {
				t.Fatalf("branding: %d %s", rec.Code, rec.Body.String())
			}
			var brand user.BrandingResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &brand); err != nil {
				t.Fatal(err)
			}
			if brand.Name != tc.name {
				t.Fatalf("brand = %+v, want %s", brand, tc.name)
			}
			if tc.name == "" && strings.TrimSpace(rec.Body.String()) != "{}" {
				t.Fatalf("unconfigured domain received default branding: %s", rec.Body.String())
			}
			if tc.name != "" && (brand.PanelURL != "https://team.example" ||
				brand.Theme.Primary != "#123456" || brand.Theme.Background != "#ffffff") {
				t.Fatalf("custom values and default colors: %+v", brand)
			}
			if rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(strings.Join(rec.Header().Values("Vary"), ","), "Origin") {
				t.Fatalf("unsafe cache headers: %v", rec.Header())
			}
			for _, secret := range []string{r.orgID, "organization_id", "owner_id", "seats_used", "email", "slug"} {
				if strings.Contains(rec.Body.String(), secret) {
					t.Fatalf("public branding leaks %s", secret)
				}
			}
		})
	}
	for _, origin := range []string{"null", "https://team.example/", "https://team.example?", "https://team.example#", "https://user@team.example", "https://team.example:99999", "https://team.example https://evil.example"} {
		rec := brandingRequest(router, "GET", "/api/v1/branding", "team.example", origin, "", "")
		if rec.Code != 400 {
			t.Fatalf("invalid Origin %q: %d %s", origin, rec.Code, rec.Body.String())
		}
	}
	req := httptest.NewRequest("GET", "/api/v1/branding?domain=team.example", nil)
	req.Host = "unknown.example"
	req.Header.Set("X-Forwarded-Host", "team.example")
	req.Header.Set("Forwarded", "host=team.example;proto=https")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Fatalf("untrusted headers or query select a brand: %d %s", rec.Code, rec.Body.String())
	}
	req.Header.Add("Origin", "https://team.example")
	req.Header.Add("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("multiple origins accepted: %d", rec.Code)
	}
}

func TestBrandingCORSOnlyAllowsRegisteredHTTPSOriginsOnCustomerAPI(t *testing.T) {
	r := newPaywallRig(t)
	r.signUp(t, "cors-branding@acme.com")
	setTestBranding(t, r.db, r.orgID, bson.M{"name": "Alpha", "domain": "team.example"})
	router := api.New(r.service, server.NewService(nil), r.billing, api.Config{
		AllowedOrigins: []string{"https://main.example"},
	}).Router()
	for _, tc := range []struct {
		origin, path string
		allowed      bool
	}{
		{"https://team.example", "/api/v1/me", true},
		{"https://team.example:443", "/api/v1/me", true},
		{"https://main.example", "/api/v1/admin/me", true},
		{"https://team.example", "/api/v1/admin/me", false},
		{"https://team.example", "/api/v1/admin", false},
		{"https://team.example.evil.example", "/api/v1/me", false},
		{"https://evil.example", "/api/v1/me", false},
		{"http://team.example", "/api/v1/me", false},
		{"https://team.example:444", "/api/v1/me", false},
		{"https://team.example", "/health", false},
	} {
		rec := brandingRequest(router, "OPTIONS", tc.path, "api.example", tc.origin, "", "")
		got := rec.Header().Get("Access-Control-Allow-Origin")
		if (got != "") != tc.allowed || (tc.allowed && got != tc.origin) || rec.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("CORS %s %s: %v", tc.origin, tc.path, rec.Header())
		}
	}
	setTestBranding(t, r.db, r.orgID, bson.M{"name": "Alpha", "domain": "team.example", "theme": bson.M{"primary": "url(https://evil.example)"}})
	rec := brandingRequest(router, "OPTIONS", "/api/v1/me", "api.example", "https://team.example", "", "")
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://team.example" {
		t.Fatalf("invalid visual field revoked trusted domain CORS: %v", rec.Header())
	}
	rec = brandingRequest(router, "GET", "/api/v1/branding", "team.example", "", "", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"name":"Contact"`) ||
		!strings.Contains(rec.Body.String(), `"panel_url":"https://team.example"`) {
		t.Fatalf("invalid branding must fall back: %d %s", rec.Code, rec.Body.String())
	}
	setTestBranding(t, r.db, r.orgID, bson.M{"name": "Alpha", "domain": bson.A{"team.example"}})
	rec = brandingRequest(router, "OPTIONS", "/api/v1/me", "api.example", "https://team.example", "", "")
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("malformed domain grants CORS: %v", rec.Header())
	}
}

func TestBrandingDoesNotChangeAuthenticatedOrganizationOrAllowConfigurationWrites(t *testing.T) {
	r := newPaywallRig(t)
	r.signUp(t, "alpha-brand@acme.com")
	alphaID, alphaToken := r.orgID, r.token
	alpha, err := r.users.GetByEmail(context.Background(), "alpha-brand@acme.com")
	if err != nil {
		t.Fatal(err)
	}
	setTestBranding(t, r.db, alphaID, bson.M{"name": "Alpha", "domain": "alpha.example"})
	r.signUp(t, "beta-brand@acme.com")
	setTestBranding(t, r.db, r.orgID, bson.M{"name": "Beta", "domain": "beta.example"})
	_, invoice, err := r.billing.Subscribe(context.Background(), r.orgID, activity.Actor{},
		billing.SubscribeReq{PlanID: "team-10", PaymentMethod: billing.MethodCrypto})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.billing.ApplyPayment(context.Background(), billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "branding-payment", InvoiceID: invoice.ID,
		AmountCents: invoice.AmountCents, Currency: invoice.Currency,
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ token, name string }{{r.token, "Beta"}, {alphaToken, "Alpha"}} {
		rec := brandingRequest(r.router, "GET", "/api/v1/me", "alpha.example", "https://alpha.example", tc.token, "")
		var body struct {
			Branding     user.BrandingResponse `json:"branding"`
			Organization map[string]any        `json:"organization"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 || body.Branding.Name != tc.name || body.Organization["branding"] != nil {
			t.Fatalf("domain affected account or raw branding leaked: %d %s", rec.Code, rec.Body.String())
		}
	}
	rec := brandingRequest(r.router, "GET", "/api/v1/users/"+alpha.ID, "alpha.example", "https://alpha.example", r.token, "")
	if rec.Code != 404 {
		t.Fatalf("foreign account visible through domain: %d %s", rec.Code, rec.Body.String())
	}
	rec = brandingRequest(r.router, "GET", "/api/v1/me", "alpha.example", "https://alpha.example", "", "")
	if rec.Code != 401 {
		t.Fatalf("domain bypassed authorization: %d", rec.Code)
	}
	rec = brandingRequest(r.router, "PATCH", "/api/v1/organization", "beta.example", "", r.token,
		`{"name":"Beta","branding":{"name":"Evil","domain":"evil.example"}}`)
	if rec.Code != 400 {
		t.Fatalf("customer can set branding: %d %s", rec.Code, rec.Body.String())
	}
	rec = brandingRequest(r.router, "POST", "/api/v1/auth/register", "beta.example", "", "",
		`{"branding":{"name":"Evil","domain":"evil.example"}}`)
	if rec.Code != 400 {
		t.Fatalf("registration accepts branding: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBrandingJSONOmitsUnconfiguredBranding(t *testing.T) {
	ctx := context.Background()
	r := newPaywallRig(t)
	r.signUp(t, "optional-brand@acme.com")
	owner, err := r.users.GetByEmail(ctx, "optional-brand@acme.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.users.Update(ctx, owner.ID, bson.M{
		"sub_token": "optional-brand-token", "rw_uuid": "optional-brand-user", "rw_short_uuid": "optional-brand-short",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, invoice, err := r.billing.Subscribe(ctx, r.orgID, activity.Actor{},
		billing.SubscribeReq{PlanID: "team-10", PaymentMethod: billing.MethodCrypto})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.billing.ApplyPayment(ctx, billing.PaymentEvent{
		Provider: "test", ProviderPaymentID: "optional-brand-payment", InvoiceID: invoice.ID,
		AmountCents: invoice.AmountCents, Currency: invoice.Currency,
	}); err != nil {
		t.Fatal(err)
	}
	orgID, err := bson.ObjectIDFromHex(r.orgID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		set      bool
		branding any
		wantName string
	}{
		{"missing", false, nil, ""},
		{"null", true, nil, ""},
		{"custom", true, bson.M{"name": "Aurora VPN", "theme": bson.M{"primary": "#22D3EE"}}, "Aurora VPN"},
		{"explicit_default", true, bson.M{"name": "Contact"}, "Contact"},
		{"invalid", true, bson.M{"name": "Aurora VPN", "theme": bson.M{"primary": "invalid"}}, "Contact"},
		{"malformed", true, "Aurora VPN", "Contact"},
		{"removed", false, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			update := bson.M{"$unset": bson.M{"branding": ""}}
			if tc.set {
				update = bson.M{"$set": bson.M{"branding": tc.branding}}
			}
			if _, err := r.db.Collection("organizations").UpdateOne(ctx, bson.M{"_id": orgID}, update); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"/api/v1/me", "/api/v1/me/connection", "/api/v1/connection/optional-brand-token"} {
				rec := brandingRequest(r.router, "GET", path, "foreign.example", "https://foreign.example", r.token, "")
				if rec.Code != http.StatusOK {
					t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
				}
				var body map[string]json.RawMessage
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				raw, present := body["branding"]
				if present != (tc.wantName != "") {
					t.Fatalf("%s: incorrect branding presence: %s", path, rec.Body.String())
				}
				if !present {
					continue
				}
				var brand user.BrandingResponse
				if err := json.Unmarshal(raw, &brand); err != nil {
					t.Fatal(err)
				}
				if brand.Name != tc.wantName || brand.Theme.Background != "#ffffff" || brand.PanelURL != "http://localhost:3000" {
					t.Fatalf("%s: configured branding changed: %+v", path, brand)
				}
			}
		})
	}
}

func TestBrandingSubscriptionUsesTokenOrganizationAndKeepsProviderBody(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	member := r.addUser(t, "vpn-brand@acme.com")
	id, _ := bson.ObjectIDFromHex(member.ID)
	if _, err := r.db.Collection("users").UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"sub_token": "branding-sub-token"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	member, err := r.users.GetByID(ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	svc := user.NewService(r.users, nil, r.orgs, nil, r.provider, nil, nil, user.Config{
		FrontendURL: "https://main.example", SubscriptionURL: "https://sub.example",
	})
	router := api.New(svc, nil, nil, api.Config{}).Router()
	original, err := r.provider.GetSubscription(ctx, member.RemnawaveShortUUID, "Happ/1.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "Компания Альфа", strings.Repeat("Я", 30)} {
		if name != "" {
			setTestBranding(t, r.db, r.org.ID, bson.M{"name": name, "domain": "team.example"})
		}
		req := httptest.NewRequest("GET", "/s/branding-sub-token", nil)
		req.Host = "evil.example"
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("User-Agent", "Happ/1.0")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		want := name
		if want == "" {
			want = "Contact"
		}
		chars := []rune(want)
		want = string(chars[:min(25, len(chars))])
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(rec.Header().Get("Profile-Title"), "base64:"))
		if err != nil || string(decoded) != want || rec.Code != 200 || rec.Body.String() != string(original.Body) || rec.Header().Get("Content-Type") != original.ContentType {
			t.Fatalf("subscription changed or wrong brand: %d %v %s, title=%s err=%v", rec.Code, rec.Header(), rec.Body.String(), decoded, err)
		}
		connection, err := svc.ConnectionByToken(ctx, member.SubToken)
		if err != nil || connection.OrganizationName != r.org.Name || connection.SubscriptionURL != "https://sub.example/s/branding-sub-token" {
			t.Fatalf("connection: %+v %v", connection, err)
		}
		if name == "" {
			if connection.Branding != nil {
				t.Fatalf("connection received unconfigured branding: %+v", connection.Branding)
			}
		} else if connection.Branding == nil || connection.Branding.Name != name {
			t.Fatalf("connection lost configured branding: %+v", connection.Branding)
		}
	}
	if err := r.orgs.SetEntitlement(ctx, r.org.ID, 10, time.Now().Add(-time.Hour), time.Now()); err != nil {
		t.Fatal(err)
	}
	rec := brandingRequest(router, "GET", "/s/branding-sub-token", "team.example", "", "", "")
	if rec.Code != 403 || rec.Header().Get("Profile-Title") != "" {
		t.Fatalf("branding bypasses access expiry: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBrandingInviteAndResetLinksComeFromStoredOrganization(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, time.Hour, time.Second)
	owner := r.owner(t, "links-brand@acme.com")
	if err := r.store.MarkVerified(ctx, owner.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	owner, _ = r.store.GetByID(ctx, owner.ID)
	setTestBranding(t, r.db, owner.OrganizationID, bson.M{"name": "Alpha", "domain": "team.example"})
	if _, err := r.service.Create(ctx, owner, user.CreateUserReq{Name: "Администратор", Email: "admin-brand@acme.com", Role: user.RoleAdmin}); err != nil {
		t.Fatal(err)
	}
	r.service.WaitBackground()
	if !strings.Contains(r.mail.letters[len(r.mail.letters)-1], "https://team.example?invite=") {
		t.Fatal("invite did not use organization panel")
	}
	rec := brandingRequest(r.router, "POST", "/api/v1/auth/password/forgot", "evil.example", "https://evil.example", "", `{"email":"links-brand@acme.com"}`)
	if rec.Code != 200 {
		t.Fatalf("forgot: %d %s", rec.Code, rec.Body.String())
	}
	r.service.WaitBackground()
	letter := r.mail.letters[len(r.mail.letters)-1]
	if !strings.Contains(letter, "https://team.example?reset=") || strings.Contains(letter, "evil.example") {
		t.Fatal("reset link used request headers instead of stored domain")
	}
}

func TestBrandingThreeDSReturnsToStoredPanelForSuccessAndErrors(t *testing.T) {
	ctx := context.Background()
	r := newCardRig(t)
	vault, err := cardpay.NewVault(testVaultSecret)
	if err != nil {
		t.Fatal(err)
	}
	r.service = billing.NewService(r.store, r.orgs, activity.NewService(activity.NewStore(r.db, time.Hour)),
		r.crypto, r.cards, vault, nil, billing.Config{
			ThreeDSURL: "https://api.example/api/v1/billing/3ds", ThreeDSReturnSecret: testSecret,
		})
	_, invoice := r.subscribe(t, "team-10", billing.MethodCard)
	setTestBranding(t, r.db, r.org.ID, bson.M{"name": "Alpha", "domain": "team.example"})
	r.cards.Require3DS = true
	charge, challenge, err := r.service.PayByCard(ctx, r.org.ID, activity.Actor{}, billing.CardPaymentReq{
		InvoiceID: invoice.ID, Cryptogram: "c", IPAddress: "203.0.113.7",
	})
	if err != nil {
		t.Fatal(err)
	}
	answer := r.service.ThreeDSResponse(charge, challenge)
	svc := user.NewService(nil, nil, r.orgs, nil, nil, nil, nil, user.Config{FrontendURL: "https://main.example"})
	router := api.New(svc, nil, r.service, api.Config{FrontendURL: "https://main.example"}).Router()
	for _, tc := range []struct{ pares, outcome string }{{"", "error"}, {"pares", "success"}} {
		r.cards.Require3DS = false
		req := httptest.NewRequest("POST", answer.TermURL,
			strings.NewReader(url.Values{"MD": {answer.MD}, "PaRes": {tc.pares}}.Encode()))
		req.Host = "evil.example"
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 303 || rec.Header().Get("Location") != "https://team.example/billing?payment="+tc.outcome {
			t.Fatalf("3DS redirect %s: %d %v", tc.outcome, rec.Code, rec.Header())
		}
	}
	for _, query := range []string{"", "?return_token=forged", "?return_token=first&return_token=second"} {
		req := httptest.NewRequest("POST", "/api/v1/billing/3ds/"+charge.ID+query,
			strings.NewReader(url.Values{"MD": {answer.MD}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 303 || !strings.HasPrefix(rec.Header().Get("Location"), "https://main.example/billing?") {
			t.Fatalf("untrusted callback reveals organization after completion: %d %v", rec.Code, rec.Header())
		}
	}
	rec := brandingRequest(router, "POST", "/api/v1/billing/3ds/invalid", "evil.example", "", "", "")
	if rec.Code != 303 || rec.Header().Get("Location") != "https://main.example/billing?payment=error" {
		t.Fatalf("unknown 3DS charge: %d %v", rec.Code, rec.Header())
	}
}

func TestBrandingThreeDSReturnTokenIsBoundToAttempt(t *testing.T) {
	svc := billing.NewService(nil, nil, nil, nil, nil, nil, nil, billing.Config{
		ThreeDSURL: "https://api.example/api/v1/billing/3ds", ThreeDSReturnSecret: testSecret,
	})
	id := storage.NewID()
	response := svc.ThreeDSResponse(&billing.CardCharge{ID: id}, &cardpay.Challenge{})
	callback, err := url.Parse(response.TermURL)
	if err != nil {
		t.Fatal(err)
	}
	token := callback.Query().Get("return_token")
	if len(token) != 43 || strings.Contains(token, id) {
		t.Fatalf("invalid return token format: %q", token)
	}
	for _, tc := range []struct{ id, token string }{
		{id, ""}, {id, "forged"}, {storage.NewID(), token}, {id, token + "x"},
	} {
		if _, err := svc.ThreeDSOrganization(context.Background(), tc.id, tc.token); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("untrusted return token accessed payment storage: %v", err)
		}
	}
	withoutSecret := billing.NewService(nil, nil, nil, nil, nil, nil, nil, billing.Config{})
	if _, err := withoutSecret.ThreeDSOrganization(context.Background(), id, token); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("missing secret trusts return token: %v", err)
	}
}

func TestBrandingDefaultAndReservedPanelDomain(t *testing.T) {
	r := newRig(t, 5)
	setTestBranding(t, r.db, r.org.ID, bson.M{"name": "Other", "domain": "main.example"})
	svc := user.NewService(nil, nil, r.orgs, nil, nil, nil, nil, user.Config{FrontendURL: "https://main.example"})
	brand, custom, err := svc.BrandingByDomain(context.Background(), "main.example")
	if err != nil || custom || brand.Name != "Contact" || brand.PanelURL != "https://main.example" {
		t.Fatalf("primary panel changed by an organization: %+v %t %v", brand, custom, err)
	}
	router := api.New(svc, nil, nil, api.Config{}).Router()
	rec := brandingRequest(router, "GET", "/api/v1/branding", "main.example", "", "", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Fatalf("primary panel received default or tenant branding: %d %s", rec.Code, rec.Body.String())
	}
	if got := svc.BrandingFor(&organization.Organization{Status: organization.StatusSuspended, Branding: &organization.Branding{Name: "Other"}}); got.Name != "Contact" {
		t.Fatalf("suspended organization branded: %+v", got)
	}
}

func TestBrandingRateLimitDoesNotRevokeCORS(t *testing.T) {
	r := newPaywallRig(t)
	r.signUp(t, "limit-brand@acme.com")
	setTestBranding(t, r.db, r.orgID, bson.M{"name": "Alpha", "domain": "team.example"})
	router := api.New(r.service, server.NewService(nil), r.billing, api.Config{
		AllowedOrigins: []string{"https://main.example"}, RateLimitEnabled: true,
	}).Router()
	limited := false
	for range 75 {
		rec := brandingRequest(router, "GET", "/api/v1/branding", "api.example", "https://team.example", "", "")
		if rec.Code == 429 {
			limited = true
			if rec.Header().Get("Retry-After") == "" {
				t.Fatal("branding limit has no Retry-After")
			}
		} else if rec.Code != 200 {
			t.Fatalf("branding response: %d %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "https://team.example" {
			t.Fatal("branding limiter revoked CORS instead of a readable response")
		}
	}
	if !limited {
		t.Fatal("public branding endpoint is not rate limited")
	}
	for range 135 {
		rec := brandingRequest(router, "GET", "/api/v1/me", "api.example", "https://team.example", "", "")
		if rec.Code != 401 || rec.Header().Get("Access-Control-Allow-Origin") != "https://team.example" {
			t.Fatalf("customer CORS changed after a request burst: %d %v", rec.Code, rec.Header())
		}
	}
}

func TestBrandingDatabaseFailureIsNotDefaultAndStopsCrossOriginActions(t *testing.T) {
	r := newPaywallRig(t)
	router := api.New(r.service, server.NewService(nil), r.billing, api.Config{
		AllowedOrigins: []string{"https://main.example"},
	}).Router()
	if err := r.db.Client().Disconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	rec := brandingRequest(router, "GET", "/api/v1/branding", "team.example", "", "", "")
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "Contact") {
		t.Fatalf("database failure hidden by fallback: %d %s", rec.Code, rec.Body.String())
	}
	rec = brandingRequest(router, "POST", "/api/v1/auth/register", "api.example", "https://team.example", "", "{")
	if rec.Code != 500 {
		t.Fatalf("failed CORS lookup reached action validation: %d %s", rec.Code, rec.Body.String())
	}
}

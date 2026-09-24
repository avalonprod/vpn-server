package tests

import (
	"context"
	"html"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/user"
)

func TestConnectPageBrandingEscapesHTML(t *testing.T) {
	name := `</title><script>alert("brand")</script> & Компания`
	logo := `https://cdn.example/logo.svg?q="><svg/onload=alert(1)>&size=32`
	if !(&organization.Branding{Name: name, LogoURL: logo}).Valid() {
		t.Fatal("проверка должна использовать допустимые значения брендинга")
	}
	page, err := user.RenderConnectPage(user.ConnectPageData{
		SubscriptionURL: "https://sub.example/s/token",
		Branding:        user.BrandingResponse{Name: name, LogoURL: logo},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<title>Подключение к VPN — " + html.EscapeString(name) + "</title>",
		`<span class="logo-name">` + html.EscapeString(name) + "</span>",
		`<footer>© <span id="year"></span> ` + html.EscapeString(name) + "</footer>",
		`src="` + html.EscapeString(logo) + `" alt="" referrerpolicy="no-referrer"`,
		"--bg: #ffffff;",
		"--muted: #0a0a0ab3;",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("нет безопасно отрисованного значения %q", want)
		}
	}
	for _, forbidden := range []string{name, logo, "<svg/onload", "Contact Business"} {
		if strings.Contains(page, forbidden) {
			t.Errorf("в HTML попало неэкранированное значение или стандартный бренд: %q", forbidden)
		}
	}
	baseline, err := user.RenderConnectPage(user.ConnectPageData{SubscriptionURL: "https://sub.example/s/token"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"<script>", "</script>", "</title>", "</style>"} {
		if got, want := strings.Count(page, tag), strings.Count(baseline, tag); got != want {
			t.Errorf("брендинг изменил границы %s: %d вместо %d", tag, got, want)
		}
	}
}

func TestConnectPageInvalidBrandingKeepsDefaultAppearance(t *testing.T) {
	for _, tc := range []struct {
		name  string
		brand user.BrandingResponse
	}{
		{"missing", user.BrandingResponse{}},
		{"invalid_name", user.BrandingResponse{Name: "Aurora\nVPN"}},
		{"invalid_logo", user.BrandingResponse{Name: "Aurora VPN", LogoURL: "javascript:alert(1)"}},
		{"invalid_color", user.BrandingResponse{Name: "Aurora VPN", Theme: user.BrandThemeResponse{Primary: "</style><script>alert(1)</script>"}}},
		{"short_color", user.BrandingResponse{Name: "Aurora VPN", Theme: user.BrandThemeResponse{Text: "#abc"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := user.RenderConnectPage(user.ConnectPageData{Branding: tc.brand})
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{
				"<title>Подключение к VPN — Contact Business</title>",
				`<span class="logo-name">Contact</span>`,
				"@media (prefers-color-scheme: dark)",
				"--bg: #0a0a0a;",
			} {
				if !strings.Contains(page, want) {
					t.Errorf("нет стандартного оформления %q", want)
				}
			}
			if strings.Contains(page, "color-scheme: normal") || strings.Contains(page, "Aurora") || strings.Contains(page, "alert(1)") || strings.Contains(page, "<img ") {
				t.Fatal("невалидное оформление не заменилось на стандартное")
			}
		})
	}
}

func newConnectBrandingRig(t *testing.T) (*rig, *user.User, http.Handler) {
	t.Helper()
	r := newRig(t, 5)
	member := r.addUser(t, "connect-brand@acme.com")
	member.SubToken = "connect-brand-token"
	if err := r.users.Update(context.Background(), member.ID, bson.M{"sub_token": member.SubToken}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.reconciler.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc := user.NewService(r.users, nil, r.orgs, nil, r.provider, nil, nil, user.Config{
		FrontendURL: "https://main.example", SubscriptionURL: "https://sub.example",
	})
	return r, member, api.New(svc, nil, nil, api.Config{}).Router()
}

func TestConnectPageUsesTokenBrandingAndKeepsSubscriptionLink(t *testing.T) {
	r, member, router := newConnectBrandingRig(t)
	foreign := &organization.Organization{
		ID: "507f1f77bcf86cd799439011", OwnerID: "507f1f77bcf86cd799439012",
		Name: "Чужая организация", Slug: "foreign", Status: organization.StatusActive,
		Branding: &organization.Branding{Name: "Foreign Brand", Domain: "foreign.example"},
	}
	if err := r.orgs.Create(context.Background(), foreign); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		brand any
		want  string
	}{
		{"default", nil, "Contact Business"},
		{"custom", bson.M{
			"name": "Aurora VPN", "domain": "aurora.example", "logo_url": "https://cdn.example/aurora.svg",
			"theme": bson.M{
				"primary": "#22D3EE", "primary_foreground": "#083344", "background": "#0B1220",
				"surface": "#111C30", "text": "#E2E8F0",
			},
		}, "Aurora VPN"},
		{"invalid", bson.M{"name": "Aurora VPN", "theme": bson.M{"primary": "</style><script>alert(1)</script>"}}, "Contact Business"},
		{"malformed", "Aurora VPN", "Contact Business"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setTestBranding(t, r.db, r.org.ID, tc.brand)
			rec := brandingRequest(router, "GET", "/connect/"+member.SubToken+"?domain=foreign.example", "foreign.example", "https://foreign.example", "", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("страница подключения: %d %s", rec.Code, rec.Body.String())
			}
			page := rec.Body.String()
			for _, want := range []string{
				"<title>Подключение к VPN — " + tc.want + "</title>",
				"var SUBSCRIPTION_URL = 'https://sub.example/s/" + member.SubToken + "'",
				`id="qr"`, "qr.addData(SUBSCRIPTION_URL)", "navigator.clipboard.writeText(SUBSCRIPTION_URL)",
			} {
				if !strings.Contains(page, want) {
					t.Errorf("страница потеряла %q", want)
				}
			}
			if strings.Contains(page, "Foreign Brand") || strings.Contains(page, "foreign.example") || strings.Contains(page, "alert(1)") {
				t.Fatal("оформление подменено доменом запроса или невалидным документом")
			}
			for header, want := range map[string]string{
				"Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store",
				"Referrer-Policy": "no-referrer", "X-Robots-Tag": "noindex, nofollow",
			} {
				if got := rec.Header().Get(header); got != want {
					t.Errorf("%s = %q, ожидалось %q", header, got, want)
				}
			}
			if tc.name == "custom" {
				for _, want := range []string{
					"--bg: #0B1220;", "--surface: #111C30;", "--fg: #E2E8F0;",
					"--primary: #22D3EE;", "--primary-fg: #083344;",
					`src="https://cdn.example/aurora.svg"`, `referrerpolicy="no-referrer"`,
				} {
					if !strings.Contains(page, want) {
						t.Errorf("не применилось оформление %q", want)
					}
				}
				if strings.Contains(page, "Contact Business") || strings.Contains(page, `class="badge-business"`) {
					t.Fatal("страница организации содержит стандартный бренд")
				}
			}
		})
	}
}

func TestConnectPageBrandingDoesNotBypassAccess(t *testing.T) {
	for _, state := range []string{"unknown_token", "suspended", "removed", "expired", "closed", "unprovisioned"} {
		t.Run(state, func(t *testing.T) {
			r, member, router := newConnectBrandingRig(t)
			setTestBranding(t, r.db, r.org.ID, bson.M{"name": "Aurora VPN", "domain": "aurora.example"})
			ctx := context.Background()
			want := http.StatusForbidden
			var err error
			switch state {
			case "unknown_token":
				member.SubToken = "unknown"
				want = http.StatusNotFound
			case "suspended", "removed":
				err = r.users.Update(ctx, member.ID, bson.M{"status": state}, time.Now())
			case "expired":
				err = r.orgs.SetEntitlement(ctx, r.org.ID, 5, time.Now().Add(-time.Hour), time.Now())
			case "closed":
				id, _ := bson.ObjectIDFromHex(r.org.ID)
				_, err = r.db.Collection("organizations").UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"status": state}})
			case "unprovisioned":
				err = r.users.Update(ctx, member.ID, bson.M{"rw_uuid": "", "rw_short_uuid": ""}, time.Now())
				want = http.StatusServiceUnavailable
			}
			if err != nil {
				t.Fatal(err)
			}
			rec := brandingRequest(router, "GET", "/connect/"+member.SubToken, "aurora.example", "https://aurora.example", "", "")
			if rec.Code != want || strings.Contains(rec.Body.String(), "Aurora VPN") || strings.Contains(rec.Body.String(), "https://sub.example/s/") {
				t.Fatalf("брендинг обошёл проверку доступа: %d %s, ожидалось %d", rec.Code, rec.Body.String(), want)
			}
		})
	}
}

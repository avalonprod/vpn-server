package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
)

func TestBrandingDomainValidation(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"panel.acme.example", "panel.acme.example"},
		{"PANEL.Acme.Example", "panel.acme.example"},
		{"xn--e1afmkfd.xn--p1ai", "xn--e1afmkfd.xn--p1ai"},
		{"", ""},
		{"localhost", ""},
		{"panel.localhost", ""},
		{"127.0.0.1", ""},
		{"127.1", ""},
		{"[::1]", ""},
		{"https://panel.acme.example", ""},
		{"panel.acme.example:443", ""},
		{"panel.acme.example.", ""},
		{"panel.acme.example/path", ""},
		{"panel.acme.example@attacker.example", ""},
		{"*.acme.example", ""},
		{"panel..acme.example", ""},
		{"-panel.acme.example", ""},
		{"panel-.acme.example", ""},
		{"panel_acme.example", ""},
		{"пример.рф", ""},
		{"panel.\u212aacme.example", ""},
		{" panel.acme.example", ""},
		{"panel.acme.example\r\n", ""},
		{"panel.123", ""},
		{strings.Repeat("a", 64) + ".example", ""},
		{strings.Repeat(strings.Repeat("a", 63)+".", 4) + "example", ""},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			got, ok := organization.CanonicalBrandingDomain(tc.input)
			if got != tc.want || ok != (tc.want != "") {
				t.Fatalf("domain %q: got %q, %v; want %q", tc.input, got, ok, tc.want)
			}
		})
	}
}

func TestBrandingValidationRejectsUnsafeValues(t *testing.T) {
	cases := []struct {
		name string
		edit func(*organization.Branding)
	}{
		{"пустое имя", func(b *organization.Branding) { b.Name = " " }},
		{"слишком длинное имя", func(b *organization.Branding) { b.Name = strings.Repeat("я", 101) }},
		{"управляющий символ", func(b *organization.Branding) { b.Name = "Acme\r\nInjected: true" }},
		{"переключение направления", func(b *organization.Branding) { b.Name = "Acme\u202e" }},
		{"невидимый символ", func(b *organization.Branding) { b.Name = "Acme\u200b" }},
		{"разделитель строк", func(b *organization.Branding) { b.Name = "Acme\u2028VPN" }},
		{"неверный UTF-8", func(b *organization.Branding) { b.Name = string([]byte{0xff}) }},
		{"произвольный HTML как цвет", func(b *organization.Branding) { b.Theme.Primary = "</style><script>" }},
		{"короткий цвет", func(b *organization.Branding) { b.Theme.Background = "#fff" }},
		{"CSS вместо цвета", func(b *organization.Branding) { b.Theme.Text = "red" }},
		{"неверный цвет текста кнопки", func(b *organization.Branding) { b.Theme.PrimaryForeground = "#gggggg" }},
		{"неверный цвет поверхности", func(b *organization.Branding) { b.Theme.Surface = "#ffffffff" }},
		{"http logo", func(b *organization.Branding) { b.LogoURL = "http://cdn.example/logo.png" }},
		{"data logo", func(b *organization.Branding) { b.LogoURL = "data:image/svg+xml,<svg/>" }},
		{"javascript logo", func(b *organization.Branding) { b.LogoURL = "javascript:alert(1)" }},
		{"relative logo", func(b *organization.Branding) { b.LogoURL = "//cdn.example/logo.png" }},
		{"userinfo logo", func(b *organization.Branding) { b.LogoURL = "https://user:pass@cdn.example/logo.png" }},
		{"empty logo host", func(b *organization.Branding) { b.LogoURL = "https:///logo.png" }},
		{"invalid logo host", func(b *organization.Branding) { b.LogoURL = "https://cdn..example/logo.png" }},
		{"invalid logo port", func(b *organization.Branding) { b.LogoURL = "https://cdn.example:99999/logo.png" }},
		{"empty logo port", func(b *organization.Branding) { b.LogoURL = "https://cdn.example:/logo.png" }},
		{"zero logo port", func(b *organization.Branding) { b.LogoURL = "https://cdn.example:0/logo.png" }},
		{"non-numeric logo port", func(b *organization.Branding) { b.LogoURL = "https://cdn.example:https/logo.png" }},
		{"invalid logo IPv6", func(b *organization.Branding) { b.LogoURL = "https://[not-ipv6]/logo.png" }},
		{"bracketed logo domain", func(b *organization.Branding) { b.LogoURL = "https://[cdn.example]/logo.png" }},
		{"long logo", func(b *organization.Branding) { b.LogoURL = "https://cdn.example/" + strings.Repeat("a", 2048) }},
		{"неверный домен", func(b *organization.Branding) { b.Domain = "https://panel.acme.example" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			brand := &organization.Branding{Name: "Acme VPN"}
			tc.edit(brand)
			if brand.Valid() || len(brand.Problems()) == 0 {
				t.Fatalf("unsafe brand accepted: %+v", brand)
			}
		})
	}
}

func TestBrandingOptionalFieldsAndPrivateStorage(t *testing.T) {
	var absent *organization.Branding
	if absent.Valid() || len(absent.Problems()) != 0 {
		t.Fatal("отсутствие брендинга должно оставаться безопасным штатным состоянием")
	}
	brand := &organization.Branding{Name: strings.Repeat("я", 100)}
	if !brand.Valid() {
		t.Fatalf("достаточно корректного имени без домена и темы: %v", brand.Problems())
	}
	brand = &organization.Branding{
		Name:    "Acme VPN",
		Domain:  "PANEL.Acme.Example",
		LogoURL: "https://cdn.example/logo.svg?version=1",
		Theme: organization.BrandTheme{
			Primary: "#aAbBcC", PrimaryForeground: "#FFFFFF", Background: "#ffffff",
			Surface: "#eeeeee", Text: "#111111",
		},
	}
	if !brand.Valid() {
		t.Fatalf("корректный брендинг отклонён: %v", brand.Problems())
	}
	body, err := json.Marshal(organization.Organization{ID: "test", Name: "Company", Branding: brand})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "branding") || strings.Contains(string(body), "Acme VPN") ||
		strings.Contains(string(body), "cdn.example") {
		t.Fatalf("внутренний branding утёк в обычный ответ организации: %s", body)
	}
}

func createBrandingOrganization(t *testing.T, store *organization.Store, slug string,
	brand *organization.Branding) *organization.Organization {
	t.Helper()
	now := time.Now().UTC()
	org := &organization.Organization{
		ID: storage.NewID(), Name: "Company " + slug, Slug: slug, OwnerID: storage.NewID(),
		Status: organization.StatusActive, TeamSize: 5, SeatsLimit: 5, SeatsUsed: 1,
		Branding: brand, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.Create(context.Background(), org); err != nil {
		t.Fatalf("create %s: %v", slug, err)
	}
	return org
}

func TestBrandingStoreKeepsOldOrganizationsAndUsesOptionalField(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := organization.NewStore(db)
	if err := store.EnsureIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		org := createBrandingOrganization(t, store, fmt.Sprintf("default-%d", i), nil)
		read, err := store.GetByID(ctx, org.ID)
		if err != nil || read.Branding != nil {
			t.Fatalf("organization without branding: %+v, %v", read, err)
		}
		id, _ := bson.ObjectIDFromHex(org.ID)
		var raw bson.Raw
		if err := db.Collection("organizations").FindOne(ctx, bson.M{"_id": id}).Decode(&raw); err != nil {
			t.Fatal(err)
		}
		if _, err := raw.LookupErr("branding"); err == nil {
			t.Fatalf("не заданный брендинг не должен записываться: %s", raw)
		}
	}
	for i := range 2 {
		org := createBrandingOrganization(t, store, fmt.Sprintf("brand-%d", i),
			&organization.Branding{Name: "Acme VPN"})
		read, err := store.GetByID(ctx, org.ID)
		if err != nil || !read.Branding.Valid() || read.Branding.Domain != "" {
			t.Fatalf("branding without domain: %+v, %v", read, err)
		}
	}
}

func TestBrandingDomainIndexUpgradesOldSchemaAndRejectsCaseDuplicates(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	col := db.Collection("organizations")
	if _, err := col.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "slug", Value: 1}}, Options: options.Index().SetUnique(true),
	}); err != nil {
		t.Fatal(err)
	}
	store := organization.NewStore(db)
	first := createBrandingOrganization(t, store, "old-first", nil)
	second := createBrandingOrganization(t, store, "old-second", nil)
	for range 2 {
		if err := store.EnsureIndexes(ctx); err != nil {
			t.Fatalf("повторный старт с прежним slug-индексом: %v", err)
		}
	}
	firstID, _ := bson.ObjectIDFromHex(first.ID)
	secondID, _ := bson.ObjectIDFromHex(second.ID)
	if _, err := col.UpdateOne(ctx, bson.M{"_id": firstID}, bson.M{"$set": bson.M{
		"branding": bson.M{"name": "Acme VPN", "domain": "PANEL.Acme.Example"},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := col.UpdateOne(ctx, bson.M{"_id": secondID}, bson.M{"$set": bson.M{
		"branding": bson.M{"name": "Other VPN", "domain": "panel.acme.example"},
	}}); !mongo.IsDuplicateKeyError(err) {
		t.Fatalf("один домен в разном регистре занят двумя организациями: %v", err)
	}
	for _, domain := range []string{"panel.acme.example", "PANEL.Acme.Example"} {
		found, err := store.GetByBrandingDomain(ctx, domain)
		if err != nil || found.ID != first.ID || found.Branding.Domain != "panel.acme.example" {
			t.Fatalf("case-insensitive lookup %q: %+v, %v", domain, found, err)
		}
	}
	if err := store.EnsureIndexes(ctx); err != nil {
		t.Fatalf("старт с заполненным брендингом: %v", err)
	}
}

func TestBrandingLookupRequiresActiveOrganizationButNotPaidAccess(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := organization.NewStore(db)
	if err := store.EnsureIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		status organization.Status
		found  bool
	}{
		{organization.StatusActive, true},
		{organization.StatusSuspended, false},
		{organization.StatusClosed, false},
		{organization.Status("ACTIVE"), false},
	}
	for i, tc := range cases {
		domain := fmt.Sprintf("panel-%d.acme.example", i)
		org := createBrandingOrganization(t, store, fmt.Sprintf("status-%d", i),
			&organization.Branding{Name: "Acme VPN", Domain: domain})
		id, _ := bson.ObjectIDFromHex(org.ID)
		if _, err := db.Collection("organizations").UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{
			"status": string(tc.status), "expires_at": time.Now().UTC().Add(-time.Hour),
		}}); err != nil {
			t.Fatal(err)
		}
		found, err := store.GetByBrandingDomain(ctx, domain)
		if tc.found {
			if err != nil || found.ID != org.ID {
				t.Fatalf("истечение подписки не должно убирать брендинг: %+v, %v", found, err)
			}
		} else if !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("статус %s не должен отдавать брендинг: %+v, %v", tc.status, found, err)
		}
	}
	if _, err := store.GetByBrandingDomain(ctx, "unknown.acme.example"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("unknown domain: %v", err)
	}
}

func TestMalformedBrandingDoesNotBreakOrganizationReads(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := organization.NewStore(db)
	if err := store.EnsureIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	cases := []any{
		"not an object", 42, bson.A{bson.M{"name": "Array"}},
		bson.M{"name": 42},
		bson.M{"name": "Acme", "domain": bson.A{"panel.acme.example"}},
		bson.M{"name": "Acme", "domain": "panel.\u212aacme.example"},
		bson.M{"name": "Acme", "theme": "dark"},
		bson.M{"name": "Acme", "theme": bson.M{"primary": 123}},
		bson.M{"name": "Acme", "logo_url": bson.M{"url": "https://cdn.example/logo.png"}},
		bson.M{"name": "Acme\nVPN"},
		bson.M{"name": "Acme", "theme": bson.M{"text": "expression(alert(1))"}},
		bson.M{"name": "Acme", "logo_url": "javascript:alert(1)"},
	}
	for i, rawBrand := range cases {
		org := createBrandingOrganization(t, store, fmt.Sprintf("malformed-%d", i), nil)
		id, _ := bson.ObjectIDFromHex(org.ID)
		if _, err := db.Collection("organizations").UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{
			"branding": rawBrand,
		}}); err != nil {
			t.Fatal(err)
		}
		read, err := store.GetByID(ctx, org.ID)
		if err != nil {
			t.Fatalf("неверный branding %d ломает чтение организации: %v", i, err)
		}
		if read.ID != org.ID || read.Name != org.Name || read.SeatsLimit != org.SeatsLimit {
			t.Fatalf("неверный branding %d изменил организацию: %+v", i, read)
		}
		if read.Branding == nil || read.Branding.Valid() || len(read.Branding.Problems()) == 0 {
			t.Fatalf("неверный branding %d не виден в диагностике: %+v", i, read.Branding)
		}
	}
	if _, err := store.GetByBrandingDomain(ctx, "panel.kacme.example"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Unicode-символ в документе не должен становиться разрешённым ASCII-доменом: %v", err)
	}
	org := createBrandingOrganization(t, store, "invalid-lookup", nil)
	id, _ := bson.ObjectIDFromHex(org.ID)
	if _, err := db.Collection("organizations").UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{
		"branding": bson.M{"domain": "broken.acme.example", "name": "Acme", "theme": bson.M{"primary": "bad"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if found, err := store.GetByBrandingDomain(ctx, "broken.acme.example"); err != nil || found.ID != org.ID || found.Branding.Valid() {
		t.Fatalf("ошибка темы не должна терять доверенный домен: %+v %v", found, err)
	}
}

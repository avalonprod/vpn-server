package organization

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type Branding struct {
	Domain  string
	Name    string
	LogoURL string
	Theme   BrandTheme

	problems []string
}

type BrandTheme struct {
	Primary           string
	PrimaryForeground string
	Background        string
	Surface           string
	Text              string
}

func (b *Branding) Valid() bool {
	return b != nil && len(b.Problems()) == 0
}

func (b *Branding) Problems() []string {
	if b == nil {
		return nil
	}
	problems := append([]string(nil), b.problems...)
	if strings.TrimSpace(b.Name) == "" || !utf8.ValidString(b.Name) ||
		utf8.RuneCountInString(b.Name) > 100 || unsafeBrandText(b.Name) {
		problems = append(problems, "branding.name must contain 1 to 100 characters without control or format characters")
	}
	if b.Domain != "" {
		if _, ok := CanonicalBrandingDomain(b.Domain); !ok {
			problems = append(problems, "branding.domain must be a DNS hostname without a scheme, port or trailing dot")
		}
	}
	if b.LogoURL != "" && !validBrandLogo(b.LogoURL) {
		problems = append(problems, "branding.logo_url must be an absolute HTTPS URL without credentials, at most 2048 bytes")
	}
	colors := []struct {
		name  string
		value string
	}{
		{"primary", b.Theme.Primary},
		{"primary_foreground", b.Theme.PrimaryForeground},
		{"background", b.Theme.Background},
		{"surface", b.Theme.Surface},
		{"text", b.Theme.Text},
	}
	for _, color := range colors {
		if color.value != "" && !validBrandColor(color.value) {
			problems = append(problems, "branding.theme."+color.name+" must be a #RRGGBB color")
		}
	}
	return problems
}

func CanonicalBrandingDomain(host string) (string, bool) {
	if host == "" || len(host) > 253 {
		return "", false
	}
	for _, char := range host {
		if char > unicode.MaxASCII {
			return "", false
		}
	}
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host) != nil {
		return "", false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for _, char := range label {
			if char != '-' && (char < 'a' || char > 'z') && (char < '0' || char > '9') {
				return "", false
			}
		}
	}
	if !strings.ContainsAny(labels[len(labels)-1], "abcdefghijklmnopqrstuvwxyz") {
		return "", false
	}
	return host, true
}

func unsafeBrandText(value string) bool {
	for _, char := range value {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) || char == '\u2028' || char == '\u2029' {
			return true
		}
	}
	return false
}

func validBrandLogo(raw string) bool {
	if len(raw) > 2048 || !utf8.ValidString(raw) || unsafeBrandText(raw) {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.Opaque != "" || strings.HasSuffix(parsed.Host, ":") {
		return false
	}
	if port := parsed.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return false
		}
	}
	host := parsed.Hostname()
	if net.ParseIP(host) != nil {
		return !strings.HasPrefix(parsed.Host, "[") || strings.Contains(host, ":")
	}
	if strings.HasPrefix(parsed.Host, "[") {
		return false
	}
	_, ok := CanonicalBrandingDomain(host)
	return ok
}

func validBrandColor(value string) bool {
	if len(value) != 7 || value[0] != '#' {
		return false
	}
	for _, char := range value[1:] {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') && (char < 'A' || char > 'F') {
			return false
		}
	}
	return true
}

type brandingDoc struct {
	Domain  string           `bson:"domain,omitempty"`
	Name    string           `bson:"name"`
	LogoURL string           `bson:"logo_url,omitempty"`
	Theme   brandingThemeDoc `bson:"theme,omitempty"`
}

type brandingThemeDoc struct {
	Primary           string `bson:"primary,omitempty"`
	PrimaryForeground string `bson:"primary_foreground,omitempty"`
	Background        string `bson:"background,omitempty"`
	Surface           string `bson:"surface,omitempty"`
	Text              string `bson:"text,omitempty"`
}

func brandingRawOf(b *Branding) (bson.RawValue, error) {
	if b == nil {
		return bson.RawValue{}, nil
	}
	if problems := b.Problems(); len(problems) > 0 {
		return bson.RawValue{}, fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	t, data, err := bson.MarshalValue(brandingDoc{
		Domain:  strings.ToLower(b.Domain),
		Name:    b.Name,
		LogoURL: b.LogoURL,
		Theme: brandingThemeDoc{
			Primary:           b.Theme.Primary,
			PrimaryForeground: b.Theme.PrimaryForeground,
			Background:        b.Theme.Background,
			Surface:           b.Theme.Surface,
			Text:              b.Theme.Text,
		},
	})
	return bson.RawValue{Type: t, Value: data}, err
}

func brandingFrom(value bson.RawValue) *Branding {
	if value.Type == 0 || value.Type == bson.TypeNull {
		return nil
	}
	b := &Branding{}
	raw, ok := value.DocumentOK()
	if !ok {
		b.problems = append(b.problems, "branding must be an object")
		return b
	}
	b.Domain = brandString(raw, "domain", "branding", &b.problems)
	if canonical, ok := CanonicalBrandingDomain(b.Domain); ok {
		b.Domain = canonical
	}
	b.Name = brandString(raw, "name", "branding", &b.problems)
	b.LogoURL = brandString(raw, "logo_url", "branding", &b.problems)
	theme, err := raw.LookupErr("theme")
	if err != nil {
		return b
	}
	colors, ok := theme.DocumentOK()
	if !ok {
		b.problems = append(b.problems, "branding.theme must be an object")
		return b
	}
	b.Theme = BrandTheme{
		Primary:           brandString(colors, "primary", "branding.theme", &b.problems),
		PrimaryForeground: brandString(colors, "primary_foreground", "branding.theme", &b.problems),
		Background:        brandString(colors, "background", "branding.theme", &b.problems),
		Surface:           brandString(colors, "surface", "branding.theme", &b.problems),
		Text:              brandString(colors, "text", "branding.theme", &b.problems),
	}
	return b
}

func brandString(raw bson.Raw, key, prefix string, problems *[]string) string {
	value, err := raw.LookupErr(key)
	if err != nil {
		return ""
	}
	text, ok := value.StringValueOK()
	if !ok {
		*problems = append(*problems, prefix+"."+key+" must be a string")
	}
	return text
}

func brandingDomainCollation() *options.Collation {
	return &options.Collation{Locale: "en", Strength: 2}
}

func (s *Store) GetByBrandingDomain(ctx context.Context, domain string) (*Organization, error) {
	domain, ok := CanonicalBrandingDomain(domain)
	if !ok {
		return nil, storage.ErrNotFound
	}
	var d doc
	err := s.col.FindOne(ctx, bson.M{
		"branding.domain": bson.M{"$eq": domain, "$type": "string"},
		"status":          string(StatusActive),
	}, options.FindOne().SetCollation(brandingDomainCollation())).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "get organization by branding domain")
	}
	org := d.toModel()
	if org.Status != StatusActive || org.Branding == nil || org.Branding.Domain != domain {
		return nil, storage.ErrNotFound
	}
	if canonical, ok := CanonicalBrandingDomain(org.Branding.Domain); !ok || canonical != domain {
		return nil, storage.ErrNotFound
	}
	return org, nil
}

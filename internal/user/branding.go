package user

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
)

type BrandingResponse struct {
	Name     string             `json:"name"`
	LogoURL  string             `json:"logo_url"`
	Theme    BrandThemeResponse `json:"theme"`
	PanelURL string             `json:"panel_url"`
}

type BrandThemeResponse struct {
	Primary           string `json:"primary"`
	PrimaryForeground string `json:"primary_foreground"`
	Background        string `json:"background"`
	Surface           string `json:"surface"`
	Text              string `json:"text"`
}

func (s *Service) DefaultBranding() BrandingResponse {
	result := defaultBranding()
	result.PanelURL = strings.TrimRight(s.cfg.FrontendURL, "/")
	return result
}

func defaultBranding() BrandingResponse {
	return BrandingResponse{
		Name: "Contact",
		Theme: BrandThemeResponse{
			Primary:           "#171717",
			PrimaryForeground: "#fafafa",
			Background:        "#ffffff",
			Surface:           "#ffffff",
			Text:              "#0a0a0a",
		},
	}
}

func (s *Service) BrandingFor(org *organization.Organization) BrandingResponse {
	result := s.DefaultBranding()
	if org == nil || org.Status != organization.StatusActive || org.Branding == nil {
		return result
	}
	return resolveBranding(org.Branding, result)
}

func (s *Service) ConfiguredBrandingFor(org *organization.Organization) *BrandingResponse {
	if org == nil || org.Branding == nil {
		return nil
	}
	brand := s.BrandingFor(org)
	return &brand
}

func resolveBranding(b *organization.Branding, result BrandingResponse) BrandingResponse {
	if domain, ok := organization.CanonicalBrandingDomain(b.Domain); ok {
		result.PanelURL = "https://" + domain
	}
	if !b.Valid() {
		return result
	}
	result.Name = strings.TrimSpace(b.Name)
	result.LogoURL = b.LogoURL
	for _, field := range []struct {
		value  string
		target *string
	}{
		{b.Theme.Primary, &result.Theme.Primary},
		{b.Theme.PrimaryForeground, &result.Theme.PrimaryForeground},
		{b.Theme.Background, &result.Theme.Background},
		{b.Theme.Surface, &result.Theme.Surface},
		{b.Theme.Text, &result.Theme.Text},
	} {
		if field.value != "" {
			*field.target = field.value
		}
	}
	return result
}

func (s *Service) BrandingByDomain(ctx context.Context, domain string) (BrandingResponse, bool, error) {
	domain, ok := organization.CanonicalBrandingDomain(domain)
	if !ok {
		return s.DefaultBranding(), false, nil
	}
	frontend, err := url.Parse(s.cfg.FrontendURL)
	if err == nil && strings.EqualFold(strings.TrimSuffix(frontend.Hostname(), "."), domain) {
		return s.DefaultBranding(), false, nil
	}
	org, err := s.organizations.GetByBrandingDomain(ctx, domain)
	if errors.Is(err, storage.ErrNotFound) {
		return s.DefaultBranding(), false, nil
	}
	if err != nil {
		return BrandingResponse{}, false, err
	}
	return s.BrandingFor(org), true, nil
}

func (s *Service) PanelURL(ctx context.Context, organizationID string) (string, error) {
	org, err := s.organizations.GetByID(ctx, organizationID)
	if err != nil {
		return "", err
	}
	return s.BrandingFor(org).PanelURL, nil
}

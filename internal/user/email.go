package user

import (
	"bytes"
	"fmt"
	"html"
	"text/template"

	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/templates"
)

type ActivationEmailData struct {
	Name             string
	OrganizationName string
	Code             string
	ExpiresIn        string
	SupportEmail     string
}

var activationTemplate = template.Must(template.New("activation").Parse(templates.Activation))

func RenderActivationEmail(data ActivationEmailData) (string, error) {
	escaped := ActivationEmailData{
		Name:             html.EscapeString(data.Name),
		OrganizationName: html.EscapeString(data.OrganizationName),
		Code:             html.EscapeString(data.Code),
		ExpiresIn:        html.EscapeString(data.ExpiresIn),
		SupportEmail:     html.EscapeString(data.SupportEmail),
	}

	var buf bytes.Buffer
	if err := activationTemplate.Execute(&buf, escaped); err != nil {
		return "", fmt.Errorf("service: render activation email: %w", err)
	}
	return buf.String(), nil
}

type InviteEmailData struct {
	InviterName      string
	OrganizationName string
	InviteURL        string
	ExpiresInHours   int
	SupportEmail     string
}

var inviteTemplate = template.Must(template.New("invite").Parse(templates.Invite))

func RenderInviteEmail(data InviteEmailData) (string, error) {
	escaped := InviteEmailData{
		InviterName:      html.EscapeString(data.InviterName),
		OrganizationName: html.EscapeString(data.OrganizationName),
		InviteURL:        html.EscapeString(data.InviteURL),
		ExpiresInHours:   data.ExpiresInHours,
		SupportEmail:     html.EscapeString(data.SupportEmail),
	}

	var buf bytes.Buffer
	if err := inviteTemplate.Execute(&buf, escaped); err != nil {
		return "", fmt.Errorf("admin: render invite email: %w", err)
	}
	return buf.String(), nil
}

type PasswordResetEmailData struct {
	Login        string
	ResetURL     string
	ExpiresIn    string
	SupportEmail string
}

var passwordResetTemplate = template.Must(template.New("password_reset").Parse(templates.PasswordReset))

func RenderPasswordResetEmail(data PasswordResetEmailData) (string, error) {
	escaped := PasswordResetEmailData{
		Login:        html.EscapeString(data.Login),
		ResetURL:     html.EscapeString(data.ResetURL),
		ExpiresIn:    html.EscapeString(data.ExpiresIn),
		SupportEmail: html.EscapeString(data.SupportEmail),
	}

	var buf bytes.Buffer
	if err := passwordResetTemplate.Execute(&buf, escaped); err != nil {
		return "", fmt.Errorf("user: render password reset email: %w", err)
	}
	return buf.String(), nil
}

type PasswordChangedEmailData struct {
	Name         string
	Login        string
	SupportEmail string
}

var passwordChangedTemplate = template.Must(template.New("password_changed").Parse(templates.PasswordChanged))

func RenderPasswordChangedEmail(data PasswordChangedEmailData) (string, error) {
	escaped := PasswordChangedEmailData{
		Name:         html.EscapeString(data.Name),
		Login:        html.EscapeString(data.Login),
		SupportEmail: html.EscapeString(data.SupportEmail),
	}

	var buf bytes.Buffer
	if err := passwordChangedTemplate.Execute(&buf, escaped); err != nil {
		return "", fmt.Errorf("admin: render password changed email: %w", err)
	}
	return buf.String(), nil
}

type ConnectPageData struct {
	SubscriptionURL string
	Branding        BrandingResponse
}

type connectPageView struct {
	SubscriptionURL string
	Branding        BrandingResponse
	CustomBranding  bool
}

var connectTemplate = template.Must(template.New("connect").Parse(templates.Connect))

func RenderConnectPage(data ConnectPageData) (string, error) {
	defaults := defaultBranding()
	brand := resolveBranding(&organization.Branding{
		Name:    data.Branding.Name,
		LogoURL: data.Branding.LogoURL,
		Theme:   organization.BrandTheme(data.Branding.Theme),
	}, defaults)
	custom := brand.Name != defaults.Name || brand.LogoURL != "" || brand.Theme != defaults.Theme
	brand.Name = html.EscapeString(brand.Name)
	brand.LogoURL = html.EscapeString(brand.LogoURL)

	var buf bytes.Buffer
	err := connectTemplate.Execute(&buf, connectPageView{
		SubscriptionURL: template.JSEscapeString(data.SubscriptionURL),
		Branding:        brand,
		CustomBranding:  custom,
	})
	if err != nil {
		return "", fmt.Errorf("service: render connect page: %w", err)
	}
	return buf.String(), nil
}

type SubscriptionEmailData struct {
	Name             string
	OrganizationName string
	ConnectURL       string
	SupportEmail     string
}

var subscriptionTemplate = template.Must(
	template.New("subscription").Parse(templates.Subscription))

func RenderSubscriptionEmail(data SubscriptionEmailData) (string, error) {
	escaped := SubscriptionEmailData{
		Name:             html.EscapeString(data.Name),
		OrganizationName: html.EscapeString(data.OrganizationName),
		ConnectURL:       html.EscapeString(data.ConnectURL),
		SupportEmail:     html.EscapeString(data.SupportEmail),
	}

	var buf bytes.Buffer
	if err := subscriptionTemplate.Execute(&buf, escaped); err != nil {
		return "", fmt.Errorf("user: render subscription email: %w", err)
	}
	return buf.String(), nil
}

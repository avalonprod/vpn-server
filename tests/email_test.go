package tests

import (
	"strings"
	"testing"

	"github.com/spaceszone/vpn-server/internal/service"
)

func TestRenderActivationEmail(t *testing.T) {
	body, err := service.RenderActivationEmail(service.ActivationEmailData{
		Name:             "Roman",
		OrganizationName: "Acme",
		ActivationURL:    "https://api.acme.com/api/v1/auth/verify?token=abc123",
		ExpiresInHours:   48,
		SupportEmail:     "support@acme.com",
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	for _, want := range []string{
		"Roman",
		"Acme",
		"https://api.acme.com/api/v1/auth/verify?token=abc123",
		"48",
		"support@acme.com",
		"Активировать аккаунт",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rendered email must contain %q", want)
		}
	}

	if strings.Contains(body, "{{") {
		t.Error("rendered email still contains template placeholders")
	}
	if !strings.Contains(body, "<!--[if mso]>") {
		t.Error("outlook conditional comments must survive rendering")
	}
}

func TestRenderActivationEmailEscapesInput(t *testing.T) {
	body, err := service.RenderActivationEmail(service.ActivationEmailData{
		Name:             `<script>alert(1)</script>`,
		OrganizationName: `Acme" onmouseover="evil()`,
		ActivationURL:    "https://api.acme.com/api/v1/auth/verify?token=abc",
		ExpiresInHours:   48,
		SupportEmail:     "support@acme.com",
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	if strings.Contains(body, "<script>") {
		t.Error("user input must be escaped")
	}
	if strings.Contains(body, `onmouseover="evil()`) {
		t.Error("attribute injection must be escaped")
	}
}

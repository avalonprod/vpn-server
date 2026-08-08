package tests

import (
	"strings"
	"testing"

	"github.com/spaceszone/vpn-server/internal/user"
)

func TestRenderActivationEmail(t *testing.T) {
	body, err := user.RenderActivationEmail(user.ActivationEmailData{
		Name:             "Roman",
		OrganizationName: "Acme",
		Code:             "418302",
		ExpiresIn:        "2 минуты",
		SupportEmail:     "support@acme.com",
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	for _, want := range []string{
		"Roman",
		"Acme",
		"418302",
		"2 минуты",
		"support@acme.com",
		"Код подтверждения",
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
	body, err := user.RenderActivationEmail(user.ActivationEmailData{
		Name:             `<script>alert(1)</script>`,
		OrganizationName: `Acme" onmouseover="evil()`,
		Code:             "418302",
		ExpiresIn:        "2 минуты",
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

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

func TestRenderConnectPage(t *testing.T) {
	page, err := user.RenderConnectPage(user.ConnectPageData{
		SubscriptionURL: "https://sub.acme.com/s/2f1a9c",
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	if !strings.Contains(page, `var SUBSCRIPTION_URL = 'https://sub.acme.com/s/2f1a9c'`) {
		t.Fatal("адрес подписки не подставился в страницу")
	}
	if strings.Contains(page, "DEMO-TOKEN") {
		t.Fatal("в странице осталась демонстрационная ссылка")
	}
	if strings.Contains(page, "{{") {
		t.Fatal("в странице остались плейсхолдеры шаблона")
	}
	for _, want := range []string{"qrcode", "Скопировать ссылку", "id=\"clients\""} {
		if !strings.Contains(page, want) {
			t.Fatalf("страница потеряла %q", want)
		}
	}
}

func TestConnectPageEscapesSubscriptionURL(t *testing.T) {
	clean, err := user.RenderConnectPage(user.ConnectPageData{SubscriptionURL: "https://x/s/ok"})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	scriptTags := strings.Count(clean, "</script>")

	t.Run("кавычка не закрывает строку", func(t *testing.T) {
		page, err := user.RenderConnectPage(user.ConnectPageData{
			SubscriptionURL: `https://x/s/a'); alert(1); //`,
		})
		if err != nil {
			t.Fatalf("render: %v", err)
		}

		if !strings.Contains(page, `a\'); alert(1)`) {
			t.Fatal("кавычка обязана быть экранирована")
		}
		if strings.Contains(page, `= 'https://x/s/a';`) {
			t.Fatal("строка оборвалась на подставленной кавычке")
		}
	})

	t.Run("тег не закрывает скрипт", func(t *testing.T) {
		page, err := user.RenderConnectPage(user.ConnectPageData{
			SubscriptionURL: `https://x/s/</script><script>alert(1)</script>`,
		})
		if err != nil {
			t.Fatalf("render: %v", err)
		}

		if got := strings.Count(page, "</script>"); got != scriptTags {
			t.Fatalf("закрывающих тегов %d вместо %d: значение вырвалось из скрипта", got, scriptTags)
		}
	})
}

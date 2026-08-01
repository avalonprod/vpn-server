package service

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
)

// Mailer отправляет письма. Реализация — pkg/mailer.
type Mailer interface {
	Send(ctx context.Context, to, subject, htmlBody string) error
}

type activationEmailData struct {
	OwnerName     string
	CompanyName   string
	Login         string
	Password      string
	ActivationURL string
}

var activationEmailTemplate = template.Must(template.New("activation").Parse(`
<!doctype html>
<html lang="ru">
<body style="margin:0;padding:0;background:#f4f5f7;font-family:-apple-system,Segoe UI,Roboto,Arial,sans-serif;color:#1a1a1a;">
  <table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#f4f5f7;padding:32px 16px;">
    <tr>
      <td align="center">
        <table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:520px;background:#ffffff;border-radius:12px;padding:32px;">
          <tr>
            <td>
              <h1 style="margin:0 0 16px;font-size:22px;">Здравствуйте, {{.OwnerName}}!</h1>
              <p style="margin:0 0 24px;font-size:15px;line-height:22px;color:#4a4a4a;">
                Аккаунт для команды <b>{{.CompanyName}}</b> создан. Ниже данные для входа
                в админ-панель — сохраните их.
              </p>

              <table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#f7f8fa;border-radius:8px;padding:16px;margin-bottom:24px;">
                <tr>
                  <td style="font-size:14px;line-height:24px;color:#1a1a1a;">
                    Логин: <b>{{.Login}}</b><br>
                    Пароль: <b>{{.Password}}</b>
                  </td>
                </tr>
              </table>

              <p style="margin:0 0 24px;font-size:15px;line-height:22px;color:#4a4a4a;">
                Чтобы подтвердить почту и активировать аккаунт, нажмите кнопку:
              </p>

              <table role="presentation" cellpadding="0" cellspacing="0" style="margin-bottom:24px;">
                <tr>
                  <td align="center" style="background:#2563eb;border-radius:8px;">
                    <a href="{{.ActivationURL}}"
                       style="display:inline-block;padding:14px 28px;font-size:15px;font-weight:600;color:#ffffff;text-decoration:none;">
                      Активировать аккаунт
                    </a>
                  </td>
                </tr>
              </table>

              <p style="margin:0;font-size:13px;line-height:20px;color:#8a8a8a;">
                Если кнопка не работает, откройте ссылку:<br>
                <a href="{{.ActivationURL}}" style="color:#2563eb;word-break:break-all;">{{.ActivationURL}}</a>
              </p>
            </td>
          </tr>
        </table>
      </td>
    </tr>
  </table>
</body>
</html>
`))

func renderActivationEmail(data activationEmailData) (string, error) {
	var buf bytes.Buffer
	if err := activationEmailTemplate.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("service: render activation email: %w", err)
	}
	return buf.String(), nil
}

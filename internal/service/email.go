package service

import (
	"bytes"
	"fmt"
	"html"
	"text/template"

	"github.com/spaceszone/vpn-server/templates"
)

type ActivationEmailData struct {
	Name             string
	OrganizationName string
	ActivationURL    string
	ExpiresInHours   int
	SupportEmail     string
}

var activationTemplate = template.Must(template.New("activation").Parse(templates.Activation))

func RenderActivationEmail(data ActivationEmailData) (string, error) {
	escaped := ActivationEmailData{
		Name:             html.EscapeString(data.Name),
		OrganizationName: html.EscapeString(data.OrganizationName),
		ActivationURL:    html.EscapeString(data.ActivationURL),
		ExpiresInHours:   data.ExpiresInHours,
		SupportEmail:     html.EscapeString(data.SupportEmail),
	}

	var buf bytes.Buffer
	if err := activationTemplate.Execute(&buf, escaped); err != nil {
		return "", fmt.Errorf("service: render activation email: %w", err)
	}
	return buf.String(), nil
}

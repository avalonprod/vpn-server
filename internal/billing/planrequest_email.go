package billing

import (
	"bytes"
	"fmt"
	"html"
	"strconv"
	"text/template"

	"github.com/spaceszone/vpn-server/templates"
)

type PlanRequestEmailData struct {
	OrganizationName string
	TeamSize         string
	RequesterName    string
	RequesterEmail   string
	RequesterContact string
	CreatedAt        string
	RequestID        string
}

var planRequestTemplate = template.Must(template.New("plan_request").Parse(templates.PlanRequest))

func RenderPlanRequestEmail(data PlanRequestEmailData) (string, error) {
	escaped := PlanRequestEmailData{
		OrganizationName: html.EscapeString(data.OrganizationName),
		TeamSize:         html.EscapeString(data.TeamSize),
		RequesterName:    html.EscapeString(data.RequesterName),
		RequesterEmail:   html.EscapeString(data.RequesterEmail),
		RequesterContact: html.EscapeString(data.RequesterContact),
		CreatedAt:        html.EscapeString(data.CreatedAt),
		RequestID:        html.EscapeString(data.RequestID),
	}

	var buf bytes.Buffer
	if err := planRequestTemplate.Execute(&buf, escaped); err != nil {
		return "", fmt.Errorf("billing: render plan request email: %w", err)
	}
	return buf.String(), nil
}

func planRequestEmail(req *PlanRequest) PlanRequestEmailData {
	return PlanRequestEmailData{
		OrganizationName: req.OrganizationName,
		TeamSize:         teamSizeText(req.TeamSize),
		RequesterName:    req.Requester.Name,
		RequesterEmail:   req.Requester.Email,
		RequesterContact: req.Requester.Contact,
		CreatedAt:        req.CreatedAt.Format("02.01.2006 15:04") + " UTC",
		RequestID:        req.ID,
	}
}

func teamSizeText(size int) string {
	if size <= 0 {
		return "не указан"
	}
	return strconv.Itoa(size)
}

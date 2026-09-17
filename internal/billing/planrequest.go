package billing

import "time"

type PlanRequestStatus string

const (
	PlanRequestNew  PlanRequestStatus = "new"
	PlanRequestDone PlanRequestStatus = "done"
)

type Requester struct {
	ID      string
	Name    string
	Email   string
	Contact string
}

type PlanRequest struct {
	ID               string
	OrganizationID   string
	OrganizationName string
	TeamSize         int
	Requester        Requester
	Status           PlanRequestStatus
	CreatedAt        time.Time
	NotifiedAt       *time.Time
}

type PlanRequestResponse struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func (r *PlanRequest) Response() PlanRequestResponse {
	return PlanRequestResponse{
		ID:        r.ID,
		Status:    string(r.Status),
		CreatedAt: r.CreatedAt,
	}
}

package model

import "time"

type Admin struct {
	ID                  string     `json:"id"`
	OrganizationID      string     `json:"organization_id"`
	Name                string     `json:"name"`
	Email               string     `json:"email"`
	PasswordHash        string     `json:"-"`
	AcceptedTerms       bool       `json:"accepted_terms"`
	EmailVerified       bool       `json:"email_verified"`
	ActivationTokenHash string     `json:"-"`
	ActivationExpiresAt time.Time  `json:"-"`
	ActivationSentAt    time.Time  `json:"-"`
	ActivatedAt         *time.Time `json:"activated_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

func (a *Admin) HasPassword() bool {
	return a.PasswordHash != ""
}

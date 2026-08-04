package admin

import "time"

type Admin struct {
	ID             string       `json:"id"`
	OrganizationID string       `json:"organization_id"`
	Name           string       `json:"name"`
	Email          string       `json:"email"`
	PasswordHash   string       `json:"-"`
	Role           Role         `json:"role"`
	Permissions    []Permission `json:"permissions"`
	AcceptedTerms  bool         `json:"accepted_terms"`
	EmailVerified  bool         `json:"email_verified"`
	VerifiedAt     *time.Time   `json:"verified_at,omitempty"`
	LastVisitAt    *time.Time   `json:"last_visit_at,omitempty"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
}

func (a *Admin) HasPassword() bool {
	return a.PasswordHash != ""
}

type Session struct {
	RefreshToken string
	ExpiresAt    time.Time
}

func (s *Session) Expired(now time.Time) bool {
	return now.After(s.ExpiresAt)
}

type Verification struct {
	AdminID   string
	TokenHash string
	ExpiresAt time.Time
	SentAt    time.Time
	CreatedAt time.Time
}

type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

type SignInUserReq struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type SignInUserRes struct {
	Tokens
}

type SignUpUserReq struct {
	Name            string `json:"name"`
	CompanyName     string `json:"company_name"`
	TeamSize        int    `json:"team_size"`
	Email           string `json:"email"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
	AcceptedTerms   bool   `json:"accepted_terms"`
}

type Invite struct {
	ID             string       `json:"id"`
	OrganizationID string       `json:"organization_id"`
	Email          string       `json:"email"`
	Permissions    []Permission `json:"permissions"`
	TokenHash      string       `json:"-"`
	InvitedBy      string       `json:"invited_by"`
	ExpiresAt      time.Time    `json:"expires_at"`
	CreatedAt      time.Time    `json:"created_at"`
}

type CreateInviteReq struct {
	Email       string       `json:"email"`
	Permissions []Permission `json:"permissions"`
}

type InviteRes struct {
	Invite *Invite `json:"invite"`
	Token  string  `json:"token"`
}

type InviteInfo struct {
	Email            string    `json:"email"`
	OrganizationName string    `json:"organization_name"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type AcceptInviteReq struct {
	Token           string `json:"token"`
	Name            string `json:"name"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
}

type UpdateOrganizationReq struct {
	Name string `json:"name"`
}

type UpdateProfileReq struct {
	Name string `json:"name"`
}

type UpdatePasswordReq struct {
	CurrentPassword    string `json:"current_password"`
	NewPassword        string `json:"new_password"`
	NewPasswordConfirm string `json:"new_password_confirm"`
}

type UpdatePermissionsReq struct {
	Permissions []Permission `json:"permissions"`
}

type VerificationStatus struct {
	EmailVerified            bool      `json:"email_verified"`
	ResendAvailableAt        time.Time `json:"resend_available_at"`
	ResendAvailableInSeconds int       `json:"resend_available_in_seconds"`
}

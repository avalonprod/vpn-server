package admin

import "time"

// Admin — доменная модель. Наружу она не отдаётся: за форму ответа отвечает
// AdminResponse, поэтому новое поле не утечёт в API по недосмотру.
type Admin struct {
	ID                string
	OrganizationID    string
	Name              string
	Email             string
	PasswordHash      string
	Role              Role
	Permissions       []Permission
	AcceptedTerms     bool
	EmailVerified     bool
	VerifiedAt        *time.Time
	LastVisitAt       *time.Time
	PasswordChangedAt time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func (a *Admin) HasPassword() bool {
	return a.PasswordHash != ""
}

type AdminResponse struct {
	ID             string       `json:"id"`
	OrganizationID string       `json:"organization_id"`
	Name           string       `json:"name"`
	Email          string       `json:"email"`
	Role           Role         `json:"role"`
	Permissions    []Permission `json:"permissions"`
	EmailVerified  bool         `json:"email_verified"`
	VerifiedAt     *time.Time   `json:"verified_at,omitempty"`
	LastVisitAt    *time.Time   `json:"last_visit_at,omitempty"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
}

func (a *Admin) Response() AdminResponse {
	permissions := a.Permissions
	if permissions == nil {
		permissions = []Permission{}
	}

	return AdminResponse{
		ID:             a.ID,
		OrganizationID: a.OrganizationID,
		Name:           a.Name,
		Email:          a.Email,
		Role:           a.Role,
		Permissions:    permissions,
		EmailVerified:  a.EmailVerified,
		VerifiedAt:     a.VerifiedAt,
		LastVisitAt:    a.LastVisitAt,
		CreatedAt:      a.CreatedAt,
		UpdatedAt:      a.UpdatedAt,
	}
}

func AdminResponses(admins []Admin) []AdminResponse {
	out := make([]AdminResponse, 0, len(admins))
	for i := range admins {
		out = append(out, admins[i].Response())
	}
	return out
}

type Session struct {
	ID         string    `json:"id"`
	AdminID    string    `json:"-"`
	UserAgent  string    `json:"user_agent,omitempty"`
	IP         string    `json:"ip,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
}

// SessionContext — то, что известно о клиенте в момент входа: попадает в список
// активных сессий, чтобы владелец аккаунта узнавал свои устройства.
type SessionContext struct {
	UserAgent string
	IP        string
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

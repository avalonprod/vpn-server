package user

import "time"

type Status string

const (
	StatusInvited   Status = "invited"
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
	StatusRemoved   Status = "removed"
)

type User struct {
	ID             string
	OrganizationID string
	Name           string
	Email          string
	EmailLC        string
	Contact        string
	Role           Role
	Status         Status

	PasswordHash      string
	AcceptedTerms     bool
	EmailVerified     bool
	VerifiedAt        *time.Time
	LastVisitAt       *time.Time
	PasswordChangedAt time.Time
	SessionsClosedAt  *time.Time

	DeviceLimit        int
	RemnawaveUUID      string
	RemnawaveShortUUID string
	RemnawaveUsername  string
	SubToken           string
	SubTokenAt         *time.Time

	LastCounterBytes int64
	LastSampledAt    *time.Time

	WelcomeSentAt *time.Time

	Dirty   bool
	DirtyAt *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (a *User) HasPassword() bool {
	return a.PasswordHash != ""
}

func (a *User) Provisioned() bool { return a.RemnawaveShortUUID != "" }

type UserResponse struct {
	ID             string     `json:"id"`
	OrganizationID string     `json:"organization_id"`
	Name           string     `json:"name"`
	Email          string     `json:"email"`
	Contact        string     `json:"contact,omitempty"`
	Role           Role       `json:"role"`
	Status         Status     `json:"status"`
	DeviceLimit    int        `json:"device_limit"`
	Provisioned    bool       `json:"provisioned"`
	EmailVerified  bool       `json:"email_verified"`
	VerifiedAt     *time.Time `json:"verified_at,omitempty"`
	LastVisitAt    *time.Time `json:"last_visit_at,omitempty"`
	LastSampledAt  *time.Time `json:"last_sampled_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (a *User) Response() UserResponse {
	return UserResponse{
		ID:             a.ID,
		OrganizationID: a.OrganizationID,
		Name:           a.Name,
		Email:          a.Email,
		Contact:        a.Contact,
		Role:           a.Role,
		Status:         a.Status,
		DeviceLimit:    a.DeviceLimit,
		Provisioned:    a.Provisioned(),
		EmailVerified:  a.EmailVerified,
		VerifiedAt:     a.VerifiedAt,
		LastVisitAt:    a.LastVisitAt,
		LastSampledAt:  a.LastSampledAt,
		CreatedAt:      a.CreatedAt,
		UpdatedAt:      a.UpdatedAt,
	}
}

func UserResponses(admins []User) []UserResponse {
	out := make([]UserResponse, 0, len(admins))
	for i := range admins {
		out = append(out, admins[i].Response())
	}
	return out
}

type Session struct {
	ID         string    `json:"id"`
	UserID     string    `json:"-"`
	UserAgent  string    `json:"user_agent,omitempty"`
	IP         string    `json:"ip,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
}

type SessionContext struct {
	UserAgent string
	IP        string
}

type Verification struct {
	UserID    string
	CodeHash  string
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
	Contact         string `json:"contact"`
	Email           string `json:"email"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
	AcceptedTerms   bool   `json:"accepted_terms"`
	UTM             UTMReq `json:"utm"`
}

type UTMReq struct {
	Source   string `json:"source"`
	Medium   string `json:"medium"`
	Campaign string `json:"campaign"`
	Term     string `json:"term"`
	Content  string `json:"content"`
}

type Invite struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	TokenHash string    `json:"-"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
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

type PasswordReset struct {
	UserID    string
	TokenHash string
	ExpiresAt time.Time
	SentAt    time.Time
	CreatedAt time.Time
}

type PasswordResetInfo struct {
	Email     string    `json:"email"`
	ExpiresAt time.Time `json:"expires_at"`
}

type ResetPasswordReq struct {
	Token           string `json:"token"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
}

type ForgotPasswordStatus struct {
	ResendAvailableAt        time.Time `json:"resend_available_at"`
	ResendAvailableInSeconds int       `json:"resend_available_in_seconds"`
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

type CreateUserReq struct {
	Email       string `json:"email"`
	Name        string `json:"name"`
	Role        Role   `json:"role"`
	DeviceLimit int    `json:"device_limit"`
}

type ChangeRoleReq struct {
	Role Role `json:"role"`
}

type UpdateUserReq struct {
	Name        *string `json:"name"`
	DeviceLimit *int    `json:"device_limit"`
	Status      *Status `json:"status"`
}

type ListParams struct {
	OrganizationID string
	Query          string
	Role           Role
	Page           int
	PerPage        int
}

type Page struct {
	Items      []UserResponse `json:"items"`
	Page       int            `json:"page"`
	PerPage    int            `json:"per_page"`
	Total      int64          `json:"total"`
	TotalPages int            `json:"total_pages"`
}

type VerificationStatus struct {
	EmailVerified            bool      `json:"email_verified"`
	ResendAvailableAt        time.Time `json:"resend_available_at"`
	ResendAvailableInSeconds int       `json:"resend_available_in_seconds"`
}

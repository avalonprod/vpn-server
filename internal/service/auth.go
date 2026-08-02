package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
	"github.com/spaceszone/vpn-server/pkg/jwt"
	"github.com/spaceszone/vpn-server/pkg/password"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

const emailSendTimeout = 30 * time.Second

type AuthService struct {
	store      *store.Store
	mailer     Mailer
	tokens     *jwt.Manager
	cfg        Config
	background *sync.WaitGroup
}

type RegisterInput struct {
	Name          string   `json:"name"`
	CompanyEmail  string   `json:"company_email"`
	CompanyName   string   `json:"company_name"`
	TeamSize      int      `json:"team_size"`
	ServerCodes   []string `json:"server_codes"`
	AcceptedTerms bool     `json:"accepted_terms"`
}

type RegisterResult struct {
	Admin        *model.Admin        `json:"admin"`
	Organization *model.Organization `json:"organization"`
	Activation   ActivationStatus    `json:"activation"`
}

type ActivationStatus struct {
	EmailQueued              bool      `json:"email_queued"`
	ExpiresAt                time.Time `json:"expires_at"`
	ExpiresInSeconds         int       `json:"expires_in_seconds"`
	ResendAvailableInSeconds int       `json:"resend_available_in_seconds"`
}

type ActivationInfo struct {
	Email            string    `json:"email"`
	Name             string    `json:"name"`
	OrganizationName string    `json:"organization_name"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type SetPasswordInput struct {
	Token           string `json:"token"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
}

type AcceptInviteInput struct {
	Name            string `json:"name"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
	AcceptedTerms   bool   `json:"accepted_terms"`
}

type AuthResult struct {
	Token        string              `json:"token"`
	ExpiresAt    time.Time           `json:"expires_at"`
	Admin        *model.Admin        `json:"admin"`
	Organization *model.Organization `json:"organization,omitempty"`
}

const maxTeamSize = 100000

func (s *AuthService) Register(ctx context.Context, in RegisterInput) (*RegisterResult, error) {
	companyName, err := validateName(in.CompanyName, "company_name")
	if err != nil {
		return nil, err
	}
	ownerName, err := validateName(in.Name, "name")
	if err != nil {
		return nil, err
	}

	email := normalizeEmail(in.CompanyEmail)
	if err := validateEmail(email); err != nil {
		return nil, err
	}
	if in.TeamSize < 1 || in.TeamSize > maxTeamSize {
		return nil, invalid("team_size must be between 1 and %d", maxTeamSize)
	}
	if !in.AcceptedTerms {
		return nil, invalid("terms must be accepted")
	}

	selected, err := s.selectServers(ctx, in.ServerCodes)
	if err != nil {
		return nil, err
	}

	activationToken, err := secret.Token()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	orgID := store.NewID()

	owner := &model.Admin{
		ID:                  store.NewID(),
		OrganizationID:      orgID,
		Name:                ownerName,
		Email:               email,
		Role:                model.RoleOwner,
		Permissions:         []model.Permission{},
		AcceptedTerms:       true,
		ActivationTokenHash: secret.Hash(activationToken),
		ActivationExpiresAt: now.Add(s.cfg.ActivationTTL),
		ActivationSentAt:    now,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if err := s.store.Admins.Create(ctx, owner); err != nil {
		if errors.Is(err, store.ErrEmailExists) {
			return nil, ErrEmailExists
		}
		return nil, err
	}

	org := &model.Organization{
		ID:              orgID,
		Name:            companyName,
		Email:           email,
		OwnerID:         owner.ID,
		TeamSize:        in.TeamSize,
		SelectedServers: selected.Servers,
		TotalAmount:     selected.Total,
		Currency:        selected.Currency,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.store.Organizations.Create(ctx, org); err != nil {
		if delErr := s.store.Admins.Delete(ctx, owner.ID); delErr != nil {
			slog.Error("rollback owner failed", "admin_id", owner.ID, "error", delErr)
		}
		return nil, err
	}

	s.sendActivationEmail(owner, org.Name, activationToken)

	return &RegisterResult{
		Admin:        owner,
		Organization: org,
		Activation:   s.activationStatus(owner.ActivationExpiresAt, owner.ActivationSentAt),
	}, nil
}

func (s *AuthService) ResendActivation(ctx context.Context, email string) (*ActivationStatus, error) {
	admin, err := s.store.Admins.GetByEmail(ctx, normalizeEmail(email))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if admin.HasPassword() {
		return nil, ErrAlreadyActivated
	}

	now := time.Now().UTC()
	if wait := s.cfg.ResendCooldown - now.Sub(admin.ActivationSentAt); wait > 0 {
		seconds := int(wait.Round(time.Second).Seconds())
		return nil, &TooManyRequestsError{
			Message:    fmt.Sprintf("activation email was already sent, try again in %d seconds", seconds),
			RetryAfter: wait,
		}
	}

	token, err := secret.Token()
	if err != nil {
		return nil, err
	}
	expiresAt := now.Add(s.cfg.ActivationTTL)

	if err := s.store.Admins.RefreshActivation(ctx, admin.ID, secret.Hash(token), expiresAt, now); err != nil {
		return nil, err
	}

	organizationName := ""
	if org, err := s.store.Organizations.GetByID(ctx, admin.OrganizationID); err == nil {
		organizationName = org.Name
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	s.sendActivationEmail(admin, organizationName, token)

	status := s.activationStatus(expiresAt, now)
	return &status, nil
}

func (s *AuthService) Activate(ctx context.Context, token string) error {
	admin, err := s.activationAdmin(ctx, token)
	if err != nil {
		return err
	}
	if admin.EmailVerified {
		return nil
	}
	return s.store.Admins.MarkEmailVerified(ctx, admin.ID, time.Now().UTC())
}

func (s *AuthService) ActivationInfo(ctx context.Context, token string) (*ActivationInfo, error) {
	admin, err := s.activationAdmin(ctx, token)
	if err != nil {
		return nil, err
	}

	info := &ActivationInfo{
		Email:     admin.Email,
		Name:      admin.Name,
		ExpiresAt: admin.ActivationExpiresAt,
	}
	if org, err := s.store.Organizations.GetByID(ctx, admin.OrganizationID); err == nil {
		info.OrganizationName = org.Name
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return info, nil
}

func (s *AuthService) SetPassword(ctx context.Context, in SetPasswordInput) error {
	admin, err := s.activationAdmin(ctx, in.Token)
	if err != nil {
		return err
	}
	if err := validatePassword(in.Password, in.PasswordConfirm); err != nil {
		return err
	}

	hash, err := password.Hash(in.Password)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	activatedAt := admin.ActivatedAt
	if activatedAt == nil {
		activatedAt = &now
	}

	return s.store.Admins.SetPassword(ctx, admin.ID, hash, activatedAt, now)
}

func (s *AuthService) Login(ctx context.Context, email, plain string) (*AuthResult, error) {
	admin, err := s.store.Admins.GetByEmail(ctx, normalizeEmail(email))
	if errors.Is(err, store.ErrNotFound) {
		password.VerifyDummy()
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}

	if !admin.HasPassword() {
		password.VerifyDummy()
		return nil, ErrPasswordNotSet
	}
	if !password.Verify(admin.PasswordHash, plain) {
		return nil, ErrInvalidCredentials
	}
	if !admin.EmailVerified {
		return nil, ErrEmailNotVerified
	}

	org, err := s.store.Organizations.GetByID(ctx, admin.OrganizationID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	return s.newAuthResult(admin, org)
}

func (s *AuthService) InviteInfo(ctx context.Context, token string) (*model.Invite, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrInviteInvalid
	}

	invite, err := s.store.Invites.GetByTokenHash(ctx, secret.Hash(token))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrInviteInvalid
	}
	if err != nil {
		return nil, err
	}
	if invite.Accepted() || invite.Expired(time.Now().UTC()) {
		return nil, ErrInviteInvalid
	}
	return invite, nil
}

func (s *AuthService) AcceptInvite(ctx context.Context, token string, in AcceptInviteInput) (*AuthResult, error) {
	invite, err := s.InviteInfo(ctx, token)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = invite.Name
	}
	name, err = validateName(name, "name")
	if err != nil {
		return nil, err
	}
	if err := validatePassword(in.Password, in.PasswordConfirm); err != nil {
		return nil, err
	}
	if !in.AcceptedTerms {
		return nil, invalid("terms must be accepted")
	}

	hash, err := password.Hash(in.Password)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	admin := &model.Admin{
		ID:             store.NewID(),
		OrganizationID: invite.OrganizationID,
		Name:           name,
		Email:          invite.Email,
		PasswordHash:   hash,
		Role:           model.RoleAdmin,
		Permissions:    invite.Permissions,
		AcceptedTerms:  true,
		EmailVerified:  true,
		ActivatedAt:    &now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.Admins.Create(ctx, admin); err != nil {
		if errors.Is(err, store.ErrEmailExists) {
			return nil, ErrEmailExists
		}
		return nil, err
	}

	if err := s.store.Invites.MarkAccepted(ctx, invite.ID, now); err != nil {
		return nil, err
	}

	org, err := s.store.Organizations.GetByID(ctx, admin.OrganizationID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	return s.newAuthResult(admin, org)
}

func (s *AuthService) Authenticate(ctx context.Context, raw string) (*model.Admin, error) {
	claims, err := s.tokens.Parse(raw)
	if err != nil {
		return nil, ErrUnauthorized
	}

	admin, err := s.store.Admins.GetByID(ctx, claims.Subject)
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrInvalidID) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if !admin.HasPassword() || !admin.EmailVerified {
		return nil, ErrUnauthorized
	}
	return admin, nil
}

func (s *AuthService) FrontendLoginURL() string { return s.cfg.FrontendLoginURL }

func (s *AuthService) FrontendCreatePasswordURL() string { return s.cfg.FrontendCreatePasswordURL }

func (s *AuthService) activationAdmin(ctx context.Context, token string) (*model.Admin, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrActivationInvalid
	}

	admin, err := s.store.Admins.GetByActivationTokenHash(ctx, secret.Hash(token))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrActivationInvalid
	}
	if err != nil {
		return nil, err
	}
	if time.Now().UTC().After(admin.ActivationExpiresAt) {
		return nil, ErrActivationInvalid
	}
	return admin, nil
}

func (s *AuthService) newAuthResult(admin *model.Admin, org *model.Organization) (*AuthResult, error) {
	signed, expiresAt, err := s.tokens.Issue(admin.ID, admin.OrganizationID, string(admin.Role), time.Now().UTC())
	if err != nil {
		return nil, err
	}

	return &AuthResult{
		Token:        signed,
		ExpiresAt:    expiresAt,
		Admin:        admin,
		Organization: org,
	}, nil
}

func (s *AuthService) activationStatus(expiresAt, sentAt time.Time) ActivationStatus {
	now := time.Now().UTC()

	resendIn := s.cfg.ResendCooldown - now.Sub(sentAt)
	if resendIn < 0 {
		resendIn = 0
	}
	expiresIn := expiresAt.Sub(now)
	if expiresIn < 0 {
		expiresIn = 0
	}

	return ActivationStatus{
		EmailQueued:              true,
		ExpiresAt:                expiresAt,
		ExpiresInSeconds:         int(expiresIn.Round(time.Second).Seconds()),
		ResendAvailableInSeconds: int(resendIn.Round(time.Second).Seconds()),
	}
}

func (s *AuthService) sendActivationEmail(admin *model.Admin, organizationName, token string) {
	body, err := renderActivationEmail(activationEmailData{
		OwnerName:     admin.Name,
		CompanyName:   organizationName,
		Login:         admin.Email,
		ActivationURL: s.cfg.PublicURL + "/api/v1/auth/activate?token=" + url.QueryEscape(token),
	})
	if err != nil {
		slog.Error("render activation email failed", "email", admin.Email, "error", err)
		return
	}

	s.background.Add(1)
	go func() {
		defer s.background.Done()

		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		defer cancel()

		if err := s.mailer.Send(ctx, admin.Email, "Активация аккаунта", body); err != nil {
			slog.Error("activation email failed", "email", admin.Email, "error", err)
		}
	}()
}

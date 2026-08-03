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

const (
	emailSendTimeout = 30 * time.Second
	maxTeamSize      = 100000
)

type AuthService struct {
	store      *store.Store
	mailer     Mailer
	tokens     *jwt.Manager
	cfg        Config
	background *sync.WaitGroup
}

type RegisterInput struct {
	Name            string `json:"name"`
	CompanyName     string `json:"company_name"`
	TeamSize        int    `json:"team_size"`
	Email           string `json:"email"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
	AcceptedTerms   bool   `json:"accepted_terms"`
}

type VerificationStatus struct {
	EmailVerified            bool      `json:"email_verified"`
	ResendAvailableAt        time.Time `json:"resend_available_at"`
	ResendAvailableInSeconds int       `json:"resend_available_in_seconds"`
}

type AuthResult struct {
	Token        string              `json:"token"`
	ExpiresAt    time.Time           `json:"expires_at"`
	Admin        *model.Admin        `json:"admin"`
	Organization *model.Organization `json:"organization,omitempty"`
}

func (s *AuthService) Register(ctx context.Context, in RegisterInput) (*VerificationStatus, error) {
	companyName, err := validateName(in.CompanyName, "company_name")
	if err != nil {
		return nil, err
	}
	ownerName, err := validateName(in.Name, "name")
	if err != nil {
		return nil, err
	}

	email := normalizeEmail(in.Email)
	if err := validateEmail(email); err != nil {
		return nil, err
	}
	if in.TeamSize < 1 || in.TeamSize > maxTeamSize {
		return nil, invalid("team_size must be between 1 and %d", maxTeamSize)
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
	verificationToken, err := secret.Token()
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
		PasswordHash:        hash,
		AcceptedTerms:       true,
		ActivationTokenHash: secret.Hash(verificationToken),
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
		ID:        orgID,
		Name:      companyName,
		Email:     email,
		OwnerID:   owner.ID,
		TeamSize:  in.TeamSize,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.Organizations.Create(ctx, org); err != nil {
		if delErr := s.store.Admins.Delete(ctx, owner.ID); delErr != nil {
			slog.Error("rollback owner failed", "admin_id", owner.ID, "error", delErr)
		}
		return nil, err
	}

	s.sendVerificationEmail(owner, org.Name, verificationToken)

	status := s.verificationStatus(owner)
	return &status, nil
}

func (s *AuthService) ResendVerification(ctx context.Context, email string) (*VerificationStatus, error) {
	admin, err := s.store.Admins.GetByEmail(ctx, normalizeEmail(email))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if admin.EmailVerified {
		return nil, ErrAlreadyVerified
	}

	now := time.Now().UTC()
	if wait := s.cfg.ResendCooldown - now.Sub(admin.ActivationSentAt); wait > 0 {
		seconds := int(wait.Round(time.Second).Seconds())
		return nil, &TooManyRequestsError{
			Message:    fmt.Sprintf("verification email was already sent, try again in %d seconds", seconds),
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

	s.sendVerificationEmail(admin, organizationName, token)

	admin.ActivationExpiresAt = expiresAt
	admin.ActivationSentAt = now
	status := s.verificationStatus(admin)
	return &status, nil
}

func (s *AuthService) VerifyEmail(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return ErrVerificationInvalid
	}

	err := s.store.Admins.ConsumeActivation(ctx, secret.Hash(token), time.Now().UTC())
	if errors.Is(err, store.ErrNotFound) {
		return ErrVerificationInvalid
	}
	return err
}

func (s *AuthService) VerificationStatus(actor *model.Admin) VerificationStatus {
	return s.verificationStatus(actor)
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

	if !admin.HasPassword() || !password.Verify(admin.PasswordHash, plain) {
		password.VerifyDummy()
		return nil, ErrInvalidCredentials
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
	if !admin.HasPassword() {
		return nil, ErrUnauthorized
	}
	return admin, nil
}

func (s *AuthService) FrontendURL() string { return s.cfg.FrontendURL }

func (s *AuthService) newAuthResult(admin *model.Admin, org *model.Organization) (*AuthResult, error) {
	signed, expiresAt, err := s.tokens.Issue(admin.ID, admin.OrganizationID, time.Now().UTC())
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

func (s *AuthService) verificationStatus(admin *model.Admin) VerificationStatus {
	if admin.EmailVerified {
		return VerificationStatus{EmailVerified: true}
	}

	resendAt := admin.ActivationSentAt.Add(s.cfg.ResendCooldown)
	resendIn := time.Until(resendAt)
	if resendIn < 0 {
		resendIn = 0
	}

	return VerificationStatus{
		ResendAvailableAt:        resendAt,
		ResendAvailableInSeconds: int(resendIn.Round(time.Second).Seconds()),
	}
}

func (s *AuthService) sendVerificationEmail(admin *model.Admin, organizationName, token string) {
	body, err := RenderActivationEmail(ActivationEmailData{
		Name:             admin.Name,
		OrganizationName: organizationName,
		ActivationURL:    s.cfg.PublicURL + "/api/v1/auth/verify?token=" + url.QueryEscape(token),
		ExpiresInHours:   int(s.cfg.ActivationTTL.Hours()),
		SupportEmail:     s.cfg.SupportEmail,
	})
	if err != nil {
		slog.Error("render verification email failed", "email", admin.Email, "error", err)
		return
	}

	s.background.Add(1)
	go func() {
		defer s.background.Done()

		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		defer cancel()

		if err := s.mailer.Send(ctx, admin.Email, "Активация аккаунта", body); err != nil {
			slog.Error("verification email failed", "email", admin.Email, "error", err)
		}
	}()
}

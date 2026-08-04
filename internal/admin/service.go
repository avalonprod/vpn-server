package admin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/pkg/hasher"
	"github.com/spaceszone/vpn-server/pkg/jwt"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

const (
	emailSendTimeout = 30 * time.Second
	maxTeamSize      = 100000
)

type Mailer interface {
	Send(ctx context.Context, to, subject, htmlBody string) error
}

type Config struct {
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	VerificationTTL time.Duration
	InviteTTL       time.Duration
	ResendCooldown  time.Duration
	PublicURL       string
	FrontendURL     string
	SupportEmail    string
}

type Service struct {
	store         *Store
	organizations *organization.Store
	activity      *activity.Service
	mailer        Mailer
	jwtManager    jwt.TokenManager
	cfg           Config
	background    *sync.WaitGroup
}

func NewService(store *Store, organizations *organization.Store, activityLog *activity.Service, mailer Mailer, jwtManager jwt.TokenManager, cfg Config) *Service {
	if cfg.AccessTokenTTL <= 0 {
		cfg.AccessTokenTTL = 15 * time.Minute
	}
	if cfg.RefreshTokenTTL <= 0 {
		cfg.RefreshTokenTTL = 30 * 24 * time.Hour
	}
	if cfg.VerificationTTL <= 0 {
		cfg.VerificationTTL = 48 * time.Hour
	}
	if cfg.InviteTTL <= 0 {
		cfg.InviteTTL = 72 * time.Hour
	}
	if cfg.ResendCooldown <= 0 {
		cfg.ResendCooldown = 2 * time.Minute
	}

	return &Service{
		store:         store,
		organizations: organizations,
		activity:      activityLog,
		mailer:        mailer,
		jwtManager:    jwtManager,
		cfg:           cfg,
		background:    &sync.WaitGroup{},
	}
}

func (s *Service) WaitBackground() { s.background.Wait() }

func (s *Service) FrontendURL() string { return s.cfg.FrontendURL }

func (s *Service) SignUp(ctx context.Context, inp SignUpUserReq) (VerificationStatus, error) {
	companyName, err := validateName(inp.CompanyName, "company_name")
	if err != nil {
		return VerificationStatus{}, err
	}
	ownerName, err := validateName(inp.Name, "name")
	if err != nil {
		return VerificationStatus{}, err
	}

	email := normalizeEmail(inp.Email)
	if err := validateEmail(email); err != nil {
		return VerificationStatus{}, err
	}
	if inp.TeamSize < 1 || inp.TeamSize > maxTeamSize {
		return VerificationStatus{}, apperr.Invalid("team_size must be between 1 and %d", maxTeamSize)
	}
	if err := validatePassword(inp.Password, inp.PasswordConfirm); err != nil {
		return VerificationStatus{}, err
	}
	if !inp.AcceptedTerms {
		return VerificationStatus{}, apperr.Invalid("terms must be accepted")
	}

	passwordHash, err := hasher.Hash(inp.Password)
	if err != nil {
		return VerificationStatus{}, err
	}

	now := time.Now().UTC()
	orgID := storage.NewID()

	owner := &Admin{
		ID:             storage.NewID(),
		OrganizationID: orgID,
		Name:           ownerName,
		Email:          email,
		PasswordHash:   passwordHash,
		Role:           RoleOwner,
		Permissions:    []Permission{},
		AcceptedTerms:  true,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.Create(ctx, owner); err != nil {
		if errors.Is(err, storage.ErrDuplicate) {
			return VerificationStatus{}, apperr.ErrEmailExists
		}
		return VerificationStatus{}, err
	}

	org := &organization.Organization{
		ID:        orgID,
		Name:      companyName,
		OwnerID:   owner.ID,
		TeamSize:  inp.TeamSize,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.organizations.Create(ctx, org); err != nil {
		if delErr := s.store.Delete(ctx, owner.ID); delErr != nil {
			slog.Error("rollback owner failed", "admin_id", owner.ID, "error", delErr)
		}
		return VerificationStatus{}, err
	}

	verification, err := s.startVerification(ctx, owner, org.Name, now)
	if err != nil {
		return VerificationStatus{}, err
	}

	s.record(ctx, owner, activity.ActionOrganizationCreated, activity.TypeCreate, org.Name)
	return s.status(verification), nil
}

func (s *Service) SignIn(ctx context.Context, inp SignInUserReq) (SignInUserRes, error) {
	account, err := s.store.GetByEmail(ctx, normalizeEmail(inp.Email))
	if errors.Is(err, storage.ErrNotFound) {
		hasher.VerifyDummy()
		return SignInUserRes{}, apperr.ErrInvalidCredentials
	}
	if err != nil {
		return SignInUserRes{}, err
	}

	if !account.HasPassword() || !hasher.Verify(account.PasswordHash, inp.Password) {
		hasher.VerifyDummy()
		return SignInUserRes{}, apperr.ErrInvalidCredentials
	}

	tokens, err := s.createSession(ctx, account.ID)
	if err != nil {
		return SignInUserRes{}, err
	}
	return SignInUserRes{tokens}, nil
}

func (s *Service) Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return Tokens{}, apperr.ErrRefreshInvalid
	}

	account, err := s.store.GetByRefreshToken(ctx, refreshToken, time.Now().UTC())
	if errors.Is(err, storage.ErrNotFound) {
		return Tokens{}, apperr.ErrRefreshInvalid
	}
	if err != nil {
		return Tokens{}, err
	}

	return s.createSession(ctx, account.ID)
}

func (s *Service) Logout(ctx context.Context, refreshToken string) error {
	if strings.TrimSpace(refreshToken) == "" {
		return nil
	}

	err := s.store.ClearSession(ctx, refreshToken)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	return err
}

func (s *Service) UpdateProfile(ctx context.Context, actor *Admin, inp UpdateProfileReq) (*Admin, error) {
	name, err := validateName(inp.Name, "name")
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if err := s.store.UpdateName(ctx, actor.ID, name, now); err != nil {
		return nil, notFoundOr(err)
	}

	updated := *actor
	updated.Name = name
	updated.UpdatedAt = now
	return &updated, nil
}

func (s *Service) UpdatePassword(ctx context.Context, actor *Admin, inp UpdatePasswordReq) error {
	if !actor.HasPassword() || !hasher.Verify(actor.PasswordHash, inp.CurrentPassword) {
		hasher.VerifyDummy()
		return apperr.ErrInvalidCredentials
	}
	if err := validatePassword(inp.NewPassword, inp.NewPasswordConfirm); err != nil {
		return err
	}
	if inp.NewPassword == inp.CurrentPassword {
		return apperr.Invalid("new password must differ from the current one")
	}

	passwordHash, err := hasher.Hash(inp.NewPassword)
	if err != nil {
		return err
	}
	if err := s.store.UpdatePassword(ctx, actor.ID, passwordHash, time.Now().UTC()); err != nil {
		return err
	}

	s.sendPasswordChangedEmail(actor)
	return nil
}

func (s *Service) sendPasswordChangedEmail(account *Admin) {
	body, err := RenderPasswordChangedEmail(PasswordChangedEmailData{
		Name:         account.Name,
		Login:        account.Email,
		SupportEmail: s.cfg.SupportEmail,
	})
	if err != nil {
		slog.Error("render password changed email failed", "email", account.Email, "error", err)
		return
	}

	s.background.Add(1)
	go func() {
		defer s.background.Done()

		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		defer cancel()

		if err := s.mailer.Send(ctx, account.Email, "Пароль изменён", body); err != nil {
			slog.Error("password changed email failed", "email", account.Email, "error", err)
		}
	}()
}

func (s *Service) Authenticate(ctx context.Context, accessToken string) (*Admin, error) {
	subject, err := s.jwtManager.Parse(accessToken)
	if err != nil {
		return nil, apperr.ErrUnauthorized
	}

	account, err := s.store.GetByID(ctx, subject)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return nil, apperr.ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if !account.HasPassword() {
		return nil, apperr.ErrUnauthorized
	}
	return account, nil
}

func (s *Service) VerifyEmail(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return apperr.ErrVerificationInvalid
	}

	now := time.Now().UTC()

	used, err := s.store.ConsumeVerification(ctx, secret.Hash(token), now)
	if errors.Is(err, storage.ErrNotFound) {
		return apperr.ErrVerificationInvalid
	}
	if err != nil {
		return err
	}
	return s.store.MarkVerified(ctx, used.AdminID, now)
}

func (s *Service) ResendVerification(ctx context.Context, email string) (VerificationStatus, error) {
	account, err := s.store.GetByEmail(ctx, normalizeEmail(email))
	if errors.Is(err, storage.ErrNotFound) {
		return VerificationStatus{}, apperr.ErrNotFound
	}
	if err != nil {
		return VerificationStatus{}, err
	}
	if account.EmailVerified {
		return VerificationStatus{}, apperr.ErrAlreadyVerified
	}

	now := time.Now().UTC()

	current, err := s.store.GetVerification(ctx, account.ID)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return VerificationStatus{}, err
	}
	if current != nil {
		if wait := s.cfg.ResendCooldown - now.Sub(current.SentAt); wait > 0 {
			seconds := int(wait.Round(time.Second).Seconds())
			return VerificationStatus{}, &apperr.TooManyRequestsError{
				Message:    fmt.Sprintf("verification email was already sent, try again in %d seconds", seconds),
				RetryAfter: wait,
			}
		}
	}

	organizationName := ""
	if org, err := s.organizations.GetByID(ctx, account.OrganizationID); err == nil {
		organizationName = org.Name
	} else if !errors.Is(err, storage.ErrNotFound) {
		return VerificationStatus{}, err
	}

	verification, err := s.startVerification(ctx, account, organizationName, now)
	if err != nil {
		return VerificationStatus{}, err
	}
	return s.status(verification), nil
}

func (s *Service) Organization(ctx context.Context, actor *Admin) (*organization.Organization, error) {
	org, err := s.organizations.GetByID(ctx, actor.OrganizationID)
	if err != nil {
		return nil, notFoundOr(err)
	}
	return org, nil
}

func (s *Service) UpdateOrganization(ctx context.Context, actor *Admin, inp UpdateOrganizationReq) (*organization.Organization, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if actor.Role != RoleOwner {
		return nil, apperr.ErrForbidden
	}

	name, err := validateName(inp.Name, "name")
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if err := s.organizations.UpdateName(ctx, actor.OrganizationID, name, now); err != nil {
		return nil, notFoundOr(err)
	}

	org, err := s.organizations.GetByID(ctx, actor.OrganizationID)
	if err != nil {
		return nil, notFoundOr(err)
	}

	s.record(ctx, actor, activity.ActionOrganizationRenamed, activity.TypeUpdate, org.Name)
	return org, nil
}

func (s *Service) record(ctx context.Context, actor *Admin, action string, kind activity.Type, target string) {
	s.activity.Record(ctx, activity.Entry{
		OrganizationID: actor.OrganizationID,
		Actor: activity.Actor{
			ID:    actor.ID,
			Name:  actor.Name,
			Email: actor.Email,
		},
		Action: action,
		Type:   kind,
		Target: target,
	})
}

func (s *Service) VerificationStatus(ctx context.Context, account *Admin) VerificationStatus {
	if account.EmailVerified {
		return VerificationStatus{EmailVerified: true}
	}

	current, err := s.store.GetVerification(ctx, account.ID)
	if err != nil {
		return VerificationStatus{}
	}
	return s.status(current)
}

func (s *Service) createSession(ctx context.Context, adminID string) (Tokens, error) {
	var (
		tokens Tokens
		err    error
	)

	now := time.Now().UTC()

	tokens.AccessToken, err = s.jwtManager.NewJWT(adminID, s.cfg.AccessTokenTTL)
	if err != nil {
		return Tokens{}, err
	}

	tokens.RefreshToken, err = s.jwtManager.NewRefreshToken()
	if err != nil {
		return Tokens{}, err
	}

	session := Session{
		RefreshToken: tokens.RefreshToken,
		ExpiresAt:    now.Add(s.cfg.RefreshTokenTTL),
	}
	if err := s.store.SetSession(ctx, adminID, session, now); err != nil {
		return Tokens{}, err
	}
	return tokens, nil
}

func (s *Service) startVerification(ctx context.Context, account *Admin, organizationName string, now time.Time) (*Verification, error) {
	token, err := secret.Token()
	if err != nil {
		return nil, err
	}

	verification := &Verification{
		AdminID:   account.ID,
		TokenHash: secret.Hash(token),
		ExpiresAt: now.Add(s.cfg.VerificationTTL),
		SentAt:    now,
		CreatedAt: now,
	}
	if err := s.store.UpsertVerification(ctx, verification); err != nil {
		return nil, err
	}

	s.sendVerificationEmail(account, organizationName, token)
	return verification, nil
}

func (s *Service) status(verification *Verification) VerificationStatus {
	resendAt := verification.SentAt.Add(s.cfg.ResendCooldown)

	resendIn := time.Until(resendAt)
	if resendIn < 0 {
		resendIn = 0
	}

	return VerificationStatus{
		ResendAvailableAt:        resendAt,
		ResendAvailableInSeconds: int(resendIn.Round(time.Second).Seconds()),
	}
}

func (s *Service) sendVerificationEmail(account *Admin, organizationName, token string) {
	body, err := RenderActivationEmail(ActivationEmailData{
		Name:             account.Name,
		OrganizationName: organizationName,
		ActivationURL:    s.cfg.PublicURL + "/api/v1/auth/verify?token=" + url.QueryEscape(token),
		ExpiresInHours:   int(s.cfg.VerificationTTL.Hours()),
		SupportEmail:     s.cfg.SupportEmail,
	})
	if err != nil {
		slog.Error("render verification email failed", "email", account.Email, "error", err)
		return
	}

	s.background.Add(1)
	go func() {
		defer s.background.Done()

		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		defer cancel()

		if err := s.mailer.Send(ctx, account.Email, "Активация аккаунта", body); err != nil {
			slog.Error("verification email failed", "email", account.Email, "error", err)
		}
	}()
}

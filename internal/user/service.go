package user

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/vpn"
	"github.com/spaceszone/vpn-server/pkg/hasher"
	"github.com/spaceszone/vpn-server/pkg/jwt"
	"github.com/spaceszone/vpn-server/pkg/mailer"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

const (
	emailSendTimeout = 30 * time.Second
	maxTeamSize      = 100000
	maxContactLength = 200
	maxUTMLength     = 200
	codeDigits       = 6
	codeAttempts     = 8
	maxCodeAttempts  = 5

	defaultMailConcurrency = 4
	answerFloor            = 150 * time.Millisecond
	rollbackTimeout        = 10 * time.Second
)

type Mailer interface {
	Send(ctx context.Context, msg mailer.Message) error
}

type Config struct {
	LeadRecipients   []int64
	SubscriptionURL  string
	PublicURL        string
	Squad            string
	MailConcurrency  int
	AccessTokenTTL   time.Duration
	RefreshTokenTTL  time.Duration
	VerificationTTL  time.Duration
	InviteTTL        time.Duration
	PasswordResetTTL time.Duration
	ResendCooldown   time.Duration
	FrontendURL      string
	SupportEmail     string
}

type Service struct {
	store         *Store
	sessions      *SessionStore
	organizations *organization.Store
	provider      vpn.Provider
	activity      *activity.Service
	mailer        Mailer
	jwtManager    jwt.TokenManager
	cfg           Config
	background    *sync.WaitGroup
	mailSlots     chan struct{}
}

func NewService(store *Store, sessions *SessionStore, organizations *organization.Store,
	activityLog *activity.Service, provider vpn.Provider,
	mailer Mailer, jwtManager jwt.TokenManager, cfg Config) *Service {
	if cfg.AccessTokenTTL <= 0 {
		cfg.AccessTokenTTL = 15 * time.Minute
	}
	if cfg.RefreshTokenTTL <= 0 {
		cfg.RefreshTokenTTL = 30 * 24 * time.Hour
	}
	if cfg.VerificationTTL <= 0 {
		cfg.VerificationTTL = 2 * time.Minute
	}
	if cfg.InviteTTL <= 0 {
		cfg.InviteTTL = 72 * time.Hour
	}
	if cfg.PasswordResetTTL <= 0 {
		cfg.PasswordResetTTL = 30 * time.Minute
	}
	if cfg.ResendCooldown <= 0 {
		cfg.ResendCooldown = 2 * time.Minute
	}
	if cfg.MailConcurrency < 1 {
		cfg.MailConcurrency = defaultMailConcurrency
	}

	return &Service{
		store:         store,
		sessions:      sessions,
		organizations: organizations,
		provider:      provider,
		activity:      activityLog,
		mailer:        mailer,
		jwtManager:    jwtManager,
		cfg:           cfg,
		background:    &sync.WaitGroup{},
		mailSlots:     make(chan struct{}, cfg.MailConcurrency),
	}
}

func (s *Service) WaitBackground() { s.background.Wait() }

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
	contact, err := validateContact(inp.Contact)
	if err != nil {
		return VerificationStatus{}, err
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

	ownerSubToken, err := secret.Token()
	if err != nil {
		return VerificationStatus{}, err
	}

	owner := &User{
		ID:                storage.NewID(),
		OrganizationID:    orgID,
		Name:              ownerName,
		Email:             canonicalEmail(inp.Email),
		EmailLC:           email,
		Contact:           contact,
		Role:              RoleOwner,
		Status:            StatusActive,
		PasswordHash:      passwordHash,
		AcceptedTerms:     true,
		DeviceLimit:       defaultDevices,
		SubToken:          ownerSubToken,
		SubTokenAt:        &now,
		Dirty:             true,
		DirtyAt:           &now,
		PasswordChangedAt: now,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := s.store.Create(ctx, owner); err != nil {
		if errors.Is(err, storage.ErrDuplicate) {
			return VerificationStatus{}, apperr.ErrEmailExists
		}
		return VerificationStatus{}, err
	}

	slug, err := s.organizations.UniqueSlug(ctx, companyName)
	if err != nil {
		s.rollbackOwner(ctx, owner.ID)
		return VerificationStatus{}, err
	}

	org := &organization.Organization{
		ID:             orgID,
		Name:           companyName,
		Slug:           slug,
		OwnerID:        owner.ID,
		TeamSize:       inp.TeamSize,
		Status:         organization.StatusActive,
		SeatsLimit:     1,
		ExpiresAt:      &now,
		SeatsUsed:      1,
		UTM:            cleanUTM(inp.UTM),
		LeadRecipients: s.cfg.LeadRecipients,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.organizations.Create(ctx, org); err != nil {
		s.rollbackOwner(ctx, owner.ID)
		return VerificationStatus{}, err
	}

	verification, err := s.startVerification(ctx, owner, org.Name, now)
	if err != nil {
		return VerificationStatus{}, err
	}

	s.record(ctx, owner, activity.ActionOrganizationCreated, activity.TypeCreate, org.Name)
	return s.status(verification), nil
}

func (s *Service) rollbackOwner(ctx context.Context, id string) {
	ctx, cancel := detach(ctx)
	defer cancel()

	if err := s.store.Delete(ctx, id); err != nil {
		slog.Error("rollback owner failed", "user_id", id, "error", err)
	}
}

func (s *Service) SignIn(ctx context.Context, inp SignInUserReq, client SessionContext) (SignInUserRes, error) {
	account, err := s.store.GetByEmail(ctx, normalizeEmail(inp.Email))
	if errors.Is(err, storage.ErrNotFound) {
		hasher.VerifyDummy()
		return SignInUserRes{}, apperr.ErrInvalidCredentials
	}
	if err != nil {
		return SignInUserRes{}, err
	}

	if !account.HasPassword() {
		hasher.VerifyDummy()
		return SignInUserRes{}, apperr.ErrInvalidCredentials
	}
	if !hasher.Verify(account.PasswordHash, inp.Password) {
		return SignInUserRes{}, apperr.ErrInvalidCredentials
	}
	if account.Status != StatusActive {
		return SignInUserRes{}, apperr.ErrInvalidCredentials
	}

	tokens, err := s.startSession(ctx, account.ID, client)
	if err != nil {
		return SignInUserRes{}, err
	}

	if err := s.store.TouchLastVisit(ctx, account.ID, time.Now().UTC()); err != nil {
		slog.Error("touch last visit failed", "user_id", account.ID, "error", err)
	}
	return SignInUserRes{tokens}, nil
}

func (s *Service) Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return Tokens{}, apperr.ErrRefreshInvalid
	}

	now := time.Now().UTC()

	newToken, err := secret.Token()
	if err != nil {
		return Tokens{}, err
	}

	session, err := s.sessions.Rotate(ctx,
		secret.Hash(refreshToken), secret.Hash(newToken), now.Add(s.cfg.RefreshTokenTTL), now)
	if errors.Is(err, storage.ErrNotFound) {
		return Tokens{}, apperr.ErrRefreshInvalid
	}
	if err != nil {
		return Tokens{}, err
	}

	account, err := s.store.GetByID(ctx, session.UserID)
	if err != nil {
		return Tokens{}, apperr.ErrRefreshInvalid
	}
	if !account.HasPassword() || account.Status != StatusActive {
		return Tokens{}, apperr.ErrRefreshInvalid
	}

	accessToken, err := s.jwtManager.NewJWT(session.UserID, s.cfg.AccessTokenTTL)
	if err != nil {
		return Tokens{}, err
	}
	return Tokens{AccessToken: accessToken, RefreshToken: newToken}, nil
}

func (s *Service) Logout(ctx context.Context, refreshToken string) error {
	if strings.TrimSpace(refreshToken) == "" {
		return nil
	}

	err := s.sessions.DeleteByToken(ctx, secret.Hash(refreshToken))
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	return err
}

func (s *Service) LogoutAll(ctx context.Context, actor *User) error {
	if err := s.sessions.DeleteByUser(ctx, actor.ID); err != nil {
		return err
	}
	return s.store.CloseSessions(ctx, actor.ID, time.Now().UTC())
}

func (s *Service) Sessions(ctx context.Context, actor *User) ([]Session, error) {
	return s.sessions.ListByUser(ctx, actor.ID, time.Now().UTC())
}

func (s *Service) UpdateProfile(ctx context.Context, actor *User, inp UpdateProfileReq) (*User, error) {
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

func (s *Service) UpdatePassword(ctx context.Context, actor *User, inp UpdatePasswordReq) error {
	if !actor.HasPassword() || !hasher.Verify(actor.PasswordHash, inp.CurrentPassword) {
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

	now := time.Now().UTC()
	if err := s.store.UpdatePassword(ctx, actor.ID, passwordHash, now); err != nil {
		return err
	}

	if err := s.sessions.DeleteByUser(ctx, actor.ID); err != nil {
		return err
	}
	if err := s.store.DeletePasswordResets(ctx, actor.ID); err != nil {
		slog.Error("delete password resets failed", "user_id", actor.ID, "error", err)
	}

	s.sendPasswordChangedEmail(actor)
	return nil
}

func detach(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
}

func (s *Service) send(ctx context.Context, msg mailer.Message) error {
	select {
	case s.mailSlots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.mailSlots }()

	sendCtx, cancel := context.WithTimeout(ctx, emailSendTimeout)
	defer cancel()

	return s.mailer.Send(sendCtx, msg)
}

func (s *Service) sendAsync(msg mailer.Message) {
	s.background.Add(1)
	go func() {
		defer s.background.Done()

		if err := s.send(context.Background(), msg); err != nil {
			slog.Error("email failed", "to", msg.To, "subject", msg.Subject, "error", err)
		}
	}()
}

func (s *Service) sendPasswordChangedEmail(account *User) {
	body, err := RenderPasswordChangedEmail(PasswordChangedEmailData{
		Name:         account.Name,
		Login:        account.Email,
		SupportEmail: s.cfg.SupportEmail,
	})
	if err != nil {
		slog.Error("render password changed email failed", "email", account.Email, "error", err)
		return
	}

	s.sendAsync(mailer.Message{
		To:      account.Email,
		Subject: "Пароль изменён",
		HTML:    body,
	})
}

func (s *Service) Authenticate(ctx context.Context, accessToken string) (*User, error) {
	claims, err := s.jwtManager.Parse(accessToken)
	if err != nil {
		return nil, apperr.ErrUnauthorized
	}

	account, err := s.store.GetByID(ctx, claims.Subject)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return nil, apperr.ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if !account.HasPassword() || account.Status != StatusActive {
		return nil, apperr.ErrUnauthorized
	}

	if claims.IssuedAt.Before(tokensValidFrom(account)) {
		return nil, apperr.ErrUnauthorized
	}
	return account, nil
}

func tokensValidFrom(account *User) time.Time {
	from := account.PasswordChangedAt
	if account.SessionsClosedAt != nil && account.SessionsClosedAt.After(from) {
		from = *account.SessionsClosedAt
	}
	return from
}

func (s *Service) VerifyEmail(ctx context.Context, email, code string) error {
	deadline := time.Now().Add(answerFloor)
	err := s.verifyEmail(ctx, email, code)
	holdUntil(ctx, deadline)
	return err
}

func (s *Service) verifyEmail(ctx context.Context, email, code string) error {
	normalized := normalizeEmail(email)
	code = strings.TrimSpace(code)

	if !validCode(code) || validateEmail(normalized) != nil {
		return apperr.ErrVerificationInvalid
	}

	account, err := s.store.GetByEmail(ctx, normalized)
	if errors.Is(err, storage.ErrNotFound) {
		return apperr.ErrVerificationInvalid
	}
	if err != nil {
		return err
	}

	now := time.Now().UTC()

	used, err := s.store.ConsumeVerification(ctx, account.ID, secret.Hash(code), maxCodeAttempts, now)
	if errors.Is(err, storage.ErrNotFound) {
		if err := s.store.FailVerificationAttempt(ctx, account.ID, maxCodeAttempts); err != nil {
			slog.Error("count verification attempt failed", "user_id", account.ID, "error", err)
		}
		return apperr.ErrVerificationInvalid
	}
	if err != nil {
		return err
	}
	return s.store.MarkVerified(ctx, used.UserID, now)
}

func humanDuration(d time.Duration) string {
	minutes := int(d.Round(time.Minute).Minutes())
	if minutes < 1 {
		return "меньше минуты"
	}

	days, minutes := minutes/(24*60), minutes%(24*60)
	hours, minutes := minutes/60, minutes%60

	parts := make([]string, 0, 3)
	if days > 0 {
		parts = append(parts, plural(days, "день", "дня", "дней"))
	}
	if hours > 0 {
		parts = append(parts, plural(hours, "час", "часа", "часов"))
	}
	if minutes > 0 && days == 0 {
		parts = append(parts, plural(minutes, "минуту", "минуты", "минут"))
	}
	return strings.Join(parts, " ")
}

func plural(n int, one, few, many string) string {
	word := many
	switch {
	case n%10 == 1 && n%100 != 11:
		word = one
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 12 || n%100 > 14):
		word = few
	}
	return fmt.Sprintf("%d %s", n, word)
}

func holdUntil(ctx context.Context, deadline time.Time) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return
	}

	timer := time.NewTimer(remaining)
	defer timer.Stop()

	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func validCode(code string) bool {
	if len(code) != codeDigits {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (s *Service) ResendVerification(ctx context.Context, email string) (VerificationStatus, error) {
	deadline := time.Now().Add(answerFloor)
	status, err := s.resendVerification(ctx, email)
	holdUntil(ctx, deadline)
	return status, err
}

func (s *Service) resendVerification(ctx context.Context, email string) (VerificationStatus, error) {
	normalized := normalizeEmail(email)
	if err := validateEmail(normalized); err != nil {
		return VerificationStatus{}, err
	}

	now := time.Now().UTC()

	answer := VerificationStatus{
		ResendAvailableAt:        now.Add(s.cfg.ResendCooldown),
		ResendAvailableInSeconds: int(s.cfg.ResendCooldown.Round(time.Second).Seconds()),
	}

	account, err := s.store.GetByEmail(ctx, normalized)
	if errors.Is(err, storage.ErrNotFound) {
		return answer, nil
	}
	if err != nil {
		return VerificationStatus{}, err
	}
	if account.EmailVerified {
		return answer, nil
	}

	current, err := s.store.GetVerification(ctx, account.ID)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return VerificationStatus{}, err
	}
	if current != nil && now.Sub(current.SentAt) < s.cfg.ResendCooldown {
		return answer, nil
	}

	organizationName := ""
	if org, err := s.organizations.GetByID(ctx, account.OrganizationID); err == nil {
		organizationName = org.Name
	} else if !errors.Is(err, storage.ErrNotFound) {
		return VerificationStatus{}, err
	}

	if _, err := s.startVerification(ctx, account, organizationName, now); err != nil {
		return VerificationStatus{}, err
	}
	return answer, nil
}

func (s *Service) Organization(ctx context.Context, actor *User) (*organization.Organization, error) {
	org, err := s.organizations.GetByID(ctx, actor.OrganizationID)
	if err != nil {
		return nil, notFoundOr(err)
	}
	return org, nil
}

func (s *Service) UpdateOrganization(ctx context.Context, actor *User, inp UpdateOrganizationReq) (*organization.Organization, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.Role.Staff() {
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

func (s *Service) record(ctx context.Context, actor *User, action string, kind activity.Type, target string) {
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

func (s *Service) VerificationStatus(ctx context.Context, account *User) VerificationStatus {
	if account.EmailVerified {
		return VerificationStatus{EmailVerified: true}
	}

	current, err := s.store.GetVerification(ctx, account.ID)
	if err != nil {
		return VerificationStatus{}
	}
	return s.status(current)
}

func (s *Service) startSession(ctx context.Context, userID string, client SessionContext) (Tokens, error) {
	now := time.Now().UTC()

	accessToken, err := s.jwtManager.NewJWT(userID, s.cfg.AccessTokenTTL)
	if err != nil {
		return Tokens{}, err
	}

	refreshToken, err := secret.Token()
	if err != nil {
		return Tokens{}, err
	}

	session := &Session{
		UserID:    userID,
		UserAgent: client.UserAgent,
		IP:        client.IP,
		ExpiresAt: now.Add(s.cfg.RefreshTokenTTL),
		CreatedAt: now,
	}
	if err := s.sessions.Create(ctx, session, secret.Hash(refreshToken)); err != nil {
		return Tokens{}, err
	}

	return Tokens{AccessToken: accessToken, RefreshToken: refreshToken}, nil
}

func (s *Service) startVerification(ctx context.Context, account *User, organizationName string, now time.Time) (*Verification, error) {
	previous := ""
	if current, err := s.store.GetVerification(ctx, account.ID); err == nil {
		previous = current.CodeHash
	} else if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}

	code, hash, err := freshCode(previous)
	if err != nil {
		return nil, err
	}

	verification := &Verification{
		UserID:    account.ID,
		CodeHash:  hash,
		ExpiresAt: now.Add(s.cfg.VerificationTTL),
		SentAt:    now,
		CreatedAt: now,
	}
	if err := s.store.UpsertVerification(ctx, verification); err != nil {
		return nil, err
	}

	s.sendVerificationEmail(account, organizationName, code)
	return verification, nil
}

func freshCode(previousHash string) (code, hash string, err error) {
	for range codeAttempts {
		code, err = secret.Code(codeDigits)
		if err != nil {
			return "", "", err
		}
		hash = secret.Hash(code)
		if hash != previousHash {
			return code, hash, nil
		}
	}
	return "", "", errors.New("service: could not generate a code different from the previous one")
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

func (s *Service) sendVerificationEmail(account *User, organizationName, code string) {
	body, err := RenderActivationEmail(ActivationEmailData{
		Name:             account.Name,
		OrganizationName: organizationName,
		Code:             code,
		ExpiresIn:        humanDuration(s.cfg.VerificationTTL),
		SupportEmail:     s.cfg.SupportEmail,
	})
	if err != nil {
		slog.Error("render verification email failed", "email", account.Email, "error", err)
		return
	}

	s.sendAsync(mailer.Message{
		To:      account.Email,
		Subject: "Активация аккаунта",
		HTML:    body,
	})
}

package admin

import (
	"context"
	"errors"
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
	sessions      *SessionStore
	organizations *organization.Store
	activity      *activity.Service
	mailer        Mailer
	jwtManager    jwt.TokenManager
	cfg           Config
	background    *sync.WaitGroup
}

func NewService(store *Store, sessions *SessionStore, organizations *organization.Store, activityLog *activity.Service, mailer Mailer, jwtManager jwt.TokenManager, cfg Config) *Service {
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
		sessions:      sessions,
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
		ID:                storage.NewID(),
		OrganizationID:    orgID,
		Name:              ownerName,
		Email:             email,
		PasswordHash:      passwordHash,
		Role:              RoleOwner,
		Permissions:       []Permission{},
		AcceptedTerms:     true,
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
		return VerificationStatus{}, err
	}

	org := &organization.Organization{
		ID:       orgID,
		Name:     companyName,
		Slug:     slug,
		OwnerID:  owner.ID,
		TeamSize: inp.TeamSize,
		Status:   organization.StatusActive,
		// Мест столько же, сколько заявленный размер команды: единственное
		// известное на момент регистрации число. Меняется тарифом.
		SeatsLimit: inp.TeamSize,
		Locations:  []string{},
		// Сверка создаст сквад в панели, когда та будет доступна. Ответ
		// пользователю не ждёт панель: её недоступность не должна ломать
		// регистрацию — это худший момент для отказа.
		Dirty:     true,
		DirtyAt:   &now,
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

func (s *Service) SignIn(ctx context.Context, inp SignInUserReq, client SessionContext) (SignInUserRes, error) {
	account, err := s.store.GetByEmail(ctx, normalizeEmail(inp.Email))
	if errors.Is(err, storage.ErrNotFound) {
		// Единственное место, где нужен фиктивный хеш: без него ответ по
		// несуществующему адресу приходил бы заметно быстрее и выдавал,
		// зарегистрирован ли email. В ветке ниже bcrypt уже отработал.
		hasher.VerifyDummy()
		return SignInUserRes{}, apperr.ErrInvalidCredentials
	}
	if err != nil {
		return SignInUserRes{}, err
	}

	if !account.HasPassword() || !hasher.Verify(account.PasswordHash, inp.Password) {
		return SignInUserRes{}, apperr.ErrInvalidCredentials
	}

	tokens, err := s.startSession(ctx, account.ID, client)
	if err != nil {
		return SignInUserRes{}, err
	}

	if err := s.store.TouchLastVisit(ctx, account.ID, time.Now().UTC()); err != nil {
		slog.Error("touch last visit failed", "admin_id", account.ID, "error", err)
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

	accessToken, err := s.jwtManager.NewJWT(session.AdminID, s.cfg.AccessTokenTTL)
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

func (s *Service) LogoutAll(ctx context.Context, actor *Admin) error {
	return s.sessions.DeleteByAdmin(ctx, actor.ID)
}

func (s *Service) Sessions(ctx context.Context, actor *Admin) ([]Session, error) {
	return s.sessions.ListByAdmin(ctx, actor.ID, time.Now().UTC())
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

	// Смена пароля обрывает доступ везде: refresh-сессии удаляются, а выданные
	// access-токены перестают проходить проверку по password_changed_at.
	// Иначе тот, кто увёл пароль, оставался бы внутри и после его замены.
	if err := s.sessions.DeleteByAdmin(ctx, actor.ID); err != nil {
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
	if !account.HasPassword() {
		return nil, apperr.ErrUnauthorized
	}

	// Токен, выданный до смены пароля, больше не действует: иначе тот, кто увёл
	// пароль, продолжал бы работать до истечения access-токена.
	if !account.PasswordChangedAt.IsZero() && claims.IssuedAt.Before(account.PasswordChangedAt) {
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

// ResendVerification отвечает одинаково независимо от того, есть ли такой
// аккаунт и подтверждён ли он: ручка публичная, и разные ответы позволяли бы
// перебором адресов узнать, кто зарегистрирован в сервисе.
func (s *Service) ResendVerification(ctx context.Context, email string) (VerificationStatus, error) {
	normalized := normalizeEmail(email)
	if err := validateEmail(normalized); err != nil {
		return VerificationStatus{}, err
	}

	now := time.Now().UTC()

	// Ответ всегда один и тот же: пауза до следующей попытки отсчитывается от
	// текущего момента. Значение не зависит от того, существует ли аккаунт,
	// поэтому по нему нельзя отличить занятый адрес от свободного.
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

// startSession выдаёт пару токенов и заводит запись о сессии. В базе лежит
// только SHA-256 от refresh-токена: сам токен есть лишь у клиента, поэтому
// дамп базы не даёт войти под чужим аккаунтом.
func (s *Service) startSession(ctx context.Context, adminID string, client SessionContext) (Tokens, error) {
	now := time.Now().UTC()

	accessToken, err := s.jwtManager.NewJWT(adminID, s.cfg.AccessTokenTTL)
	if err != nil {
		return Tokens{}, err
	}

	refreshToken, err := secret.Token()
	if err != nil {
		return Tokens{}, err
	}

	session := &Session{
		AdminID:   adminID,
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

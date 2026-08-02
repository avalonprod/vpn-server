package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/crypto/bcrypt"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
)

const (
	minPasswordLen = 8
	// emailSendTimeout — потолок на фоновую отправку письма.
	emailSendTimeout = 30 * time.Second
)

// AuthService — регистрация, активация, вход и приём приглашений.
type AuthService struct {
	store  *store.Store
	mailer Mailer
	cfg    Config
}

// RegisterInput — данные регистрации команды с лендинга.
// Пароля здесь нет: владелец задаёт его сам по ссылке из письма.
type RegisterInput struct {
	Name          string   `json:"name"`          // имя владельца
	CompanyEmail  string   `json:"company_email"` // почта компании, она же логин
	CompanyName   string   `json:"company_name"`
	TeamSize      int      `json:"team_size"`
	ServerCodes   []string `json:"server_codes"` // выбранные локации из каталога
	AcceptedTerms bool     `json:"accepted_terms"`
}

// RegisterResult — ответ на регистрацию. Токена нет: сначала активация
// почты и создание пароля.
type RegisterResult struct {
	Admin        *model.Admin        `json:"admin"`
	Organization *model.Organization `json:"organization"`
	Activation   ActivationStatus    `json:"activation"`
}

// ActivationStatus — состояние ссылки активации для интерфейса:
// сколько она живёт и когда можно просить письмо повторно.
type ActivationStatus struct {
	// EmailQueued — письмо поставлено в отправку. Она идёт фоном,
	// результат виден в логах, а не в этом ответе.
	EmailQueued bool `json:"email_queued"`
	// ExpiresAt — до какого момента работает ссылка из письма.
	ExpiresAt time.Time `json:"expires_at"`
	// ExpiresInSeconds — то же самое в секундах, чтобы фронтенду
	// не пришлось сверять часы.
	ExpiresInSeconds int `json:"expires_in_seconds"`
	// ResendAvailableInSeconds — пауза до кнопки «Отправить ещё раз».
	ResendAvailableInSeconds int `json:"resend_available_in_seconds"`
}

// activationStatus собирает состояние активации на текущий момент.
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

// AuthResult — результат успешной аутентификации.
type AuthResult struct {
	Token        string              `json:"token"`
	ExpiresAt    time.Time           `json:"expires_at"`
	Admin        *model.Admin        `json:"admin"`
	Organization *model.Organization `json:"organization,omitempty"`
}

// Claims — полезная нагрузка JWT.
type Claims struct {
	jwt.RegisteredClaims
	OrganizationID string     `json:"org"`
	Role           model.Role `json:"role"`
}

// Register создаёт организацию и её владельца, после чего отправляет
// письмо со ссылкой активации.
func (s *AuthService) Register(ctx context.Context, in RegisterInput) (*RegisterResult, error) {
	companyName := strings.TrimSpace(in.CompanyName)
	ownerName := strings.TrimSpace(in.Name)
	email := normalizeEmail(in.CompanyEmail)

	if companyName == "" {
		return nil, invalid("company_name is required")
	}
	if ownerName == "" {
		return nil, invalid("name is required")
	}
	if err := validateEmail(email); err != nil {
		return nil, err
	}
	if in.TeamSize < 1 {
		return nil, invalid("team_size must be at least 1")
	}
	if !in.AcceptedTerms {
		return nil, invalid("terms must be accepted")
	}

	// Сумму и валюту считает backend по каталогу: с фронта приходят
	// только коды выбранных локаций.
	selected, err := s.selectServers(ctx, in.ServerCodes)
	if err != nil {
		return nil, err
	}

	// Пароль владелец задаёт сам на странице создания пароля,
	// сюда он не приходит и здесь не генерируется.
	activationToken, err := randomToken()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	orgID := bson.NewObjectID()
	ownerID := bson.NewObjectID()

	owner := &model.Admin{
		ID:             ownerID,
		OrganizationID: orgID,
		Name:           ownerName,
		Email:          email,
		// PasswordHash пустой до тех пор, пока владелец не задаст пароль.
		Role: model.RoleOwner,
		// У владельца нет списка доступов — ему разрешено всё.
		Permissions:         []model.Permission{},
		AcceptedTerms:       true,
		EmailVerified:       false,
		ActivationToken:     activationToken,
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
		OwnerID:         ownerID,
		TeamSize:        in.TeamSize,
		SelectedServers: selected.Servers,
		TotalAmount:     selected.Total,
		Currency:        selected.Currency,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.store.Organizations.Create(ctx, org); err != nil {
		// Откатываем владельца, чтобы не осталось админа без организации.
		_ = s.store.Admins.Delete(ctx, ownerID)
		return nil, err
	}

	s.sendActivationEmailAsync(owner, org, activationToken)

	return &RegisterResult{
		Admin:        owner,
		Organization: org,
		Activation:   s.activationStatus(owner.ActivationExpiresAt, owner.ActivationSentAt),
	}, nil
}

// ResendActivation отправляет письмо активации повторно.
// Между отправками выдерживается пауза ResendCooldown.
func (s *AuthService) ResendActivation(ctx context.Context, email string) (*ActivationStatus, error) {
	admin, err := s.store.Admins.GetByEmail(ctx, normalizeEmail(email))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// Пароль уже создан — активировать нечего.
	if admin.PasswordHash != "" {
		return nil, ErrAlreadyActivated
	}

	now := time.Now().UTC()
	if wait := s.cfg.ResendCooldown - now.Sub(admin.ActivationSentAt); wait > 0 {
		return nil, &TooManyRequestsError{
			Message:    fmt.Sprintf("activation email was already sent, try again in %d seconds", int(wait.Round(time.Second).Seconds())),
			RetryAfter: wait,
		}
	}

	// Новый токен: старая ссылка перестаёт работать, срок жизни считается заново.
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	expiresAt := now.Add(s.cfg.ActivationTTL)

	if err := s.store.Admins.Update(ctx, admin.ID, bson.M{
		"activation_token":      token,
		"activation_expires_at": expiresAt,
		"activation_sent_at":    now,
		"updated_at":            now,
	}); err != nil {
		return nil, err
	}

	org, err := s.store.Organizations.GetByID(ctx, admin.OrganizationID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if org == nil {
		org = &model.Organization{}
	}

	s.sendActivationEmailAsync(admin, org, token)

	status := s.activationStatus(expiresAt, now)
	return &status, nil
}

// sendActivationEmailAsync отправляет письмо фоном: почтовый сервер бывает
// медленным или недоступным, и HTTP-запрос не должен этого ждать.
func (s *AuthService) sendActivationEmailAsync(admin *model.Admin, org *model.Organization, token string) {
	go func() {
		// Контекст запроса уже закрыт — берём свой.
		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		defer cancel()

		if err := s.sendActivationEmail(ctx, admin, org, token); err != nil {
			slog.Error("activation email failed", "email", admin.Email, "error", err)
		}
	}()
}

// selectedServers — результат разбора выбранных локаций.
type selectedServers struct {
	Servers  []model.SelectedServer
	Total    float64
	Currency string
}

// selectServers разворачивает коды локаций в выбранные серверы и считает сумму.
// Каталог берётся из базы, цены и валюта копируются на момент регистрации.
func (s *AuthService) selectServers(ctx context.Context, codes []string) (*selectedServers, error) {
	if len(codes) == 0 {
		return nil, invalid("server_codes must contain at least one server")
	}

	// Порядок кодов из запроса сохраняем, дубликаты убираем.
	wanted := make([]string, 0, len(codes))
	seen := make(map[string]struct{}, len(codes))
	for _, raw := range codes {
		code := strings.ToLower(strings.TrimSpace(raw))
		if code == "" {
			return nil, invalid("server_codes must not contain empty values")
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		wanted = append(wanted, code)
	}

	found, err := s.store.Locations.ListByCodes(ctx, wanted)
	if err != nil {
		return nil, err
	}

	byCode := make(map[string]model.ServerLocation, len(found))
	for _, location := range found {
		byCode[location.Code] = location
	}

	result := &selectedServers{Servers: make([]model.SelectedServer, 0, len(wanted))}
	for _, code := range wanted {
		location, ok := byCode[code]
		if !ok {
			return nil, invalid("unknown server code: %s", code)
		}

		currency := normalizeCurrency(location.Currency)
		if currency == "" {
			currency = s.cfg.DefaultCurrency
		}
		// Складывать цены в разных валютах нельзя.
		if result.Currency == "" {
			result.Currency = currency
		} else if result.Currency != currency {
			return nil, invalid("selected servers have different currencies: %s and %s", result.Currency, currency)
		}

		result.Servers = append(result.Servers, model.SelectedServer{
			Code:     location.Code,
			Name:     location.Name,
			City:     location.City,
			Country:  location.Country,
			Price:    location.PricePerMonth,
			Currency: currency,
		})
		result.Total += location.PricePerMonth
	}

	return result, nil
}

func normalizeCurrency(currency string) string {
	return strings.ToUpper(strings.TrimSpace(currency))
}

func (s *AuthService) sendActivationEmail(ctx context.Context, owner *model.Admin, org *model.Organization, token string) error {
	body, err := renderActivationEmail(activationEmailData{
		OwnerName:     owner.Name,
		CompanyName:   org.Name,
		Login:         owner.Email,
		ActivationURL: s.cfg.PublicURL + "/api/v1/auth/activate?token=" + url.QueryEscape(token),
	})
	if err != nil {
		return err
	}
	return s.mailer.Send(ctx, owner.Email, "Активация аккаунта", body)
}

// activationAdmin находит владельца по токену активации и проверяет срок.
func (s *AuthService) activationAdmin(ctx context.Context, token string) (*model.Admin, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrActivationInvalid
	}

	admin, err := s.store.Admins.GetByActivationToken(ctx, token)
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

// Activate подтверждает почту по ссылке из письма.
// Токен не гасится: он ещё нужен фронтенду, чтобы создать пароль.
func (s *AuthService) Activate(ctx context.Context, token string) error {
	admin, err := s.activationAdmin(ctx, token)
	if err != nil {
		return err
	}
	if admin.EmailVerified {
		return nil
	}

	now := time.Now().UTC()
	return s.store.Admins.Update(ctx, admin.ID, bson.M{
		"email_verified": true,
		"activated_at":   now,
		"updated_at":     now,
	})
}

// ActivationInfo — данные для страницы создания пароля.
type ActivationInfo struct {
	Email            string    `json:"email"`
	Name             string    `json:"name"`
	OrganizationName string    `json:"organization_name"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// ActivationInfo возвращает данные владельца по токену,
// чтобы фронтенд мог показать, для кого создаётся пароль.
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

// SetPasswordInput — создание пароля по токену из письма.
type SetPasswordInput struct {
	Token           string `json:"token"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
}

// SetPassword задаёт пароль владельца и гасит токен активации.
// После этого можно логиниться парой email/пароль.
func (s *AuthService) SetPassword(ctx context.Context, in SetPasswordInput) error {
	admin, err := s.activationAdmin(ctx, in.Token)
	if err != nil {
		return err
	}
	if err := validatePassword(in.Password, in.PasswordConfirm); err != nil {
		return err
	}

	hash, err := hashPassword(in.Password)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	set := bson.M{
		"password_hash": hash,
		// Пароль задан по ссылке из письма — почта тем самым подтверждена.
		"email_verified":   true,
		"activation_token": "",
		"updated_at":       now,
	}
	if admin.ActivatedAt == nil {
		set["activated_at"] = now
	}

	return s.store.Admins.Update(ctx, admin.ID, set)
}

// Login проверяет пару email/пароль и выдаёт токен.
func (s *AuthService) Login(ctx context.Context, email, password string) (*AuthResult, error) {
	admin, err := s.store.Admins.GetByEmail(ctx, normalizeEmail(email))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}

	// Пароль ещё не создан по ссылке из письма.
	if admin.PasswordHash == "" {
		return nil, ErrPasswordNotSet
	}
	if bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(password)) != nil {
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

// InviteInfo возвращает приглашение по токену (для формы принятия).
func (s *AuthService) InviteInfo(ctx context.Context, token string) (*model.Invite, error) {
	invite, err := s.store.Invites.GetByToken(ctx, token)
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

// AcceptInviteInput — данные для принятия приглашения.
type AcceptInviteInput struct {
	Name            string `json:"name"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
	AcceptedTerms   bool   `json:"accepted_terms"`
}

// AcceptInvite создаёт админа по приглашению и сразу логинит его.
func (s *AuthService) AcceptInvite(ctx context.Context, token string, in AcceptInviteInput) (*AuthResult, error) {
	invite, err := s.InviteInfo(ctx, token)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = invite.Name
	}
	if name == "" {
		return nil, invalid("name is required")
	}
	if err := validatePassword(in.Password, in.PasswordConfirm); err != nil {
		return nil, err
	}
	if !in.AcceptedTerms {
		return nil, invalid("terms must be accepted")
	}

	hash, err := hashPassword(in.Password)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	admin := &model.Admin{
		OrganizationID: invite.OrganizationID,
		Name:           name,
		Email:          invite.Email,
		PasswordHash:   hash,
		Role:           model.RoleAdmin,
		Permissions:    invite.Permissions,
		AcceptedTerms:  true,
		// Ссылка на инвайт пришла на эту почту — считаем её подтверждённой.
		EmailVerified: true,
		ActivatedAt:   &now,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.Admins.Create(ctx, admin); err != nil {
		if errors.Is(err, store.ErrEmailExists) {
			return nil, ErrEmailExists
		}
		return nil, err
	}

	if err := s.store.Invites.Update(ctx, invite.ID, bson.M{"accepted_at": now}); err != nil {
		return nil, err
	}

	org, err := s.store.Organizations.GetByID(ctx, admin.OrganizationID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	return s.newAuthResult(admin, org)
}

// Authenticate разбирает JWT и возвращает текущего админа.
func (s *AuthService) Authenticate(ctx context.Context, token string) (*model.Admin, error) {
	claims := &Claims{}
	parsed, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(s.cfg.JWTSecret), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil || !parsed.Valid {
		return nil, ErrUnauthorized
	}

	id, err := bson.ObjectIDFromHex(claims.Subject)
	if err != nil {
		return nil, ErrUnauthorized
	}

	admin, err := s.store.Admins.GetByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	return admin, nil
}

func (s *AuthService) newAuthResult(admin *model.Admin, org *model.Organization) (*AuthResult, error) {
	now := time.Now().UTC()
	expiresAt := now.Add(s.cfg.JWTTTL)

	claims := &Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   admin.ID.Hex(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
		OrganizationID: admin.OrganizationID.Hex(),
		Role:           admin.Role,
	}

	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.cfg.JWTSecret))
	if err != nil {
		return nil, fmt.Errorf("service: sign token: %w", err)
	}

	return &AuthResult{
		Token:        signed,
		ExpiresAt:    expiresAt,
		Admin:        admin,
		Organization: org,
	}, nil
}

func hashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("service: hash password: %w", err)
	}
	return string(hash), nil
}

func validatePassword(password, confirm string) error {
	if len(password) < minPasswordLen {
		return invalid("password must be at least %d characters", minPasswordLen)
	}
	if password != confirm {
		return invalid("passwords do not match")
	}
	return nil
}

func validateEmail(email string) error {
	if email == "" {
		return invalid("email is required")
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return invalid("email is not valid")
	}
	return nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// randomToken генерирует случайный токен приглашения.
func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("service: random token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

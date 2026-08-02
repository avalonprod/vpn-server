package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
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

const minPasswordLen = 8

// AuthService — регистрация, активация, вход и приём приглашений.
type AuthService struct {
	store  *store.Store
	mailer Mailer
	cfg    Config
}

// RegisterInput — данные регистрации команды.
// Пароль владельца backend генерирует сам и отправляет письмом.
type RegisterInput struct {
	Name          string   `json:"name"`          // имя владельца
	CompanyEmail  string   `json:"company_email"` // почта компании, она же логин
	CompanyName   string   `json:"company_name"`
	TeamSize      int      `json:"team_size"`
	ServerCodes   []string `json:"server_codes"` // выбранные локации из каталога
	TotalAmount   float64  `json:"total_amount"` // сумма с фронта, сверяется с каталогом
	Currency      string   `json:"currency"`     // необязательно, тоже сверяется
	AcceptedTerms bool     `json:"accepted_terms"`
}

// RegisterResult — ответ на регистрацию. Токена нет: сначала активация почты.
type RegisterResult struct {
	Admin        *model.Admin        `json:"admin"`
	Organization *model.Organization `json:"organization"`
	EmailSent    bool                `json:"email_sent"`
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
// письмо с логином, паролем и ссылкой активации.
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

	selected, err := s.selectServers(ctx, in.ServerCodes)
	if err != nil {
		return nil, err
	}
	// Сумма с фронта — не источник правды, только сверка.
	if in.TotalAmount != 0 && math.Abs(in.TotalAmount-selected.Total) > 0.01 {
		return nil, invalid("total_amount does not match selected servers: expected %.2f %s",
			selected.Total, selected.Currency)
	}
	// Валюту тоже сверяем, если фронт её прислал.
	if in.Currency != "" && normalizeCurrency(in.Currency) != selected.Currency {
		return nil, invalid("currency does not match selected servers: expected %s", selected.Currency)
	}

	password, err := generatePassword()
	if err != nil {
		return nil, err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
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
		PasswordHash:   hash,
		Role:           model.RoleOwner,
		// У владельца нет списка доступов — ему разрешено всё.
		Permissions:         []model.Permission{},
		AcceptedTerms:       true,
		EmailVerified:       false,
		ActivationToken:     activationToken,
		ActivationExpiresAt: now.Add(s.cfg.ActivationTTL),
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

	emailSent := true
	if err := s.sendActivationEmail(ctx, owner, org, password, activationToken); err != nil {
		// Аккаунт уже создан — регистрацию не валим, но фиксируем проблему.
		slog.Error("activation email failed", "email", email, "error", err)
		emailSent = false
	}

	return &RegisterResult{Admin: owner, Organization: org, EmailSent: emailSent}, nil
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

func (s *AuthService) sendActivationEmail(ctx context.Context, owner *model.Admin, org *model.Organization, password, token string) error {
	body, err := renderActivationEmail(activationEmailData{
		OwnerName:     owner.Name,
		CompanyName:   org.Name,
		Login:         owner.Email,
		Password:      password,
		ActivationURL: s.cfg.PublicURL + "/api/v1/auth/activate?token=" + url.QueryEscape(token),
	})
	if err != nil {
		return err
	}
	return s.mailer.Send(ctx, owner.Email, "Активация аккаунта", body)
}

// Activate подтверждает почту по токену из письма.
func (s *AuthService) Activate(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return ErrActivationInvalid
	}

	admin, err := s.store.Admins.GetByActivationToken(ctx, token)
	if errors.Is(err, store.ErrNotFound) {
		return ErrActivationInvalid
	}
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	if now.After(admin.ActivationExpiresAt) {
		return ErrActivationInvalid
	}

	return s.store.Admins.Update(ctx, admin.ID, bson.M{
		"email_verified":   true,
		"activated_at":     now,
		"activation_token": "",
		"updated_at":       now,
	})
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

// passwordAlphabet — без похожих символов (0/O, 1/l/I), чтобы пароль
// из письма можно было спокойно перепечатать руками.
const passwordAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// generatePassword создаёт пароль владельца, который уходит письмом.
func generatePassword() (string, error) {
	const length = 14

	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("service: generate password: %w", err)
	}
	for i, b := range buf {
		buf[i] = passwordAlphabet[int(b)%len(passwordAlphabet)]
	}
	return string(buf), nil
}

// randomToken генерирует случайный токен приглашения.
func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("service: random token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

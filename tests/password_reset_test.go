package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

var resetLinkInLetter = regexp.MustCompile(`\?reset=([0-9a-f]{64})`)

func (b *letterbox) resetTokens(t *testing.T) []string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()

	out := make([]string, 0, len(b.letters))
	for _, letter := range b.letters {
		found := map[string]bool{}
		for _, m := range resetLinkInLetter.FindAllStringSubmatch(letter, -1) {
			found[m[1]] = true
		}
		if len(found) == 0 {
			continue
		}
		if len(found) != 1 {
			t.Fatalf("в письме должна быть ровно одна ссылка, нашли %d", len(found))
		}
		for token := range found {
			out = append(out, token)
		}
	}
	return out
}

type reset struct {
	service  *user.Service
	sessions *user.SessionStore
	store    *user.Store
	orgs     *organization.Store
	mail     *letterbox
	db       *mongo.Database
	router   http.Handler
}

func newReset(t *testing.T, ttl, cooldown time.Duration) *reset {
	t.Helper()
	ctx := context.Background()

	db := testDB(t)
	users := user.NewStore(db)
	sessions := user.NewSessionStore(db)
	orgs := organization.NewStore(db)
	logs := activity.NewStore(db, time.Hour)

	for _, store := range []interface{ EnsureIndexes(context.Context) error }{users, sessions, orgs, logs} {
		if err := store.EnsureIndexes(ctx); err != nil {
			t.Fatalf("indexes: %v", err)
		}
	}

	tokens, err := jwt.NewManager(testSecret)
	if err != nil {
		t.Fatalf("jwt: %v", err)
	}

	box := &letterbox{}
	activityLog := activity.NewService(logs)
	service := user.NewService(users, sessions, orgs, activityLog, nil, box, tokens, user.Config{
		VerificationTTL:  2 * time.Minute,
		ResendCooldown:   cooldown,
		PasswordResetTTL: ttl,
		FrontendURL:      "http://localhost:3000",
	})

	billingService := billing.NewService(nil, nil, activityLog, nil, nil, nil, nil, billing.Config{})

	return &reset{
		service:  service,
		sessions: sessions,
		store:    users,
		orgs:     orgs,
		mail:     box,
		db:       db,
		router:   api.New(service, server.NewService(nil), billingService, api.Config{}).Router(),
	}
}

func (r *reset) owner(t *testing.T, email string) *user.User {
	t.Helper()
	ctx := context.Background()

	if _, err := r.service.SignUp(ctx, user.SignUpUserReq{
		Name:            "Роман",
		CompanyName:     "Acme " + email,
		TeamSize:        5,
		Contact:         "@roman",
		Email:           email,
		Password:        "supersecret",
		PasswordConfirm: "supersecret",
		AcceptedTerms:   true,
	}); err != nil {
		t.Fatalf("регистрация %s: %v", email, err)
	}
	r.service.WaitBackground()

	account, err := r.store.GetByEmail(ctx, strings.ToLower(email))
	if err != nil {
		t.Fatalf("чтение аккаунта: %v", err)
	}
	if err := r.orgs.SetSeatsLimit(ctx, account.OrganizationID, 10, time.Now().UTC()); err != nil {
		t.Fatalf("места: %v", err)
	}
	return account
}

func (r *reset) verifiedOwner(t *testing.T, email string) *user.User {
	t.Helper()
	ctx := context.Background()

	r.owner(t, email)
	if err := r.service.VerifyEmail(ctx, email, r.mail.last(t)); err != nil {
		t.Fatalf("подтверждение почты %s: %v", email, err)
	}

	account, err := r.store.GetByEmail(ctx, strings.ToLower(email))
	if err != nil {
		t.Fatalf("чтение аккаунта: %v", err)
	}
	return account
}

func (r *reset) forgot(t *testing.T, email string) string {
	t.Helper()

	before := len(r.mail.resetTokens(t))
	if _, err := r.service.ForgotPassword(context.Background(), email); err != nil {
		t.Fatalf("запрос восстановления: %v", err)
	}
	r.service.WaitBackground()

	tokens := r.mail.resetTokens(t)
	if len(tokens) != before+1 {
		t.Fatalf("ждали одно письмо восстановления, всего их %d (было %d)", len(tokens), before)
	}
	return tokens[len(tokens)-1]
}

func (r *reset) apply(token, password string) error {
	return r.service.ResetPassword(context.Background(), user.ResetPasswordReq{
		Token:           token,
		Password:        password,
		PasswordConfirm: password,
	})
}

func (r *reset) signIn(t *testing.T, email, password string) (user.Tokens, error) {
	t.Helper()

	res, err := r.service.SignIn(context.Background(),
		user.SignInUserReq{Email: email, Password: password}, user.SessionContext{})
	return res.Tokens, err
}

func (r *reset) storedLinks(t *testing.T) int64 {
	t.Helper()

	count, err := r.db.Collection("password_resets").CountDocuments(context.Background(), bson.M{})
	if err != nil {
		t.Fatalf("подсчёт ссылок: %v", err)
	}
	return count
}

func TestForgotPasswordLetsTheOwnerSetANewPassword(t *testing.T) {
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")

	token := r.forgot(t, "own@acme.com")
	if err := r.apply(token, "brand-new-secret"); err != nil {
		t.Fatalf("смена пароля: %v", err)
	}

	if _, err := r.signIn(t, "own@acme.com", "brand-new-secret"); err != nil {
		t.Fatalf("вход с новым паролем: %v", err)
	}
	if _, err := r.signIn(t, "own@acme.com", "supersecret"); err == nil {
		t.Fatal("старый пароль всё ещё пускает")
	}
}

func TestResetLinkIsStoredOnlyAsHash(t *testing.T) {
	r := newReset(t, 30*time.Minute, time.Millisecond)
	account := r.owner(t, "own@acme.com")
	token := r.forgot(t, "own@acme.com")

	var stored struct {
		UserID    bson.ObjectID `bson:"user_id"`
		TokenHash string        `bson:"token_hash"`
	}
	err := r.db.Collection("password_resets").
		FindOne(context.Background(), bson.M{}).Decode(&stored)
	if err != nil {
		t.Fatalf("чтение ссылки: %v", err)
	}

	if stored.UserID.Hex() != account.ID {
		t.Fatalf("ссылка привязана к чужому аккаунту: %s", stored.UserID.Hex())
	}
	if stored.TokenHash != secret.Hash(token) {
		t.Fatal("в базе лежит не SHA-256 от токена из письма")
	}
	if strings.Contains(stored.TokenHash, token) {
		t.Fatal("сырой токен попал в базу: дамп базы отдал бы чужие аккаунты")
	}
}

func TestResetLinkIsSingleUse(t *testing.T) {
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")
	token := r.forgot(t, "own@acme.com")

	if err := r.apply(token, "brand-new-secret"); err != nil {
		t.Fatalf("первая смена: %v", err)
	}
	if left := r.storedLinks(t); left != 0 {
		t.Fatalf("после смены в базе осталось ссылок: %d", left)
	}

	err := r.apply(token, "another-secret-1")
	if !errors.Is(err, apperr.ErrPasswordResetInvalid) {
		t.Fatalf("та же ссылка сработала второй раз: %v", err)
	}
	if _, err := r.signIn(t, "own@acme.com", "another-secret-1"); err == nil {
		t.Fatal("вторая смена всё-таки записала пароль")
	}
}

func TestConcurrentUseOfTheSameResetLinkSucceedsOnce(t *testing.T) {
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")
	token := r.forgot(t, "own@acme.com")

	const racers = 8

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		success int
	)

	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start

			if err := r.apply(token, fmt.Sprintf("racer-secret-%d", i)); err == nil {
				mu.Lock()
				success++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()

	if success != 1 {
		t.Fatalf("успешных смен %d, ждали ровно одну: гашение обязано быть атомарным", success)
	}
	if left := r.storedLinks(t); left != 0 {
		t.Fatalf("после гонки в базе осталось ссылок: %d", left)
	}
}

func TestNewResetLinkCancelsThePreviousOne(t *testing.T) {
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")

	first := r.forgot(t, "own@acme.com")
	time.Sleep(5 * time.Millisecond)
	second := r.forgot(t, "own@acme.com")

	if first == second {
		t.Fatal("второе письмо повторило прежний токен")
	}
	if left := r.storedLinks(t); left != 1 {
		t.Fatalf("ссылок в базе %d, на человека должна быть одна", left)
	}

	if err := r.apply(first, "brand-new-secret"); !errors.Is(err, apperr.ErrPasswordResetInvalid) {
		t.Fatalf("прежняя ссылка обязана умереть после новой: %v", err)
	}
	if err := r.apply(second, "brand-new-secret"); err != nil {
		t.Fatalf("последняя ссылка не сработала: %v", err)
	}
}

func TestResetKeepsTheCooldownBetweenLetters(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, 2*time.Minute)
	r.owner(t, "own@acme.com")

	for range 3 {
		if _, err := r.service.ForgotPassword(ctx, "own@acme.com"); err != nil {
			t.Fatalf("запрос восстановления: %v", err)
		}
	}
	r.service.WaitBackground()

	if sent := len(r.mail.resetTokens(t)); sent != 1 {
		t.Fatalf("писем восстановления %d, пауза в две минуты обязана оставить одно", sent)
	}
}

func TestPasswordResetEndsEverySession(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")

	phone, err := r.signIn(t, "own@acme.com", "supersecret")
	if err != nil {
		t.Fatalf("вход с телефона: %v", err)
	}
	laptop, err := r.signIn(t, "own@acme.com", "supersecret")
	if err != nil {
		t.Fatalf("вход с ноутбука: %v", err)
	}

	token := r.forgot(t, "own@acme.com")
	if err := r.apply(token, "brand-new-secret"); err != nil {
		t.Fatalf("смена пароля: %v", err)
	}

	for name, pair := range map[string]user.Tokens{"телефон": phone, "ноутбук": laptop} {
		if _, err := r.service.Refresh(ctx, pair.RefreshToken); err == nil {
			t.Fatalf("%s: refresh-токен пережил смену пароля", name)
		}
		if _, err := r.service.Authenticate(ctx, pair.AccessToken); err == nil {
			t.Fatalf("%s: access-токен пережил смену пароля", name)
		}
	}
}

func TestForgotPasswordDoesNotRevealWhetherAccountExists(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")

	known, err := r.service.ForgotPassword(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("известный адрес: %v", err)
	}
	unknown, err := r.service.ForgotPassword(ctx, "nobody@acme.com")
	if err != nil {
		t.Fatalf("неизвестный адрес: %v", err)
	}
	repeat, err := r.service.ForgotPassword(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("повтор: %v", err)
	}

	if known.ResendAvailableInSeconds != unknown.ResendAvailableInSeconds ||
		known.ResendAvailableInSeconds != repeat.ResendAvailableInSeconds {
		t.Fatalf("ответы различаются: %d, %d, %d", known.ResendAvailableInSeconds,
			unknown.ResendAvailableInSeconds, repeat.ResendAvailableInSeconds)
	}
}

func TestForgotPasswordAnswerTimeDoesNotRevealWhetherAccountExists(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, 2*time.Minute)
	r.owner(t, "own@acme.com")

	const floor = 150 * time.Millisecond

	measure := func(email string) time.Duration {
		started := time.Now()
		if _, err := r.service.ForgotPassword(ctx, email); err != nil {
			t.Fatalf("%s: %v", email, err)
		}
		return time.Since(started)
	}

	known := measure("own@acme.com")
	unknown := measure("nobody@acme.com")

	if known < floor || unknown < floor {
		t.Fatalf("ответ быстрее пола в %s: известный %s, неизвестный %s", floor, known, unknown)
	}

	drift := known - unknown
	if drift < 0 {
		drift = -drift
	}
	if drift > 40*time.Millisecond {
		t.Fatalf("разница во времени ответа %s читается по сети: известный %s, неизвестный %s",
			drift, known, unknown)
	}
}

func TestResetLinkGoesOnlyToAccountsThatCanSignIn(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, time.Millisecond)
	owner := r.verifiedOwner(t, "own@acme.com")

	employee, err := r.service.Create(ctx, owner, user.CreateUserReq{
		Email: "staff@acme.com", Name: "Сотрудник", Role: user.RoleUser,
	})
	if err != nil {
		t.Fatalf("создание сотрудника: %v", err)
	}

	if _, err := r.service.Create(ctx, owner, user.CreateUserReq{
		Email: "admin@acme.com", Name: "Админ", Role: user.RoleAdmin,
	}); err != nil {
		t.Fatalf("создание админа: %v", err)
	}

	suspended := user.StatusSuspended
	if _, err := r.service.Update(ctx, owner, employee.ID,
		user.UpdateUserReq{Status: &suspended}); err != nil {
		t.Fatalf("блокировка: %v", err)
	}
	r.service.WaitBackground()

	before := len(r.mail.resetTokens(t))
	for _, email := range []string{"staff@acme.com", "admin@acme.com", "nobody@acme.com"} {
		if _, err := r.service.ForgotPassword(ctx, email); err != nil {
			t.Fatalf("%s: %v", email, err)
		}
	}
	r.service.WaitBackground()

	if sent := len(r.mail.resetTokens(t)); sent != before {
		t.Fatalf("ушло %d лишних писем: восстановление доступно только активному персоналу с паролем",
			sent-before)
	}
	if links := r.storedLinks(t); links != 0 {
		t.Fatalf("в базе завелось %d ссылок для тех, кто не входит в панель", links)
	}
}

func TestResetLinkDiesWhenTheAccountIsSuspended(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, time.Millisecond)
	owner := r.verifiedOwner(t, "own@acme.com")

	admin, err := r.service.Create(ctx, owner, user.CreateUserReq{
		Email: "admin@acme.com", Name: "Админ", Role: user.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("создание админа: %v", err)
	}
	if err := r.service.AcceptInvite(ctx, user.AcceptInviteReq{
		Token:           inviteTokenFromLetters(t, r.mail),
		Name:            "Админ",
		Password:        "supersecret",
		PasswordConfirm: "supersecret",
	}); err != nil {
		t.Fatalf("принятие приглашения: %v", err)
	}
	r.service.WaitBackground()

	token := r.forgot(t, "admin@acme.com")

	suspended := user.StatusSuspended
	if _, err := r.service.Update(ctx, owner, admin.ID,
		user.UpdateUserReq{Status: &suspended}); err != nil {
		t.Fatalf("блокировка: %v", err)
	}

	if err := r.apply(token, "brand-new-secret"); !errors.Is(err, apperr.ErrPasswordResetInvalid) {
		t.Fatalf("ссылка сработала у заблокированного: %v", err)
	}
	if _, err := r.service.PasswordResetInfo(ctx, token); !errors.Is(err, apperr.ErrPasswordResetInvalid) {
		t.Fatalf("данные ссылки отдались заблокированному: %v", err)
	}
}

var inviteLinkInLetter = regexp.MustCompile(`\?invite=([0-9a-f]{64})`)

func inviteTokenFromLetters(t *testing.T, box *letterbox) string {
	t.Helper()
	box.mu.Lock()
	defer box.mu.Unlock()

	for i := len(box.letters) - 1; i >= 0; i-- {
		if m := inviteLinkInLetter.FindStringSubmatch(box.letters[i]); m != nil {
			return m[1]
		}
	}
	t.Fatal("письма с приглашением не было")
	return ""
}

func TestExpiredResetLinkIsRejected(t *testing.T) {
	r := newReset(t, 300*time.Millisecond, time.Millisecond)
	r.owner(t, "own@acme.com")
	token := r.forgot(t, "own@acme.com")

	time.Sleep(400 * time.Millisecond)

	if err := r.apply(token, "brand-new-secret"); !errors.Is(err, apperr.ErrPasswordResetInvalid) {
		t.Fatalf("просроченная ссылка принята: %v", err)
	}
	if _, err := r.signIn(t, "own@acme.com", "supersecret"); err != nil {
		t.Fatalf("пароль изменился по просроченной ссылке: %v", err)
	}
}

func TestBadNewPasswordDoesNotBurnTheResetLink(t *testing.T) {
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")
	token := r.forgot(t, "own@acme.com")

	cases := []struct {
		name string
		req  user.ResetPasswordReq
	}{
		{"короткий", user.ResetPasswordReq{Token: token, Password: "short", PasswordConfirm: "short"}},
		{"не совпал", user.ResetPasswordReq{Token: token, Password: "supersecret", PasswordConfirm: "other-one"}},
		{"пустой", user.ResetPasswordReq{Token: token}},
	}

	for _, c := range cases {
		err := r.service.ResetPassword(context.Background(), c.req)
		if err == nil {
			t.Fatalf("%s: пароль принят", c.name)
		}
		if errors.Is(err, apperr.ErrPasswordResetInvalid) {
			t.Fatalf("%s: ошибка в пароле сожгла ссылку", c.name)
		}
	}

	if err := r.apply(token, "brand-new-secret"); err != nil {
		t.Fatalf("ссылка не пережила опечатку в форме: %v", err)
	}
}

func TestChangingPasswordCancelsThePendingResetLink(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, time.Millisecond)
	account := r.owner(t, "own@acme.com")

	token := r.forgot(t, "own@acme.com")

	if err := r.service.UpdatePassword(ctx, account, user.UpdatePasswordReq{
		CurrentPassword:    "supersecret",
		NewPassword:        "chosen-by-owner",
		NewPasswordConfirm: "chosen-by-owner",
	}); err != nil {
		t.Fatalf("смена пароля: %v", err)
	}

	if err := r.apply(token, "taken-over"); !errors.Is(err, apperr.ErrPasswordResetInvalid) {
		t.Fatalf("ссылка пережила смену пароля владельцем: %v", err)
	}
	if _, err := r.signIn(t, "own@acme.com", "chosen-by-owner"); err != nil {
		t.Fatalf("пароль владельца перебит по старой ссылке: %v", err)
	}
}

func TestResetLinkTouchesOnlyItsOwnAccount(t *testing.T) {
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "first@acme.com")
	r.owner(t, "second@acme.com")

	token := r.forgot(t, "first@acme.com")
	if err := r.apply(token, "brand-new-secret"); err != nil {
		t.Fatalf("смена пароля: %v", err)
	}

	if _, err := r.signIn(t, "second@acme.com", "supersecret"); err != nil {
		t.Fatalf("чужой пароль изменился: %v", err)
	}
	if _, err := r.signIn(t, "second@acme.com", "brand-new-secret"); err == nil {
		t.Fatal("ссылка одного аккаунта сменила пароль другому")
	}
}

func TestResetLinkDoesNotVerifyEmail(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")

	token := r.forgot(t, "own@acme.com")
	if err := r.apply(token, "brand-new-secret"); err != nil {
		t.Fatalf("смена пароля: %v", err)
	}

	account, err := r.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("чтение аккаунта: %v", err)
	}
	if account.EmailVerified {
		t.Fatal("переход по ссылке подтвердил почту: это второй путь мимо кода из письма")
	}
}

func TestPasswordResetInfoDoesNotSpendTheLink(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, time.Millisecond)
	account := r.owner(t, "own@acme.com")
	token := r.forgot(t, "own@acme.com")

	info, err := r.service.PasswordResetInfo(ctx, token)
	if err != nil {
		t.Fatalf("данные ссылки: %v", err)
	}
	if info.Email != account.Email {
		t.Fatalf("ссылка показала чужой адрес: %q", info.Email)
	}
	if info.ExpiresAt.IsZero() {
		t.Fatal("срок ссылки не отдан: форме нечего показать")
	}

	if err := r.apply(token, "brand-new-secret"); err != nil {
		t.Fatalf("проверка ссылки её израсходовала: %v", err)
	}
}

func TestUnknownResetTokenAnswersLikeAnExpiredOne(t *testing.T) {
	ctx := context.Background()
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")
	token := r.forgot(t, "own@acme.com")

	if err := r.apply(token, "brand-new-secret"); err != nil {
		t.Fatalf("смена пароля: %v", err)
	}

	spent := r.apply(token, "brand-new-secret")
	unknown := r.apply(strings.Repeat("a", 64), "brand-new-secret")
	empty := r.apply("   ", "brand-new-secret")

	if spent == nil || unknown == nil || empty == nil {
		t.Fatal("все три ветки обязаны быть ошибкой")
	}
	if spent.Error() != unknown.Error() || spent.Error() != empty.Error() {
		t.Fatalf("ответы различаются: %q, %q, %q", spent, unknown, empty)
	}
	if _, err := r.service.PasswordResetInfo(ctx, strings.Repeat("b", 64)); err == nil ||
		err.Error() != spent.Error() {
		t.Fatalf("проверка ссылки отвечает иначе: %v", err)
	}
}

func (r *reset) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	r.router.ServeHTTP(rec, req)
	return rec
}

func TestPasswordResetOverHTTP(t *testing.T) {
	r := newReset(t, 30*time.Minute, time.Millisecond)
	r.owner(t, "own@acme.com")

	rec := r.do(t, http.MethodPost, "/api/v1/auth/password/forgot", `{"email":"own@acme.com"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("forgot: ожидали 200, получили %d (%s)", rec.Code, rec.Body.String())
	}

	var status map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("разбор ответа: %v", err)
	}
	if _, ok := status["resend_available_in_seconds"]; !ok {
		t.Fatalf("в ответе нет паузы до следующего письма: %s", rec.Body.String())
	}
	if body := rec.Body.String(); strings.Contains(body, "reset") && strings.Contains(body, "token") {
		t.Fatalf("токен ушёл в ответ ручки, а должен быть только в письме: %s", body)
	}

	r.service.WaitBackground()
	token := r.mail.resetTokens(t)[0]

	rec = r.do(t, http.MethodGet, "/api/v1/auth/password/reset/"+token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("проверка ссылки: ожидали 200, получили %d (%s)", rec.Code, rec.Body.String())
	}

	rec = r.do(t, http.MethodPost, "/api/v1/auth/password/reset",
		`{"token":"`+token+`","password":"brand-new-secret","password_confirm":"brand-new-secret"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("смена пароля: ожидали 204, получили %d (%s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); strings.Contains(body, "access_token") {
		t.Fatalf("восстановление выдало токены входа: %s", body)
	}

	rec = r.do(t, http.MethodPost, "/api/v1/auth/password/reset",
		`{"token":"`+token+`","password":"brand-new-secret","password_confirm":"brand-new-secret"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("повтор по той же ссылке: ожидали 400, получили %d", rec.Code)
	}

	rec = r.do(t, http.MethodPost, "/api/v1/auth/login",
		`{"email":"own@acme.com","password":"brand-new-secret"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("вход с новым паролем: ожидали 200, получили %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestForgotPasswordValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"пустое тело", `{}`},
		{"почта не почта", `{"email":"acme"}`},
		{"лишнее поле", `{"email":"a@acme.com","password":"supersecret"}`},
		{"не json", `hello`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := request(t, http.MethodPost, "/api/v1/auth/password/forgot", "", c.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("ожидали 400, получили %d (%s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestResetPasswordValidationDoesNotTouchTheDatabase(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"пустое тело", `{}`},
		{"нет токена", `{"password":"supersecret","password_confirm":"supersecret"}`},
		{"короткий пароль", `{"token":"abc","password":"short","password_confirm":"short"}`},
		{"пароли не совпадают", `{"token":"abc","password":"supersecret","password_confirm":"other-one"}`},
		{"лишнее поле", `{"token":"abc","password":"supersecret","password_confirm":"supersecret","email":"a@b.c"}`},
		{"не json", `hello`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := request(t, http.MethodPost, "/api/v1/auth/password/reset", "", c.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("ожидали 400, получили %d (%s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestForgotPasswordIsRateLimited(t *testing.T) {
	byIP := firstRejected(t, func(i int) string {
		return fmt.Sprintf(`{"email":"person-%d@acme.com"}`, i)
	})
	byEmail := firstRejected(t, func(int) string {
		return `{"email":"one@acme.com"}`
	})

	if byIP == 0 {
		t.Fatal("40 запросов подряд обязаны упереться в лимитер")
	}
	if byEmail >= byIP {
		t.Fatalf("у одного адреса отдельного бюджета нет: перебор разных адресов остановился на %d, "+
			"одного и того же — на %d", byIP, byEmail)
	}
}

func firstRejected(t *testing.T, body func(int) string) int {
	t.Helper()

	handler := limitedRouter(t)
	for i := range 40 {
		rec := post(handler, "/api/v1/auth/password/forgot", body(i))
		if rec.Code == http.StatusTooManyRequests {
			if rec.Header().Get("Retry-After") == "" {
				t.Error("429 обязан нести Retry-After")
			}
			return i + 1
		}
	}
	return 0
}

func TestPasswordResetIndexesMatchRealFields(t *testing.T) {
	ctx := context.Background()
	users := user.NewStore(testDB(t))
	if err := users.EnsureIndexes(ctx); err != nil {
		t.Fatalf("indexes: %v", err)
	}

	now := time.Now().UTC()
	for i, hash := range []string{"reset-a", "reset-b"} {
		err := users.UpsertPasswordReset(ctx, &user.PasswordReset{
			UserID:    storage.NewID(),
			TokenHash: hash,
			ExpiresAt: now.Add(time.Hour),
			SentAt:    now,
			CreatedAt: now,
		})
		if err != nil {
			t.Fatalf("ссылка %d не создалась: %v", i+1, err)
		}
	}
}

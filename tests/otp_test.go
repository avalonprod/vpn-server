package tests

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
	"github.com/spaceszone/vpn-server/pkg/mailer"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

type letterbox struct {
	mu      sync.Mutex
	letters []string
}

func (b *letterbox) Send(_ context.Context, msg mailer.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.letters = append(b.letters, msg.HTML)
	return nil
}

var codeInLetter = regexp.MustCompile(`>\s*(\d{6})\s*<`)

func (b *letterbox) codes(t *testing.T) []string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()

	out := make([]string, 0, len(b.letters))
	for _, letter := range b.letters {
		found := map[string]bool{}
		for _, m := range codeInLetter.FindAllStringSubmatch(letter, -1) {
			found[m[1]] = true
		}
		if len(found) != 1 {
			t.Fatalf("в письме должен быть ровно один шестизначный код, нашли %d: %v", len(found), found)
		}
		for code := range found {
			out = append(out, code)
		}
	}
	return out
}

func (b *letterbox) last(t *testing.T) string {
	t.Helper()
	codes := b.codes(t)
	if len(codes) == 0 {
		t.Fatal("писем не было")
	}
	return codes[len(codes)-1]
}

type signup struct {
	service *user.Service
	mail    *letterbox
	store   *user.Store
	orgs    *organization.Store
	db      *mongo.Database
}

func newSignup(t *testing.T, ttl, cooldown time.Duration) *signup {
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
	service := user.NewService(users, sessions, orgs,
		activity.NewService(logs), nil, box, tokens, user.Config{
			VerificationTTL: ttl,
			ResendCooldown:  cooldown,
			FrontendURL:     "http://localhost:3000",
		})

	return &signup{service: service, mail: box, store: users, orgs: orgs, db: db}
}

func (s *signup) register(t *testing.T, email string) {
	t.Helper()

	if _, err := s.service.SignUp(context.Background(), user.SignUpUserReq{
		Name:            "Роман",
		CompanyName:     "Acme " + email,
		TeamSize:        5,
		Contact:         "@roman",
		Email:           email,
		Password:        "supersecret",
		PasswordConfirm: "supersecret",
		AcceptedTerms:   true,
	}); err != nil {
		t.Fatalf("регистрация: %v", err)
	}
	s.service.WaitBackground()
}

func (s *signup) storedCodes(t *testing.T) int64 {
	t.Helper()

	count, err := s.db.Collection("verifications").CountDocuments(context.Background(), bson.M{})
	if err != nil {
		t.Fatalf("подсчёт кодов: %v", err)
	}
	return count
}

func (s *signup) verified(t *testing.T, email string) bool {
	t.Helper()

	account, err := s.store.GetByEmail(context.Background(), strings.ToLower(email))
	if err != nil {
		t.Fatalf("чтение аккаунта: %v", err)
	}
	return account.EmailVerified
}

func TestRegistrationSendsSixDigitCode(t *testing.T) {
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")

	codes := s.mail.codes(t)
	if len(codes) != 1 {
		t.Fatalf("писем %d, ждали одно", len(codes))
	}
	if len(codes[0]) != 6 {
		t.Fatalf("код %q не шестизначный", codes[0])
	}

	for _, letter := range s.mail.letters {
		if strings.Contains(letter, "/auth/verify?token=") {
			t.Fatal("в письме осталась ссылка подтверждения")
		}
	}

	if err := s.service.VerifyEmail(context.Background(), "own@acme.com", codes[0]); err != nil {
		t.Fatalf("подтверждение: %v", err)
	}
	if !s.verified(t, "own@acme.com") {
		t.Fatal("почта не подтвердилась")
	}
}

func TestCodeIsSingleUse(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")
	code := s.mail.last(t)

	if s.storedCodes(t) != 1 {
		t.Fatalf("до подтверждения кодов в базе %d, ждали один", s.storedCodes(t))
	}

	if err := s.service.VerifyEmail(ctx, "own@acme.com", code); err != nil {
		t.Fatalf("первое подтверждение: %v", err)
	}

	if left := s.storedCodes(t); left != 0 {
		t.Fatalf("после подтверждения в базе осталось кодов: %d", left)
	}

	if err := s.service.VerifyEmail(ctx, "own@acme.com", code); err == nil {
		t.Fatal("тот же код сработал второй раз")
	}
}

func TestBurnedCodeLeavesNothingBehind(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")
	code := s.mail.last(t)

	wrong := "000000"
	if wrong == code {
		wrong = "111111"
	}
	for range 5 {
		_ = s.service.VerifyEmail(ctx, "own@acme.com", wrong)
	}

	if left := s.storedCodes(t); left != 0 {
		t.Fatalf("сожжённый код остался в базе: %d", left)
	}
}

func TestConcurrentUseOfTheSameCodeSucceedsOnce(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")
	code := s.mail.last(t)

	const racers = 8

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		success int
	)

	start := make(chan struct{})
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start

			if err := s.service.VerifyEmail(ctx, "own@acme.com", code); err == nil {
				mu.Lock()
				success++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()

	if success != 1 {
		t.Fatalf("успешных подтверждений %d, ждали ровно одно: удаление обязано быть атомарным", success)
	}
	if left := s.storedCodes(t); left != 0 {
		t.Fatalf("после гонки в базе осталось кодов: %d", left)
	}
}

func TestWrongCodeBurnsAfterFiveAttempts(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")
	code := s.mail.last(t)

	wrong := "000000"
	if wrong == code {
		wrong = "111111"
	}

	for i := range 5 {
		if err := s.service.VerifyEmail(ctx, "own@acme.com", wrong); err == nil {
			t.Fatalf("попытка %d: неверный код принят", i+1)
		}
	}

	if err := s.service.VerifyEmail(ctx, "own@acme.com", code); err == nil {
		t.Fatal("после пяти промахов код обязан сгореть, даже правильный")
	}
	if s.verified(t, "own@acme.com") {
		t.Fatal("почта подтвердилась перебором")
	}
}

func TestCodeOfOneAccountDoesNotVerifyAnother(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)

	s.register(t, "first@acme.com")
	first := s.mail.last(t)
	s.register(t, "second@acme.com")

	if err := s.service.VerifyEmail(ctx, "second@acme.com", first); err == nil {
		t.Fatal("код одного аккаунта подтвердил другой: поиск не привязан к почте")
	}
	if s.verified(t, "second@acme.com") {
		t.Fatal("чужой аккаунт подтвердился")
	}

	if err := s.service.VerifyEmail(ctx, "first@acme.com", first); err != nil {
		t.Fatalf("свой код должен работать: %v", err)
	}
}

func TestExpiredCodeIsRejected(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 300*time.Millisecond, time.Millisecond)
	s.register(t, "own@acme.com")
	code := s.mail.last(t)

	time.Sleep(500 * time.Millisecond)

	if err := s.service.VerifyEmail(ctx, "own@acme.com", code); err == nil {
		t.Fatal("протухший код принят")
	}
}

func TestResendGivesNewCodeAndKeepsCooldown(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")

	if _, err := s.service.ResendVerification(ctx, "own@acme.com"); err != nil {
		t.Fatalf("повтор: %v", err)
	}
	s.service.WaitBackground()

	if len(s.mail.codes(t)) != 1 {
		t.Fatal("код выслан раньше, чем истекла пауза в две минуты")
	}

	fast := newSignup(t, 2*time.Minute, time.Millisecond)
	fast.register(t, "own@acme.com")
	before := fast.mail.last(t)

	time.Sleep(5 * time.Millisecond)
	if _, err := fast.service.ResendVerification(ctx, "own@acme.com"); err != nil {
		t.Fatalf("повтор: %v", err)
	}
	fast.service.WaitBackground()

	after := fast.mail.last(t)
	if after == before {
		t.Fatal("повторный код совпал с прежним")
	}
	if err := fast.service.VerifyEmail(ctx, "own@acme.com", before); err == nil {
		t.Fatal("прежний код обязан переставать работать после выдачи нового")
	}
	if err := fast.service.VerifyEmail(ctx, "own@acme.com", after); err != nil {
		t.Fatalf("новый код не сработал: %v", err)
	}
}

func TestResendDoesNotRevealWhetherEmailExists(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")

	known, err := s.service.ResendVerification(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("известный адрес: %v", err)
	}
	unknown, err := s.service.ResendVerification(ctx, "nobody@acme.com")
	if err != nil {
		t.Fatalf("неизвестный адрес: %v", err)
	}

	if known.ResendAvailableInSeconds != unknown.ResendAvailableInSeconds {
		t.Fatalf("ответы различаются: %d против %d",
			known.ResendAvailableInSeconds, unknown.ResendAvailableInSeconds)
	}
	if known.EmailVerified != unknown.EmailVerified {
		t.Fatal("ответы различаются флагом подтверждения")
	}
}

func TestVerifyAnswersTheSameForUnknownEmailAndWrongCode(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")

	missing := s.service.VerifyEmail(ctx, "nobody@acme.com", "123456")
	wrong := s.service.VerifyEmail(ctx, "own@acme.com", "000000")

	if missing == nil || wrong == nil {
		t.Fatal("оба вызова обязаны быть ошибкой")
	}
	if missing.Error() != wrong.Error() {
		t.Fatalf("ответы различаются: %q против %q", missing, wrong)
	}
	if !strings.Contains(missing.Error(), apperr.ErrVerificationInvalid.Error()) {
		t.Fatalf("неожиданная ошибка: %v", missing)
	}
}

func TestAnswerTimeDoesNotRevealWhetherEmailExists(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, time.Millisecond)
	s.register(t, "own@acme.com")

	const floor = 150 * time.Millisecond

	measure := func(call func()) time.Duration {
		started := time.Now()
		call()
		return time.Since(started)
	}

	cases := []struct {
		name string
		call func()
	}{
		{"известный адрес, неверный код", func() {
			_ = s.service.VerifyEmail(ctx, "own@acme.com", "000000")
		}},
		{"неизвестный адрес", func() {
			_ = s.service.VerifyEmail(ctx, "nobody@acme.com", "000000")
		}},
		{"кривой код", func() {
			_ = s.service.VerifyEmail(ctx, "own@acme.com", "12345")
		}},
		{"повтор известному", func() {
			_, _ = s.service.ResendVerification(ctx, "own@acme.com")
		}},
		{"повтор неизвестному", func() {
			_, _ = s.service.ResendVerification(ctx, "nobody@acme.com")
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if elapsed := measure(c.call); elapsed < floor {
				t.Fatalf("ответ за %v, а пол — %v: по времени видно, какой это случай", elapsed, floor)
			}
		})
	}
}

func TestRegistrationHasFourOutcomes(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)

	form := func(email string) user.SignUpUserReq {
		return user.SignUpUserReq{
			Name:            "Роман",
			CompanyName:     "Acme",
			TeamSize:        5,
			Contact:         "@roman",
			Email:           email,
			Password:        "supersecret",
			PasswordConfirm: "supersecret",
			AcceptedTerms:   true,
		}
	}

	if _, err := s.service.SignUp(ctx, form("own@acme.com")); err != nil {
		t.Fatalf("первая регистрация: %v", err)
	}

	t.Run("адрес занят", func(t *testing.T) {
		_, err := s.service.SignUp(ctx, form("own@acme.com"))
		if !errors.Is(err, apperr.ErrEmailExists) {
			t.Fatalf("ждали ErrEmailExists, получили %v", err)
		}
	})

	t.Run("занят независимо от регистра", func(t *testing.T) {
		_, err := s.service.SignUp(ctx, form("OWN@Acme.COM"))
		if !errors.Is(err, apperr.ErrEmailExists) {
			t.Fatalf("ждали ErrEmailExists, получили %v", err)
		}
	})

	t.Run("занятый адрес не выдаёт токенов", func(t *testing.T) {
		status, err := s.service.SignUp(ctx, form("own@acme.com"))
		if err == nil {
			t.Fatal("повторная регистрация обязана быть ошибкой")
		}
		if status != (user.VerificationStatus{}) {
			t.Fatalf("вместе с ошибкой уехало состояние: %+v", status)
		}
	})

	t.Run("адрес не разобрать", func(t *testing.T) {
		var invalid *apperr.ValidationError
		if _, err := s.service.SignUp(ctx, form("не-адрес")); !errors.As(err, &invalid) {
			t.Fatalf("ждали ошибку разбора, получили %v", err)
		}
	})
}

func TestGeneratedCodesLookRandom(t *testing.T) {
	const (
		runs = 3000

		maxExpectedCollisions = 30
	)

	seen := map[string]int{}
	digits := map[rune]int{}

	for range runs {
		code, err := secret.Code(6)
		if err != nil {
			t.Fatalf("генерация: %v", err)
		}
		if len(code) != 6 {
			t.Fatalf("длина %q не шесть", code)
		}
		seen[code]++
		for _, r := range code {
			if r < '0' || r > '9' {
				t.Fatalf("не цифра в %q", code)
			}
			digits[r]++
		}
	}

	collisions := runs - len(seen)
	if collisions > maxExpectedCollisions {
		t.Fatalf("совпадений %d из %d при ожидаемых ~5 — генератор повторяется", collisions, runs)
	}

	expected := runs * 6 / 10
	for r, count := range digits {
		if count < expected/2 || count > expected*2 {
			t.Fatalf("цифра %q встретилась %d раз при ожидаемых ~%d — распределение смещено",
				string(r), count, expected)
		}
	}
	if len(digits) != 10 {
		t.Fatalf("в кодах встретилось %d разных цифр из 10", len(digits))
	}
}

package tests

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/reconcile"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
	"github.com/spaceszone/vpn-server/pkg/jwt"
	"github.com/spaceszone/vpn-server/pkg/mailer"
)

type slowMailer struct {
	delay time.Duration

	mu      sync.Mutex
	now     int
	peak    int
	sent    []string
	keys    []string
	failing atomic.Bool
}

func (m *slowMailer) Send(_ context.Context, msg mailer.Message) error {
	m.mu.Lock()
	m.now++
	m.peak = max(m.peak, m.now)
	m.mu.Unlock()

	time.Sleep(m.delay)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.now--

	if m.failing.Load() {
		return errors.New("smtp: too many connections")
	}
	m.sent = append(m.sent, msg.To)
	m.keys = append(m.keys, msg.IdempotencyKey)
	return nil
}

func (m *slowMailer) stats() (peak int, sent []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.peak, append([]string(nil), m.sent...)
}

type mailRig struct {
	service    *user.Service
	users      *user.Store
	orgs       *organization.Store
	mailer     *slowMailer
	provider   *vpn.Fake
	reconciler *reconcile.Reconciler
	org        *organization.Organization
	owner      *user.User
}

func newMailRig(t *testing.T, concurrency int, delay, retryAfter time.Duration) *mailRig {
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

	now := time.Now().UTC()
	org := &organization.Organization{
		ID: storage.NewID(), Name: "Acme", Slug: "acme", OwnerID: storage.NewID(),
		Status: organization.StatusActive, SeatsLimit: 100, CreatedAt: now, UpdatedAt: now,
	}
	if err := orgs.Create(ctx, org); err != nil {
		t.Fatalf("организация: %v", err)
	}

	tokens, err := jwt.NewManager(testSecret)
	if err != nil {
		t.Fatalf("jwt: %v", err)
	}

	mailer := &slowMailer{delay: delay}
	provider := vpn.NewFake()
	provider.AddSquad("main")

	service := user.NewService(users, sessions, orgs, activity.NewService(logs),
		provider, mailer, tokens, user.Config{
			MailConcurrency: concurrency,
			Squad:           "main",
			SubscriptionURL: "http://localhost:8080",
			PublicURL:       "http://localhost:8080",
		})

	owner := &user.User{
		ID: org.OwnerID, OrganizationID: org.ID,
		Email: "own@acme.com", EmailLC: "own@acme.com", Name: "Владелец",
		Role: user.RoleOwner, Status: user.StatusActive, EmailVerified: true,
		DeviceLimit: 3, CreatedAt: now, UpdatedAt: now,
	}
	if err := users.Create(ctx, owner); err != nil {
		t.Fatalf("владелец: %v", err)
	}

	return &mailRig{
		service: service, users: users, orgs: orgs, mailer: mailer, provider: provider,
		org: org, owner: owner,
		reconciler: reconcile.New(orgs, users, reconcile.NewStateStore(db),
			provider, service, reconcile.Config{Squad: "main", WelcomeRetryAfter: retryAfter}),
	}
}

func (r *mailRig) addEmployees(t *testing.T, n int) {
	t.Helper()
	ctx := context.Background()

	now := time.Now().UTC()
	for i := range n {
		person := &user.User{
			ID: storage.NewID(), OrganizationID: r.org.ID,
			Email: emailOf(i), EmailLC: emailOf(i), Name: "Сотрудник",
			Role: user.RoleUser, Status: user.StatusActive, DeviceLimit: 3,
			SubToken: storage.NewID(), SubTokenAt: &now,
			Dirty: true, DirtyAt: &now, CreatedAt: now, UpdatedAt: now,
		}
		if err := r.users.Create(ctx, person); err != nil {
			t.Fatalf("сотрудник %d: %v", i, err)
		}
	}
}

func emailOf(i int) string {
	return "e" + string(rune('a'+i/26)) + string(rune('a'+i%26)) + "@acme.com"
}

func TestWelcomeEmailsGoOneAtATime(t *testing.T) {
	ctx := context.Background()
	r := newMailRig(t, 3, 30*time.Millisecond, time.Minute)
	r.addEmployees(t, 20)

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	peak, sent := r.mailer.stats()
	if len(sent) != 20 {
		t.Fatalf("отправлено %d писем, ждали 20", len(sent))
	}
	if peak != 1 {
		t.Fatalf("пик %d: сверка отправляет письма по одному, чтобы знать исход каждого", peak)
	}
}

func TestParallelEmailsRespectTheLimit(t *testing.T) {
	const limit = 3

	ctx := context.Background()
	r := newMailRig(t, limit, 40*time.Millisecond, time.Minute)

	batch := make([]user.ImportRow, 0, 20)
	for i := range 20 {
		batch = append(batch, user.ImportRow{
			Email: emailOf(i), Name: "Админ", Role: user.RoleAdmin,
		})
	}

	if _, err := r.service.Import(ctx, r.owner, user.ImportReq{Users: batch}); err != nil {
		t.Fatalf("импорт: %v", err)
	}
	r.service.WaitBackground()

	peak, sent := r.mailer.stats()
	if len(sent) != 20 {
		t.Fatalf("отправлено %d приглашений, ждали 20", len(sent))
	}
	if peak > limit {
		t.Fatalf("одновременно отправлялось %d писем при пределе %d", peak, limit)
	}
	if peak < 2 {
		t.Fatalf("пик %d: письма шли по одному, предел не проверен", peak)
	}
}

func TestFailedWelcomeIsRetriedOnNextPass(t *testing.T) {
	ctx := context.Background()
	r := newMailRig(t, 4, 0, time.Millisecond)
	r.addEmployees(t, 5)

	r.mailer.failing.Store(true)
	if err := r.reconciler.RunOnce(ctx); err == nil {
		t.Fatal("проход с падающей почтой обязан вернуть ошибку")
	}

	if _, sent := r.mailer.stats(); len(sent) != 0 {
		t.Fatalf("успешных отправок %d, ждали 0", len(sent))
	}

	for i := range 5 {
		person, err := r.users.GetByEmail(ctx, emailOf(i))
		if err != nil {
			t.Fatalf("сотрудник: %v", err)
		}
		if person.WelcomeSentAt != nil {
			t.Fatal("отметка об отправке не должна ставиться, пока письмо не ушло")
		}
	}

	r.mailer.failing.Store(false)
	time.Sleep(5 * time.Millisecond)
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход после починки почты: %v", err)
	}

	_, sent := r.mailer.stats()
	if len(sent) != 5 {
		t.Fatalf("после восстановления отправлено %d писем, ждали 5", len(sent))
	}

	for i := range 5 {
		person, err := r.users.GetByEmail(ctx, emailOf(i))
		if err != nil {
			t.Fatalf("сотрудник: %v", err)
		}
		if person.WelcomeSentAt == nil {
			t.Fatalf("%s не получил отметку после успешной отправки", emailOf(i))
		}
	}
}

func TestWelcomeIsSentOnlyOnce(t *testing.T) {
	ctx := context.Background()
	r := newMailRig(t, 4, 0, time.Millisecond)
	r.addEmployees(t, 5)

	for pass := range 4 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	_, sent := r.mailer.stats()
	if len(sent) != 5 {
		t.Fatalf("отправлено %d писем на пять человек за четыре прохода: повторов быть не должно", len(sent))
	}
}

func TestWelcomeCarriesStableIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	r := newMailRig(t, 4, 0, time.Millisecond)
	r.addEmployees(t, 1)

	r.mailer.failing.Store(true)
	_ = r.reconciler.RunOnce(ctx)
	r.mailer.failing.Store(false)
	time.Sleep(5 * time.Millisecond)
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	r.mailer.mu.Lock()
	keys := append([]string(nil), r.mailer.keys...)
	r.mailer.mu.Unlock()

	if len(keys) == 0 {
		t.Fatal("письмо не ушло")
	}
	for _, key := range keys {
		if key == "" {
			t.Fatal("у письма сотруднику должен быть ключ идемпотентности: иначе повтор доставит его дважды")
		}
		if len(key) > 256 {
			t.Fatalf("ключ длиннее 256 символов, Resend такой отвергнет: %d", len(key))
		}
	}
}

func TestAllEmailsGoThroughOneLimit(t *testing.T) {
	const limit = 2

	ctx := context.Background()
	r := newMailRig(t, limit, 30*time.Millisecond, time.Minute)

	batch := make([]user.ImportRow, 0, 12)
	for i := range 12 {
		batch = append(batch, user.ImportRow{Email: emailOf(i), Name: "Админ", Role: user.RoleAdmin})
	}
	if _, err := r.service.Import(ctx, r.owner, user.ImportReq{Users: batch}); err != nil {
		t.Fatalf("импорт: %v", err)
	}
	r.service.WaitBackground()

	peak, sent := r.mailer.stats()
	if len(sent) != 12 {
		t.Fatalf("писем %d, ждали 12", len(sent))
	}
	if peak > limit {
		t.Fatalf("одновременно %d при пределе %d: письма мимо семафора", peak, limit)
	}
}

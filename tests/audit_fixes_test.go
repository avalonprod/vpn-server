package tests

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/usage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
	"github.com/spaceszone/vpn-server/pkg/mailer"
)

func TestSuspendedUserKeepsRoleUntilUnsuspended(t *testing.T) {
	ctx := context.Background()
	s, owner := roleRig(t)

	worker, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "bob@acme.com", Name: "Боб",
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}

	suspended := user.StatusSuspended
	if _, err := s.service.Update(ctx, owner, worker.ID, user.UpdateUserReq{
		Status: &suspended,
	}); err != nil {
		t.Fatalf("блокировка: %v", err)
	}

	var invalid *apperr.ValidationError
	if _, err := s.service.ChangeRole(ctx, owner, worker.ID, user.RoleAdmin); !errors.As(err, &invalid) {
		t.Fatalf("повышение заблокированного вернуло бы ему доступ, получили %v", err)
	}

	person, err := s.store.GetByID(ctx, worker.ID)
	if err != nil {
		t.Fatalf("человек: %v", err)
	}
	if person.Status != user.StatusSuspended || person.Role != user.RoleUser {
		t.Fatalf("после отказа %s/%s, ждали user/suspended", person.Role, person.Status)
	}
}

func TestInvitedAdminCannotBeActivatedThroughSuspended(t *testing.T) {
	ctx := context.Background()
	s, owner := roleRig(t)

	admin, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "ann@acme.com", Role: user.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}

	suspended := user.StatusSuspended
	if _, err := s.service.Update(ctx, owner, admin.ID, user.UpdateUserReq{
		Status: &suspended,
	}); err != nil {
		t.Fatalf("блокировка: %v", err)
	}

	active := user.StatusActive
	var invalid *apperr.ValidationError
	if _, err := s.service.Update(ctx, owner, admin.ID, user.UpdateUserReq{
		Status: &active,
	}); !errors.As(err, &invalid) {
		t.Fatalf("активация без пароля делает приглашение мёртвым, получили %v", err)
	}
}

func TestManualResendIsNotDeduplicatedByResend(t *testing.T) {
	ctx := context.Background()
	r := newMailRig(t, 4, 0, time.Millisecond)
	r.addEmployees(t, 1)

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	person, err := r.users.GetByEmail(ctx, emailOf(0))
	if err != nil {
		t.Fatalf("сотрудник: %v", err)
	}
	if err := r.service.ResendInvite(ctx, r.owner, person.ID); err != nil {
		t.Fatalf("повторная отправка: %v", err)
	}

	r.mailer.mu.Lock()
	keys := append([]string(nil), r.mailer.keys...)
	r.mailer.mu.Unlock()

	if len(keys) != 2 {
		t.Fatalf("писем %d, ждали два: автоматическое и повторное по кнопке", len(keys))
	}
	if keys[0] == "" {
		t.Fatal("письму от сверки нужен ключ: она повторяет отправку сама")
	}
	if keys[1] != "" {
		t.Fatalf("у повторной отправки по кнопке ключа быть не должно, иначе Resend её проглотит: %q", keys[1])
	}
}

func TestRemovedUserWithoutPanelIdStopsBeingStale(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)

	person := r.addUser(t, "gone@acme.com")
	if _, err := r.users.MarkRemoved(ctx, person.ID, time.Now().UTC()); err != nil {
		t.Fatalf("удаление: %v", err)
	}

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход: %v", err)
	}

	stale, err := r.users.ListStale(ctx, 100)
	if err != nil {
		t.Fatalf("устаревшие: %v", err)
	}
	for i := range stale {
		if stale[i].ID == person.ID {
			t.Fatal("удалённый без rw_uuid остался бы в выборке навсегда и вытеснил бы живых")
		}
	}
}

func TestFailedProvisioningIsVisibleInStatus(t *testing.T) {
	ctx := context.Background()
	r := newMailRig(t, 4, 0, time.Millisecond)
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("подготовка, пустой проход: %v", err)
	}
	r.addEmployees(t, 1)

	r.provider.FailWith = errors.New("panel is on fire")
	if err := r.reconciler.RunOnce(ctx); err == nil {
		t.Fatal("проход с падающей панелью обязан вернуть ошибку")
	}

	r.provider.FailWith = nil
	r.provider.SetInbounds([]vpn.Inbound{{Tag: "VLESS_PL", Type: "vless"}})

	status, err := r.service.IntegrationStatus(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("статус: %v", err)
	}
	if status.MembersFailed != 1 {
		t.Fatalf("members_failed=%d, ждали 1: отказ обязан быть виден без логов", status.MembersFailed)
	}
	if !strings.Contains(status.SyncError, "panel is on fire") {
		t.Fatalf("в статусе нет причины отказа: %q", status.SyncError)
	}
	if !strings.Contains(status.Hint, "не может завести") {
		t.Fatalf("подсказка не называет главную проблему: %q", status.Hint)
	}

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход после починки: %v", err)
	}

	status, err = r.service.IntegrationStatus(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("статус: %v", err)
	}
	if status.MembersFailed != 0 || status.SyncError != "" {
		t.Fatalf("успешный проход обязан снять отметку, осталось %d: %q",
			status.MembersFailed, status.SyncError)
	}
}

func TestLogoutAllStopsIssuedAccessTokens(t *testing.T) {
	ctx := context.Background()
	s, owner := roleRig(t)

	session, err := s.service.SignIn(ctx, user.SignInUserReq{
		Email: "own@acme.com", Password: "supersecret",
	}, user.SessionContext{})
	if err != nil {
		t.Fatalf("вход: %v", err)
	}
	if _, err := s.service.Authenticate(ctx, session.AccessToken); err != nil {
		t.Fatalf("подготовка, токен должен работать: %v", err)
	}

	time.Sleep(2 * time.Millisecond)
	if err := s.service.LogoutAll(ctx, owner); err != nil {
		t.Fatalf("выход со всех устройств: %v", err)
	}

	if _, err := s.service.Authenticate(ctx, session.AccessToken); err == nil {
		t.Fatal("«выйти на всех устройствах» обязан обрывать и выданные access-токены")
	}
	if _, err := s.service.Refresh(ctx, session.RefreshToken); err == nil {
		t.Fatal("сессии должны быть удалены")
	}
}

func TestUnconfiguredMailerFailsLoudly(t *testing.T) {
	err := mailer.New(mailer.Config{From: "noreply@acme.com"}).
		Send(context.Background(), mailer.Message{To: "bob@acme.com", Subject: "тема"})

	if !errors.Is(err, mailer.ErrNotConfigured) {
		t.Fatalf("без ключа Resend отправка обязана быть ошибкой, получили %v", err)
	}
}

func TestPanelErrorsDoNotLeakTheSubscriptionToken(t *testing.T) {
	const short = "s3cr3t-short-uuid"

	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 500, `{"message":"boom"}`)
	})

	_, err := newProvider(t, stub).GetSubscription(context.Background(), short, "curl/8")
	if err == nil {
		t.Fatal("панель ответила 500, ждали ошибку")
	}
	if strings.Contains(err.Error(), short) {
		t.Fatalf("токен подписки попал в текст ошибки, а оттуда в лог: %v", err)
	}
	if !strings.Contains(err.Error(), "/api/sub/***") {
		t.Fatalf("по ошибке всё ещё должно быть понятно, какая ручка упала: %v", err)
	}
}

func TestUsageCollectorWritesSampleBeforeMovingTheCursor(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)

	person := r.addUser(t, "traffic@acme.com")
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход сверки: %v", err)
	}

	provisioned, err := r.users.GetByID(ctx, person.ID)
	if err != nil {
		t.Fatalf("сотрудник: %v", err)
	}
	r.provider.SetCounter(provisioned.RemnawaveUUID, 5_000)

	samples := usage.NewStore(r.db, time.Hour)
	if err := samples.EnsureIndexes(ctx); err != nil {
		t.Fatalf("индексы: %v", err)
	}

	collector := usage.NewCollector(r.users, samples, r.provider, usage.Config{})
	if err := collector.RunOnce(ctx); err != nil {
		t.Fatalf("сбор: %v", err)
	}

	after, err := r.users.GetByID(ctx, person.ID)
	if err != nil {
		t.Fatalf("сотрудник: %v", err)
	}
	if after.LastCounterBytes != 5_000 {
		t.Fatalf("курсор %d, ждали 5000", after.LastCounterBytes)
	}

	r.provider.SetCounter(provisioned.RemnawaveUUID, 4_000)
	if err := collector.RunOnce(ctx); err != nil {
		t.Fatalf("сбор после сброса счётчика: %v", err)
	}

	after, err = r.users.GetByID(ctx, person.ID)
	if err != nil {
		t.Fatalf("сотрудник: %v", err)
	}
	if after.LastCounterBytes != 4_000 {
		t.Fatalf("после сброса счётчика курсор %d, ждали 4000", after.LastCounterBytes)
	}
}

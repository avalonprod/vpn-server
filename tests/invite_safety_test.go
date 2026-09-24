package tests

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

func invitedAdmin(t *testing.T) (*signup, *user.User, string) {
	t.Helper()
	s, owner := roleRig(t)
	admin, err := s.service.Create(context.Background(), owner, user.CreateUserReq{
		Email: "invited@acme.com", Role: user.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("создание приглашённого администратора: %v", err)
	}
	s.service.WaitBackground()
	return s, admin, inviteToken(t, lastInvite(t, s))
}

func TestConcurrentAcceptInviteSucceedsOnce(t *testing.T) {
	ctx := context.Background()
	s, admin, token := invitedAdmin(t)
	type result struct {
		password string
		err      error
	}
	const racers = 8
	results := make(chan result, racers)
	start := make(chan struct{})
	for i := range racers {
		go func() {
			<-start
			password := fmt.Sprintf("invited-secret-%d", i)
			err := s.service.AcceptInvite(ctx, user.AcceptInviteReq{
				Token: token, Name: "Анна", Password: password, PasswordConfirm: password,
			})
			results <- result{password: password, err: err}
		}()
	}
	close(start)
	var accepted []string
	var rejected []string
	for range racers {
		result := <-results
		if result.err == nil {
			accepted = append(accepted, result.password)
			continue
		}
		if !errors.Is(result.err, apperr.ErrInviteInvalid) {
			t.Errorf("повторное принятие должно отвергать приглашение: %v", result.err)
		}
		rejected = append(rejected, result.password)
	}
	if len(accepted) != 1 {
		t.Fatalf("успешных принятий %d, ждали ровно одно", len(accepted))
	}
	if _, err := s.service.SignIn(ctx, user.SignInUserReq{
		Email: admin.Email, Password: accepted[0],
	}, user.SessionContext{}); err != nil {
		t.Fatalf("пароль принятого запроса должен работать: %v", err)
	}
	for _, password := range rejected {
		if _, err := s.service.SignIn(ctx, user.SignInUserReq{
			Email: admin.Email, Password: password,
		}, user.SessionContext{}); err == nil {
			t.Fatal("отклонённое принятие перезаписало пароль")
		}
	}
	if _, err := s.service.InviteInfo(ctx, token); !errors.Is(err, apperr.ErrInviteInvalid) {
		t.Fatalf("принятое приглашение должно быть погашено: %v", err)
	}
}

func TestInviteActivationRequiresInvitedStaff(t *testing.T) {
	for _, tc := range []struct {
		name   string
		role   user.Role
		status user.Status
	}{
		{"active", user.RoleAdmin, user.StatusActive},
		{"suspended", user.RoleAdmin, user.StatusSuspended},
		{"removed", user.RoleAdmin, user.StatusRemoved},
		{"employee", user.RoleUser, user.StatusInvited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, admin, _ := invitedAdmin(t)
			if err := s.store.ChangeRole(ctx, admin.ID, tc.role, tc.status, nil, time.Now().UTC()); err != nil {
				t.Fatalf("смена состояния во время принятия: %v", err)
			}
			before, err := s.store.GetByID(ctx, admin.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.store.Activate(ctx, admin.ID, "Новое имя", "replacement-hash", time.Now().UTC()); !errors.Is(err, storage.ErrNotFound) {
				t.Fatalf("активация после смены состояния должна быть отклонена: %v", err)
			}
			after, err := s.store.GetByID(ctx, admin.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatal("отклонённая активация изменила аккаунт")
			}
		})
	}
}

func TestConsumeInviteChecksTokenAndExpiry(t *testing.T) {
	ctx := context.Background()
	s, _, token := invitedAdmin(t)
	hash := secret.Hash(token)
	invite, err := s.store.GetInviteByTokenHash(ctx, hash, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.ConsumeInvite(ctx, invite.ID, secret.Hash("another-token"), time.Now().UTC()); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("чужой токен не должен погасить приглашение: %v", err)
	}
	if err := s.store.ConsumeInvite(ctx, invite.ID, hash, invite.ExpiresAt); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("истёкшее приглашение не должно приниматься: %v", err)
	}
	if _, err := s.store.GetInviteByTokenHash(ctx, hash, time.Now().UTC()); err != nil {
		t.Fatalf("отклонённый запрос удалил приглашение: %v", err)
	}
	if err := s.store.ConsumeInvite(ctx, invite.ID, hash, time.Now().UTC()); err != nil {
		t.Fatalf("первое гашение: %v", err)
	}
	if err := s.store.ConsumeInvite(ctx, invite.ID, hash, time.Now().UTC()); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("повторное гашение должно быть отклонено: %v", err)
	}
}

func TestInvalidInviteFormDoesNotConsumeToken(t *testing.T) {
	for _, tc := range []struct {
		name     string
		password string
		confirm  string
	}{
		{"short_password", "short", "short"},
		{"password_mismatch", "valid-secret-one", "valid-secret-two"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, _, token := invitedAdmin(t)
			if err := s.service.AcceptInvite(ctx, user.AcceptInviteReq{
				Token: token, Name: "Анна", Password: tc.password, PasswordConfirm: tc.confirm,
			}); err == nil {
				t.Fatal("неверная форма не должна приниматься")
			}
			if _, err := s.service.InviteInfo(ctx, token); err != nil {
				t.Fatalf("неверная форма потратила приглашение: %v", err)
			}
			if err := s.service.AcceptInvite(ctx, user.AcceptInviteReq{
				Token: token, Name: "Анна", Password: "valid-secret", PasswordConfirm: "valid-secret",
			}); err != nil {
				t.Fatalf("исправленная форма: %v", err)
			}
		})
	}
}

func TestReissuedInviteCannotBeConsumedByPreviousRequest(t *testing.T) {
	ctx := context.Background()
	s, admin, firstToken := invitedAdmin(t)
	first, err := s.store.GetInviteByTokenHash(ctx, secret.Hash(firstToken), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	owner, err := s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.service.ResendInvite(ctx, owner, admin.ID); err != nil {
		t.Fatalf("повторная выдача приглашения: %v", err)
	}
	s.service.WaitBackground()
	secondToken := inviteToken(t, lastInvite(t, s))
	if firstToken == secondToken {
		t.Fatal("повторная выдача должна менять токен")
	}
	if err := s.store.ConsumeInvite(ctx, first.ID, secret.Hash(firstToken), time.Now().UTC()); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("старый запрос не должен погасить новое приглашение: %v", err)
	}
	if err := s.service.AcceptInvite(ctx, user.AcceptInviteReq{
		Token: secondToken, Name: "Анна", Password: "valid-secret", PasswordConfirm: "valid-secret",
	}); err != nil {
		t.Fatalf("новое приглашение должно работать: %v", err)
	}
}

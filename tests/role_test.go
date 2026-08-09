package tests

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/user"
)

func roleRig(t *testing.T) (*signup, *user.User) {
	t.Helper()
	ctx := context.Background()

	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")

	owner, err := s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	if err := s.store.MarkVerified(ctx, owner.ID, time.Now().UTC()); err != nil {
		t.Fatalf("подтверждение: %v", err)
	}
	if err := s.orgs.SetSeatsLimit(ctx, owner.OrganizationID, 50, time.Now().UTC()); err != nil {
		t.Fatalf("места: %v", err)
	}

	owner, err = s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	return s, owner
}

func TestPromotingEmployeeSendsInvite(t *testing.T) {
	ctx := context.Background()
	s, owner := roleRig(t)

	worker, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "bob@acme.com", Name: "Боб",
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}
	before := len(s.mail.letters)

	updated, err := s.service.ChangeRole(ctx, owner, worker.ID, user.RoleAdmin)
	if err != nil {
		t.Fatalf("повышение: %v", err)
	}
	s.service.WaitBackground()

	if updated.Role != user.RoleAdmin {
		t.Fatalf("роль %s, ждали admin", updated.Role)
	}
	if updated.Status != user.StatusInvited {
		t.Fatalf("статус %s: администратору нужно задать пароль, значит приглашён", updated.Status)
	}

	if len(s.mail.letters) != before+1 {
		t.Fatalf("писем %d, ждали на одно больше: должно уйти приглашение", len(s.mail.letters))
	}
	letter := s.mail.letters[len(s.mail.letters)-1]
	if !contains(letter, "invite=") {
		t.Fatal("в письме должна быть ссылка приглашения")
	}
}

func TestPromotedEmployeeCanAcceptInviteAndLogIn(t *testing.T) {
	ctx := context.Background()
	s, owner := roleRig(t)

	worker, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "bob@acme.com", Name: "Боб",
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}
	if _, err := s.service.ChangeRole(ctx, owner, worker.ID, user.RoleAdmin); err != nil {
		t.Fatalf("повышение: %v", err)
	}
	s.service.WaitBackground()

	token := inviteToken(t, lastInvite(t, s))
	if err := s.service.AcceptInvite(ctx, user.AcceptInviteReq{
		Token: token, Name: "Боб Петров",
		Password: "supersecret", PasswordConfirm: "supersecret",
	}); err != nil {
		t.Fatalf("принятие приглашения: %v", err)
	}

	if _, err := s.service.SignIn(ctx, user.SignInUserReq{
		Email: "bob@acme.com", Password: "supersecret",
	}, user.SessionContext{}); err != nil {
		t.Fatalf("бывший сотрудник должен входить в панель: %v", err)
	}
}

func TestDemotingAdminTakesAwayPanelAccess(t *testing.T) {
	ctx := context.Background()
	s, owner := roleRig(t)

	admin, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "ann@acme.com", Role: user.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}
	s.service.WaitBackground()

	token := inviteToken(t, lastInvite(t, s))
	if err := s.service.AcceptInvite(ctx, user.AcceptInviteReq{
		Token: token, Name: "Анна", Password: "supersecret", PasswordConfirm: "supersecret",
	}); err != nil {
		t.Fatalf("принятие: %v", err)
	}

	session, err := s.service.SignIn(ctx, user.SignInUserReq{
		Email: "ann@acme.com", Password: "supersecret",
	}, user.SessionContext{})
	if err != nil {
		t.Fatalf("подготовка, вход: %v", err)
	}

	updated, err := s.service.ChangeRole(ctx, owner, admin.ID, user.RoleUser)
	if err != nil {
		t.Fatalf("понижение: %v", err)
	}
	if updated.Role != user.RoleUser || updated.Status != user.StatusActive {
		t.Fatalf("после понижения %s/%s, ждали user/active", updated.Role, updated.Status)
	}

	if _, err := s.service.Authenticate(ctx, session.AccessToken); err == nil {
		t.Fatal("выданный ранее токен обязан перестать работать")
	}
	if _, err := s.service.Refresh(ctx, session.RefreshToken); err == nil {
		t.Fatal("сессии понижённого должны быть удалены")
	}
	if _, err := s.service.SignIn(ctx, user.SignInUserReq{
		Email: "ann@acme.com", Password: "supersecret",
	}, user.SessionContext{}); err == nil {
		t.Fatal("сотрудник не входит в панель: пароля у него быть не должно")
	}
}

func TestDemotedAdminGetsConfigurationByEmail(t *testing.T) {
	ctx := context.Background()
	s, owner := roleRig(t)

	admin, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "ann@acme.com", Role: user.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}
	if err := s.store.SetProvisioned(ctx, admin.ID, "u-1", "s-1", "acme-1", time.Now().UTC()); err != nil {
		t.Fatalf("подготовка: %v", err)
	}
	if err := s.store.MarkWelcomeSent(ctx, admin.ID, time.Now().UTC()); err != nil {
		t.Fatalf("подготовка: %v", err)
	}

	if _, err := s.service.ChangeRole(ctx, owner, admin.ID, user.RoleUser); err != nil {
		t.Fatalf("понижение: %v", err)
	}

	person, err := s.store.GetByID(ctx, admin.ID)
	if err != nil {
		t.Fatalf("человек: %v", err)
	}
	if person.WelcomeSentAt != nil {
		t.Fatal("отметка об отправке должна сброситься: в панель он больше не войдёт и ссылку увидит только письмом")
	}
}

func TestOnlyOwnerChangesRoles(t *testing.T) {
	ctx := context.Background()
	s, owner := roleRig(t)

	admin, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "ann@acme.com", Role: user.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}
	worker, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "bob@acme.com", Name: "Боб",
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}
	s.service.WaitBackground()

	token := inviteToken(t, lastInvite(t, s))
	if err := s.service.AcceptInvite(ctx, user.AcceptInviteReq{
		Token: token, Name: "Анна", Password: "supersecret", PasswordConfirm: "supersecret",
	}); err != nil {
		t.Fatalf("принятие: %v", err)
	}
	actingAdmin, err := s.store.GetByID(ctx, admin.ID)
	if err != nil {
		t.Fatalf("администратор: %v", err)
	}

	if _, err := s.service.ChangeRole(ctx, actingAdmin, worker.ID, user.RoleAdmin); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("администратор не меняет роли, получили %v", err)
	}
	if _, err := s.service.ChangeRole(ctx, owner, owner.ID, user.RoleUser); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("роль владельца менять нельзя, получили %v", err)
	}

	for _, role := range []user.Role{"owner", "нечто", ""} {
		var invalid *apperr.ValidationError
		if _, err := s.service.ChangeRole(ctx, owner, worker.ID, role); !errors.As(err, &invalid) {
			t.Fatalf("role=%q должна отвергаться, получили %v", role, err)
		}
	}
}

func TestChangingToSameRoleDoesNothing(t *testing.T) {
	ctx := context.Background()
	s, owner := roleRig(t)

	worker, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "bob@acme.com", Name: "Боб",
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}
	before := len(s.mail.letters)

	updated, err := s.service.ChangeRole(ctx, owner, worker.ID, user.RoleUser)
	if err != nil {
		t.Fatalf("та же роль: %v", err)
	}
	s.service.WaitBackground()

	if updated.Status != user.StatusActive {
		t.Fatalf("статус не должен меняться, стал %s", updated.Status)
	}
	if len(s.mail.letters) != before {
		t.Fatal("повторная установка той же роли не должна слать письма")
	}
}

func contains(text, want string) bool { return strings.Contains(text, want) }

func lastInvite(t *testing.T, s *signup) string {
	t.Helper()

	for i := len(s.mail.letters) - 1; i >= 0; i-- {
		if strings.Contains(s.mail.letters[i], "?invite=") {
			return s.mail.letters[i]
		}
	}
	t.Fatal("приглашения среди писем нет")
	return ""
}

func inviteToken(t *testing.T, letter string) string {
	t.Helper()

	m := regexp.MustCompile(`\?invite=([a-f0-9]+)`).FindStringSubmatch(letter)
	if m == nil {
		t.Fatal("в письме нет ссылки приглашения")
	}
	return m[1]
}

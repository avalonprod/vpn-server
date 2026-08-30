package tests

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

func TestPanelAddressIsNotLeakedInErrors(t *testing.T) {
	provider, err := vpn.New(vpn.Config{
		BaseURL: "http://10.77.77.77:9999",
		Token:   "token",
		Timeout: 300 * time.Millisecond,
		Retries: 1,
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	_, err = provider.ListInbounds(context.Background())
	if err == nil {
		t.Fatal("ждали ошибку от недоступной панели")
	}
	if strings.Contains(err.Error(), "10.77.77.77") {
		t.Fatalf("внутренний адрес панели попал в ошибку: %v", err)
	}
}

func TestEmailWithDisplayNameIsNormalized(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name  string
		typed string
		want  string
	}{
		{"с именем", `Роман <roman@acme.com>`, "roman@acme.com"},
		{"с кавычками", `"Bob" <bob@acme.com>`, "bob@acme.com"},
		{"с пробелами и регистром", `  Carl@Acme.COM  `, "carl@acme.com"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSignup(t, 2*time.Minute, 2*time.Minute)

			if _, err := s.service.SignUp(ctx, user.SignUpUserReq{
				Name: "Роман", CompanyName: "Acme", TeamSize: 5, Contact: "@roman", Email: c.typed,
				Password: "supersecret", PasswordConfirm: "supersecret", AcceptedTerms: true,
			}); err != nil {
				t.Fatalf("регистрация: %v", err)
			}

			account, err := s.store.GetByEmail(ctx, c.want)
			if err != nil {
				t.Fatalf("аккаунт по адресу %q не найден: %v", c.want, err)
			}
			if strings.ContainsAny(account.Email, "<>\"") {
				t.Fatalf("в поле email осталось отображаемое имя: %q", account.Email)
			}
			if !strings.EqualFold(account.Email, c.want) {
				t.Fatalf("email = %q, ждали %q", account.Email, c.want)
			}
		})
	}
}

func TestDeletedUserLosesAccessImmediately(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")

	account, err := s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("аккаунт: %v", err)
	}

	res, err := s.service.SignIn(ctx, user.SignInUserReq{
		Email: "own@acme.com", Password: "supersecret",
	}, user.SessionContext{})
	if err != nil {
		t.Fatalf("вход: %v", err)
	}

	if _, err := s.service.Authenticate(ctx, res.AccessToken); err != nil {
		t.Fatalf("токен обязан работать до удаления: %v", err)
	}

	now := time.Now().UTC()
	if _, err := s.store.MarkRemoved(ctx, account.ID, now); err != nil {
		t.Fatalf("удаление: %v", err)
	}

	if _, err := s.service.Authenticate(ctx, res.AccessToken); err == nil {
		t.Fatal("выданный ранее токен обязан перестать работать сразу после удаления")
	}

	if _, err := s.service.SignIn(ctx, user.SignInUserReq{
		Email: "own@acme.com", Password: "supersecret",
	}, user.SessionContext{}); err == nil {
		t.Fatal("удалённый аккаунт не должен входить со старым паролем")
	}
}

func TestSuspendedUserLosesAccessImmediately(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")

	account, err := s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("аккаунт: %v", err)
	}

	res, err := s.service.SignIn(ctx, user.SignInUserReq{
		Email: "own@acme.com", Password: "supersecret",
	}, user.SessionContext{})
	if err != nil {
		t.Fatalf("вход: %v", err)
	}

	now := time.Now().UTC()
	if err := s.store.Update(ctx, account.ID,
		map[string]any{"status": string(user.StatusSuspended)}, now); err != nil {
		t.Fatalf("блокировка: %v", err)
	}

	if _, err := s.service.Authenticate(ctx, res.AccessToken); err == nil {
		t.Fatal("заблокированный аккаунт не должен проходить аутентификацию")
	}

	if _, err := s.service.Refresh(ctx, res.RefreshToken); err == nil {
		t.Fatal("заблокированный аккаунт не должен обновлять токены")
	}
}

func TestConcurrentRemovalReleasesOneSeat(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)

	victim := r.addUser(t, "victim@acme.com")

	const racers = 24

	var wg sync.WaitGroup
	start := make(chan struct{})
	removed := make([]bool, racers)

	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start

			ok, err := r.users.MarkRemoved(ctx, victim.ID, time.Now().UTC())
			if err == nil {
				removed[i] = ok
			}
		}()
	}
	close(start)
	wg.Wait()

	wins := 0
	for _, ok := range removed {
		if ok {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("удаление сработало %d раз, ждали ровно одно: иначе место освобождается дважды", wins)
	}
}

func TestUserSearchIgnoresCase(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)

	found := r.addUser(t, "someone@acme.com")
	now := time.Now().UTC()
	if err := r.users.Update(ctx, found.ID, map[string]any{"name": "Пётр Иванов"}, now); err != nil {
		t.Fatalf("имя: %v", err)
	}

	for _, query := range []string{"пётр", "Пётр", "ПЁТР", "иванов"} {
		t.Run(query, func(t *testing.T) {
			list, total, err := r.users.List(ctx, user.ListParams{
				OrganizationID: r.org.ID, Query: query, Page: 1, PerPage: 20,
			})
			if err != nil {
				t.Fatalf("поиск: %v", err)
			}
			if total != 1 || len(list) != 1 {
				t.Fatalf("по запросу %q найдено %d, ждали 1", query, total)
			}
		})
	}
}

func TestHugePageDoesNotBreakListing(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "someone@acme.com")

	for _, page := range []int{1, 1_000_000, 1<<62 - 1} {
		t.Run("", func(t *testing.T) {
			_, _, err := r.users.List(ctx, user.ListParams{
				OrganizationID: r.org.ID, Page: page, PerPage: 20,
			})
			if err != nil {
				t.Fatalf("page=%d уронил выборку: %v", page, err)
			}
		})
	}
}

func TestExplicitZeroDeviceLimitIsRejected(t *testing.T) {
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
	if err := s.orgs.SetSeatsLimit(ctx, owner.OrganizationID, 10, time.Now().UTC()); err != nil {
		t.Fatalf("места: %v", err)
	}
	owner, _ = s.store.GetByEmail(ctx, "own@acme.com")

	created, err := s.service.Create(ctx, owner, user.CreateUserReq{
		Email: "worker@acme.com", Name: "Работник",
	})
	if err != nil {
		t.Fatalf("создание: %v", err)
	}
	if created.DeviceLimit != 3 {
		t.Fatalf("без явного значения ждали умолчание 3, получили %d", created.DeviceLimit)
	}

	zero := 0
	_, err = s.service.Update(ctx, owner, created.ID, user.UpdateUserReq{DeviceLimit: &zero})

	var invalid *apperr.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("device_limit=0 обязан быть ошибкой валидации, получили %v", err)
	}
}

func TestUserListFiltersOnlyByRole(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 20)

	now := time.Now().UTC()
	seed := func(email string, role user.Role, status user.Status) *user.User {
		t.Helper()

		m := r.addUser(t, email)
		fields := map[string]any{"role": string(role), "status": string(status)}
		if err := r.users.Update(ctx, m.ID, fields, now); err != nil {
			t.Fatalf("подготовка %s: %v", email, err)
		}
		return m
	}

	seed("owner@acme.com", user.RoleOwner, user.StatusActive)
	seed("admin@acme.com", user.RoleAdmin, user.StatusActive)
	seed("blocked@acme.com", user.RoleAdmin, user.StatusSuspended)
	seed("worker@acme.com", user.RoleUser, user.StatusActive)
	gone := seed("gone@acme.com", user.RoleUser, user.StatusActive)

	if _, err := r.users.MarkRemoved(ctx, gone.ID, now); err != nil {
		t.Fatalf("удаление: %v", err)
	}

	list := func(role user.Role) []user.User {
		t.Helper()

		items, _, err := r.users.List(ctx, user.ListParams{
			OrganizationID: r.org.ID, Role: role, Page: 1, PerPage: 50,
		})
		if err != nil {
			t.Fatalf("список role=%q: %v", role, err)
		}
		return items
	}

	emails := func(items []user.User) []string {
		out := make([]string, 0, len(items))
		for i := range items {
			out = append(out, items[i].EmailLC)
		}
		sort.Strings(out)
		return out
	}

	t.Run("без фильтра — все, кроме удалённых", func(t *testing.T) {
		got := emails(list(""))
		want := []string{"admin@acme.com", "blocked@acme.com", "owner@acme.com", "worker@acme.com"}
		if !slices.Equal(got, want) {
			t.Fatalf("получили %v, ждали %v", got, want)
		}
	})

	t.Run("администраторы включают владельца", func(t *testing.T) {
		got := emails(list(user.RoleAdmin))
		want := []string{"admin@acme.com", "blocked@acme.com", "owner@acme.com"}
		if !slices.Equal(got, want) {
			t.Fatalf("получили %v, ждали %v: владелец тоже администратор", got, want)
		}
	})

	t.Run("сотрудники", func(t *testing.T) {
		got := emails(list(user.RoleUser))
		want := []string{"worker@acme.com"}
		if !slices.Equal(got, want) {
			t.Fatalf("получили %v, ждали %v", got, want)
		}
	})

	t.Run("заблокированный остаётся в списке", func(t *testing.T) {
		for _, item := range list(user.RoleAdmin) {
			if item.EmailLC == "blocked@acme.com" && item.Status != user.StatusSuspended {
				t.Fatalf("статус потерялся: %s", item.Status)
			}
		}
	})
}

func TestUserListAcceptsOnlyAdminAndUserRoles(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, 2*time.Minute, 2*time.Minute)
	s.register(t, "own@acme.com")

	owner, err := s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}

	for _, role := range []user.Role{user.RoleAdmin, user.RoleUser, ""} {
		t.Run("принимается "+string(role), func(t *testing.T) {
			if _, err := s.service.List(ctx, owner, user.ListParams{Role: role}); err != nil {
				t.Fatalf("role=%q должна приниматься: %v", role, err)
			}
		})
	}

	for _, role := range []user.Role{"owner", "removed", "suspended", "нечто"} {
		t.Run("отвергается "+string(role), func(t *testing.T) {
			_, err := s.service.List(ctx, owner, user.ListParams{Role: role})

			var invalid *apperr.ValidationError
			if !errors.As(err, &invalid) {
				t.Fatalf("role=%q обязана быть ошибкой валидации, получили %v", role, err)
			}
		})
	}
}

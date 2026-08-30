package tests

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/user"
)

func signUpWithContact(t *testing.T, s *signup, email, contact string) error {
	t.Helper()

	_, err := s.service.SignUp(context.Background(), user.SignUpUserReq{
		Name:            "Роман",
		CompanyName:     "Acme " + email,
		TeamSize:        5,
		Contact:         contact,
		Email:           email,
		Password:        "supersecret",
		PasswordConfirm: "supersecret",
		AcceptedTerms:   true,
	})
	if err == nil {
		s.service.WaitBackground()
	}
	return err
}

func TestRegistrationStoresTheContact(t *testing.T) {
	s := newSignup(t, time.Minute, time.Minute)

	if err := signUpWithContact(t, s, "owner@acme.com", "  @roman  "); err != nil {
		t.Fatalf("регистрация: %v", err)
	}

	owner, err := s.store.GetByEmail(context.Background(), "owner@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	if owner.Contact != "@roman" {
		t.Fatalf("контакт должен сохраниться обрезанным, получили %q", owner.Contact)
	}

	body, err := json.Marshal(owner.Response())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(body), `"contact":"@roman"`) {
		t.Fatalf("контакт должен уходить в карточку человека: %s", body)
	}
}

func TestRegistrationRequiresAContact(t *testing.T) {
	cases := []struct {
		name    string
		contact string
	}{
		{"поля нет", ""},
		{"одни пробелы", "   "},
		{"неразрывные пробелы", "\u00a0\u00a0"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSignup(t, time.Minute, time.Minute)

			var invalid *apperr.ValidationError
			err := signUpWithContact(t, s, "nocontact@acme.com", c.contact)
			if !errors.As(err, &invalid) {
				t.Fatalf("контакт обязателен, ожидали 400, получили %v", err)
			}
			if _, err := s.store.GetByEmail(context.Background(), "nocontact@acme.com"); err == nil {
				t.Fatal("отказ по контакту не должен оставлять заведённого владельца")
			}
		})
	}
}

func TestUserWithoutAContactDoesNotShowTheField(t *testing.T) {
	member := user.User{ID: "1", OrganizationID: "2", Name: "Иван", Email: "ivan@acme.com"}

	body, err := json.Marshal(member.Response())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(body), `"contact"`) {
		t.Fatalf("у сотрудника контакта нет, поле не должно появляться: %s", body)
	}
}

func TestContactIsRejectedWhenUnusable(t *testing.T) {
	cases := []struct {
		name    string
		contact string
	}{
		{"длиннее 200 символов", strings.Repeat("я", 201)},
		{"перевод строки", "@roman\nBcc: victim@acme.com"},
		{"нулевой байт", "@roman\x00"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSignup(t, time.Minute, time.Minute)

			if err := signUpWithContact(t, s, "bad@acme.com", c.contact); err == nil {
				t.Fatal("такой контакт обязан вернуть ошибку")
			}
			if _, err := s.store.GetByEmail(context.Background(), "bad@acme.com"); err == nil {
				t.Fatal("отказ по контакту не должен оставлять заведённого владельца")
			}
		})
	}
}

func TestContactOfExactlyTheLimitIsAccepted(t *testing.T) {
	s := newSignup(t, time.Minute, time.Minute)

	contact := strings.Repeat("я", 200)
	if err := signUpWithContact(t, s, "edge@acme.com", contact); err != nil {
		t.Fatalf("200 символов это предел, а не перебор: %v", err)
	}

	owner, err := s.store.GetByEmail(context.Background(), "edge@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	if owner.Contact != contact {
		t.Fatalf("контакт длиной 200 символов должен сохраниться целиком, получили %d", len([]rune(owner.Contact)))
	}
}

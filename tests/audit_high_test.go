package tests

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

func proxiedRouter(t *testing.T, trusted ...string) http.Handler {
	t.Helper()

	tokens, err := jwt.NewManager(testSecret)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}

	activityLog := activity.NewService(nil)
	users := user.NewService(nil, nil, nil, activityLog, nil, nil, tokens, user.Config{})
	billingService := billing.NewService(nil, nil, activityLog, nil, nil, nil, nil, billing.Config{})
	return api.New(users, server.NewService(nil), billingService, api.Config{
		RateLimitEnabled: true,
		TrustProxy:       true,
		TrustedProxies:   trusted,
	}).Router()
}

func postAs(handler http.Handler, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func limitedAt(handler http.Handler, path string, bodies func(int) string,
	headers func(int) map[string]string, attempts int) int {

	for i := range attempts {
		rec := postAs(handler, path, bodies(i), headers(i))
		if rec.Code == http.StatusTooManyRequests {
			return i + 1
		}
	}
	return 0
}

func fromNewClient(i int) map[string]string {
	return map[string]string{
		"X-Forwarded-For": fmt.Sprintf("198.51.%d.%d, 192.0.2.10", i/200+1, i%200+1),
	}
}

func TestPerAccountLimitCannotBeDodgedByAddressForm(t *testing.T) {
	handler := proxiedRouter(t, "192.0.2.0/24")

	forms := []string{
		`{"email":"bob@x.com","password":"supersecret"}`,
		`{"email":"a1 <bob@x.com>","password":"supersecret"}`,
		`{"email":"zzz <BOB@X.com>","password":"supersecret"}`,
		`{"email":"<bob@x.com>","password":"supersecret"}`,
		`{"email":"  Bob@X.Com  ","password":"supersecret"}`,
	}

	at := limitedAt(handler, "/api/v1/auth/login",
		func(i int) string { return forms[i%len(forms)] }, fromNewClient, 60)

	if at == 0 {
		t.Fatal("перебор одного аккаунта в разных формах записи адреса не ограничен вовсе: " +
			"каждая форма получает свой бюджет")
	}
	if at > 15 {
		t.Fatalf("ограничение сработало только на попытке %d, а бюджет аккаунта — 10", at)
	}
}

func TestPerAccountLimitDoesNotCatchOtherAccounts(t *testing.T) {
	handler := proxiedRouter(t, "192.0.2.0/24")

	at := limitedAt(handler, "/api/v1/auth/login",
		func(i int) string {
			return fmt.Sprintf(`{"email":"user%d@x.com","password":"supersecret"}`, i)
		}, fromNewClient, 40)

	if at != 0 {
		t.Fatalf("разные аккаунты с разных адресов не должны делить бюджет, отказ на попытке %d", at)
	}
}

func TestForgotPasswordLimitCannotBeDodgedByAddressForm(t *testing.T) {
	handler := proxiedRouter(t, "192.0.2.0/24")

	forms := []string{
		`{"email":"bob@x.com"}`,
		`{"email":"a1 <bob@x.com>"}`,
		`{"email":"<BOB@X.com>"}`,
	}

	at := limitedAt(handler, "/api/v1/auth/password/forgot",
		func(i int) string { return forms[i%len(forms)] }, fromNewClient, 40)

	if at == 0 {
		t.Fatal("письма восстановления на один адрес не ограничены: " +
			"жертву можно завалить письмами с нашего домена")
	}
	if at > 8 {
		t.Fatalf("ограничение сработало только на попытке %d, а бюджет адреса — 3", at)
	}
}

func TestSpoofedClientAddressHeadersDoNotUnlockTheLimiter(t *testing.T) {
	handler := proxiedRouter(t, "10.0.0.0/8")
	body := `{"name":"Роман","company_name":"Acme","team_size":5,"contact":"@roman",` +
		`"email":"own@acme.com","password":"supersecret",` +
		`"password_confirm":"supersecret","accepted_terms":true}`

	at := limitedAt(handler, "/api/v1/auth/register",
		func(int) string { return body },
		func(i int) map[string]string {
			return map[string]string{
				"True-Client-IP": fmt.Sprintf("203.0.113.%d", i%200+1),
				"X-Real-IP":      fmt.Sprintf("198.51.100.%d", i%200+1),
			}
		}, 40)

	if at == 0 {
		t.Fatal("подделка True-Client-IP и X-Real-IP снимает ограничение по адресу: " +
			"регистрация, письма и bcrypt становятся безлимитными")
	}
}

func TestSpoofedForwardedForDoesNotUnlockTheLimiter(t *testing.T) {
	handler := proxiedRouter(t, "192.0.2.0/24")
	body := `{"name":"Роман","company_name":"Acme","team_size":5,"contact":"@roman",` +
		`"email":"own@acme.com","password":"supersecret",` +
		`"password_confirm":"supersecret","accepted_terms":true}`

	at := limitedAt(handler, "/api/v1/auth/register",
		func(int) string { return body },
		func(i int) map[string]string {
			return map[string]string{
				"X-Forwarded-For": fmt.Sprintf("203.0.113.%d, 198.51.100.7, 192.0.2.10", i%200+1),
			}
		}, 40)

	if at == 0 {
		t.Fatal("подделанная левая часть X-Forwarded-For снимает ограничение по адресу")
	}
}

func TestClientAddressIsTakenFromTheFirstUntrustedHop(t *testing.T) {
	handler := proxiedRouter(t, "192.0.2.0/24")
	body := `{"name":"Роман","company_name":"Acme","team_size":5,"contact":"@roman",` +
		`"email":"own@acme.com","password":"supersecret",` +
		`"password_confirm":"supersecret","accepted_terms":true}`

	at := limitedAt(handler, "/api/v1/auth/register",
		func(int) string { return body },
		func(int) map[string]string {
			return map[string]string{"X-Forwarded-For": "203.0.113.9, 198.51.100.7, 192.0.2.10"}
		}, 40)
	if at == 0 {
		t.Fatal("подготовка: лимит по адресу не сработал")
	}

	rec := postAs(handler, "/api/v1/auth/register", body, map[string]string{
		"X-Forwarded-For": "203.0.113.9, 198.51.100.8, 192.0.2.10",
	})
	if rec.Code == http.StatusTooManyRequests {
		t.Fatal("другой клиент за тем же прокси не должен получать чужой лимит")
	}
}

func TestRegistrationDoesNotLetTheClientSetItsOwnSeatLimit(t *testing.T) {
	s := newSignup(t, time.Minute, time.Minute)

	if _, err := s.service.SignUp(context.Background(), user.SignUpUserReq{
		Name: "Роман", CompanyName: "Acme", TeamSize: 100000, Contact: "@roman",
		Email: "own@acme.com", Password: "supersecret",
		PasswordConfirm: "supersecret", AcceptedTerms: true,
	}); err != nil {
		t.Fatalf("регистрация: %v", err)
	}
	s.service.WaitBackground()

	org, err := s.orgs.GetBySlug(context.Background(), "acme")
	if err != nil {
		t.Fatalf("организация: %v", err)
	}
	if org.TeamSize != 100000 {
		t.Fatalf("ответ анкеты обязан сохраниться: team_size=%d", org.TeamSize)
	}
	if org.SeatsLimit != 1 {
		t.Fatalf("до оплаты место только у владельца, а не столько, сколько попросили в форме: "+
			"seats_limit=%d", org.SeatsLimit)
	}
}

func TestDeletedEmployeeFreesTheAddress(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, time.Minute, time.Minute)
	s.register(t, "own@acme.com")

	owner, err := s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}

	member := &user.User{
		ID: storage.NewID(), OrganizationID: owner.OrganizationID,
		Email: "ann@acme.com", EmailLC: "ann@acme.com", Name: "Анна",
		Role: user.RoleUser, Status: user.StatusActive, DeviceLimit: 3,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := s.store.Create(ctx, member); err != nil {
		t.Fatalf("сотрудник: %v", err)
	}

	removed, err := s.store.MarkRemoved(ctx, member.ID, time.Now().UTC())
	if err != nil {
		t.Fatalf("удаление: %v", err)
	}
	if !removed {
		t.Fatal("удаление не сработало")
	}

	again := &user.User{
		ID: storage.NewID(), OrganizationID: owner.OrganizationID,
		Email: "ann@acme.com", EmailLC: "ann@acme.com", Name: "Анна",
		Role: user.RoleUser, Status: user.StatusActive, DeviceLimit: 3,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := s.store.Create(ctx, again); err != nil {
		t.Fatalf("адрес удалённого сотрудника обязан освобождаться: %v", err)
	}

	var doc struct {
		RemovedEmail string `bson:"removed_email"`
		EmailLC      string `bson:"email_lc"`
	}
	id, err := storage.ObjectID(member.ID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if err := s.db.Collection("users").FindOne(ctx, bson.M{"_id": id}).Decode(&doc); err != nil {
		t.Fatalf("удалённая запись: %v", err)
	}
	if doc.RemovedEmail != "ann@acme.com" {
		t.Fatalf("прежний адрес обязан остаться в записи для истории: %q", doc.RemovedEmail)
	}
	if !strings.HasSuffix(doc.EmailLC, "@removed.invalid") {
		t.Fatalf("адрес удалённого обязан стать недоступным для почты: %q", doc.EmailLC)
	}
}

func TestDeletedOwnEmailCanRegisterAgain(t *testing.T) {
	ctx := context.Background()
	s := newSignup(t, time.Minute, time.Minute)
	s.register(t, "own@acme.com")

	owner, err := s.store.GetByEmail(ctx, "own@acme.com")
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	if _, err := s.store.MarkRemoved(ctx, owner.ID, time.Now().UTC()); err != nil {
		t.Fatalf("удаление: %v", err)
	}

	if _, err := s.service.SignUp(ctx, user.SignUpUserReq{
		Name: "Роман", CompanyName: "Acme Two", TeamSize: 5, Contact: "@roman",
		Email: "own@acme.com", Password: "supersecret",
		PasswordConfirm: "supersecret", AcceptedTerms: true,
	}); err != nil {
		t.Fatalf("человек обязан суметь завести организацию заново: %v", err)
	}
	s.service.WaitBackground()
}

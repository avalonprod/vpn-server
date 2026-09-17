package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/user"
)

func signUpWithUTM(t *testing.T, s *signup, email string, utm user.UTMReq) {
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
		UTM:             utm,
	}); err != nil {
		t.Fatalf("регистрация: %v", err)
	}
	s.service.WaitBackground()
}

func registeredOrganization(t *testing.T, s *signup, email string) (*organization.Organization, map[string]string) {
	t.Helper()
	ctx := context.Background()

	owner, err := s.store.GetByEmail(ctx, email)
	if err != nil {
		t.Fatalf("владелец: %v", err)
	}
	org, err := s.orgs.GetByID(ctx, owner.OrganizationID)
	if err != nil {
		t.Fatalf("организация: %v", err)
	}

	id, err := bson.ObjectIDFromHex(org.ID)
	if err != nil {
		t.Fatalf("id организации: %v", err)
	}
	var raw bson.Raw
	if err := s.db.Collection("organizations").FindOne(ctx, bson.M{"_id": id}).Decode(&raw); err != nil {
		t.Fatalf("сырой документ организации: %v", err)
	}
	return org, storedUTM(t, raw)
}

func storedUTM(t *testing.T, raw bson.Raw) map[string]string {
	t.Helper()

	value, err := raw.LookupErr("utm")
	if err != nil {
		return nil
	}
	doc, ok := value.DocumentOK()
	if !ok {
		t.Fatalf("utm должен быть вложенным документом, а не %s", value.Type)
	}
	elements, err := doc.Elements()
	if err != nil {
		t.Fatalf("элементы utm: %v", err)
	}

	fields := make(map[string]string, len(elements))
	for _, element := range elements {
		text, ok := element.Value().StringValueOK()
		if !ok {
			t.Fatalf("utm.%s должен быть строкой, а не %s", element.Key(), element.Value().Type)
		}
		fields[element.Key()] = text
	}
	return fields
}

func TestRegistrationStoresUTMOnTheOrganization(t *testing.T) {
	s := newSignup(t, time.Minute, time.Minute)

	signUpWithUTM(t, s, "owner@acme.com", user.UTMReq{
		Source:   "  yandex ",
		Medium:   "cpc",
		Campaign: "Весна-2026",
	})

	org, stored := registeredOrganization(t, s, "owner@acme.com")

	want := organization.UTM{Source: "yandex", Medium: "cpc", Campaign: "Весна-2026"}
	if org.UTM == nil || *org.UTM != want {
		t.Fatalf("организация должна вернуть метки %+v, получили %+v", want, org.UTM)
	}

	wantStored := map[string]string{"source": "yandex", "medium": "cpc", "campaign": "Весна-2026"}
	if !reflect.DeepEqual(stored, wantStored) {
		t.Fatalf("в документе должны лежать ровно непустые поля %v, получили %v", wantStored, stored)
	}
}

func TestRegistrationWithoutUTMLeavesTheFieldOut(t *testing.T) {
	cases := []struct {
		name  string
		email string
		utm   user.UTMReq
	}{
		{"меток нет", "direct@acme.com", user.UTMReq{}},
		{"одни пробелы", "blank@acme.com", user.UTMReq{Source: "   ", Campaign: " "}},
		{"одни невидимые символы", "invisible@acme.com", user.UTMReq{Source: string(rune(0x200b)) + string(rune(0x1f))}},
	}

	s := newSignup(t, time.Minute, time.Minute)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			signUpWithUTM(t, s, c.email, c.utm)

			org, stored := registeredOrganization(t, s, c.email)
			if org.UTM != nil {
				t.Fatalf("без меток организация не должна их возвращать, получили %+v", org.UTM)
			}
			if stored != nil {
				t.Fatalf("без меток в документе не должно быть поля utm, получили %v", stored)
			}
		})
	}
}

func TestUTMIsCleanedNotRejected(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"управляющий символ", "yan" + string(rune(0x1f)) + "dex", "yandex"},
		{"перевод строки", "yan" + string(rune(10)) + "dex", "yandex"},
		{"невидимый символ", "yan" + string(rune(0x200b)) + "dex", "yandex"},
		{"переключатель направления", string(rune(0x202e)) + "yandex", "yandex"},
		{"неразрывные пробелы по краям", string(rune(0xa0)) + "yandex" + string(rune(0xa0)), "yandex"},
		{"длиннее предела", strings.Repeat("я", 250), strings.Repeat("я", 200)},
		{"пробел на границе обрезки", strings.Repeat("a", 199) + "  b", strings.Repeat("a", 199)},
		{"регистр и кириллица как есть", "Яндекс Директ", "Яндекс Директ"},
	}

	s := newSignup(t, time.Minute, time.Minute)
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			email := fmt.Sprintf("case%d@acme.com", i)
			signUpWithUTM(t, s, email, user.UTMReq{Source: c.in})

			org, stored := registeredOrganization(t, s, email)
			if org.UTM == nil || org.UTM.Source != c.want {
				t.Fatalf("ждали source %q, получили %+v", c.want, org.UTM)
			}
			if !reflect.DeepEqual(stored, map[string]string{"source": c.want}) {
				t.Fatalf("в документе ждали только source %q, получили %v", c.want, stored)
			}
		})
	}
}

func TestUTMDoesNotLeakIntoTheOrganizationResponse(t *testing.T) {
	org := organization.Organization{
		ID:   "1",
		Name: "Acme",
		UTM:  &organization.UTM{Source: "yandex", Campaign: "secret-campaign"},
	}

	body, err := json.Marshal(org)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(body), "utm") || strings.Contains(string(body), "yandex") {
		t.Fatalf("метки не должны попадать в ответ API: %s", body)
	}
}

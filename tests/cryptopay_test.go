package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

const webhookBody = `{"payment_id":123456789,"parent_payment_id":null,"invoice_id":null,` +
	`"payment_status":"finished","pay_address":"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",` +
	`"payin_extra_id":null,"price_amount":49,"price_currency":"usd","pay_amount":49.02,` +
	`"actually_paid":49.02,"actually_paid_at_fiat":0,"pay_currency":"usdttrc20",` +
	`"order_id":"68b9f0c2a4d3e5f60718293a","order_description":null,"purchase_id":"5837122679",` +
	`"outcome_amount":48.9,"outcome_currency":"usdttrc20"}`

func TestSignatureMatchesTheReferenceImplementation(t *testing.T) {
	cases := []struct {
		name string
		body string
		sig  string
	}{
		{
			name: "вебхук платежа",
			body: webhookBody,
			sig: "1ee004f848d604078f87bfde9c687ee9024e0f03fb2752b86d8f71d0b8ff714d" +
				"e910ad25c8ec86fe8495f9d1e936f2e6aecd3d88fbbcfabc0c735205852e4fb5",
		},
		{
			name: "вложенный объект сортируется тоже",
			body: `{"payment_id":6249365965,"payment_status":"partially_paid",` +
				`"fee":{"currency":"usdttrc20","depositFee":0.09853637216235617,` +
				`"withdrawalFee":0,"serviceFee":0},"actually_paid":30,"pay_amount":49.02,` +
				`"order_id":"68b9f0c2a4d3e5f60718293a"}`,
			sig: "26bbef6a8df5cc2a6e64763d72f301004a69bc1000bf466e093891d4a501c1be" +
				"23e9a1d0f627f6f8746b6f91a6ad03627621642e80479133957e7bef33f2f3f3",
		},
		{
			name: "кириллица, слэши и html не экранируются",
			body: `{"order_description":"Команда, план «Рост»",` +
				`"url":"https://vpn.example.com/api/v1/webhooks/nowpayments",` +
				`"payment_id":"5745459419","payment_status":"waiting","tag":"<b>&amp;</b>"}`,
			sig: "dee358a2bf80185755f9776cc3dffc7a6b8b5502041c504c7a68db2ce9ac26f7" +
				"e1140e4c2f3b8cddcd3f2bae5b43c1b7f9bd8e814454bd3cbe077c3db1b2775a",
		},
		{
			name: "массив как объект с индексами — так делает пример на Node",
			body: `{"payment_id":42,"payment_status":"finished",` +
				`"payment_extra_ids":[5513339153,5513339154],"order_id":"68b9f0c2a4d3e5f60718293a"}`,
			sig: "9f290ed17f7b91935a838d879e1038b4164c2af75b4e0267c90e756b2f6b869e" +
				"4a52e35c380d3201bce67cf0b8e391716157f611ccb035d0db9908fe935d0d1a",
		},
		{
			name: "массив как массив — так делают примеры на Python и PHP",
			body: `{"payment_id":42,"payment_status":"finished",` +
				`"payment_extra_ids":[5513339153,5513339154],"order_id":"68b9f0c2a4d3e5f60718293a"}`,
			sig: "b02bcc03c27b2188127d1fb920bd9bf2df585cd1bcf4554f7e6037f5c7b32486" +
				"835a562fec485f8f3dee1fe3235a8900a3a3f79e289876e6af6d6a2a2ef3dd1f",
		},
		{
			name: "массив из двенадцати: ключи-индексы идут числами, а не строками",
			body: `{"payment_id":42,"payment_status":"finished",` +
				`"payment_extra_ids":[10,11,12,13,14,15,16,17,18,19,20,21],` +
				`"order_id":"68b9f0c2a4d3e5f60718293a"}`,
			sig: "cc344a345850c47deda5175d5c86bbde1ed21f51ce40d7667ea4f11e36691526" +
				"6a53d307231f03b7a5bfd0f51662d5eec910b0e9fee6ba0943e0ddbcfefbed85",
		},
		{
			name: "массив из двенадцати, вариант Python и PHP",
			body: `{"payment_id":42,"payment_status":"finished",` +
				`"payment_extra_ids":[10,11,12,13,14,15,16,17,18,19,20,21],` +
				`"order_id":"68b9f0c2a4d3e5f60718293a"}`,
			sig: "f0f9b8091c772d63b703ad988130f64c7bf90ca3f341cae1aa294b200a8127ba" +
				"495cfd0cbeb818b72fd0eba5c0218046bbd2bed438e6fbc69c6338424e19db9f",
		},
		{
			name: "длинный массив внутри вложенного объекта",
			body: `{"payment_id":8,"payment_status":"finished","fee":{"parts":[1,2,3,4,5,6,7,8,9,10,11]}}`,
			sig: "165da312d751eae8ac1c716ceb0509bb2bd62aeabfa71e8e8ddf956e22b21863" +
				"e05105505c56f06a2cf823d494d5afcea619a6c9730a7e70f1877260b922b579",
		},
		{
			name: "числовые ключи объекта идут раньше буквенных",
			body: `{"10":"ten","2":"two","b":"bee","a":"aye","payment_id":7,"payment_status":"waiting"}`,
			sig: "862902bb3bdfedfd6071e0b36f92144add5d74b5974e659cdc9472981ef0e1a2" +
				"bc02fd87c1fc3802e803f0132a9c64e0005e683504e3dd0a31aeec2cf21b26c2",
		},
	}

	fake := cryptopay.NewFake(testIPNSecret)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := fake.VerifySignature([]byte(c.body), c.sig); err != nil {
				t.Fatalf("подпись из эталонной реализации не принята: %v", err)
			}
		})
	}
}

func TestSignatureRejectsEverythingElse(t *testing.T) {
	fake := cryptopay.NewFake(testIPNSecret)

	valid, err := cryptopay.Sign(testIPNSecret, []byte(webhookBody))
	if err != nil {
		t.Fatalf("подпись: %v", err)
	}

	other, err := cryptopay.Sign("another-secret", []byte(webhookBody))
	if err != nil {
		t.Fatalf("подпись: %v", err)
	}

	tampered := strings.Replace(webhookBody, `"price_amount":49`, `"price_amount":4900`, 1)
	if tampered == webhookBody {
		t.Fatal("тело не изменилось, тест бесполезен")
	}

	cases := []struct {
		name string
		body string
		sig  string
	}{
		{"подписи нет", webhookBody, ""},
		{"подпись не hex", webhookBody, "не-шестнадцатеричная-строка"},
		{"подпись короче", webhookBody, valid[:len(valid)-2]},
		{"подпись длиннее", webhookBody, valid + "ab"},
		{"подпись от другого секрета", webhookBody, other},
		{"поменяли сумму в теле", tampered, valid},
		{"подпись от другого тела", `{"payment_id":1}`, valid},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := fake.VerifySignature([]byte(c.body), c.sig)
			if !errors.Is(err, cryptopay.ErrBadSignature) {
				t.Fatalf("ждали отказ по подписи, получили %v", err)
			}
		})
	}
}

func TestSignatureNeedsASecret(t *testing.T) {
	empty := cryptopay.NewFake("")

	valid, err := cryptopay.Sign("", []byte(webhookBody))
	if err != nil {
		t.Fatalf("подпись: %v", err)
	}
	if err := empty.VerifySignature([]byte(webhookBody), valid); !errors.Is(err, cryptopay.ErrBadSignature) {
		t.Fatalf("без секрета проверять нечем, ждали отказ, получили %v", err)
	}
}

func TestSignatureSurvivesNumbersItCannotReformat(t *testing.T) {
	body := `{"actually_paid":0.000000000000000001,"pay_amount":1.10,` +
		`"payment_id":9007199254740993,"payment_status":"finished"}`

	fake := cryptopay.NewFake(testIPNSecret)
	signature, err := cryptopay.Sign(testIPNSecret, []byte(body))
	if err != nil {
		t.Fatalf("подпись: %v", err)
	}
	if err := fake.VerifySignature([]byte(body), signature); err != nil {
		t.Fatalf("числа переформатировались при канонизации: %v", err)
	}

	charge, err := fake.ParseCharge([]byte(body))
	if err != nil {
		t.Fatalf("разбор: %v", err)
	}
	if charge.PaymentID != "9007199254740993" {
		t.Fatalf("payment_id потерял точность: %q", charge.PaymentID)
	}
	if charge.ActuallyPaid != "0.000000000000000001" {
		t.Fatalf("сумма потеряла точность: %q", charge.ActuallyPaid)
	}
}

func TestParseChargeAcceptsBothShapesOfTheSameField(t *testing.T) {
	fake := cryptopay.NewFake(testIPNSecret)

	asString, err := fake.ParseCharge([]byte(
		`{"payment_id":"5745459419","payment_status":"waiting","pay_amount":"49.02","order_id":"abc"}`))
	if err != nil {
		t.Fatalf("payment_id строкой: %v", err)
	}
	asNumber, err := fake.ParseCharge([]byte(
		`{"payment_id":5745459419,"payment_status":"waiting","pay_amount":49.02,"order_id":"abc"}`))
	if err != nil {
		t.Fatalf("payment_id числом: %v", err)
	}

	if asString.PaymentID != asNumber.PaymentID || asString.PayAmount != asNumber.PayAmount {
		t.Fatalf("разбор зависит от формы поля: %+v против %+v", asString, asNumber)
	}
}

func TestParseChargeRefusesAPaymentWithoutIdentityOrStatus(t *testing.T) {
	fake := cryptopay.NewFake(testIPNSecret)

	for _, body := range []string{
		`{"payment_status":"finished","order_id":"abc"}`,
		`{"payment_id":"","payment_status":"finished"}`,
		`{"payment_id":null,"payment_status":"finished"}`,
		`{"payment_id":"5745459419"}`,
		`{"payment_id":"5745459419","payment_status":""}`,
	} {
		if _, err := fake.ParseCharge([]byte(body)); err == nil {
			t.Fatalf("пустой платёж принят как значение: %s", body)
		}
	}
}

func TestCreateChargeSendsWhatTheDocumentationAsksFor(t *testing.T) {
	var got struct {
		PriceAmount      json.RawMessage `json:"price_amount"`
		PriceCurrency    string          `json:"price_currency"`
		PayCurrency      string          `json:"pay_currency"`
		OrderID          string          `json:"order_id"`
		OrderDescription string          `json:"order_description"`
		IPNCallbackURL   string          `json:"ipn_callback_url"`
		IsFixedRate      bool            `json:"is_fixed_rate"`
		IsFeePaidByUser  bool            `json:"is_fee_paid_by_user"`
	}
	var apiKey, path string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKey, path = r.Header.Get("x-api-key"), r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("тело запроса: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"payment_id":"5745459419","payment_status":"waiting",
			"pay_address":"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t","price_amount":49,
			"price_currency":"usd","pay_amount":49.02,"pay_currency":"usdttrc20",
			"order_id":"68b9f0c2a4d3e5f60718293a","network":"trx",
			"created_at":"2026-08-10T15:00:22.742Z","valid_until":"2026-08-17T15:00:22.742Z"}`))
	}))
	defer srv.Close()

	remote := newRemote(t, srv.URL, 1)
	charge, err := remote.CreateCharge(context.Background(), cryptopay.ChargeRequest{
		OrderID:     "68b9f0c2a4d3e5f60718293a",
		Description: "Команда, 2026-08-10",
		AmountCents: 4900,
		CallbackURL: "https://vpn.example.com" + api.CallbackPath,
	})
	if err != nil {
		t.Fatalf("создание платежа: %v", err)
	}

	switch {
	case apiKey != "test-api-key":
		t.Fatalf("ключ не ушёл в заголовке x-api-key: %q", apiKey)
	case path != "/payment":
		t.Fatalf("не тот путь: %q", path)
	case string(got.PriceAmount) != "49.00":
		t.Fatalf("цена ушла как %s, ждали число 49.00", got.PriceAmount)
	case got.PriceCurrency != "usd" || got.PayCurrency != "usdttrc20":
		t.Fatalf("валюты: %s -> %s", got.PriceCurrency, got.PayCurrency)
	case got.OrderID != "68b9f0c2a4d3e5f60718293a":
		t.Fatalf("order_id: %q", got.OrderID)
	case got.IPNCallbackURL != "https://vpn.example.com/api/v1/webhooks/nowpayments":
		t.Fatalf("адрес обратного вызова: %q", got.IPNCallbackURL)
	case got.IsFixedRate || got.IsFeePaidByUser:
		t.Fatalf("комиссию платим мы и курс не фиксируем: fixed=%v fee_by_user=%v",
			got.IsFixedRate, got.IsFeePaidByUser)
	}

	switch {
	case charge.PaymentID != "5745459419":
		t.Fatalf("payment_id: %q", charge.PaymentID)
	case charge.PayAddress != "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t":
		t.Fatalf("адрес: %q", charge.PayAddress)
	case charge.PayAmount != "49.02":
		t.Fatalf("сумма: %q", charge.PayAmount)
	case charge.Status != cryptopay.StatusWaiting:
		t.Fatalf("статус: %q", charge.Status)
	case charge.ExpiresAt.IsZero():
		t.Fatal("срок жизни платежа не разобран")
	}
}

func TestCreateChargeRefusesAnAnswerAboutAnotherOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"payment_id":"1","payment_status":"waiting","pay_address":"T1",
			"pay_amount":49.02,"pay_currency":"usdttrc20","order_id":"somebody-elses-order"}`))
	}))
	defer srv.Close()

	_, err := newRemote(t, srv.URL, 1).CreateCharge(context.Background(), cryptopay.ChargeRequest{
		OrderID: "68b9f0c2a4d3e5f60718293a", AmountCents: 4900,
	})
	if err == nil {
		t.Fatal("ответ про чужой заказ принят")
	}
}

func TestCreateChargeRefusesAPaymentWithoutAnAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"payment_id":"1","payment_status":"waiting","pay_address":"",
			"pay_amount":49.02,"pay_currency":"usdttrc20","order_id":"order-1"}`))
	}))
	defer srv.Close()

	_, err := newRemote(t, srv.URL, 1).CreateCharge(context.Background(), cryptopay.ChargeRequest{
		OrderID: "order-1", AmountCents: 4900,
	})
	if err == nil {
		t.Fatal("платёж без адреса принят: платить было бы некуда")
	}
}

func TestClientRetriesServerErrorsAndGivesUpOnClientErrors(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		wantCalls   int32
		wantWrapped error
	}{
		{"500 повторяем", http.StatusInternalServerError, 3, cryptopay.ErrUnavailable},
		{"429 повторяем", http.StatusTooManyRequests, 3, cryptopay.ErrUnavailable},
		{"400 не повторяем", http.StatusBadRequest, 1, cryptopay.ErrRejected},
		{"401 не повторяем", http.StatusUnauthorized, 1, cryptopay.ErrRejected},
		{"404 не повторяем", http.StatusNotFound, 1, cryptopay.ErrNotFound},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int32

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(`{"message":"nope"}`))
			}))
			defer srv.Close()

			_, err := newRemote(t, srv.URL, 3).Charge(context.Background(), "5745459419")
			if !errors.Is(err, c.wantWrapped) {
				t.Fatalf("ошибка %v, ждали %v", err, c.wantWrapped)
			}
			if calls.Load() != c.wantCalls {
				t.Fatalf("запросов %d, ждали %d", calls.Load(), c.wantCalls)
			}
		})
	}
}

func TestClientStopsRetryingOnceItSucceeds(t *testing.T) {
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"payment_id":"5745459419","payment_status":"finished",
			"actually_paid":49.02,"pay_amount":49.02,"pay_currency":"usdttrc20",
			"price_amount":49,"price_currency":"usd","order_id":"order-1"}`))
	}))
	defer srv.Close()

	charge, err := newRemote(t, srv.URL, 3).Charge(context.Background(), "5745459419")
	if err != nil {
		t.Fatalf("после повтора должно получиться: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("запросов %d, ждали 2", calls.Load())
	}
	if charge.Status != cryptopay.StatusFinished {
		t.Fatalf("статус: %q", charge.Status)
	}
}

func TestFormatCentsNeverLosesACent(t *testing.T) {
	cases := map[int64]string{
		0: "0.00", 1: "0.01", 9: "0.09", 10: "0.10", 99: "0.99",
		100: "1.00", 4900: "49.00", 12900: "129.00", 100000: "1000.00",
	}
	for cents, want := range cases {
		if got := cryptopay.FormatCents(cents); got != want {
			t.Fatalf("%d центов -> %q, ждали %q", cents, got, want)
		}
	}
}

func newRemote(t *testing.T, baseURL string, retries int) *cryptopay.Remote {
	t.Helper()

	remote, err := cryptopay.New(cryptopay.Config{
		BaseURL:   baseURL,
		APIKey:    "test-api-key",
		IPNSecret: testIPNSecret,
		Timeout:   5 * time.Second,
		Retries:   retries,
	})
	if err != nil {
		t.Fatalf("клиент: %v", err)
	}
	return remote
}

func TestProviderRefusesToStartWithoutKeys(t *testing.T) {
	cases := []cryptopay.Config{
		{BaseURL: "", APIKey: "k", IPNSecret: "s"},
		{BaseURL: "https://api.nowpayments.io/v1", APIKey: "", IPNSecret: "s"},
		{BaseURL: "https://api.nowpayments.io/v1", APIKey: "k", IPNSecret: ""},
	}
	for _, cfg := range cases {
		if _, err := cryptopay.New(cfg); err == nil {
			t.Fatalf("клиент собрался без обязательных полей: %+v", cfg)
		}
	}
}

func cryptoRouter(crypto cryptopay.Provider) http.Handler {
	tokens, err := jwt.NewManager(testSecret)
	if err != nil {
		panic(err)
	}

	activityLog := activity.NewService(nil)
	users := user.NewService(nil, nil, nil, activityLog, nil, nil, tokens, user.Config{})
	billingService, err := billing.NewService(nil, nil, activityLog, crypto, billing.Config{})
	if err != nil {
		panic(err)
	}
	return api.New(users, server.NewService(nil), billingService, api.Config{}).Router()
}

func callback(t *testing.T, router http.Handler, body, signature string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, api.CallbackPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set("x-nowpayments-sig", signature)
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestCallbackWithoutAValidSignatureChangesNothing(t *testing.T) {
	router := cryptoRouter(cryptopay.NewFake(testIPNSecret))

	valid, err := cryptopay.Sign(testIPNSecret, []byte(webhookBody))
	if err != nil {
		t.Fatalf("подпись: %v", err)
	}

	cases := []struct {
		name string
		body string
		sig  string
	}{
		{"подписи нет вовсе", webhookBody, ""},
		{"подпись от чужого секрета", webhookBody, strings.Repeat("ab", 64)},
		{"тело подменили", strings.Replace(webhookBody, "49.02", "0.02", 1), valid},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := callback(t, router, c.body, c.sig)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("ждали 401, получили %d (%s)", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCallbackRejectsBodiesItCannotUnderstand(t *testing.T) {
	router := cryptoRouter(cryptopay.NewFake(testIPNSecret))

	for _, body := range []string{
		`{"payment_status":"finished"}`,
		`{"payment_id":"123"}`,
	} {
		signature, err := cryptopay.Sign(testIPNSecret, []byte(body))
		if err != nil {
			t.Fatalf("подпись: %v", err)
		}

		rec := callback(t, router, body, signature)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("ждали 400 на %s, получили %d (%s)", body, rec.Code, rec.Body.String())
		}
	}
}

func TestCallbackSaysWhenCryptoIsOff(t *testing.T) {
	rec := callback(t, cryptoRouter(nil), webhookBody, strings.Repeat("ab", 64))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ждали 503, получили %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "NOWPAYMENTS_API_KEY") {
		t.Fatalf("ответ не называет причину: %s", rec.Body.String())
	}
}

func TestCallbackRefusesHugeBodies(t *testing.T) {
	huge := `{"payment_id":"1","payment_status":"finished","order_description":"` +
		strings.Repeat("x", 70<<10) + `"}`

	rec := callback(t, cryptoRouter(cryptopay.NewFake(testIPNSecret)), huge, strings.Repeat("ab", 64))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("ждали 413, получили %d", rec.Code)
	}
}

func TestPaymentResponseCarriesNothingSecret(t *testing.T) {
	charge := billing.Charge{
		ID:                "6a797e83c88d612d2e456552",
		ProviderPaymentID: "5745459419",
		Provider:          billing.ProviderNowPayments,
		Status:            cryptopay.StatusWaiting,
		Address:           "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		Amount:            "49.02",
		Currency:          cryptopay.Currency,
		Network:           cryptopay.Network,
		PriceCents:        4900,
		PriceCurrency:     "USD",
		InvoiceID:         "6a797e83c88d612d2e456553",
		OrganizationID:    "6a797e83c88d612d2e456554",
	}

	encoded, err := json.Marshal(charge.Response())
	if err != nil {
		t.Fatalf("ответ: %v", err)
	}

	for _, forbidden := range []string{
		charge.ProviderPaymentID,
		charge.OrganizationID,
		"provider",
		"review_reason",
	} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("наружу ушло лишнее (%s): %s", forbidden, encoded)
		}
	}

	for _, needed := range []string{"pay_address", "pay_amount", "usdttrc20", "needs_review"} {
		if !strings.Contains(string(encoded), needed) {
			t.Fatalf("в ответе нет %s, платить будет нечем: %s", needed, encoded)
		}
	}
}

func TestNothingLeaksTheApiKeyOrTheSecret(t *testing.T) {
	secrets := []string{testIPNSecret, "test-api-key"}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"amount is too small"}`))
	}))
	defer srv.Close()

	_, err := newRemote(t, srv.URL, 1).CreateCharge(context.Background(), cryptopay.ChargeRequest{
		OrderID: "6a797e83c88d612d2e456553", AmountCents: 4900,
	})
	if err == nil {
		t.Fatal("отказ провайдера должен быть ошибкой")
	}
	for _, secret := range secrets {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("ключ утёк в текст ошибки: %s", err)
		}
	}

	rec := callback(t, cryptoRouter(cryptopay.NewFake(testIPNSecret)), webhookBody, strings.Repeat("ab", 64))
	for _, secret := range secrets {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("секрет утёк в ответ: %s", rec.Body.String())
		}
	}
}

package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

const testCardSecret = "test-api-secret"

const testVaultSecret = "vault-secret-of-at-least-32-characters"

func TestCardSignatureMatchesReferenceVectors(t *testing.T) {
	vectors := []struct {
		body      string
		signature string
	}{
		{
			`{"TransactionId":891510444,"Amount":49.00,"Currency":"USD","InvoiceId":"6707f0a1e2b3c4d5e6f70123","Status":"Completed"}`,
			"wN64fJCN5NhGfzEeiFnCSCREqXJPip+4OqqCIRs45RI=",
		},
		{
			"TransactionId=891510444&Amount=49.00&Currency=USD&InvoiceId=6707f0a1e2b3c4d5e6f70123&Status=Completed",
			"Uluwr0vEO6bhpFe7ZgF/5vBNtaVKxdWm4dN5PqlL1EA=",
		},
		{
			`{"a":"<b>&'\""}`,
			"a1V+dArC5fLNWvpu6odxMqTgNJQ4stS0gxfHqHx08/A=",
		},
		{
			"",
			"aqq0C0DZoKDrw6uG49rhmOLAE2zt2NAHf06mDjaHMng=",
		},
	}

	for _, vector := range vectors {
		got := cardpay.Sign(testCardSecret, []byte(vector.body))
		if got != vector.signature {
			t.Fatalf("подпись тела %q равна %q, эталон %q", vector.body, got, vector.signature)
		}

		fake := cardpay.NewFake(testCardSecret)
		if err := fake.VerifySignature([]byte(vector.body), vector.signature); err != nil {
			t.Fatalf("своя же подпись не принята: %v", err)
		}
	}
}

func TestCardSignatureRejectsWhatItShould(t *testing.T) {
	fake := cardpay.NewFake(testCardSecret)
	body := []byte(`{"TransactionId":1,"Amount":1.00}`)
	valid := cardpay.Sign(testCardSecret, body)

	cases := []struct {
		name       string
		body       []byte
		signatures []string
	}{
		{"подписи нет вовсе", body, nil},
		{"подпись пустая", body, []string{"", "  "}},
		{"подпись от чужого ключа", body, []string{cardpay.Sign("other-secret", body)}},
		{"тело подменили", []byte(`{"TransactionId":1,"Amount":100.00}`), []string{valid}},
		{"подпись обрезана", body, []string{valid[:len(valid)-4]}},
		{"мусор вместо подписи", body, []string{"not base64 at all"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := fake.VerifySignature(tc.body, tc.signatures...)
			if !errors.Is(err, cardpay.ErrBadSignature) {
				t.Fatalf("подпись принята или ошибка не та: %v", err)
			}
		})
	}
}

func TestCardSignatureAcceptsEitherHeader(t *testing.T) {
	fake := cardpay.NewFake(testCardSecret)
	body := []byte(`{"TransactionId":7,"Amount":7.00}`)
	valid := cardpay.Sign(testCardSecret, body)

	if err := fake.VerifySignature(body, "", valid); err != nil {
		t.Fatalf("подпись во втором заголовке не принята: %v", err)
	}
	if err := fake.VerifySignature(body, valid, "garbage"); err != nil {
		t.Fatalf("верная подпись рядом с мусором не принята: %v", err)
	}
}

func TestNotificationReadsBothJSONAndForm(t *testing.T) {
	jsonBody := []byte(`{"TransactionId":891510444,"InvoiceId":"inv-1","AccountId":"org-1",` +
		`"Amount":49.00,"Currency":"USD","Status":"Completed","TestMode":1,` +
		`"CardFirstSix":"424242","CardLastFour":"4242","CardType":"Visa","CardExpDate":"12/30",` +
		`"Token":"tk_1","Data":{"nested":"ignored"}}`)
	formBody := []byte("TransactionId=891510444&InvoiceId=inv-1&AccountId=org-1&Amount=49.00" +
		"&Currency=USD&Status=Completed&TestMode=1&CardFirstSix=424242&CardLastFour=4242" +
		"&CardType=Visa&CardExpDate=12%2F30&Token=tk_1")

	fromJSON, err := cardpay.ParseNotification("application/json", jsonBody)
	if err != nil {
		t.Fatalf("json: %v", err)
	}
	fromForm, err := cardpay.ParseNotification("application/x-www-form-urlencoded", formBody)
	if err != nil {
		t.Fatalf("форма: %v", err)
	}

	if *fromJSON != *fromForm {
		t.Fatalf("json и форма разобраны по-разному:\n%+v\n%+v", fromJSON, fromForm)
	}
	if fromJSON.TransactionID != 891510444 || fromJSON.InvoiceID != "inv-1" {
		t.Fatalf("не то уведомление: %+v", fromJSON)
	}
	if fromJSON.Card.Mask != "424242••••••4242" || fromJSON.Card.ExpMonth != 12 || fromJSON.Card.ExpYear != 2030 {
		t.Fatalf("карта разобрана неверно: %+v", fromJSON.Card)
	}
	if !fromJSON.TestMode {
		t.Fatalf("TestMode=1 прочитан как %v", fromJSON.TestMode)
	}
}

func TestNotificationKeepsLongNumbersExactly(t *testing.T) {
	body := []byte(`{"TransactionId":9007199254740993,"Amount":0.17070286}`)

	note, err := cardpay.ParseNotification("application/json", body)
	if err != nil {
		t.Fatalf("разбор: %v", err)
	}
	if note.TransactionID != 9007199254740993 {
		t.Fatalf("номер транзакции стал %d", note.TransactionID)
	}
	if note.Amount != "0.17070286" {
		t.Fatalf("сумма стала %q — цифры потеряны", note.Amount)
	}
}

func TestNotificationWithoutTransactionIsRefused(t *testing.T) {
	for _, body := range []string{`{"InvoiceId":"inv-1"}`, ``, `not json and not a form`} {
		if _, err := cardpay.ParseNotification("application/json", []byte(body)); err == nil {
			t.Fatalf("тело %q принято за уведомление", body)
		}
	}
}

func TestVaultHidesTheTokenAndNoticesTampering(t *testing.T) {
	vault, err := cardpay.NewVault(testVaultSecret)
	if err != nil {
		t.Fatalf("хранилище: %v", err)
	}

	const token = "tk_020a924486aa4df254331afa33f2a"

	sealed, err := vault.Seal(token)
	if err != nil {
		t.Fatalf("шифрование: %v", err)
	}
	if strings.Contains(sealed, token) {
		t.Fatalf("токен виден в зашифрованном значении: %s", sealed)
	}

	twice, err := vault.Seal(token)
	if err != nil {
		t.Fatalf("шифрование: %v", err)
	}
	if twice == sealed {
		t.Fatalf("два шифрования дали одно значение — nonce не меняется")
	}

	back, err := vault.Open(sealed)
	if err != nil || back != token {
		t.Fatalf("расшифровка вернула %q, ошибка %v", back, err)
	}

	broken := []byte(sealed)
	broken[len(broken)-1] ^= 'x'
	if _, err := vault.Open(string(broken)); err == nil {
		t.Fatalf("подменённое значение расшифровалось")
	}

	other, err := cardpay.NewVault("another-vault-secret-32-characters-long")
	if err != nil {
		t.Fatalf("второе хранилище: %v", err)
	}
	if _, err := other.Open(sealed); err == nil {
		t.Fatalf("чужой ключ расшифровал токен")
	}
}

func TestVaultRefusesAShortSecret(t *testing.T) {
	if _, err := cardpay.NewVault("too-short"); err == nil {
		t.Fatalf("короткий ключ принят")
	}
}

func TestCardChargeSendsWhatCloudPaymentsExpects(t *testing.T) {
	var (
		path      string
		user      string
		password  string
		requestID string
		body      map[string]any
	)

	remote := cardServer(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		user, password, _ = r.BasicAuth()
		requestID = r.Header.Get("X-Request-ID")

		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)

		writeCardModel(w, true, map[string]any{
			"TransactionId": 891510444, "Status": "Completed", "Amount": 49.00,
			"Currency": "USD", "InvoiceId": "inv-1", "AccountId": "org-1",
			"Token": "tk_1", "CardFirstSix": "424242", "CardLastFour": "4242",
		})
	})

	result, err := remote.Charge(context.Background(), cardpay.ChargeRequest{
		RequestID:   "charge-1",
		InvoiceID:   "inv-1",
		AccountID:   "org-1",
		Description: "Старт, 2026-08-22",
		AmountCents: 4900,
		Currency:    "USD",
		Cryptogram:  "cryptogram-value",
		CardHolder:  "IVAN IVANOV",
		IPAddress:   "203.0.113.7",
		Payer:       cardpay.Payer{Phone: "+7 (123) 456-78-90", Email: "own@acme.com"},
		SaveCard:    true,
	})
	if err != nil {
		t.Fatalf("оплата: %v", err)
	}
	if result.Transaction == nil || result.Transaction.Status != cardpay.StatusCompleted {
		t.Fatalf("ответ разобран неверно: %+v", result)
	}

	if path != "/payments/cards/charge" {
		t.Fatalf("одностадийная оплата ушла на %s", path)
	}
	if user != "pk_test" || password != testCardSecret {
		t.Fatalf("basic auth: %q / %q", user, password)
	}
	if requestID != "charge-1" {
		t.Fatalf("X-Request-ID равен %q — повтор запроса спишет деньги дважды", requestID)
	}
	if body["Amount"] != 49.0 {
		t.Fatalf("сумма ушла как %v, ждали 49.00", body["Amount"])
	}
	if body["CardCryptogramPacket"] != "cryptogram-value" || body["SaveCard"] != true {
		t.Fatalf("тело запроса: %+v", body)
	}
	payer, ok := body["Payer"].(map[string]any)
	if !ok || payer["Phone"] != "+71234567890" {
		t.Fatalf("телефон плательщика ушёл как %+v", body["Payer"])
	}
}

func TestCardHoldGoesToTheTwoStageEndpoint(t *testing.T) {
	var path string

	remote := cardServer(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		writeCardModel(w, true, map[string]any{
			"TransactionId": 1, "Status": "Authorized", "Amount": 1.00, "Currency": "RUB",
		})
	})

	if _, err := remote.Charge(context.Background(), cardpay.ChargeRequest{
		RequestID: "verify-1", AmountCents: 100, Currency: "RUB",
		Cryptogram: "c", IPAddress: "203.0.113.7", Hold: true,
	}); err != nil {
		t.Fatalf("холд: %v", err)
	}
	if path != "/payments/cards/auth" {
		t.Fatalf("холд ушёл на %s", path)
	}
}

func TestDeclinedCardIsAnAnswerAndNotAnError(t *testing.T) {
	remote := cardServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeCardModel(w, false, map[string]any{
			"TransactionId": 891583633, "Status": "Declined", "ReasonCode": 5051,
			"Reason": "InsufficientFunds", "CardHolderMessage": "Недостаточно средств на карте",
			"Amount": 49.00, "Currency": "USD",
		})
	})

	result, err := remote.Charge(context.Background(), cardpay.ChargeRequest{
		RequestID: "c", AmountCents: 4900, Currency: "USD",
		Cryptogram: "c", IPAddress: "203.0.113.7",
	})
	if err != nil {
		t.Fatalf("отказ банка стал ошибкой запроса: %v", err)
	}
	if result.Transaction.Status != cardpay.StatusDeclined || result.Transaction.ReasonCode != 5051 {
		t.Fatalf("отказ разобран неверно: %+v", result.Transaction)
	}
}

func TestThreeDSAnswerIsRecognised(t *testing.T) {
	remote := cardServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeCardModel(w, false, map[string]any{
			"TransactionId": 891463508, "PaReq": "pareq-value",
			"AcsUrl": "https://demo.cloudpayments.ru/acs", "IFrameIsAllowed": true,
		})
	})

	result, err := remote.Charge(context.Background(), cardpay.ChargeRequest{
		RequestID: "c", AmountCents: 4900, Currency: "USD",
		Cryptogram: "c", IPAddress: "203.0.113.7",
	})
	if err != nil {
		t.Fatalf("3-D Secure стал ошибкой: %v", err)
	}
	if !result.Pending() {
		t.Fatalf("3-D Secure не распознан: %+v", result)
	}
	if result.Challenge.TransactionID != 891463508 || result.Challenge.PaReq != "pareq-value" {
		t.Fatalf("данные для банка потеряны: %+v", result.Challenge)
	}
}

func TestCardClientRetriesServerErrorsAndNotRefusals(t *testing.T) {
	var attempts atomic.Int64

	remote := cardServer(t, func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		writeCardModel(w, true, map[string]any{
			"TransactionId": 5, "Status": "Completed", "Amount": 49.00, "Currency": "USD",
		})
	})

	if _, err := remote.Charge(context.Background(), cardpay.ChargeRequest{
		RequestID: "c", AmountCents: 4900, Currency: "USD",
		Cryptogram: "c", IPAddress: "203.0.113.7",
	}); err != nil {
		t.Fatalf("после двух 502 оплата не прошла: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("попыток было %d, ждали 3", attempts.Load())
	}

	attempts.Store(0)
	refusing := cardServer(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"Success":false,"Message":"Unauthorized"}`))
	})

	_, err := refusing.Charge(context.Background(), cardpay.ChargeRequest{
		RequestID: "c", AmountCents: 4900, Currency: "USD",
		Cryptogram: "c", IPAddress: "203.0.113.7",
	})
	if !errors.Is(err, cardpay.ErrRejected) {
		t.Fatalf("401 не стал отказом: %v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("отказ повторён %d раз — так подбирают ключ, а не платят", attempts.Load())
	}
}

func TestCardClientDoesNotRetryWithoutAnIdempotencyKey(t *testing.T) {
	var attempts atomic.Int64

	remote := cardServer(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})

	_, err := remote.Charge(context.Background(), cardpay.ChargeRequest{
		AmountCents: 4900, Currency: "USD", Cryptogram: "c", IPAddress: "203.0.113.7",
	})
	if err == nil {
		t.Fatalf("502 не стал ошибкой")
	}
	if attempts.Load() != 1 {
		t.Fatalf("запрос без ключа идемпотентности повторён %d раз: так списывают дважды",
			attempts.Load())
	}
}

func TestCardCurrenciesAreLimitedToWhatCardsAccept(t *testing.T) {
	remote := cardServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("запрос вообще не должен был уйти")
	})

	_, err := remote.Charge(context.Background(), cardpay.ChargeRequest{
		RequestID: "c", AmountCents: 4900, Currency: "KZT",
		Cryptogram: "c", IPAddress: "203.0.113.7",
	})
	if err == nil || !strings.Contains(err.Error(), "KZT") {
		t.Fatalf("валюта не проверена: %v", err)
	}
}

func TestCardNotificationFailureIsNotReportedAsAccepted(t *testing.T) {
	router := cardRouter(cardpay.NewFake(testCardSecret))
	body := `{"TransactionId":1,"InvoiceId":"6707f0a1e2b3c4d5e6f70123","Amount":49.00}`

	res := cardCallback(t, router, "check", body, cardpay.Sign(testCardSecret, []byte(body)))
	if res.Code == http.StatusOK {
		t.Fatalf("обработка без базы ответила 200: %s", res.Body)
	}
	if strings.Contains(res.Body.String(), `"code":0`) {
		t.Fatalf("неудача ответила code=0 — CloudPayments посчитает платёж принятым: %s", res.Body)
	}
}

func TestCardNotificationWithABadSignatureIsRefused(t *testing.T) {
	router := cardRouter(cardpay.NewFake(testCardSecret))
	body := `{"TransactionId":1,"InvoiceId":"inv","Amount":49.00}`

	cases := map[string]string{
		"подписи нет":   "",
		"чужая подпись": cardpay.Sign("other", []byte(body)),
		"подпись от него же, но тело другое": cardpay.Sign(testCardSecret, []byte(body+" ")),
	}

	for name, signature := range cases {
		t.Run(name, func(t *testing.T) {
			res := cardCallback(t, router, "pay", body, signature)
			if res.Code != http.StatusUnauthorized {
				t.Fatalf("ответ %d вместо 401: %s", res.Code, res.Body)
			}
			if strings.Contains(res.Body.String(), testCardSecret) {
				t.Fatalf("секрет утёк в ответ: %s", res.Body)
			}
		})
	}
}

func TestCardNotificationRefusesAnUnknownEvent(t *testing.T) {
	router := cardRouter(cardpay.NewFake(testCardSecret))
	body := `{"TransactionId":1,"Amount":1.00}`

	res := cardCallback(t, router, "recurrent", body, cardpay.Sign(testCardSecret, []byte(body)))
	if res.Code != http.StatusInternalServerError {
		t.Fatalf("неизвестное уведомление ответило %d: %s", res.Code, res.Body)
	}
}

func TestCardNotificationRefusesAHugeBody(t *testing.T) {
	router := cardRouter(cardpay.NewFake(testCardSecret))
	body := `{"TransactionId":1,"Junk":"` + strings.Repeat("a", cardpay.MaxNotifyBytes) + `"}`

	res := cardCallback(t, router, "pay", body, cardpay.Sign(testCardSecret, []byte(body)))
	if res.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("тело больше предела ответило %d", res.Code)
	}
}

func TestCardEndpointsAreClosedWhenCardsAreNotConfigured(t *testing.T) {
	router := cardRouter(nil)
	body := `{"TransactionId":1,"Amount":1.00}`

	res := cardCallback(t, router, "pay", body, cardpay.Sign(testCardSecret, []byte(body)))
	if res.Code != http.StatusInternalServerError {
		t.Fatalf("выключенный приём карт ответил %d", res.Code)
	}
}

func TestCardResponsesNeverCarryTheToken(t *testing.T) {
	card := billing.Card{
		ID: "6707f0a1e2b3c4d5e6f70123", Mask: "424242••••••4242", Type: "Visa",
		ExpMonth: 12, ExpYear: 2030, Default: true, CreatedAt: time.Now().UTC(),
	}
	charge := billing.CardCharge{
		ID: "6707f0a1e2b3c4d5e6f70124", TransactionID: 891510444,
		AmountCents: 4900, Currency: "USD", Purpose: billing.PurposePayment,
		Initiator: billing.ByCustomer, CreatedAt: time.Now().UTC(),
	}

	for _, value := range []any{card.Response(time.Now().UTC()), charge.Response()} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("ответ: %v", err)
		}
		for _, forbidden := range []string{"token", "Token", "cryptogram", "sealed", "phone"} {
			if strings.Contains(string(encoded), forbidden) {
				t.Fatalf("в ответе есть %q: %s", forbidden, encoded)
			}
		}
	}
}

func TestExpiredCardIsSeenAsExpired(t *testing.T) {
	card := billing.Card{ExpMonth: 8, ExpYear: 2026}

	if card.Expired(time.Date(2026, 8, 31, 23, 59, 0, 0, time.UTC)) {
		t.Fatalf("карта считается просроченной в последний день своего месяца")
	}
	if !card.Expired(time.Date(2026, 9, 1, 0, 0, 1, 0, time.UTC)) {
		t.Fatalf("карта не считается просроченной на следующий месяц")
	}
	if (&billing.Card{}).Expired(time.Now().UTC()) {
		t.Fatalf("карта без срока объявлена просроченной")
	}
}

func cardServer(t *testing.T, handler http.HandlerFunc) *cardpay.Remote {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	remote, err := cardpay.New(cardpay.Config{
		BaseURL:  srv.URL,
		PublicID: "pk_test",
		Secret:   testCardSecret,
		Timeout:  5 * time.Second,
		Retries:  3,
	})
	if err != nil {
		t.Fatalf("клиент: %v", err)
	}
	return remote
}

func writeCardModel(w http.ResponseWriter, success bool, model map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"Success": success, "Model": model})
}

func cardRouter(cards cardpay.Provider) http.Handler {
	tokens, err := jwt.NewManager(testSecret)
	if err != nil {
		panic(err)
	}

	var vault *cardpay.Vault
	if cards != nil {
		vault, err = cardpay.NewVault(testVaultSecret)
		if err != nil {
			panic(err)
		}
	}

	activityLog := activity.NewService(nil)
	users := user.NewService(nil, nil, nil, activityLog, nil, nil, tokens, user.Config{})
	billingService := billing.NewService(nil, nil, activityLog, nil, cards, vault, nil, billing.Config{})
	return api.New(users, server.NewService(nil), billingService, api.Config{}).Router()
}

func cardCallback(t *testing.T, router http.Handler, event, body, signature string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("%s/%s", api.CardCallbackPath, event), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set("Content-HMAC", signature)
	}

	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	return res
}

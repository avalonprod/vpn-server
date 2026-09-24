package app

import (
	"context"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/config"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
	"github.com/spaceszone/vpn-server/pkg/mongodb"
)

func Doctor(ctx context.Context, out io.Writer) error {
	p := func(format string, args ...any) {
		fmt.Fprintf(out, format+"\n", args...)
	}

	p("=== Конфигурация ===")

	cfg, err := config.Load()
	if err != nil {
		p("  ОШИБКА: %v", err)
		return err
	}

	p("  APP_ENV              %s", cfg.Env)
	p("  MONGO_URI            %s", maskURI(cfg.Mongo.URI))
	p("  MONGO_DB             %s", cfg.Mongo.Database)
	p("  REMNAWAVE_URL        %s", orNotSet(cfg.Remnawave.URL))
	p("  REMNAWAVE_TOKEN      %s", secretState(cfg.Remnawave.Token))
	p("  REMNAWAVE_SQUAD      %s", orNotSet(cfg.Remnawave.Squad))
	p("  SYNC_INTERVAL        %s", cfg.Workers.SyncInterval)
	p("  SUBSCRIPTION_URL     %s", cfg.SubscriptionURL)

	if !cfg.Remnawave.Enabled() {
		p("")
		p("  ВЫВОД: интеграция выключена — REMNAWAVE_URL пуст.")
		p("  Сотрудники создаются только в нашей базе, воркер сверки не запускается,")
		p("  подписки отвечают 503. Задайте REMNAWAVE_URL и REMNAWAVE_TOKEN.")
	}

	p("")
	p("=== MongoDB ===")

	connectCtx, cancel := context.WithTimeout(ctx, cfg.Mongo.Timeout)
	defer cancel()

	client, err := mongodb.Connect(connectCtx, mongodb.Config{
		URI:      cfg.Mongo.URI,
		Database: cfg.Mongo.Database,
		Timeout:  cfg.Mongo.Timeout,
	})
	if err != nil {
		p("  ОШИБКА подключения: %v", err)
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.Close(closeCtx)
	}()

	db := client.DB()
	p("  подключение         ок")

	var hello struct {
		SetName string `bson:"setName"`
	}
	if err := db.RunCommand(ctx, bson.M{"hello": 1}).Decode(&hello); err != nil {
		p("  режим               не определён: %v", err)
	} else if hello.SetName == "" {
		p("  режим               ОДИНОЧНЫЙ УЗЕЛ — Change Streams не работают.")
		p("                      Сверка будет идти только по таймеру SYNC_INTERVAL.")
		p("                      В MONGO_URI нужен replicaSet.")
	} else {
		p("  режим               реплика-сет %s", hello.SetName)
	}

	p("")
	p("=== Панель ===")

	var (
		provider  vpn.Provider
		remnawave *vpn.Remnawave
	)
	if cfg.Remnawave.Enabled() {
		client, err := vpn.New(vpn.Config{
			BaseURL: cfg.Remnawave.URL,
			Token:   cfg.Remnawave.Token,
			Timeout: cfg.Remnawave.Timeout,
			Retries: 1,
		})
		if err != nil {
			p("  ОШИБКА клиента: %v", err)
		} else {
			provider, remnawave = client, client
		}
	}

	if provider == nil {
		p("  пропущено: интеграция выключена")
	} else {
		checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()

		if uuid, err := provider.ResolveSquad(checkCtx, cfg.Remnawave.Squad); err != nil {
			p("  СКВАД НЕ НАЙДЕН: %v", err)
		} else {
			p("  сквад %q -> %s", cfg.Remnawave.Squad, uuid)
		}

		reportUserShape(checkCtx, p, remnawave)

		inbounds, err := provider.ListInbounds(checkCtx)
		if err != nil {
			p("  НЕДОСТУПНА: %v", err)
			p("  Проверьте адрес, токен и доступность по приватной сети.")
		} else {
			p("  доступна, точек входа: %d", len(inbounds))
			for _, inbound := range inbounds {
				p("    %-20s %s", inbound.Tag, inbound.Type)
			}
			if len(inbounds) == 0 {
				p("    ни одного инбаунда — заведите их в панели, иначе доступ невозможен")
			}
		}
	}

	p("")
	p("=== Серверы ===")

	servers := server.NewStore(db)
	fleet, err := servers.List(ctx)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return err
	}
	if len(fleet) == 0 {
		p("  пусто — каталог наполняется вставкой в коллекцию servers")
	}
	if len(fleet) > 0 && cfg.ProbeToken == "" {
		p("  PROBE_TOKEN не задан: внешних проверок нет, degraded не появится")
	}
	for i := range fleet {
		srv := &fleet[i]

		p("  %-12s %-12s health=%-8s итог=%s", srv.Code, srv.AdminStatus, srv.Health, srv.Status())
		if srv.NodeUUID == "" {
			p("      нода панели      не связана, ищется по имени %q", srv.Code)
		}
		if srv.HealthReason != "" {
			p("      причина          %s", srv.HealthReason)
		}
		if srv.HealthCheckedAt == nil {
			p("      ПРОВЕРОК НЕ БЫЛО")
		}
		for _, problem := range srv.Problems() {
			p("      ДОКУМЕНТ         %s", problem)
		}
		for _, probe := range srv.Probes {
			state := "дошёл"
			if !probe.Reachable {
				state = "НЕ ДОШЁЛ"
			}
			p("      %-16s %s, %s назад", probe.Region, state,
				time.Since(probe.CheckedAt).Truncate(time.Second))
		}
	}

	p("")
	p("=== Тарифы ===")
	reportPlans(ctx, p, billing.NewStore(db))

	p("")
	p("=== Заявки на тариф ===")
	reportPlanRequests(ctx, p, cfg, billing.NewStore(db))

	p("")
	p("=== Криптоплатежи ===")
	reportCrypto(ctx, p, cfg, billing.NewStore(db))

	p("")
	p("=== Оплата картой ===")
	reportCards(ctx, p, cfg, billing.NewStore(db))

	p("")
	p("=== Деньги без услуги ===")
	reportStrandedMoney(ctx, p, billing.NewStore(db), cfg.Billing.Interval)

	p("")
	p("=== Организации и сотрудники ===")

	orgs := organization.NewStore(db)
	users := user.NewStore(db)
	subscriptions := billing.NewStore(db)

	list, err := orgs.ListActive(ctx)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return err
	}
	if len(list) == 0 {
		p("  ни одной организации")
	}

	for i := range list {
		org := &list[i]

		total, provisioned, err := users.CountProvisioned(ctx, org.ID)
		if err != nil {
			p("  ОШИБКА: %v", err)
			return err
		}

		failed, reason, err := users.SyncFailures(ctx, org.ID)
		if err != nil {
			p("  ОШИБКА: %v", err)
			return err
		}

		entitled, err := orgs.EntitlementSynced(ctx, org.ID)
		if err != nil {
			p("  ОШИБКА: %v", err)
			return err
		}

		p("  %s (%s)", org.Name, org.Slug)
		p("    статус            %s", org.Status)
		if org.Branding != nil {
			if problems := org.Branding.Problems(); len(problems) != 0 {
				p("    брендинг          ОШИБКА: %s; используется Contact", strings.Join(problems, "; "))
			} else {
				p("    брендинг          %s, домен: %s", org.Branding.Name, org.Branding.Domain)
			}
		}
		p("    подписка          %s", subscriptionLine(ctx, subscriptions, org.ID))
		p("    доступ до         %s", expiryOf(org))
		p("    места             %d/%d", org.SeatsUsed, org.SeatsLimit)
		p("    люди              %d, заведено в панели %d", total, provisioned)
		if failed > 0 {
			p("    сверка не смогла  %d, причина: %s", failed, reason)
		}
		if !entitled {
			p("    права в панели    ещё не обновлены, сверка разошлёт их следующим проходом")
		}
		p("    ВЫВОД: %s", diagnose(org, provider, total, provisioned, failed, reason, entitled))
	}

	return nil
}

func reportUserShape(ctx context.Context, p func(string, ...any), client *vpn.Remnawave) {
	if client == nil {
		return
	}

	probe, err := client.ProbeUsers(ctx)
	if err != nil {
		p("  ФОРМА ОТВЕТА не проверена: %v", err)
		return
	}
	if probe.Users == 0 {
		p("  пользователей в панели нет, форму ответа проверить не на чем")
		return
	}

	if probe.HasUUID && probe.HasShort {
		p("  форма ответа понятна: uuid и shortUuid на месте")
		return
	}

	p("  ФОРМА ОТВЕТА НЕ ПОНЯТНА: uuid=%v shortUuid=%v", probe.HasUUID, probe.HasShort)
	p("    поля пользователя: %v", probe.Keys)
	p("    ответ панели: %s", probe.RawSample)
	p("    Пришлите эти строки: по ним разбор подстраивается под вашу версию панели.")
}

func diagnose(org *organization.Organization, provider vpn.Provider,
	total, provisioned, failed int64, reason string, entitled bool) string {

	switch {
	case provider == nil:
		return "интеграция выключена, доступ не выдаётся"
	case org.Status != organization.StatusActive:
		return "организация не активна: все её пользователи выключены"
	case !org.Active(time.Now().UTC()):
		return fmt.Sprintf("доступ организации кончился %s: VPN выключен у всех до продления",
			expiryOf(org))
	case total == 0:
		return "людей нет"
	case failed > 0:
		return fmt.Sprintf("сверка не может завести %d из %d: %s", failed, total, reason)
	case !entitled:
		return "права организации ещё не доехали до панели, сверка разошлёт их следующим проходом"
	case provisioned < total:
		return fmt.Sprintf("%d из %d ещё не заведены, сверка их подхватит", total-provisioned, total)
	default:
		return "всё в порядке"
	}
}

func reportCrypto(ctx context.Context, p func(string, ...any), cfg *config.Config, store *billing.Store) {
	p("  NOWPAYMENTS_URL      %s", orNotSet(cfg.NowPayments.URL))
	p("  NOWPAYMENTS_API_KEY  %s", secretState(cfg.NowPayments.APIKey))
	p("  IPN_SECRET           %s", secretState(cfg.NowPayments.IPNSecret))
	p("  валюта               %s (%s)", cryptopay.Currency, cryptopay.CurrencyName)
	p("  адрес обратного вызова %s", cfg.PublicURL+api.CallbackPath)

	if !cfg.NowPayments.Enabled() {
		p("")
		p("  ВЫВОД: приём оплаты выключен — нет ключа или IPN-секрета.")
		p("  Счета выставляются, но оплатить их нечем: подписка не активируется никогда.")
		return
	}

	remote, err := cryptopay.New(cryptopay.Config{
		BaseURL:   cfg.NowPayments.URL,
		APIKey:    cfg.NowPayments.APIKey,
		IPNSecret: cfg.NowPayments.IPNSecret,
		Timeout:   cfg.NowPayments.Timeout,
		Retries:   1,
	})
	if err != nil {
		p("  ОШИБКА клиента: %v", err)
		return
	}

	checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	if err := remote.Ping(checkCtx); err != nil {
		p("  НЕДОСТУПЕН: %v", err)
	} else {
		p("  доступен            ок")
	}

	if limits, err := remote.Limits(checkCtx); err != nil {
		p("  минимальная сумма   не узнать: %v", err)
	} else {
		p("  минимальная сумма   %s %s (~%s USD)", limits.MinAmount, cryptopay.Currency, limits.FiatEquivalent)
		reportPlansBelowMinimum(ctx, p, store, limits.FiatEquivalent)
	}

	charges, err := store.ListActiveCharges(ctx, 200)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	p("  платежей в работе   %d", len(charges))
	for i := range charges {
		charge := &charges[i]

		p("    %-12s %-14s счёт %s, получено %s из %s", charge.ProviderPaymentID, charge.Status,
			charge.InvoiceID, charge.ActuallyPaid, charge.Amount)
		p("        заведён %s назад, %s", age(charge.CreatedAt), lastCheck(charge.CheckedAt))
		if charge.Expired(time.Now().UTC()) {
			p("        СРОК ВЫШЕЛ — платить по этому адресу уже нельзя")
		}
	}

	review, err := store.ListChargesForReview(ctx, 200)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	if len(review) == 0 {
		p("  разбора не требует  ни один платёж")
		return
	}
	for i := range review {
		charge := &review[i]
		p("  РАЗБОР ВРУЧНУЮ      платёж %s по счёту %s: %s (получено %s %s)",
			charge.ProviderPaymentID, charge.InvoiceID, charge.ReviewReason,
			charge.ActuallyPaid, charge.Currency)
	}
}

func reportCards(ctx context.Context, p func(string, ...any), cfg *config.Config, store *billing.Store) {
	p("  CLOUDPAYMENTS_URL       %s", orNotSet(cfg.CloudPayments.URL))
	p("  CLOUDPAYMENTS_PUBLIC_ID %s", orNotSet(cfg.CloudPayments.PublicID))
	p("  API_SECRET              %s", secretState(cfg.CloudPayments.Secret))
	p("  CARD_TOKEN_SECRET       %s", secretState(cfg.CloudPayments.TokenSecret))
	p("  валюта холда            %s, %s", cfg.CloudPayments.Currency,
		cardpay.FormatCents(int64(cfg.CloudPayments.VerifyCents)))
	p("  уведомления             %s", cfg.PublicURL+api.CardCallbackPath+"/{check|pay|fail|refund}")
	p("  возврат после 3-D Secure %s", cfg.PublicURL+api.ThreeDSPath+"/{id}")

	if !cfg.CloudPayments.Enabled() {
		p("")
		p("  ВЫВОД: приём карт выключен — нет Public ID, API Secret или CARD_TOKEN_SECRET.")
		p("  Кнопка оплаты картой отвечает 503, автопродление не работает.")
		return
	}

	remote, err := cardpay.New(cardpay.Config{
		BaseURL:  cfg.CloudPayments.URL,
		PublicID: cfg.CloudPayments.PublicID,
		Secret:   cfg.CloudPayments.Secret,
		Timeout:  cfg.CloudPayments.Timeout,
		Retries:  1,
	})
	if err != nil {
		p("  ОШИБКА клиента: %v", err)
		return
	}
	if _, err := cardpay.NewVault(cfg.CloudPayments.TokenSecret); err != nil {
		p("  ОШИБКА ключа шифрования: %v", err)
		return
	}

	checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	if err := remote.Ping(checkCtx); err != nil {
		p("  НЕДОСТУПЕН: %v", err)
	} else {
		p("  доступен                ок")
	}

	saved, err := store.CountCards(ctx)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	p("  сохранённых карт        %d", saved)

	review, err := store.ListCardChargesForReview(ctx, 200)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	if len(review) == 0 {
		p("  разбора не требует      ни один платёж")
		return
	}
	for i := range review {
		charge := &review[i]
		p("  РАЗБОР ВРУЧНУЮ          транзакция %d по счёту %s: %s (%s %s, %s)",
			charge.TransactionID, orNotSet(charge.InvoiceID), charge.ReviewReason,
			cardpay.FormatCents(charge.AmountCents), charge.Currency, charge.Purpose)
	}
}

func age(at time.Time) string {
	if at.IsZero() {
		return "неизвестно сколько"
	}
	return time.Since(at).Truncate(time.Second).String()
}

func lastCheck(at time.Time) string {
	if at.IsZero() {
		return "НИ РАЗУ НЕ ПРОВЕРЕН у провайдера"
	}
	return fmt.Sprintf("проверялся %s назад", age(at))
}

func reportPlans(ctx context.Context, p func(string, ...any), store *billing.Store) {
	plans, err := store.ListPlans(ctx)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	if len(plans) == 0 {
		p("  ПУСТО — каталог наполняется вставкой в коллекцию plans,")
		p("  до этого подписаться не может никто")
	}

	known := make(map[string]bool, len(plans))
	onSale := 0
	for i := range plans {
		plan := &plans[i]
		known[plan.ID] = true

		state := "продаётся"
		switch {
		case len(plan.Problems()) > 0:
			state = "НЕ ПРОДАЁТСЯ (документ сломан)"
		case plan.Archived:
			state = "архив (продлевается, новым не предлагается)"
		default:
			onSale++
		}

		p("  %-14s %-24s %3d мест  %-26s %s",
			plan.ID, plan.Name, plan.Seats, planPrices(plan), state)
		if _, ok := plan.PriceIn(billing.CryptoCurrency()); !ok {
			p("      КРИПТОЙ НЕ ОПЛАТИТЬ — нет цены в %s", billing.CryptoCurrency())
		}
		for _, problem := range plan.Problems() {
			p("      ДОКУМЕНТ         %s", problem)
		}
	}
	if len(plans) > 0 && onSale == 0 {
		p("  НИ ОДНОГО ТАРИФА В ПРОДАЖЕ — подписаться нельзя")
	}

	inUse, err := store.PlanIDsInUse(ctx)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	for _, id := range inUse {
		if !known[id] {
			p("  ТАРИФА %s НЕТ В КАТАЛОГЕ, а подписки на него есть:", id)
			p("      счета продления по ним не выставляются")
		}
	}
}

func reportPlanRequests(ctx context.Context, p func(string, ...any),
	cfg *config.Config, store *billing.Store) {

	const limit = 200

	switch {
	case len(cfg.PlanRequestTo) == 0:
		p("  уведомления никуда не уходят: PLAN_REQUEST_EMAILS пуст, заявки видно только здесь")
	case !cfg.Email.Enabled():
		p("  уведомления не уходят: RESEND_API_KEY пуст, адреса %s",
			strings.Join(cfg.PlanRequestTo, ", "))
	default:
		p("  уведомления уходят на %s", strings.Join(cfg.PlanRequestTo, ", "))
	}

	requests, err := store.ListOpenPlanRequests(ctx, limit)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	if len(requests) == 0 {
		p("  неразобранных заявок нет")
		return
	}

	for i := range requests {
		request := &requests[i]

		p("  %-24s команда %-6d %s назад", request.OrganizationName, request.TeamSize,
			time.Since(request.CreatedAt).Truncate(time.Second))
		p("      кто просит       %s <%s>", request.Requester.Name, request.Requester.Email)
		if request.Requester.Contact != "" {
			p("      контакт          %s", request.Requester.Contact)
		}
		if request.NotifiedAt != nil {
			p("      уведомление      отправлено %s", request.NotifiedAt.Format(time.RFC3339))
		} else if len(cfg.PlanRequestTo) > 0 {
			p("      уведомление      НЕ ОТПРАВЛЕНО, следующий проход биллинга повторит")
		}
		p("      закрыть          db.plan_requests.updateOne({_id: ObjectId(%q)}, "+
			"{$set: {status: %q}})", request.ID, string(billing.PlanRequestDone))
	}
	if len(requests) == limit {
		p("  заявок больше %d — показаны самые старые", limit)
	}
}

func reportPlansBelowMinimum(ctx context.Context, p func(string, ...any),
	store *billing.Store, fiatMinimum string) {

	minimum, ok := new(big.Rat).SetString(strings.TrimSpace(fiatMinimum))
	if !ok || minimum.Sign() <= 0 {
		return
	}
	minimum.Mul(minimum, new(big.Rat).SetInt64(100))

	plans, err := store.ListPlans(ctx)
	if err != nil {
		p("    ОШИБКА: %v", err)
		return
	}
	for i := range plans {
		cents, ok := plans[i].PriceIn(billing.CryptoCurrency())
		if !ok {
			continue
		}
		if new(big.Rat).SetInt64(cents).Cmp(minimum) < 0 {
			p("    ТАРИФ %s (%d центов %s) ДЕШЕВЛЕ МИНИМУМА — его счета криптой оплатить нельзя",
				plans[i].ID, cents, billing.CryptoCurrency())
		}
	}
}

func reportStrandedMoney(ctx context.Context, p func(string, ...any),
	store *billing.Store, interval time.Duration) {

	const limit = 500

	if interval <= 0 {
		interval = time.Hour
	}
	grace := 2 * interval
	now := time.Now().UTC()
	stranded := 0

	unapplied, err := store.ListUnappliedInvoices(ctx, limit)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	for i := range unapplied {
		if !unapplied[i].PaidButNotApplied(now, grace) {
			continue
		}
		stranded++
		p("  ОПЛАЧЕН, НО НЕ ПРИМЕНЁН счёт %s (организация %s): %d центов %s получено, "+
			"подписка не активирована — смотрите раздел «Тарифы» и лог биллинга",
			unapplied[i].ID, unapplied[i].OrganizationID,
			unapplied[i].AmountCents, unapplied[i].Currency)
	}
	if len(unapplied) == limit {
		p("  неприменённых счетов больше %d — смотрели только самые старые", limit)
	}

	overpaid, err := store.ListPaidInvoices(ctx, limit)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	for i := range overpaid {
		paid, err := store.PaidTotal(ctx, overpaid[i].ID)
		if err != nil {
			p("  ОШИБКА: %v", err)
			return
		}
		if paid <= overpaid[i].AmountCents {
			continue
		}
		stranded++
		p("  ПЕРЕПЛАТА по счёту %s (%s): получено %d центов вместо %d — нужен возврат",
			overpaid[i].ID, overpaid[i].OrganizationID, paid, overpaid[i].AmountCents)
	}
	if len(overpaid) == limit {
		p("  оплаченных счетов больше %d — смотрели только самые свежие", limit)
	}

	invoices, err := store.ListVoidInvoices(ctx, limit)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return
	}
	for i := range invoices {
		paid, err := store.PaidTotal(ctx, invoices[i].ID)
		if err != nil {
			p("  ОШИБКА: %v", err)
			return
		}
		if paid == 0 {
			continue
		}
		stranded++
		p("  счёт %s: получено %d центов по погашенному счёту — нужен возврат (организация %s)",
			invoices[i].ID, paid, invoices[i].OrganizationID)
	}
	if len(invoices) == limit {
		p("  погашенных счетов больше %d — смотрели только самые свежие", limit)
	}

	if stranded == 0 {
		p("  нет: все полученные деньги учтены")
	}
}

func subscriptionLine(ctx context.Context, store *billing.Store, orgID string) string {
	sub, err := store.GetSubscription(ctx, orgID)
	if err != nil {
		return "нет — панель закрыта, оплаты не было ни разу"
	}

	line := fmt.Sprintf("%s %s, метод %s", sub.PlanID, sub.Status, sub.PaymentMethod)
	if sub.Trialing(time.Now().UTC()) {
		line += fmt.Sprintf(", ПРОБНЫЙ до %s", sub.TrialEndsAt.Format("2006-01-02 15:04"))
	} else if sub.TrialUsed() && sub.CurrentPeriodEnd.IsZero() {
		line += ", пробный кончился, ни одной оплаты не было"
	}
	if !sub.AccessUntil.IsZero() {
		line += fmt.Sprintf(", доступ до %s", sub.AccessUntil.Format("2006-01-02 15:04"))
	}
	if sub.CancelAtPeriodEnd {
		line += ", отменена с конца периода"
	}
	return line
}

func orNotSet(value string) string {
	if strings.TrimSpace(value) == "" {
		return "(не задан)"
	}
	return value
}

func secretState(value string) string {
	if strings.TrimSpace(value) == "" {
		return "(не задан)"
	}
	return fmt.Sprintf("задан, %d символов", len(value))
}

func maskURI(uri string) string {
	at := strings.LastIndex(uri, "@")
	scheme := strings.Index(uri, "://")
	if at < 0 || scheme < 0 || at < scheme {
		return uri
	}
	return uri[:scheme+3] + "***@" + uri[at+1:]
}

func planPrices(plan *billing.Plan) string {
	parts := make([]string, 0, len(plan.Prices))
	for _, code := range plan.Currencies() {
		mark := ""
		if code == plan.Currency {
			mark = "*"
		}
		parts = append(parts, fmt.Sprintf("%d %s%s", plan.Prices[code], code, mark))
	}
	if len(parts) == 0 {
		return "цен нет"
	}
	return strings.Join(parts, ", ")
}

func expiryOf(org *organization.Organization) string {
	if org.ExpiresAt == nil {
		return "БЕССРОЧНО (expires_at не задан — подписка организацию не ограничивает)"
	}
	return org.ExpiresAt.Format("2006-01-02 15:04")
}

package app

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/config"
	"github.com/spaceszone/vpn-server/internal/location"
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

	var provider vpn.Provider
	if cfg.Remnawave.Enabled() {
		remnawave, err := vpn.New(vpn.Config{
			BaseURL: cfg.Remnawave.URL,
			Token:   cfg.Remnawave.Token,
			Timeout: cfg.Remnawave.Timeout,
			Retries: 1,
		})
		if err != nil {
			p("  ОШИБКА клиента: %v", err)
		} else {
			provider = remnawave
		}
	}

	knownTags := map[string]bool{}
	if provider == nil {
		p("  пропущено: интеграция выключена")
	} else {
		checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()

		inbounds, err := provider.ListInbounds(checkCtx)
		if err != nil {
			p("  НЕДОСТУПНА: %v", err)
			p("  Проверьте адрес, токен и доступность по приватной сети.")
		} else {
			p("  доступна, точек входа: %d", len(inbounds))
			for _, inbound := range inbounds {
				knownTags[inbound.Tag] = true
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
		p("  пусто — заведите серверы через PUT /api/v1/vpn/servers")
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
	p("=== Каталог локаций ===")

	locations := location.NewStore(db)
	catalog, err := locations.ListAll(ctx)
	if err != nil {
		p("  ОШИБКА: %v", err)
		return err
	}
	if len(catalog) == 0 {
		p("  пусто — заведите локации через PUT /api/v1/vpn/locations")
	}
	for _, loc := range catalog {
		note := ""
		if len(loc.Tags) == 0 {
			note = "  <- НЕТ ТЕГОВ: доступа не даёт"
		} else if len(knownTags) > 0 {
			var missing []string
			for _, tag := range loc.Tags {
				if !knownTags[tag] {
					missing = append(missing, tag)
				}
			}
			if len(missing) > 0 {
				note = "  <- В ПАНЕЛИ НЕТ ТЕГОВ: " + strings.Join(missing, ", ")
			}
		}
		p("  %-8s активна=%-5v теги=%v%s", loc.Code, loc.Active, loc.Tags, note)
	}

	p("")
	p("=== Организации и сотрудники ===")

	orgs := organization.NewStore(db)
	users := user.NewStore(db)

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

		p("  %s (%s)", org.Name, org.Slug)
		p("    статус            %s", org.Status)
		if len(org.Locations) == 0 {
			p("    локации           все доступные в панели (явный выбор не сделан)")
		} else {
			p("    локации           %v", org.Locations)
		}
		p("    сквад             %s", orNotSet(org.SquadUUID))
		p("    места             %d/%d", org.SeatsUsed, org.SeatsLimit)
		p("    люди              %d, заведено в панели %d", total, provisioned)
		p("    ждёт сверки       %v", org.Dirty)
		if org.SyncError != "" {
			p("    ОШИБКА СВЕРКИ     %s", org.SyncError)
		}
		p("    ВЫВОД: %s", diagnose(org, provider, total, provisioned))
	}

	return nil
}

func diagnose(org *organization.Organization, provider vpn.Provider, total, provisioned int64) string {
	switch {
	case provider == nil:
		return "интеграция выключена, доступ не выдаётся"
	case org.Status != organization.StatusActive:
		return "организация не активна: все её пользователи выключены"
	case org.SyncError != "":
		return "сверка падает: " + org.SyncError
	case org.SquadUUID == "":
		return "сквад ещё не создан: подождите SYNC_INTERVAL"
	case total == 0:
		return "людей нет"
	case provisioned < total:
		return fmt.Sprintf("%d из %d ещё не заведены, сверка их подхватит", total-provisioned, total)
	default:
		return "всё в порядке"
	}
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

package tests

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

func boolp(v bool) *bool { return &v }

type fleet struct {
	store    *server.Store
	service  *server.Service
	provider *vpn.Fake
	checker  *server.Checker
}

func newFleet(t *testing.T) *fleet {
	t.Helper()
	ctx := context.Background()

	db := testDB(t)
	store := server.NewStore(db)
	if err := store.EnsureIndexes(ctx); err != nil {
		t.Fatalf("indexes: %v", err)
	}

	provider := vpn.NewFake()
	return &fleet{
		store:    store,
		service:  server.NewService(store),
		provider: provider,
		checker: server.NewChecker(store, provider, server.Config{
			Interval: time.Minute,
			ProbeTTL: 5 * time.Minute,
		}),
	}
}

func (f *fleet) add(t *testing.T, code string, status server.AdminStatus) {
	t.Helper()

	now := time.Now().UTC()
	if err := f.store.Create(context.Background(), &server.Server{
		ID:             storage.NewID(),
		Code:           code,
		Name:           "Сервер " + code,
		Domain:         code + ".example.ru",
		NodePort:       41337,
		AdminStatus:    status,
		AdminChangedAt: &now,
		Health:         server.HealthUnknown,
		HealthReason:   "проверка ещё не выполнялась",
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("создание %s: %v", code, err)
	}
}

func (f *fleet) get(t *testing.T, code string) *server.Server {
	t.Helper()

	got, err := f.store.GetByCode(context.Background(), code)
	if err != nil {
		t.Fatalf("чтение %s: %v", code, err)
	}
	return got
}

func TestHealthFollowsPanel(t *testing.T) {
	ctx := context.Background()
	f := newFleet(t)
	f.add(t, "kz1", server.AdminActive)

	t.Run("нода подключена — up и available", func(t *testing.T) {
		f.provider.SetNodes([]vpn.Node{
			{UUID: "node-kz1", Name: "kz1", Connected: boolp(true), XrayRunning: boolp(true)},
		})
		if err := f.checker.RunOnce(ctx); err != nil {
			t.Fatalf("проверка: %v", err)
		}

		got := f.get(t, "kz1")
		if got.Health != server.HealthUp || got.Status() != server.StatusAvailable {
			t.Fatalf("health=%s status=%s, ждали up/available", got.Health, got.Status())
		}
		if got.NodeUUID != "node-kz1" {
			t.Fatalf("нода не связалась по имени: %q", got.NodeUUID)
		}
	})

	t.Run("нода отвалилась — down и unavailable", func(t *testing.T) {
		f.provider.SetNodes([]vpn.Node{
			{UUID: "node-kz1", Name: "kz1", Connected: boolp(false), Message: "connection refused"},
		})
		if err := f.checker.RunOnce(ctx); err != nil {
			t.Fatalf("проверка: %v", err)
		}

		got := f.get(t, "kz1")
		if got.Health != server.HealthDown || got.Status() != server.StatusUnavailable {
			t.Fatalf("health=%s status=%s, ждали down/unavailable", got.Health, got.Status())
		}
		if got.HealthReason == "" {
			t.Fatal("причина не записана: без неё отказ снова становится молчаливым")
		}
	})

	t.Run("панель недоступна — unknown, а не down", func(t *testing.T) {
		f.provider.FailWith = vpn.ErrUnavailable
		defer func() { f.provider.FailWith = nil }()

		if err := f.checker.RunOnce(ctx); err == nil {
			t.Fatal("ждали ошибку от панели")
		}

		if got := f.get(t, "kz1"); got.Health != server.HealthUnknown {
			t.Fatalf("health=%s, ждали unknown", got.Health)
		}
	})

	t.Run("ноды нет в панели — down с внятной причиной", func(t *testing.T) {
		f.provider.SetNodes([]vpn.Node{})
		if err := f.checker.RunOnce(ctx); err != nil {
			t.Fatalf("проверка: %v", err)
		}

		got := f.get(t, "kz1")
		if got.Health != server.HealthDown {
			t.Fatalf("health=%s, ждали down", got.Health)
		}
	})
}

func TestExternalProbeMakesServerDegraded(t *testing.T) {
	ctx := context.Background()
	f := newFleet(t)
	f.add(t, "kz1", server.AdminActive)

	f.provider.SetNodes([]vpn.Node{
		{UUID: "node-kz1", Name: "kz1", Connected: boolp(true), XrayRunning: boolp(true)},
	})

	targets, err := f.service.Targets(ctx)
	if err != nil {
		t.Fatalf("цели: %v", err)
	}
	if len(targets) != 1 || targets[0].Host != "kz1.example.ru" || targets[0].Port != 41337 {
		t.Fatalf("проверяющему нечего проверять: %+v", targets)
	}

	res, err := f.service.SaveReport(ctx, server.ReportReq{
		Region: "ru-msk",
		Results: []server.ProbeResult{
			{Code: "kz1", Reachable: false, Error: "dial tcp: i/o timeout"},
			{Code: "kz9", Reachable: true},
		},
	})
	if err != nil {
		t.Fatalf("отчёт: %v", err)
	}
	if res.Accepted != 1 {
		t.Fatalf("принято %d, ждали 1", res.Accepted)
	}
	if len(res.Unknown) != 1 || res.Unknown[0] != "kz9" {
		t.Fatalf("опечатка в коде должна возвращаться в unknown, получили %v", res.Unknown)
	}

	if err := f.checker.RunOnce(ctx); err != nil {
		t.Fatalf("проверка: %v", err)
	}

	got := f.get(t, "kz1")
	if got.Health != server.HealthDegraded || got.Status() != server.StatusDegraded {
		t.Fatalf("health=%s status=%s, ждали degraded", got.Health, got.Status())
	}
	if len(got.Probes) != 1 || got.Probes[0].Region != "ru-msk" {
		t.Fatalf("отчёт региона не сохранился: %+v", got.Probes)
	}

	if _, err := f.service.SaveReport(ctx, server.ReportReq{
		Region:  "ru-msk",
		Results: []server.ProbeResult{{Code: "kz1", Reachable: true, LatencyMS: 42}},
	}); err != nil {
		t.Fatalf("повторный отчёт: %v", err)
	}
	if err := f.checker.RunOnce(ctx); err != nil {
		t.Fatalf("проверка: %v", err)
	}

	if got := f.get(t, "kz1"); got.Health != server.HealthUp {
		t.Fatalf("health=%s, ждали up: отчёт из того же региона должен заменять прежний", got.Health)
	}
	if got := f.get(t, "kz1"); len(got.Probes) != 1 {
		t.Fatalf("отчётов %d, ждали один на регион", len(got.Probes))
	}
}

func TestAdminStatusOverridesHealth(t *testing.T) {
	ctx := context.Background()
	f := newFleet(t)
	f.add(t, "kz1", server.AdminMaintenance)
	f.add(t, "kz2", server.AdminStandby)
	f.add(t, "kz3", server.AdminActive)

	f.provider.SetNodes([]vpn.Node{
		{UUID: "node-kz1", Name: "kz1", Connected: boolp(true), XrayRunning: boolp(true)},
		{UUID: "node-kz2", Name: "kz2", Connected: boolp(true), XrayRunning: boolp(true)},
		{UUID: "node-kz3", Name: "kz3", Connected: boolp(true), XrayRunning: boolp(true)},
	})
	if err := f.checker.RunOnce(ctx); err != nil {
		t.Fatalf("проверка: %v", err)
	}

	cases := []struct {
		code   string
		status server.Status
	}{
		{"kz1", server.StatusMaintenance},
		{"kz2", server.StatusUnavailable},
		{"kz3", server.StatusAvailable},
	}

	for _, c := range cases {
		got := f.get(t, c.code)
		if got.Health != server.HealthUp {
			t.Fatalf("%s: health=%s, панель видит ноду живой", c.code, got.Health)
		}
		if got.Status() != c.status {
			t.Fatalf("%s: итог %s, ждали %s — решение оператора старше наблюдения",
				c.code, got.Status(), c.status)
		}
		if got.AdminStatus != f.get(t, c.code).AdminStatus {
			t.Fatalf("%s: проверка здоровья не должна трогать решение оператора", c.code)
		}
	}
}

func TestClientsSeeOnlyNameAndStatus(t *testing.T) {
	ctx := context.Background()
	f := newFleet(t)
	f.add(t, "kz1", server.AdminActive)
	f.add(t, "kz2", server.AdminMaintenance)
	f.add(t, "kz3", server.AdminStandby)
	f.add(t, "kz4", server.AdminRetired)

	public, err := f.service.ListForClients(ctx)
	if err != nil {
		t.Fatalf("список: %v", err)
	}
	if len(public) != 2 {
		t.Fatalf("видно %d серверов, ждали 2: резерв и выведенные не показываются", len(public))
	}
	for _, item := range public {
		if item.Name == "" || item.Status == "" {
			t.Fatalf("пустое поле в %+v", item)
		}
	}

	all, err := f.store.List(ctx)
	if err != nil {
		t.Fatalf("полный список: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("в каталоге %d документов, ждали 4: клиенту показывается не всё", len(all))
	}
}

func TestRetiredServerIsNotProbed(t *testing.T) {
	ctx := context.Background()
	f := newFleet(t)
	f.add(t, "kz1", server.AdminRetired)

	f.provider.SetNodes([]vpn.Node{})
	if err := f.checker.RunOnce(ctx); err != nil {
		t.Fatalf("проверка: %v", err)
	}

	got := f.get(t, "kz1")
	if got.HealthCheckedAt != nil {
		t.Fatal("выведенную навсегда машину проверять незачем")
	}

	targets, err := f.service.Targets(ctx)
	if err != nil {
		t.Fatalf("цели: %v", err)
	}
	if len(targets) != 0 {
		t.Fatalf("проверяющему выдали %d целей, ждали 0", len(targets))
	}
}

func TestBrokenServerDocumentIsReported(t *testing.T) {
	cases := []struct {
		name string
		srv  server.Server
		want string
	}{
		{"код с точкой", server.Server{Code: "kz.1", AdminStatus: server.AdminActive}, "code"},
		{"код в один символ", server.Server{Code: "k", AdminStatus: server.AdminActive}, "code"},
		{"статуса нет", server.Server{Code: "kz1"}, "admin_status"},
		{"неизвестный статус", server.Server{Code: "kz1", AdminStatus: "broken"}, "admin_status"},
		{"порт за границей", server.Server{Code: "kz1", AdminStatus: server.AdminActive, NodePort: 70000}, "node_port"},
		{"адрес не адрес", server.Server{Code: "kz1", AdminStatus: server.AdminActive, PublicIP: "1.2.3"}, "public_ip"},
		{"домен не домен", server.Server{Code: "kz1", AdminStatus: server.AdminActive, Domain: "не хост"}, "domain"},
		{"точка в регионе", server.Server{
			Code: "kz1", AdminStatus: server.AdminActive, Domain: "kz1.example.ru", NodePort: 41337,
			Probes: []server.Probe{{Region: "ru.msk"}},
		}, "probes"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			problems := c.srv.Problems()
			if len(problems) == 0 {
				t.Fatal("сломанный документ обязан быть виден в api -doctor")
			}
			if !strings.Contains(strings.Join(problems, " "), c.want) {
				t.Fatalf("в жалобах нет %q: %v", c.want, problems)
			}
		})
	}

	good := server.Server{
		Code: "kz1", Name: "Казахстан", AdminStatus: server.AdminActive,
		Domain: "kz1.example.ru", NodePort: 41337,
	}
	if problems := good.Problems(); len(problems) != 0 {
		t.Fatalf("исправный документ не должен вызывать жалоб: %v", problems)
	}
}

func TestProbeReportRejectsRegionThatBreaksTheDocument(t *testing.T) {
	f := newFleet(t)
	f.add(t, "kz1", server.AdminActive)

	if _, err := f.service.SaveReport(context.Background(), server.ReportReq{
		Region:  "ru.msk",
		Results: []server.ProbeResult{{Code: "kz1"}},
	}); err == nil {
		t.Fatal("точка в регионе ломает ключ в документе, её нельзя пропускать")
	}
}

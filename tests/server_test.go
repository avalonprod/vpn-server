package tests

import (
	"context"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/server"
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
		service:  server.NewService(store, nil),
		provider: provider,
		checker: server.NewChecker(store, provider, server.Config{
			Interval: time.Minute,
			ProbeTTL: 5 * time.Minute,
		}),
	}
}

func (f *fleet) add(t *testing.T, code string, status server.AdminStatus) {
	t.Helper()

	if _, err := f.service.Upsert(context.Background(), server.UpsertReq{
		Code:        code,
		Name:        "Сервер " + code,
		AdminStatus: &status,
		NodePort:    intp(41337),
		Domain:      code + ".example.ru",
	}); err != nil {
		t.Fatalf("создание %s: %v", code, err)
	}
}

func (f *fleet) get(t *testing.T, code string) *server.Response {
	t.Helper()

	got, err := f.service.Get(context.Background(), code)
	if err != nil {
		t.Fatalf("чтение %s: %v", code, err)
	}
	return got
}

func intp(v int) *int { return &v }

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
		if got.Health != server.HealthUp || got.Status != server.StatusAvailable {
			t.Fatalf("health=%s status=%s, ждали up/available", got.Health, got.Status)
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
		if got.Health != server.HealthDown || got.Status != server.StatusUnavailable {
			t.Fatalf("health=%s status=%s, ждали down/unavailable", got.Health, got.Status)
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
	if got.Health != server.HealthDegraded || got.Status != server.StatusDegraded {
		t.Fatalf("health=%s status=%s, ждали degraded", got.Health, got.Status)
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
	f.add(t, "kz1", server.AdminActive)
	f.add(t, "kz2", server.AdminStandby)

	f.provider.SetNodes([]vpn.Node{
		{UUID: "node-kz1", Name: "kz1", Connected: boolp(true), XrayRunning: boolp(true)},
		{UUID: "node-kz2", Name: "kz2", Connected: boolp(true), XrayRunning: boolp(true)},
	})
	if err := f.checker.RunOnce(ctx); err != nil {
		t.Fatalf("проверка: %v", err)
	}

	if got := f.get(t, "kz2"); got.Health != server.HealthUp || got.Status != server.StatusUnavailable {
		t.Fatalf("резерв: health=%s status=%s, ждали up/unavailable", got.Health, got.Status)
	}

	updated, err := f.service.SetAdminStatus(ctx, "kz1", server.AdminStatusReq{
		AdminStatus: server.AdminMaintenance,
	})
	if err != nil {
		t.Fatalf("смена статуса: %v", err)
	}
	if updated.Status != server.StatusMaintenance {
		t.Fatalf("status=%s, ждали maintenance: решение оператора старше health", updated.Status)
	}
	if updated.Health != server.HealthUp {
		t.Fatalf("health=%s: смена admin_status не должна трогать наблюдаемое состояние", updated.Health)
	}
	if updated.AdminChangedAt == nil {
		t.Fatal("время смены решения не записано")
	}
}

func TestClientsSeeOnlyNameAndStatus(t *testing.T) {
	ctx := context.Background()
	f := newFleet(t)
	f.add(t, "kz1", server.AdminActive)
	f.add(t, "kz2", server.AdminMaintenance)
	f.add(t, "kz3", server.AdminStandby)
	f.add(t, "kz4", server.AdminRetired)

	note := "меняем IP после бана"
	if _, err := f.service.SetAdminStatus(ctx, "kz1", server.AdminStatusReq{
		AdminStatus: server.AdminActive,
		AdminNote:   &note,
	}); err != nil {
		t.Fatalf("заметка: %v", err)
	}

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

	all, err := f.service.List(ctx)
	if err != nil {
		t.Fatalf("полный список: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("оператору видно %d, ждали 4", len(all))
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

func TestServerCodeAndStatusAreValidated(t *testing.T) {
	ctx := context.Background()
	f := newFleet(t)

	active := server.AdminActive
	bad := server.AdminStatus("broken")

	cases := []struct {
		name string
		req  server.UpsertReq
	}{
		{"код с точкой", server.UpsertReq{Code: "kz.1", AdminStatus: &active}},
		{"код в один символ", server.UpsertReq{Code: "k", AdminStatus: &active}},
		{"статуса нет при создании", server.UpsertReq{Code: "kz2"}},
		{"неизвестный статус", server.UpsertReq{Code: "kz3", AdminStatus: &bad}},
		{"порт за границей", server.UpsertReq{Code: "kz4", AdminStatus: &active, NodePort: intp(70000)}},
		{"адрес не адрес", server.UpsertReq{Code: "kz5", AdminStatus: &active, PublicIP: "1.2.3"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := f.service.Upsert(ctx, c.req); err == nil {
				t.Fatal("ждали отказ")
			}
		})
	}

	if _, err := f.service.SaveReport(ctx, server.ReportReq{
		Region:  "ru.msk",
		Results: []server.ProbeResult{{Code: "kz1"}},
	}); err == nil {
		t.Fatal("точка в регионе ломает ключ в документе, её нельзя пропускать")
	}

	saved, err := f.service.Upsert(ctx, server.UpsertReq{Code: "KZ1", AdminStatus: &active})
	if err != nil {
		t.Fatalf("код с заглавными: %v", err)
	}
	if saved.Code != "kz1" {
		t.Fatalf("код сохранён как %q: регистр должен приводиться, а не отвергаться", saved.Code)
	}
	if saved.Name != "kz1" {
		t.Fatalf("название %q: без явного имени показываем код", saved.Name)
	}
}

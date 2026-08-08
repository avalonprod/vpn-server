package tests

import (
	"context"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/location"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/reconcile"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/usage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

func testDB(t *testing.T) *mongo.Database {
	t.Helper()

	uri := os.Getenv("MONGO_TEST_URI")
	if uri == "" {
		t.Skip("MONGO_TEST_URI не задан: пропускаем тесты, которым нужна база")
	}

	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })

	db := client.Database("vpn_it_" + t.Name())
	t.Cleanup(func() { _ = db.Drop(context.Background()) })

	if err := db.Drop(context.Background()); err != nil {
		t.Fatalf("drop: %v", err)
	}
	return db
}

type rig struct {
	orgs       *organization.Store
	users      *user.Store
	locations  *location.Store
	provider   *vpn.Fake
	reconciler *reconcile.Reconciler
	org        *organization.Organization
}

func newRig(t *testing.T, seats int) *rig {
	t.Helper()
	ctx := context.Background()

	db := testDB(t)
	orgs := organization.NewStore(db)
	users := user.NewStore(db)
	locations := location.NewStore(db)

	for _, store := range []interface{ EnsureIndexes(context.Context) error }{orgs, users, locations} {
		if err := store.EnsureIndexes(ctx); err != nil {
			t.Fatalf("indexes: %v", err)
		}
	}

	if _, err := db.Collection("locations").InsertOne(ctx, map[string]any{
		"code": "pl", "name": "Польша", "inbound_tags": []string{"VLESS_PL", "XHTTP_PL"},
	}); err != nil {
		t.Fatalf("seed location: %v", err)
	}

	now := time.Now().UTC()
	org := &organization.Organization{
		ID:         storage.NewID(),
		Name:       "Acme",
		Slug:       "acme",
		OwnerID:    storage.NewID(),
		Status:     organization.StatusActive,
		Locations:  []string{"pl"},
		SeatsLimit: seats,
		Dirty:      true,
		DirtyAt:    &now,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := orgs.Create(ctx, org); err != nil {
		t.Fatalf("create org: %v", err)
	}

	provider := vpn.NewFake()
	return &rig{
		orgs:      orgs,
		users:     users,
		locations: locations,
		provider:  provider,
		reconciler: reconcile.New(orgs, users, locations,
			reconcile.NewStateStore(db), provider, nil, reconcile.Config{}),
		org: org,
	}
}

func (r *rig) addUser(t *testing.T, email string) *user.User {
	t.Helper()
	ctx := context.Background()

	if _, err := r.orgs.TakeSeat(ctx, r.org.ID, time.Now().UTC()); err != nil {
		t.Fatalf("take seat: %v", err)
	}

	now := time.Now().UTC()
	m := &user.User{
		ID:             storage.NewID(),
		OrganizationID: r.org.ID,
		Email:          email,
		EmailLC:        email,
		Name:           "Сотрудник",
		Role:           user.RoleUser,
		Status:         user.StatusActive,
		DeviceLimit:    3,
		Dirty:          true,
		DirtyAt:        &now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := r.users.Create(ctx, m); err != nil {
		t.Fatalf("create member: %v", err)
	}
	return m
}

func TestReconcileIsIdempotent(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("first pass: %v", err)
	}
	if got := r.provider.CallCount("CreateUser"); got != 1 {
		t.Fatalf("первый проход должен создать пользователя, создано: %d", got)
	}
	if got := r.provider.CallCount("CreateSquad"); got != 1 {
		t.Fatalf("первый проход должен создать сквад, создано: %d", got)
	}

	r.provider.ResetCalls()
	for pass := 2; pass <= 4; pass++ {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
	}

	for _, call := range []string{"CreateUser", "UpdateUser", "CreateSquad", "UpdateSquad"} {
		if got := r.provider.CallCount(call); got != 0 {
			t.Errorf("повторные проходы не должны писать в панель, но %s вызван %d раз", call, got)
		}
	}
}

func TestSeatLimitHoldsUnderRace(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 3)

	const attempts = 20
	results := make(chan bool, attempts)

	start := make(chan struct{})
	for range attempts {
		go func() {
			<-start
			_, err := r.orgs.TakeSeat(ctx, r.org.ID, time.Now().UTC())
			results <- err == nil
		}()
	}
	close(start)

	taken := 0
	for range attempts {
		if <-results {
			taken++
		}
	}

	if taken != 3 {
		t.Fatalf("мест 3, а занято %d: атомарность нарушена", taken)
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("get org: %v", err)
	}
	if org.SeatsUsed != 3 {
		t.Fatalf("счётчик мест: ожидалось 3, получено %d", org.SeatsUsed)
	}
}

func TestSuspendingOrganizationDisablesMembers(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	username := "acme-" + m.ID[len(m.ID)-8:]
	if enabled, ok := r.provider.UserEnabled(username); !ok || !enabled {
		t.Fatalf("пользователь должен быть включён: enabled=%v найден=%v", enabled, ok)
	}

	if err := r.orgs.SetStatus(ctx, r.org.ID, organization.StatusSuspended, time.Now().UTC()); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if err := r.users.MarkOrganizationDirty(ctx, r.org.ID, time.Now().UTC()); err != nil {
		t.Fatalf("mark dirty: %v", err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass after suspend: %v", err)
	}

	enabled, ok := r.provider.UserEnabled(username)
	if !ok {
		t.Fatal("пользователь не должен удаляться при приостановке компании")
	}
	if enabled {
		t.Fatal("пользователь приостановленной компании должен быть выключен")
	}
}

func TestRemovedMemberIsDeletedFromPanel(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	now := time.Now().UTC()
	if err := r.users.Update(ctx, m.ID,
		map[string]any{"status": string(user.StatusRemoved)}, now); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass after remove: %v", err)
	}

	if got := r.provider.CallCount("DeleteUser"); got != 1 {
		t.Fatalf("ожидался один вызов удаления, получено %d", got)
	}

	updated, err := r.users.GetByID(ctx, m.ID)
	if err != nil {
		t.Fatalf("get member: %v", err)
	}
	if updated.RemnawaveUUID != "" || updated.RemnawaveUsername != "" {
		t.Fatalf("поля панели должны очиститься: uuid=%q username=%q",
			updated.RemnawaveUUID, updated.RemnawaveUsername)
	}
}

func TestUnavailablePanelIsRetried(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	r.provider.FailWith = vpn.ErrUnavailable
	if err := r.reconciler.RunOnce(ctx); err == nil {
		t.Fatal("проход при недоступной панели должен вернуть ошибку")
	}

	r.provider.FailWith = nil
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("проход после восстановления: %v", err)
	}

	if got := r.provider.CallCount("CreateUser"); got != 1 {
		t.Fatalf("после восстановления пользователь должен появиться, создано: %d", got)
	}
}

func TestInviteIsSingleUse(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	now := time.Now().UTC()
	invite := &user.Invite{
		ID:        storage.NewID(),
		UserID:    m.ID,
		TokenHash: "hash-1",
		ExpiresAt: now.Add(time.Hour),
		CreatedAt: now,
	}
	if err := r.users.CreateInvite(ctx, invite); err != nil {
		t.Fatalf("create invite: %v", err)
	}

	found, err := r.users.GetInviteByTokenHash(ctx, "hash-1", now)
	if err != nil {
		t.Fatalf("первый переход должен пройти: %v", err)
	}
	if _, err := r.users.DeleteInvite(ctx, found.ID); err != nil {
		t.Fatalf("гашение приглашения: %v", err)
	}
	if _, err := r.users.GetInviteByTokenHash(ctx, "hash-1", now); err == nil {
		t.Fatal("повторный переход по той же ссылке должен быть отклонён")
	}
}

func TestExpiredInviteIsRejectedInCode(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	now := time.Now().UTC()
	if err := r.users.CreateInvite(ctx, &user.Invite{
		ID:        storage.NewID(),
		UserID:    m.ID,
		TokenHash: "hash-expired",
		ExpiresAt: now.Add(-time.Minute),
		CreatedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("create invite: %v", err)
	}

	if _, err := r.users.GetInviteByTokenHash(ctx, "hash-expired", now); err == nil {
		t.Fatal("просроченное приглашение должно отклоняться, не дожидаясь уборки TTL")
	}
}

func TestUsageDeltaSurvivesCounterReset(t *testing.T) {
	cases := []struct {
		name              string
		current, previous int64
		want              int64
	}{
		{"обычный прирост", 1500, 1000, 500},
		{"счётчик сброшен", 200, 5000, 200},
		{"без изменений", 1000, 1000, 0},
		{"первый замер", 700, 0, 700},
	}

	for _, c := range cases {
		if got := usage.Delta(c.current, c.previous); got != c.want {
			t.Errorf("%s: Delta(%d, %d) = %d, ожидалось %d",
				c.name, c.current, c.previous, got, c.want)
		}
		if got := usage.Delta(c.current, c.previous); got < 0 {
			t.Errorf("%s: дельта не может быть отрицательной, получено %d", c.name, got)
		}
	}
}

func TestLocationChangeUpdatesSquad(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	r.provider.ResetCalls()
	if err := r.orgs.SetLocations(ctx, r.org.ID, []string{}, time.Now().UTC()); err != nil {
		t.Fatalf("set locations: %v", err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass after location change: %v", err)
	}

	if got := r.provider.CallCount("UpdateSquad"); got != 1 {
		t.Fatalf("смена локаций должна обновить сквад, вызовов: %d", got)
	}
}

func TestOrganizationWithoutLocationsGetsAllInbounds(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)

	r.provider.SetInbounds([]vpn.Inbound{
		{Tag: "VLESS_PL", Type: "vless"},
		{Tag: "VLESS_KZ", Type: "vless"},
	})
	if err := r.orgs.SetLocations(ctx, r.org.ID, []string{}, time.Now().UTC()); err != nil {
		t.Fatalf("clear locations: %v", err)
	}

	m := r.addUser(t, "ann@acme.com")
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass: %v", err)
	}

	tags := r.provider.SquadTags("org-acme")
	if len(tags) != 2 {
		t.Fatalf("сквад должен получить все инбаунды панели, получил: %v", tags)
	}

	updated, err := r.users.GetByID(ctx, m.ID)
	if err != nil {
		t.Fatalf("get member: %v", err)
	}
	if updated.RemnawaveUUID == "" {
		t.Fatal("сотрудник должен быть заведён без всякой настройки локаций")
	}
}

func TestExplicitLocationsNarrowTheSquad(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)

	r.provider.SetInbounds([]vpn.Inbound{
		{Tag: "VLESS_PL", Type: "vless"},
		{Tag: "XHTTP_PL", Type: "vless"},
		{Tag: "VLESS_KZ", Type: "vless"},
	})
	r.addUser(t, "ann@acme.com")

	if err := r.orgs.SetLocations(ctx, r.org.ID, []string{"pl"}, time.Now().UTC()); err != nil {
		t.Fatalf("set locations: %v", err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass: %v", err)
	}

	tags := r.provider.SquadTags("org-acme")
	if len(tags) != 2 {
		t.Fatalf("выбранная локация даёт ровно свои теги, получено: %v", tags)
	}
	for _, tag := range tags {
		if tag == "VLESS_KZ" {
			t.Fatal("невыбранный регион не должен попадать в сквад")
		}
	}
}

func TestSyncErrorIsStoredOnOrganization(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	r.provider.FailWith = vpn.ErrUnavailable
	if err := r.reconciler.RunOnce(ctx); err == nil {
		t.Fatal("проход при недоступной панели должен вернуть ошибку")
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("get org: %v", err)
	}
	if org.SyncError == "" {
		t.Fatal("причина сбоя должна сохраниться на организации")
	}
	if org.Dirty != true {
		t.Fatal("организация должна остаться в очереди на сверку")
	}
	t.Logf("сохранена причина: %s", org.SyncError)

	r.provider.FailWith = nil
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass after recovery: %v", err)
	}

	org, err = r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("get org: %v", err)
	}
	if org.SyncError != "" {
		t.Fatalf("после успешной сверки причина должна очищаться, осталась: %s", org.SyncError)
	}
	if org.SquadUUID == "" {
		t.Fatal("сквад должен появиться после восстановления")
	}
}

func TestOrganizationWithoutSquadRecoversOutOfQueue(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	if _, err := r.orgs.ClaimDirty(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("claim: %v", err)
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("get org: %v", err)
	}
	if org.Dirty || org.SquadUUID != "" {
		t.Fatalf("подготовка: ожидали dirty=false и пустой сквад, получили %v / %q",
			org.Dirty, org.SquadUUID)
	}

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass: %v", err)
	}

	org, err = r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("get org: %v", err)
	}
	if org.SquadUUID == "" {
		t.Fatal("сквад должен создаться даже без флага сверки")
	}

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	updated, err := r.users.GetByID(ctx, m.ID)
	if err != nil {
		t.Fatalf("get member: %v", err)
	}
	if updated.RemnawaveUUID == "" {
		t.Fatal("сотрудник должен быть заведён после восстановления организации")
	}
}

func TestSeatsRecountFixesDrift(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	if _, err := r.orgs.TakeSeat(ctx, r.org.ID, time.Now().UTC()); err != nil {
		t.Fatalf("take seat: %v", err)
	}

	org, err := r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("get org: %v", err)
	}
	if org.SeatsUsed != 2 {
		t.Fatalf("подготовка: ожидали расхождение 2 при одном сотруднике, получили %d", org.SeatsUsed)
	}

	svc := user.NewService(r.users, nil, r.orgs, r.locations, nil, r.provider, nil, nil, user.Config{})
	if err := svc.RecountSeats(ctx); err != nil {
		t.Fatalf("recount: %v", err)
	}

	org, err = r.orgs.GetByID(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("get org: %v", err)
	}
	if org.SeatsUsed != 1 {
		t.Fatalf("после пересчёта ожидали 1 занятое место, получили %d", org.SeatsUsed)
	}
}

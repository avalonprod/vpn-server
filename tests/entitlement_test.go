package tests

import (
	"context"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
)

func TestExpiredSubscriptionDisablesMembersInPanel(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	username := "acme-" + m.ID[len(m.ID)-8:]
	if enabled, ok := r.provider.UserEnabled(username); !ok || !enabled {
		t.Fatalf("до истечения сотрудник должен быть включён: enabled=%v найден=%v", enabled, ok)
	}

	past := time.Now().UTC().Add(-time.Hour)
	if err := r.orgs.SetEntitlement(ctx, r.org.ID, 10, past, time.Now().UTC()); err != nil {
		t.Fatalf("set entitlement: %v", err)
	}

	for pass := range 45 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	enabled, ok := r.provider.UserEnabled(username)
	if !ok {
		t.Fatal("пользователь не должен исчезать из панели")
	}
	if enabled {
		t.Fatal("подписка истекла, но панель всё ещё пускает сотрудника")
	}
}

func TestRenewalTurnsPanelAccessBackOn(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	past := time.Now().UTC().Add(-time.Hour)
	if err := r.orgs.SetEntitlement(ctx, r.org.ID, 10, past, time.Now().UTC()); err != nil {
		t.Fatalf("expired period: %v", err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	username := "acme-" + m.ID[len(m.ID)-8:]
	if enabled, ok := r.provider.UserEnabled(username); !ok || enabled {
		t.Fatalf("до оплаты доступа быть не должно: enabled=%v найден=%v", enabled, ok)
	}

	future := time.Now().UTC().Add(30 * 24 * time.Hour)
	if err := r.orgs.SetEntitlement(ctx, r.org.ID, 10, future, time.Now().UTC()); err != nil {
		t.Fatalf("renewal: %v", err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass after renewal: %v", err)
	}

	if enabled, _ := r.provider.UserEnabled(username); !enabled {
		t.Fatal("подписку продлили, но панель не пускает сотрудника")
	}
}

func TestPanelNeverDecidesWhenAccessEnds(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	soon := time.Now().UTC().Add(600 * time.Millisecond)
	if err := r.orgs.SetEntitlement(ctx, r.org.ID, 10, soon, time.Now().UTC()); err != nil {
		t.Fatalf("set entitlement: %v", err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	username := "acme-" + m.ID[len(m.ID)-8:]
	if enabled, ok := r.provider.UserEnabled(username); !ok || !enabled {
		t.Fatalf("пока срок не вышел, доступ должен быть: enabled=%v найден=%v", enabled, ok)
	}

	time.Sleep(time.Second)
	if enabled, _ := r.provider.UserEnabled(username); !enabled {
		t.Fatal("панель не должна выключать доступ сама: это решение бэкенда")
	}

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass after expiry: %v", err)
	}
	if enabled, _ := r.provider.UserEnabled(username); enabled {
		t.Fatal("срок вышел, бэкенд обязан выключить доступ сам")
	}
}

func TestSuspendingOrganizationReachesPanelWithoutManualMarking(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	username := "acme-" + m.ID[len(m.ID)-8:]
	if err := r.orgs.SetStatus(ctx, r.org.ID, organization.StatusSuspended, time.Now().UTC()); err != nil {
		t.Fatalf("suspend: %v", err)
	}

	for pass := range 45 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	enabled, ok := r.provider.UserEnabled(username)
	if !ok {
		t.Fatal("пользователь не должен исчезать из панели")
	}
	if enabled {
		t.Fatal("организация приостановлена, но панель всё ещё пускает сотрудника")
	}
}

func TestEntitlementDriftSettlesAndStopsRequeueing(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")
	r.addUser(t, "bob@acme.com")

	for pass := range 3 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	r.provider.ResetCalls()
	for pass := range 60 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("холостой проход %d: %v", pass+1, err)
		}
	}

	if got := r.provider.CallCount("EnsureUser"); got != 0 {
		t.Fatalf("без изменений панель трогать нельзя, но EnsureUser вызван %d раз", got)
	}
}

func TestSeatChangesDoNotRequeueMembers(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	for pass := range 3 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	r.provider.ResetCalls()
	if _, err := r.orgs.TakeSeat(ctx, r.org.ID, time.Now().UTC()); err != nil {
		t.Fatalf("take seat: %v", err)
	}
	if err := r.orgs.SetSeatsLimit(ctx, r.org.ID, 20, time.Now().UTC()); err != nil {
		t.Fatalf("seats limit: %v", err)
	}

	for pass := range 25 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	if got := r.provider.CallCount("EnsureUser"); got != 0 {
		t.Fatalf("места в панель не уходят, дёргать её незачем, но EnsureUser вызван %d раз", got)
	}
}

func TestEntitlementReachesPanelInOnePass(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	if err := r.orgs.SetEntitlement(ctx, r.org.ID,
		10, time.Now().UTC().Add(-time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("set entitlement: %v", err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass after entitlement change: %v", err)
	}

	username := "acme-" + m.ID[len(m.ID)-8:]
	if enabled, _ := r.provider.UserEnabled(username); enabled {
		t.Fatal("изменение прав обязано доезжать до панели за один проход")
	}
}

func TestLostClaimIsRecoveredByStalePass(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	if err := r.orgs.SetEntitlement(ctx, r.org.ID,
		10, time.Now().UTC().Add(-time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("set entitlement: %v", err)
	}
	if err := r.users.MarkOrganizationDirty(ctx, r.org.ID, time.Now().UTC()); err != nil {
		t.Fatalf("mark dirty: %v", err)
	}
	stamped, err := r.orgs.MarkEntitlementSynced(ctx, r.org.ID, entitlementOf(t, r))
	if err != nil {
		t.Fatalf("mark synced: %v", err)
	}
	if !stamped {
		t.Fatal("снимок обязан записаться: права между выборкой и записью не менялись")
	}
	if _, err := r.users.ClaimDirty(ctx); err != nil {
		t.Fatalf("claim: %v", err)
	}

	for pass := range 25 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	username := "acme-" + m.ID[len(m.ID)-8:]
	if enabled, _ := r.provider.UserEnabled(username); enabled {
		t.Fatal("захват, потерянный при падении процесса, обязан восстанавливаться страховочным проходом")
	}
}

func TestClosingOrganizationDisablesMembersInPanel(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}
	if err := r.orgs.SetStatus(ctx, r.org.ID, organization.StatusClosed, time.Now().UTC()); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass after close: %v", err)
	}

	username := "acme-" + m.ID[len(m.ID)-8:]
	enabled, ok := r.provider.UserEnabled(username)
	if !ok {
		t.Fatal("пользователь не должен исчезать из панели")
	}
	if enabled {
		t.Fatal("организация закрыта, но панель всё ещё пускает сотрудника")
	}
}

func TestEntitlementSyncIgnoresValueChangedMeanwhile(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	m := r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}

	stale := entitlementOf(t, r)
	if err := r.orgs.SetEntitlement(ctx, r.org.ID,
		10, time.Now().UTC().Add(-time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("set entitlement: %v", err)
	}
	stamped, err := r.orgs.MarkEntitlementSynced(ctx, r.org.ID, stale)
	if err != nil {
		t.Fatalf("mark synced: %v", err)
	}
	if stamped {
		t.Fatal("права изменились между выборкой и записью — снимок писать нельзя, " +
			"и об этом обязан сказать возвращаемый признак")
	}

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass: %v", err)
	}

	username := "acme-" + m.ID[len(m.ID)-8:]
	if enabled, _ := r.provider.UserEnabled(username); enabled {
		t.Fatal("отметка об устаревшем значении не должна гасить дрейф")
	}
}

func entitlementOf(t *testing.T, r *rig) organization.Entitlement {
	t.Helper()

	org, err := r.orgs.GetByID(context.Background(), r.org.ID)
	if err != nil {
		t.Fatalf("get org: %v", err)
	}
	return org.Entitlement(time.Now().UTC())
}

func TestLegacyOrganizationDocumentDoesNotDriftForever(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	id, err := storage.ObjectID(r.org.ID)
	if err != nil {
		t.Fatalf("id: %v", err)
	}
	if _, err := r.db.Collection("organizations").UpdateOne(ctx,
		bson.M{"_id": id},
		bson.M{"$unset": bson.M{"traffic_limit_bytes": "", "expires_at": ""}}); err != nil {
		t.Fatalf("legacy doc: %v", err)
	}

	for pass := range 3 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	r.provider.ResetCalls()
	for pass := range 40 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("холостой проход %d: %v", pass+1, err)
		}
	}

	if got := r.provider.CallCount("EnsureUser"); got != 0 {
		t.Fatalf("документ старой схемы не должен дрейфовать вечно, EnsureUser вызван %d раз", got)
	}
}

func TestExtendingLivePeriodDoesNotTouchPanel(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	if err := r.orgs.SetEntitlement(ctx, r.org.ID,
		10, time.Now().UTC().Add(30*24*time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("first period: %v", err)
	}
	for pass := range 3 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	r.provider.ResetCalls()
	if err := r.orgs.SetEntitlement(ctx, r.org.ID,
		10, time.Now().UTC().Add(60*24*time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("renewal: %v", err)
	}
	for pass := range 25 {
		if err := r.reconciler.RunOnce(ctx); err != nil {
			t.Fatalf("проход %d: %v", pass+1, err)
		}
	}

	if got := r.provider.CallCount("EnsureUser"); got != 0 {
		t.Fatalf("панель не знает про периоды: продление живой подписки её не касается, "+
			"но EnsureUser вызван %d раз", got)
	}
}

func TestEntitlementDriftIsVisibleInDiagnostics(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, 10)
	r.addUser(t, "ann@acme.com")

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("initial pass: %v", err)
	}
	synced, err := r.orgs.EntitlementSynced(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("entitlement synced: %v", err)
	}
	if !synced {
		t.Fatal("после прохода права обязаны считаться доехавшими")
	}

	if err := r.orgs.SetEntitlement(ctx, r.org.ID,
		10, time.Now().UTC().Add(-time.Hour), time.Now().UTC()); err != nil {
		t.Fatalf("set entitlement: %v", err)
	}

	synced, err = r.orgs.EntitlementSynced(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("entitlement synced: %v", err)
	}
	if synced {
		t.Fatal("изменение прав обязано быть видно в диагностике, а не молчать")
	}

	if err := r.reconciler.RunOnce(ctx); err != nil {
		t.Fatalf("pass: %v", err)
	}
	synced, err = r.orgs.EntitlementSynced(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("entitlement synced: %v", err)
	}
	if !synced {
		t.Fatal("после прохода состояние обязано сойтись")
	}
}

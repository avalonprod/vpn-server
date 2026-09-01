package tests

import (
	"context"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
)

func requesterOf(r *billingRig) billing.Requester {
	return billing.Requester{
		ID:      r.org.OwnerID,
		Name:    "Роман",
		Email:   "own@acme.com",
		Contact: "@roman",
	}
}

func (r *billingRig) organizationWithTeam(t *testing.T, name string, teamSize int) *organization.Organization {
	t.Helper()

	now := time.Now().UTC()
	org := &organization.Organization{
		ID: storage.NewID(), Name: name, Slug: name, OwnerID: storage.NewID(),
		TeamSize: teamSize, Status: organization.StatusActive,
		SeatsLimit: 1, SeatsUsed: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := r.orgs.Create(context.Background(), org); err != nil {
		t.Fatalf("организация: %v", err)
	}
	return org
}

func (r *billingRig) planRequestDocs(t *testing.T, orgID string) []bson.M {
	t.Helper()

	id, err := bson.ObjectIDFromHex(orgID)
	if err != nil {
		t.Fatalf("идентификатор организации: %v", err)
	}

	cur, err := r.db.Collection("plan_requests").Find(context.Background(),
		bson.M{"organization_id": id})
	if err != nil {
		t.Fatalf("заявки: %v", err)
	}

	var docs []bson.M
	if err := cur.All(context.Background(), &docs); err != nil {
		t.Fatalf("разбор заявок: %v", err)
	}
	return docs
}

func TestPlanRequestRecordsWhoToCallBack(t *testing.T) {
	r := newBillingRig(t)
	ctx := context.Background()

	org := r.organizationWithTeam(t, "bigco", 45)
	who := billing.Requester{
		ID: org.OwnerID, Name: "Роман", Email: "own@bigco.com", Contact: "@roman",
	}

	request, created, err := r.service.RequestPlan(ctx, org.ID, who)
	if err != nil {
		t.Fatalf("заявка: %v", err)
	}
	if !created {
		t.Fatal("первая заявка обязана быть новой")
	}
	if request.Status != billing.PlanRequestNew {
		t.Fatalf("заявка заводится открытой, получили %q", request.Status)
	}

	docs := r.planRequestDocs(t, org.ID)
	if len(docs) != 1 {
		t.Fatalf("ожидали одну заявку, в базе %d", len(docs))
	}

	doc := docs[0]
	for field, want := range map[string]any{
		"organization_name": "bigco",
		"user_name":         "Роман",
		"user_email":        "own@bigco.com",
		"user_contact":      "@roman",
		"status":            string(billing.PlanRequestNew),
	} {
		if doc[field] != want {
			t.Errorf("%s: ожидали %v, получили %v", field, want, doc[field])
		}
	}
	if size, _ := doc["team_size"].(int32); size != 45 {
		t.Errorf("размер команды из анкеты должен доехать до заявки, получили %v", doc["team_size"])
	}
}

func TestSecondPlanRequestDoesNotCreateASecondOne(t *testing.T) {
	r := newBillingRig(t)
	ctx := context.Background()

	first, _, err := r.service.RequestPlan(ctx, r.org.ID, requesterOf(r))
	if err != nil {
		t.Fatalf("первая заявка: %v", err)
	}

	second, created, err := r.service.RequestPlan(ctx, r.org.ID, requesterOf(r))
	if err != nil {
		t.Fatalf("повторное нажатие: %v", err)
	}
	if created {
		t.Fatal("повторное нажатие не должно заводить вторую заявку")
	}
	if second.ID != first.ID {
		t.Fatalf("повтор обязан вернуть ту же заявку: %s и %s", first.ID, second.ID)
	}
	if docs := r.planRequestDocs(t, r.org.ID); len(docs) != 1 {
		t.Fatalf("в базе должна остаться одна заявка, а их %d", len(docs))
	}
}

func TestParallelPlanRequestsLeaveOneRecord(t *testing.T) {
	r := newBillingRig(t)
	ctx := context.Background()

	var wg sync.WaitGroup
	ids := make([]string, 8)
	errs := make([]error, 8)

	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			request, _, err := r.service.RequestPlan(ctx, r.org.ID, requesterOf(r))
			errs[i] = err
			if err == nil {
				ids[i] = request.ID
			}
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("нажатие %d: %v", i+1, err)
		}
	}
	for i, id := range ids {
		if id != ids[0] {
			t.Fatalf("нажатие %d вернуло другую заявку: %s и %s", i+1, ids[0], id)
		}
	}
	if docs := r.planRequestDocs(t, r.org.ID); len(docs) != 1 {
		t.Fatalf("восемь одновременных нажатий оставили %d заявок вместо одной", len(docs))
	}
}

func TestClosedPlanRequestLetsTheNextOneIn(t *testing.T) {
	r := newBillingRig(t)
	ctx := context.Background()

	first, _, err := r.service.RequestPlan(ctx, r.org.ID, requesterOf(r))
	if err != nil {
		t.Fatalf("первая заявка: %v", err)
	}

	id, err := bson.ObjectIDFromHex(first.ID)
	if err != nil {
		t.Fatalf("идентификатор заявки: %v", err)
	}
	if _, err := r.db.Collection("plan_requests").UpdateOne(ctx, bson.M{"_id": id},
		bson.M{"$set": bson.M{"status": string(billing.PlanRequestDone)}}); err != nil {
		t.Fatalf("закрытие заявки: %v", err)
	}

	open, err := r.service.OpenPlanRequest(ctx, r.org.ID)
	if err != nil {
		t.Fatalf("открытая заявка: %v", err)
	}
	if open != nil {
		t.Fatal("разобранная заявка не должна показываться клиенту")
	}

	second, created, err := r.service.RequestPlan(ctx, r.org.ID, requesterOf(r))
	if err != nil {
		t.Fatalf("вторая заявка: %v", err)
	}
	if !created || second.ID == first.ID {
		t.Fatal("после разбора прежней заявки новая обязана создаться")
	}
	if docs := r.planRequestDocs(t, r.org.ID); len(docs) != 2 {
		t.Fatalf("ожидали две заявки, в базе %d", len(docs))
	}
}

func TestPlanRequestsOfTwoOrganizationsDoNotCollide(t *testing.T) {
	r := newBillingRig(t)
	ctx := context.Background()

	other := r.organizationWithTeam(t, "other", 31)

	if _, _, err := r.service.RequestPlan(ctx, r.org.ID, requesterOf(r)); err != nil {
		t.Fatalf("заявка первой организации: %v", err)
	}
	if _, _, err := r.service.RequestPlan(ctx, other.ID, billing.Requester{
		ID: other.OwnerID, Name: "Пётр", Email: "own@other.com",
	}); err != nil {
		t.Fatalf("заявка второй организации: %v", err)
	}

	for _, id := range []string{r.org.ID, other.ID} {
		if docs := r.planRequestDocs(t, id); len(docs) != 1 {
			t.Fatalf("у организации %s заявок %d, а должна быть одна", id, len(docs))
		}
	}
}

func TestPlanRequestIsWrittenToTheJournal(t *testing.T) {
	r := newBillingRig(t)
	ctx := context.Background()

	request, _, err := r.service.RequestPlan(ctx, r.org.ID, requesterOf(r))
	if err != nil {
		t.Fatalf("заявка: %v", err)
	}

	orgID, err := bson.ObjectIDFromHex(r.org.ID)
	if err != nil {
		t.Fatalf("идентификатор организации: %v", err)
	}

	var entry bson.M
	err = r.db.Collection("activity_logs").FindOne(ctx, bson.M{
		"organization_id": orgID,
		"action":          activity.ActionBillingPlanRequested,
	}).Decode(&entry)
	if err != nil {
		t.Fatalf("заявка обязана попасть в журнал организации: %v", err)
	}
	if entry["target"] != request.ID {
		t.Fatalf("в журнале должен стоять идентификатор заявки, получили %v", entry["target"])
	}
}

func TestNothingIsSentUntilTheButtonIsPressed(t *testing.T) {
	r := newBillingRig(t)

	open, err := r.service.OpenPlanRequest(context.Background(), r.org.ID)
	if err != nil {
		t.Fatalf("открытая заявка: %v", err)
	}
	if open != nil {
		t.Fatalf("заявок никто не отправлял, а ручка вернула %v", open)
	}
}

package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/leadnotify"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/telegram"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func adminAuth(t *testing.T, db *mongo.Database) *admin.Auth {
	t.Helper()
	a := admin.NewAuth(db, telegramTestToken, []int64{123, 456})
	if err := a.EnsureIndexes(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAdminSessionsAreSingleUseRevocableAndIsolated(t *testing.T) {
	db := testDB(t)
	a := adminAuth(t, db)
	ctx := context.Background()
	raw := telegramData(123, time.Now(), "one-use")
	var successes atomic.Int32
	tokens := make(chan string, 16)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := a.Exchange(ctx, raw)
			if err == nil {
				successes.Add(1)
				tokens <- res.AccessToken
			} else if !errors.Is(err, apperr.ErrUnauthorized) {
				t.Errorf("exchange: %v", err)
			}
		}()
	}
	wg.Wait()
	close(tokens)
	if successes.Load() != 1 {
		t.Fatalf("initData exchanged %d times", successes.Load())
	}
	token := <-tokens
	if session, err := a.Authenticate(ctx, token); err != nil || session.AdminID != 123 {
		t.Fatalf("session: %v %v", session, err)
	}
	var stored bson.M
	if err := db.Collection("admin_sessions").FindOne(ctx, bson.M{}).Decode(&stored); err != nil {
		t.Fatal(err)
	}
	bytes, _ := json.Marshal(stored)
	if strings.Contains(string(bytes), token) || strings.Contains(string(bytes), raw) || strings.Contains(string(bytes), telegramTestToken) {
		t.Fatal("plaintext credential persisted")
	}
	for _, other := range []*admin.Auth{admin.NewAuth(db, telegramTestToken, []int64{456}), admin.NewAuth(db, telegramTestToken+"x", []int64{123})} {
		if _, err := other.Authenticate(ctx, token); !errors.Is(err, apperr.ErrUnauthorized) {
			t.Fatalf("removed admin or rotated bot accepted: %v", err)
		}
	}
	if _, err := a.Exchange(ctx, telegramData(999, time.Now(), "outsider")); !errors.Is(err, apperr.ErrUnauthorized) {
		t.Fatal("unlisted Telegram user admitted")
	}
	manager, _ := jwt.NewManager(testSecret)
	ordinary, _ := manager.NewJWT(storage.NewID(), time.Minute)
	if _, err := a.Authenticate(ctx, ordinary); !errors.Is(err, apperr.ErrUnauthorized) {
		t.Fatal("ordinary JWT admitted")
	}
	if _, err := manager.Parse(token); err == nil {
		t.Fatal("admin token accepted as user JWT")
	}
	if err := a.Logout(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(ctx, token); !errors.Is(err, apperr.ErrUnauthorized) {
		t.Fatal("logout did not revoke session")
	}
	if _, err := a.Exchange(ctx, raw); !errors.Is(err, apperr.ErrUnauthorized) {
		t.Fatal("logout permitted replay")
	}
	res, err := a.Exchange(ctx, telegramData(123, time.Now(), "expired-session"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Collection("admin_sessions").UpdateMany(ctx, bson.M{}, bson.M{"$set": bson.M{"expires_at": time.Now().Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(ctx, res.AccessToken); !errors.Is(err, apperr.ErrUnauthorized) {
		t.Fatal("expired session accepted before TTL deletion")
	}
}

func TestAdminHTTPBoundaryAndPagination(t *testing.T) {
	db := testDB(t)
	a := adminAuth(t, db)
	data := admin.NewStore(db, time.Minute)
	handler := api.New(nil, nil, nil, api.Config{AdminAuth: a, AdminData: data}).Router()
	call := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	for _, path := range []string{"me", "overview", "organizations", "organizations/000000000000000000000000", "leads", "servers", "logout"} {
		method := "GET"
		if path == "logout" {
			method = "POST"
		}
		for _, token := range []string{"", "forged", "tga_unknown"} {
			rec := call(method, "/api/v1/admin/"+path, token, "")
			if rec.Code != 401 || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
				t.Fatalf("unprotected %s: %d", path, rec.Code)
			}
		}
	}
	raw := telegramData(123, time.Now(), "http")
	body, _ := json.Marshal(map[string]string{"init_data": raw})
	if rec := call("POST", "/api/v1/admin/auth", "", string(body)+"{}"); rec.Code != 400 {
		t.Fatal("trailing JSON accepted")
	}
	rec := call("POST", "/api/v1/admin/auth", "", string(body))
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	var auth admin.AuthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &auth); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"overview", "organizations", "leads", "servers", "me"} {
		rec := call("GET", "/api/v1/admin/"+path, auth.AccessToken, "")
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	overview := call("GET", "/api/v1/admin/overview", auth.AccessToken, "")
	var dashboard map[string]any
	if err := json.Unmarshal(overview.Body.Bytes(), &dashboard); err != nil {
		t.Fatal(err)
	}
	if dashboard["payments"] == nil || dashboard["connected_users"] == nil {
		t.Fatalf("dashboard counters are missing: %s", overview.Body)
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=x", "?cursor=invalid", "?limit=1&limit=2", "?cursor[$ne]=x", "?cursor=%ZZ", "?limit=1;q=x"} {
		rec := call("GET", "/api/v1/admin/leads"+query, auth.AccessToken, "")
		if rec.Code != 400 {
			t.Fatalf("invalid query %s: %d", query, rec.Code)
		}
	}
	if rec := call("GET", "/api/v1/admin/organizations/invalid", auth.AccessToken, ""); rec.Code != 404 {
		t.Fatal("invalid object ID accepted")
	}
	if rec := call("POST", "/api/v1/admin/logout", auth.AccessToken, ""); rec.Code != 204 {
		t.Fatal("logout failed")
	}
	if rec := call("GET", "/api/v1/admin/me", auth.AccessToken, ""); rec.Code != 401 {
		t.Fatal("revoked HTTP session accepted")
	}
	limited := false
	for range 15 {
		if rec := call("POST", "/api/v1/admin/auth", "", `{"init_data":"forged"}`); rec.Code == 429 {
			limited = rec.Header().Get("Retry-After") != ""
			break
		}
	}
	if !limited {
		t.Fatal("admin login must be limited even when general limiter is off")
	}
}

func TestAdminDisabledByDefault(t *testing.T) {
	for _, path := range []string{"me", "overview", "organizations", "leads", "servers"} {
		rec := request(t, "GET", "/api/v1/admin/"+path, "", "")
		if rec.Code != 404 {
			t.Fatalf("disabled admin endpoint: %d", rec.Code)
		}
	}
}

func insertAdminFixture(t *testing.T, db *mongo.Database, col string, docs ...any) {
	t.Helper()
	if _, err := db.Collection(col).InsertMany(context.Background(), docs); err != nil {
		t.Fatal(err)
	}
}

func TestAdminOverviewMoneyGrowthAndSubscriptionSemantics(t *testing.T) {
	db := testDB(t)
	now := time.Now().UTC()
	org1, org2 := bson.NewObjectID(), bson.NewObjectID()
	insertAdminFixture(t, db, "organizations",
		bson.M{"_id": org1, "status": "active", "created_at": now.AddDate(0, 0, -1)},
		bson.M{"_id": org2, "status": "active", "created_at": now.AddDate(0, 0, -10)},
		bson.M{"status": "closed", "created_at": now.AddDate(0, 0, -40)},
	)
	insertAdminFixture(t, db, "users",
		bson.M{"status": "active", "role": "owner", "created_at": now.AddDate(0, 0, -1), "first_vpn_activity_at": now.Add(-time.Hour)},
		bson.M{"status": "removed", "created_at": now.AddDate(0, 0, -2), "first_vpn_activity_at": now.Add(-time.Hour)},
		bson.M{"status": "invited", "created_at": now.AddDate(0, 0, -8)},
		bson.M{"status": "active", "created_at": now.AddDate(0, 0, -40), "last_counter_bytes": int64(1)},
	)
	insertAdminFixture(t, db, "subscriptions",
		bson.M{"status": "active", "access_until": now.Add(time.Hour), "trial_ends_at": now.Add(time.Hour)},
		bson.M{"status": "past_due", "access_until": now.Add(time.Hour), "current_period_end": now.Add(-time.Hour)},
		bson.M{"status": "expired", "access_until": now.Add(-time.Hour), "current_period_end": now.Add(-time.Hour)},
	)
	insertAdminFixture(t, db, "invoices", bson.M{"organization_id": org1, "status": "paid"}, bson.M{"organization_id": org1, "status": "paid"}, bson.M{"organization_id": org2, "status": "open"})
	insertAdminFixture(t, db, "payments",
		bson.M{"status": "succeeded", "currency": "USD", "amount_cents": int64(10000), "paid_at": now.AddDate(0, 0, -1)},
		bson.M{"status": "refunded", "currency": "USD", "amount_cents": int64(1500), "created_at": now.AddDate(0, 0, -1)},
		bson.M{"status": "succeeded", "currency": "USD", "amount_cents": int64(2000), "paid_at": now.AddDate(0, 0, -10)},
		bson.M{"status": "succeeded", "currency": "USD", "amount_cents": int64(3000), "paid_at": now.AddDate(0, 0, -40)},
		bson.M{"status": "succeeded", "currency": "RUB", "amount_cents": int64(9007199254740993), "paid_at": now.AddDate(0, 0, -1)},
		bson.M{"status": "pending", "currency": "RUB", "amount_cents": int64(999999), "created_at": now},
	)
	store := admin.NewStore(db, time.Minute)
	res, err := store.Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Organizations != (admin.Counts{Total: 2, New7Days: 1, New30Days: 2}) || res.Users != (admin.Counts{Total: 3, New7Days: 2, New30Days: 3}) {
		t.Fatalf("wrong counts: %+v %+v", res.Organizations, res.Users)
	}
	if res.Payments != (admin.PeriodCounts{Last7Days: 2, Last30Days: 3}) || res.ConnectedUsers != 2 {
		t.Fatalf("wrong dashboard counts: payments=%+v connected_users=%d", res.Payments, res.ConnectedUsers)
	}
	if res.Subscriptions.PaidOrganizations != 1 || res.Subscriptions.ActivePaid != 1 || res.Subscriptions.Trialing != 1 || res.Subscriptions.PastDue != 1 || res.Subscriptions.Expired != 1 {
		t.Fatalf("subscription counts: %+v", res.Subscriptions)
	}
	if len(res.Revenue) != 2 {
		t.Fatalf("currencies lost: %+v", res.Revenue)
	}
	rub, usd := res.Revenue[0], res.Revenue[1]
	if rub.Currency != "RUB" || rub.NetCents != 9007199254740993 || usd.NetCents != 13500 || usd.ReceivedCents != 15000 || usd.RefundedCents != 1500 || usd.Net7DaysCents != 8500 || usd.Net30DaysCents != 10500 {
		t.Fatalf("wrong money: %+v", res.Revenue)
	}
	cached, err := store.Overview(context.Background())
	if err != nil || cached.AsOf != res.AsOf {
		t.Fatal("overview was not cached")
	}
}

func TestAdminLeadsPaginationProjectionAndVPNEvidence(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	org1, org2, owner1, owner2 := bson.NewObjectID(), bson.NewObjectID(), bson.NewObjectID(), bson.NewObjectID()
	insertAdminFixture(t, db, "organizations", bson.M{"_id": org1, "owner_id": owner1, "name": "First", "status": "active", "created_at": now, "utm": bson.M{"source": "search", "campaign": "launch"}}, bson.M{"_id": org2, "owner_id": owner2, "name": "Second", "status": "active", "created_at": now, "expires_at": now.Add(-time.Hour)})
	insertAdminFixture(t, db, "users",
		bson.M{"_id": owner1, "organization_id": org1, "name": "Owner", "email": "owner@example.com", "contact": "@owner", "status": "active", "password_hash": "NEVER_EXPOSE", "sub_token": "NEVER_EXPOSE", "rw_short_uuid": "NEVER_EXPOSE", "last_sampled_at": now},
		bson.M{"_id": owner2, "organization_id": org2, "status": "active"},
		bson.M{"organization_id": org1, "status": "removed"},
		bson.M{"organization_id": org1, "status": "invited"},
	)
	store := admin.NewStore(db, time.Minute)
	if err := store.EnsureIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := store.Organizations(ctx, "", 1)
	if err != nil || len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatalf("first page: %+v %v", page, err)
	}
	next, err := store.Organizations(ctx, page.NextCursor, 1)
	if err != nil || len(next.Items) != 1 || next.NextCursor != "" || next.Items[0].ID == page.Items[0].ID {
		t.Fatalf("next page: %+v %v", next, err)
	}
	lead, err := store.Organization(ctx, org1.Hex())
	if err != nil {
		t.Fatal(err)
	}
	if lead.UsersCount != 2 || lead.UTM.Source != "search" || lead.Owner.Contact != "@owner" || !lead.AccessActive || !lead.Owner.Provisioned || lead.Owner.VPNConnectionStatus != "unknown" {
		t.Fatalf("lead: %+v owner %+v", lead, lead.Owner)
	}
	bytes, _ := json.Marshal(lead)
	if strings.Contains(string(bytes), "NEVER_EXPOSE") || strings.Contains(string(bytes), "password_hash") {
		t.Fatal("secrets exposed by lead projection")
	}
	users := user.NewStore(db)
	if err := users.SetUsageCursor(ctx, owner1.Hex(), 0, now); err != nil {
		t.Fatal(err)
	}
	lead, err = store.Organization(ctx, org1.Hex())
	if err != nil || lead.Owner.VPNConnectionStatus != "no_traffic_observed" {
		t.Fatalf("zero traffic: %+v %v", lead, err)
	}
	first := now.Add(time.Minute)
	for _, sample := range []struct {
		counter int64
		at      time.Time
	}{{100, first}, {0, now.Add(2 * time.Minute)}, {50, now.Add(3 * time.Minute)}} {
		if err := users.SetUsageCursor(ctx, owner1.Hex(), sample.counter, sample.at); err != nil {
			t.Fatal(err)
		}
	}
	lead, err = store.Organization(ctx, org1.Hex())
	if err != nil {
		t.Fatal(err)
	}
	if !lead.Owner.TrafficObserved || lead.Owner.FirstVPNActivityAt == nil || !lead.Owner.FirstVPNActivityAt.Equal(first) || lead.Owner.VPNConnectionStatus != "traffic_observed" {
		t.Fatalf("traffic reset erased evidence: %+v", lead.Owner)
	}
}

func TestAdminServerListIncludesRetiredAndMarksStale(t *testing.T) {
	db := testDB(t)
	now := time.Now().UTC()
	for _, v := range []struct {
		code, status, health string
		at                   time.Time
	}{{"fresh", "active", "up", now}, {"stale", "active", "up", now.Add(-time.Hour)}, {"retired", "retired", "down", now}, {"maintenance", "maintenance", "up", now.Add(-time.Hour)}} {
		insertAdminFixture(t, db, "servers", bson.M{"code": v.code, "admin_status": v.status, "health": v.health, "health_checked_at": v.at, "public_ip": "NEVER_EXPOSE", "rw_node_uuid": "NEVER_EXPOSE"})
	}
	page, err := admin.NewStore(db, time.Minute).Servers(context.Background(), "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 4 {
		t.Fatal("servers missing")
	}
	for _, server := range page.Items {
		want := map[string]string{"fresh": "available", "stale": "unknown", "retired": "unavailable", "maintenance": "maintenance"}[server.Code]
		if server.Status != want {
			t.Fatalf("server %+v expected %s", server, want)
		}
	}
	bytes, _ := json.Marshal(page)
	if strings.Contains(string(bytes), "NEVER_EXPOSE") {
		t.Fatal("server secrets exposed")
	}
}

func newLeadSignup(t *testing.T, recipients []int64) *signup {
	t.Helper()
	s := newSignup(t, time.Minute, time.Minute)
	tokens, _ := jwt.NewManager(testSecret)
	s.service = user.NewService(s.store, user.NewSessionStore(s.db), s.orgs, activity.NewService(activity.NewStore(s.db, time.Hour)), nil, s.mail, tokens, user.Config{LeadRecipients: recipients})
	if err := s.orgs.EnsureLeadNoticeIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

type leadSender struct {
	mu     sync.Mutex
	calls  map[int64]int
	failID int64
}

func (s *leadSender) Send(_ context.Context, id int64, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[id]++
	if s.failID == id {
		return &telegram.SendError{Code: 429, RetryAfter: time.Minute}
	}
	if !strings.Contains(text, "Новый лид") {
		return errors.New("wrong message")
	}
	return nil
}

func dueLeadNotices(t *testing.T, db *mongo.Database) {
	t.Helper()
	if _, err := db.Collection("organizations").UpdateMany(context.Background(), bson.M{"lead_notice.pending": true}, bson.M{"$set": bson.M{"lead_notice.next_at": time.Now().Add(-time.Second)}}); err != nil {
		t.Fatal(err)
	}
}

func TestLeadNotificationsPersistRetryAndRespectRecipients(t *testing.T) {
	s := newLeadSignup(t, []int64{123, 456, 789})
	s.register(t, "lead@example.com")
	dueLeadNotices(t, s.db)
	sender := &leadSender{calls: map[int64]int{}, failID: 456}
	data := admin.NewStore(s.db, time.Minute)
	worker := leadnotify.New(s.orgs, data, sender, []int64{123, 456})
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := worker.RunOnce(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if sender.calls[123] != 1 || sender.calls[456] != 1 || sender.calls[789] != 0 {
		t.Fatalf("duplicate or unapproved recipients: %v", sender.calls)
	}
	overview, err := data.Overview(ctx)
	if err != nil || overview.PendingNotifications != 1 || overview.FailedNotifications != 1 {
		t.Fatalf("failure invisible: %+v %v", overview, err)
	}
	var queued struct {
		Notice struct {
			Next time.Time `bson:"next_at"`
		} `bson:"lead_notice"`
	}
	if err := s.db.Collection("organizations").FindOne(ctx, bson.M{}).Decode(&queued); err != nil {
		t.Fatal(err)
	}
	if time.Until(queued.Notice.Next) < 50*time.Second {
		t.Fatal("Telegram retry_after not respected")
	}
	dueLeadNotices(t, s.db)
	sender.failID = 0
	restarted := leadnotify.New(s.orgs, admin.NewStore(s.db, time.Minute), sender, []int64{123, 456, 999})
	if err := restarted.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if err := restarted.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if sender.calls[123] != 1 || sender.calls[456] != 2 || sender.calls[789] != 0 || sender.calls[999] != 0 {
		t.Fatalf("delivered or added recipients notified: %v", sender.calls)
	}
	count, err := s.db.Collection("organizations").CountDocuments(ctx, bson.M{"lead_notice.pending": true})
	if err != nil || count != 0 {
		t.Fatal("queue not completed")
	}
}

func TestLeadNoticeLeaseRecoversAndRejectsStaleWorker(t *testing.T) {
	s := newLeadSignup(t, []int64{123})
	s.register(t, "lease@example.com")
	dueLeadNotices(t, s.db)
	ctx := context.Background()
	now := time.Now().UTC()
	first, err := s.orgs.ClaimLeadNotice(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.orgs.ClaimLeadNotice(ctx, now); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("lease claimed twice: %v", err)
	}
	second, err := s.orgs.ClaimLeadNotice(ctx, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.orgs.UpdateLeadNotice(ctx, first, []int64{123}, false, now, ""); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("stale lease overwrote new claim: %v", err)
	}
	if err := s.orgs.UpdateLeadNotice(ctx, second, []int64{123}, false, now, ""); err != nil {
		t.Fatal(err)
	}
}

func TestDisabledLeadNotificationsDoNotQueueHistoricalRegistrations(t *testing.T) {
	s := newSignup(t, time.Minute, time.Minute)
	s.register(t, "normal@example.com")
	ctx := context.Background()
	count, err := s.db.Collection("organizations").CountDocuments(ctx, bson.M{"lead_notice": bson.M{"$exists": true}})
	if err != nil || count != 0 {
		t.Fatalf("disabled integration queued notice: %d %v", count, err)
	}
	if _, err := s.orgs.ClaimLeadNotice(ctx, time.Now().Add(time.Hour)); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("historical registration queued: %v", err)
	}
}

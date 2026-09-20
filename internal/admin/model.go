package admin

import "time"

type Counts struct {
	Total     int64 `json:"total" bson:"total"`
	New7Days  int64 `json:"new_7_days" bson:"new_7_days"`
	New30Days int64 `json:"new_30_days" bson:"new_30_days"`
}

type Day struct {
	Date  string `json:"date" bson:"_id"`
	Count int64  `json:"count" bson:"count"`
}

type Revenue struct {
	Currency       string `json:"currency" bson:"_id"`
	ReceivedCents  int64  `json:"received_cents" bson:"received_cents"`
	RefundedCents  int64  `json:"refunded_cents" bson:"refunded_cents"`
	NetCents       int64  `json:"net_cents" bson:"net_cents"`
	Net7DaysCents  int64  `json:"net_7_days_cents" bson:"net_7_days_cents"`
	Net30DaysCents int64  `json:"net_30_days_cents" bson:"net_30_days_cents"`
}

type PeriodCounts struct {
	Last7Days  int64 `json:"last_7_days" bson:"last_7_days"`
	Last30Days int64 `json:"last_30_days" bson:"last_30_days"`
}

type SubscriptionCounts struct {
	PaidOrganizations int64 `json:"paid_organizations"`
	ActivePaid        int64 `json:"active_paid" bson:"active_paid"`
	Trialing          int64 `json:"trialing" bson:"trialing"`
	PastDue           int64 `json:"past_due" bson:"past_due"`
	Expired           int64 `json:"expired" bson:"expired"`
	Canceled          int64 `json:"canceled" bson:"canceled"`
}

type Overview struct {
	AsOf                 time.Time          `json:"as_of"`
	CacheTTLSeconds      int                `json:"cache_ttl_seconds"`
	Organizations        Counts             `json:"organizations"`
	Users                Counts             `json:"users"`
	Payments             PeriodCounts       `json:"payments"`
	ConnectedUsers       int64              `json:"connected_users"`
	Subscriptions        SubscriptionCounts `json:"subscriptions"`
	Revenue              []Revenue          `json:"revenue"`
	DailyOrganizations   []Day              `json:"daily_organizations"`
	DailyUsers           []Day              `json:"daily_users"`
	PendingNotifications int64              `json:"pending_notifications"`
	FailedNotifications  int64              `json:"failed_notifications"`
}

type UTM struct {
	Source   string `json:"source" bson:"source"`
	Medium   string `json:"medium" bson:"medium"`
	Campaign string `json:"campaign" bson:"campaign"`
	Term     string `json:"term" bson:"term"`
	Content  string `json:"content" bson:"content"`
}

type LeadOwner struct {
	VPNObservedAt       *time.Time `json:"vpn_observed_at" bson:"vpn_observed_at"`
	ID                  string     `json:"id" bson:"id"`
	Name                string     `json:"name" bson:"name"`
	Email               string     `json:"email" bson:"email"`
	Contact             string     `json:"contact" bson:"contact"`
	Status              string     `json:"status" bson:"status"`
	EmailVerified       bool       `json:"email_verified" bson:"email_verified"`
	Provisioned         bool       `json:"provisioned" bson:"provisioned"`
	TrafficObserved     bool       `json:"traffic_observed" bson:"traffic_observed"`
	LastSampledAt       *time.Time `json:"last_sampled_at" bson:"last_sampled_at"`
	FirstVPNActivityAt  *time.Time `json:"first_vpn_activity_at" bson:"first_vpn_activity_at"`
	LastVPNActivityAt   *time.Time `json:"last_vpn_activity_at" bson:"last_vpn_activity_at"`
	VPNConnectionStatus string     `json:"vpn_connection_status" bson:"-"`
}

type LeadSubscription struct {
	PlanID           string     `json:"plan_id" bson:"plan_id"`
	PlanName         string     `json:"plan_name" bson:"plan_name"`
	Status           string     `json:"status" bson:"status"`
	TrialEndsAt      *time.Time `json:"trial_ends_at" bson:"trial_ends_at"`
	CurrentPeriodEnd *time.Time `json:"current_period_end" bson:"current_period_end"`
	AccessUntil      *time.Time `json:"access_until" bson:"access_until"`
}

type Organization struct {
	ID           string            `json:"id" bson:"id"`
	Name         string            `json:"name" bson:"name"`
	Status       string            `json:"status" bson:"status"`
	CreatedAt    time.Time         `json:"created_at" bson:"created_at"`
	TeamSize     int               `json:"team_size" bson:"team_size"`
	SeatsLimit   int               `json:"seats_limit" bson:"seats_limit"`
	UsersCount   int64             `json:"users_count" bson:"users_count"`
	AccessActive bool              `json:"access_active" bson:"access_active"`
	UTM          UTM               `json:"utm" bson:"utm"`
	Owner        *LeadOwner        `json:"owner" bson:"owner"`
	Subscription *LeadSubscription `json:"subscription" bson:"subscription"`
}

type OrganizationPage struct {
	Items      []Organization `json:"items"`
	NextCursor string         `json:"next_cursor"`
}

type Server struct {
	ID          string     `json:"id" bson:"id"`
	Code        string     `json:"code" bson:"code"`
	Name        string     `json:"name" bson:"name"`
	AdminStatus string     `json:"admin_status" bson:"admin_status"`
	Health      string     `json:"health" bson:"health"`
	CheckedAt   *time.Time `json:"checked_at" bson:"health_checked_at"`
	Stale       bool       `json:"stale" bson:"-"`
	Status      string     `json:"status" bson:"-"`
}

type ServerPage struct {
	AsOf       time.Time `json:"as_of"`
	Items      []Server  `json:"items"`
	NextCursor string    `json:"next_cursor"`
}

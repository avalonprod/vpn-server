package activity

import "time"

type Type string

const (
	TypeCreate Type = "create"
	TypeUpdate Type = "update"
	TypeDelete Type = "delete"
)

const (
	ActionOrganizationCreated = "organization.created"
	ActionOrganizationRenamed = "organization.renamed"

	ActionUserCreated = "user.created"
	ActionUserUpdated = "user.updated"
	ActionUserJoined  = "user.joined"
	ActionUserDeleted = "user.deleted"

	ActionBillingSubscribed     = "billing.subscribed"
	ActionBillingPlanRequested  = "billing.plan_requested"
	ActionBillingPlanChanged    = "billing.plan_changed"
	ActionBillingCanceled       = "billing.canceled"
	ActionBillingResumed        = "billing.resumed"
	ActionBillingPaymentCreated = "billing.payment_created"
	ActionBillingCardAdded      = "billing.card_added"
	ActionBillingCardRemoved    = "billing.card_removed"
	ActionBillingCardDefault    = "billing.card_default"
	ActionBillingAutoRenew      = "billing.auto_renew"
)

type Actor struct {
	ID    string
	Name  string
	Email string
}

type Entry struct {
	OrganizationID string
	Actor          Actor
	Action         string
	Type           Type
	Target         string
	CreatedAt      time.Time
}

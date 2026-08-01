package model

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Invite — приглашение нового админа в организацию.
type Invite struct {
	ID             bson.ObjectID `bson:"_id,omitempty"     json:"id"`
	OrganizationID bson.ObjectID `bson:"organization_id"   json:"organization_id"`
	Email          string        `bson:"email"             json:"email"`
	Name           string        `bson:"name"              json:"name"`
	Permissions    []Permission  `bson:"permissions"       json:"permissions"`
	Token          string        `bson:"token"             json:"-"`
	InvitedBy      bson.ObjectID `bson:"invited_by"        json:"invited_by"`
	ExpiresAt      time.Time     `bson:"expires_at"        json:"expires_at"`
	AcceptedAt     *time.Time    `bson:"accepted_at"       json:"accepted_at,omitempty"`
	CreatedAt      time.Time     `bson:"created_at"        json:"created_at"`
}

func (i *Invite) Accepted() bool { return i.AcceptedAt != nil }

func (i *Invite) Expired(now time.Time) bool { return now.After(i.ExpiresAt) }

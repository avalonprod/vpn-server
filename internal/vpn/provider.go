package vpn

import (
	"context"
	"errors"
	"time"
)

var ErrNotFound = errors.New("vpn: not found")

var ErrUnavailable = errors.New("vpn: provider unavailable")

type Usage struct {
	CounterBytes int64
}

type UserSpec struct {
	Username     string
	SquadUUIDs   []string
	TrafficLimit int64
	ExpiresAt    time.Time
	DeviceLimit  int
	Enabled      bool
}

type User struct {
	UUID      string
	ShortUUID string
}

type Subscription struct {
	Body        []byte
	ContentType string
}

type Node struct {
	UUID        string
	Name        string
	Disabled    bool
	Connected   *bool
	XrayRunning *bool
	Message     string
}

type Inbound struct {
	Tag     string
	Type    string
	Port    int
	Profile string
}

type Provider interface {
	ResolveSquad(ctx context.Context, ref string) (uuid string, err error)

	EnsureUser(ctx context.Context, spec UserSpec) (User, error)

	DeleteUser(ctx context.Context, key, shortUUID string) error
	GetUsage(ctx context.Context, key, shortUUID string) (Usage, error)

	ListInbounds(ctx context.Context) ([]Inbound, error)

	ListNodes(ctx context.Context) ([]Node, error)

	GetSubscription(ctx context.Context, shortUUID, userAgent string) (Subscription, error)
}

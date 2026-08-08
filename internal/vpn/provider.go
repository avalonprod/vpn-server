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
	Online       bool
	Status       string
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
	Address     string
	Port        int
	Country     string
	Disabled    bool
	Connected   *bool
	XrayRunning *bool
	Message     string
}

type Inbound struct {
	Tag     string   `json:"tag"`
	Type    string   `json:"type"`
	Port    int      `json:"port,omitempty"`
	Profile string   `json:"profile,omitempty"`
	UsedBy  []string `json:"used_by"`
}

type Provider interface {
	EnsureSquad(ctx context.Context, name string, inboundTags []string) (uuid string, err error)

	EnsureUser(ctx context.Context, spec UserSpec) (User, error)

	DeleteUser(ctx context.Context, uuid string) error
	GetUsage(ctx context.Context, uuid string) (Usage, error)

	ListInbounds(ctx context.Context) ([]Inbound, error)

	ListNodes(ctx context.Context) ([]Node, error)

	GetSubscription(ctx context.Context, shortUUID, userAgent string) (Subscription, error)
}

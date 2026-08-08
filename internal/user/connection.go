package user

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
)

type Connection struct {
	Name             string `json:"name"`
	OrganizationName string `json:"organization_name"`

	SubscriptionURL string `json:"subscription_url"`

	Clients []Client `json:"clients"`
}

type Client struct {
	Platform    string `json:"platform"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Recommended bool   `json:"recommended,omitempty"`
}

var clients = []Client{
	{Platform: "ios", Name: "Happ", URL: "https://happ.su", Recommended: true},
	{Platform: "ios", Name: "Streisand", URL: "https://apps.apple.com/app/streisand/id6450534064"},

	{Platform: "android", Name: "Happ", URL: "https://happ.su", Recommended: true},
	{Platform: "android", Name: "v2rayNG", URL: "https://github.com/2dust/v2rayNG/releases"},
	{Platform: "android", Name: "NekoBox", URL: "https://github.com/MatsuriDayo/NekoBoxForAndroid/releases"},

	{Platform: "windows", Name: "Hiddify", URL: "https://hiddify.com", Recommended: true},
	{Platform: "windows", Name: "v2rayN", URL: "https://github.com/2dust/v2rayN/releases"},

	{Platform: "macos", Name: "Happ", URL: "https://happ.su", Recommended: true},
	{Platform: "macos", Name: "Hiddify", URL: "https://hiddify.com"},

	{Platform: "linux", Name: "Hiddify", URL: "https://hiddify.com", Recommended: true},
	{Platform: "linux", Name: "Nekoray", URL: "https://github.com/MatsuriDayo/nekoray/releases"},
}

func (s *Service) ConnectionByToken(ctx context.Context, token string) (Connection, error) {
	target, err := s.store.GetBySubToken(ctx, strings.TrimSpace(token))
	if errors.Is(err, storage.ErrNotFound) {
		return Connection{}, apperr.ErrNotFound
	}
	if err != nil {
		return Connection{}, err
	}
	return s.connectionFor(ctx, target)
}

func (s *Service) Connection(ctx context.Context, actor *User) (Connection, error) {
	return s.connectionFor(ctx, actor)
}

func (s *Service) connectionFor(ctx context.Context, target *User) (Connection, error) {
	if target.Status != StatusActive && target.Status != StatusInvited {
		return Connection{}, apperr.ErrForbidden
	}

	org, err := s.organizations.GetByID(ctx, target.OrganizationID)
	if err != nil {
		return Connection{}, notFoundOr(err)
	}
	if !org.Active(time.Now().UTC()) {
		return Connection{}, apperr.ErrForbidden
	}

	if !target.Provisioned() {
		return Connection{}, apperr.ErrSubscriptionNotReady
	}

	return Connection{
		Name:             target.Name,
		OrganizationName: org.Name,
		SubscriptionURL:  s.SubscriptionURL(target),
		Clients:          clients,
	}, nil
}

func (s *Service) ConnectPageURL(target *User) string {
	if target.SubToken == "" {
		return ""
	}
	return strings.TrimRight(s.cfg.PublicURL, "/") + "/connect/" + target.SubToken
}

func (s *Service) ConnectPage(ctx context.Context, token string) (string, error) {
	connection, err := s.ConnectionByToken(ctx, token)
	if err != nil {
		return "", err
	}
	return RenderConnectPage(ConnectPageData{SubscriptionURL: connection.SubscriptionURL})
}

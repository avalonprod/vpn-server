package server

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/vpn"
)

const (
	defaultInterval = time.Minute
	defaultProbeTTL = 5 * time.Minute
)

type Config struct {
	Interval time.Duration
	ProbeTTL time.Duration
}

type Checker struct {
	store    *Store
	provider vpn.Provider
	cfg      Config
}

func NewChecker(store *Store, provider vpn.Provider, cfg Config) *Checker {
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}
	if cfg.ProbeTTL <= 0 {
		cfg.ProbeTTL = defaultProbeTTL
	}
	return &Checker{store: store, provider: provider, cfg: cfg}
}

func (c *Checker) Run(ctx context.Context) {
	ticker := time.NewTicker(c.cfg.Interval)
	defer ticker.Stop()

	slog.Info("server health checker started",
		"interval", c.cfg.Interval, "probe_ttl", c.cfg.ProbeTTL)

	if err := c.RunOnce(ctx); err != nil && ctx.Err() == nil {
		slog.Error("health check failed", "error", err)
	}

	for {
		select {
		case <-ctx.Done():
			slog.Info("server health checker stopped")
			return
		case <-ticker.C:
			if err := c.RunOnce(ctx); err != nil && ctx.Err() == nil {
				slog.Error("health check failed", "error", err)
			}
		}
	}
}

func (c *Checker) RunOnce(ctx context.Context) error {
	servers, err := c.store.List(ctx)
	if err != nil {
		return err
	}
	if len(servers) == 0 {
		return nil
	}

	now := time.Now().UTC()

	nodes, err := c.provider.ListNodes(ctx)
	if err != nil {
		for i := range servers {
			if servers[i].AdminStatus == AdminRetired {
				continue
			}
			c.save(ctx, &servers[i], HealthUnknown, "панель недоступна: "+err.Error(), now)
		}
		return err
	}

	byUUID := make(map[string]vpn.Node, len(nodes))
	byName := make(map[string]vpn.Node, len(nodes))
	for _, node := range nodes {
		byUUID[node.UUID] = node
		if node.Name != "" {
			byName[strings.ToLower(node.Name)] = node
		}
	}

	for i := range servers {
		srv := &servers[i]
		if srv.AdminStatus == AdminRetired {
			continue
		}

		node, matched := match(srv, byUUID, byName)
		if !matched {
			c.save(ctx, srv, HealthDown, missingNodeReason(srv), now)
			continue
		}

		if srv.NodeUUID == "" {
			if err := c.store.LinkNode(ctx, srv.Code, node.UUID, now); err != nil {
				slog.Error("link node failed", "server", srv.Code, "node", node.UUID, "error", err)
			}
		}

		health, reason := evaluate(node, srv.Probes, c.cfg.ProbeTTL, now)
		c.save(ctx, srv, health, reason, now)
	}
	return nil
}

func missingNodeReason(srv *Server) string {
	if srv.NodeUUID != "" {
		return "в панели нет ноды с uuid " + srv.NodeUUID
	}
	return "в панели нет ноды с именем " + srv.Code
}

func match(srv *Server, byUUID, byName map[string]vpn.Node) (vpn.Node, bool) {
	if srv.NodeUUID != "" {
		node, ok := byUUID[srv.NodeUUID]
		return node, ok
	}
	node, ok := byName[strings.ToLower(srv.Code)]
	return node, ok
}

func evaluate(node vpn.Node, probes []Probe, ttl time.Duration, now time.Time) (Health, string) {
	if node.Disabled {
		return HealthDown, "нода выключена в панели"
	}
	if node.Connected == nil {
		return HealthUnknown, "панель не сообщила состояние ноды"
	}
	if !*node.Connected {
		return HealthDown, withMessage("нода не подключена к панели", node.Message)
	}
	if node.XrayRunning != nil && !*node.XrayRunning {
		return HealthDown, withMessage("xray на ноде не запущен", node.Message)
	}

	if failing := failingRegions(probes, ttl, now); len(failing) > 0 {
		return HealthDegraded, "панель видит ноду, но чекеры не подключаются: " + strings.Join(failing, ", ")
	}
	return HealthUp, ""
}

func failingRegions(probes []Probe, ttl time.Duration, now time.Time) []string {
	var failing []string
	for _, probe := range probes {
		if probe.Reachable || now.Sub(probe.CheckedAt) > ttl {
			continue
		}
		failing = append(failing, probe.Region)
	}
	return failing
}

func withMessage(reason, message string) string {
	if message == "" {
		return reason
	}
	return reason + ": " + message
}

func (c *Checker) save(ctx context.Context, srv *Server, health Health, reason string, now time.Time) {
	if srv.Health != health {
		slog.Info("server health changed",
			"server", srv.Code, "from", string(srv.Health), "to", string(health), "reason", reason)
	}

	if err := c.store.SetHealth(ctx, srv.Code, health, reason, now); err != nil {
		slog.Error("save health failed", "server", srv.Code, "error", err)
	}
}

package server

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
)

const (
	maxNameLength     = 120
	maxNoteLength     = 500
	maxProbeResults   = 500
	maxProbeErrorText = 200
)

var codePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$`)

var hostPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+$`)

func normalizeCode(code string) string {
	return strings.ToLower(strings.TrimSpace(code))
}

func sortProbes(probes []Probe) {
	sort.Slice(probes, func(i, j int) bool { return probes[i].Region < probes[j].Region })
}

type Service struct {
	store *Store
}

func NewService(store *Store) *Service {
	return &Service{store: store}
}

func (s *Service) ListForClients(ctx context.Context) ([]Public, error) {
	servers, err := s.store.ListForClients(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]Public, 0, len(servers))
	for i := range servers {
		out = append(out, servers[i].Public())
	}
	return out, nil
}

func (s *Service) Targets(ctx context.Context) ([]Target, error) {
	servers, err := s.store.ListTargets(ctx)
	if err != nil {
		return nil, err
	}

	targets := make([]Target, 0, len(servers))
	for i := range servers {
		host := servers[i].host()
		if host == "" || servers[i].NodePort == 0 {
			continue
		}
		targets = append(targets, Target{
			Code: servers[i].Code,
			Host: host,
			Port: servers[i].NodePort,
		})
	}
	return targets, nil
}

func (s *Service) SaveReport(ctx context.Context, inp ReportReq) (ReportRes, error) {
	region := normalizeCode(inp.Region)
	if !codePattern.MatchString(region) {
		return ReportRes{}, apperr.Invalid("region must be 2-32 characters of lowercase letters, digits and dashes")
	}
	if len(inp.Results) == 0 {
		return ReportRes{}, apperr.Invalid("results must not be empty")
	}
	if len(inp.Results) > maxProbeResults {
		return ReportRes{}, apperr.Invalid("results must contain at most %d entries", maxProbeResults)
	}

	now := time.Now().UTC()
	res := ReportRes{Unknown: []string{}}

	for _, result := range inp.Results {
		code := normalizeCode(result.Code)
		if code == "" {
			continue
		}

		text := strings.TrimSpace(result.Error)
		if len([]rune(text)) > maxProbeErrorText {
			text = string([]rune(text)[:maxProbeErrorText])
		}

		err := s.store.SaveProbe(ctx, code, Probe{
			Region:    region,
			Reachable: result.Reachable,
			LatencyMS: max(result.LatencyMS, 0),
			Error:     text,
			CheckedAt: now,
		})
		if errors.Is(err, storage.ErrNotFound) {
			res.Unknown = append(res.Unknown, code)
			continue
		}
		if err != nil {
			return ReportRes{}, err
		}
		res.Accepted++
	}

	return res, nil
}

func notFoundOr(err error) error {
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return apperr.ErrNotFound
	}
	return err
}

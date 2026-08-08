package server

import (
	"context"
	"errors"
	"net"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/location"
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

func sortProbes(probes []Probe) {
	sort.Slice(probes, func(i, j int) bool { return probes[i].Region < probes[j].Region })
}

type Service struct {
	store     *Store
	locations *location.Store
}

func NewService(store *Store, locations *location.Store) *Service {
	return &Service{store: store, locations: locations}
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

func (s *Service) List(ctx context.Context) ([]Response, error) {
	servers, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]Response, 0, len(servers))
	for i := range servers {
		out = append(out, servers[i].Response())
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, code string) (*Response, error) {
	srv, err := s.store.GetByCode(ctx, strings.TrimSpace(code))
	if err != nil {
		return nil, notFoundOr(err)
	}
	response := srv.Response()
	return &response, nil
}

func (s *Service) Upsert(ctx context.Context, inp UpsertReq) (*Response, error) {
	code := strings.ToLower(strings.TrimSpace(inp.Code))
	if !codePattern.MatchString(code) {
		return nil, apperr.Invalid("code must be 2-32 characters of lowercase letters, digits and dashes")
	}

	existing, err := s.store.GetByCode(ctx, code)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}

	fields, err := s.changes(ctx, inp, existing == nil)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()

	if existing == nil {
		return s.create(ctx, code, fields, now)
	}

	if status, ok := fields["admin_status"].(string); ok && status != string(existing.AdminStatus) {
		fields["admin_changed_at"] = now
	}

	updated, err := s.store.Update(ctx, code, fields, now)
	if err != nil {
		return nil, conflictOr(err)
	}
	response := updated.Response()
	return &response, nil
}

func (s *Service) create(ctx context.Context, code string, fields bson.M, now time.Time) (*Response, error) {
	srv := &Server{
		ID:             storage.NewID(),
		Code:           code,
		AdminStatus:    AdminStatus(fields["admin_status"].(string)),
		AdminChangedAt: &now,
		Health:         HealthUnknown,
		HealthReason:   "проверка ещё не выполнялась",
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	applyToModel(srv, fields)

	if srv.Name == "" {
		srv.Name = code
	}

	if err := s.store.Create(ctx, srv); err != nil {
		return nil, conflictOr(err)
	}
	response := srv.Response()
	return &response, nil
}

func applyToModel(srv *Server, fields bson.M) {
	if value, ok := fields["name"].(string); ok {
		srv.Name = value
	}
	if value, ok := fields["location_code"].(string); ok {
		srv.LocationCode = value
	}
	if value, ok := fields["provider"].(string); ok {
		srv.Provider = value
	}
	if value, ok := fields["domain"].(string); ok {
		srv.Domain = value
	}
	if value, ok := fields["public_ip"].(string); ok {
		srv.PublicIP = value
	}
	if value, ok := fields["node_port"].(int); ok {
		srv.NodePort = value
	}
	if value, ok := fields["admin_note"].(string); ok {
		srv.AdminNote = value
	}
	if value, ok := fields["rw_node_uuid"].(string); ok {
		srv.NodeUUID = value
	}
	if value, ok := fields["config_profile"].(string); ok {
		srv.ConfigProfile = value
	}
}

func (s *Service) changes(ctx context.Context, inp UpsertReq, creating bool) (bson.M, error) {
	fields := bson.M{}

	if name := strings.TrimSpace(inp.Name); name != "" {
		if len([]rune(name)) > maxNameLength {
			return nil, apperr.Invalid("name must be at most %d characters", maxNameLength)
		}
		fields["name"] = name
	}

	if inp.LocationCode != "" {
		code := strings.ToLower(strings.TrimSpace(inp.LocationCode))
		known, err := s.locations.ListByCodes(ctx, []string{code})
		if err != nil {
			return nil, err
		}
		if len(known) == 0 {
			return nil, apperr.Invalid("location %q is not in the catalog", code)
		}
		fields["location_code"] = code
	}

	if provider := strings.TrimSpace(inp.Provider); provider != "" {
		fields["provider"] = provider
	}

	if domain := strings.TrimSpace(inp.Domain); domain != "" {
		if !hostPattern.MatchString(domain) {
			return nil, apperr.Invalid("domain %q is not a hostname", domain)
		}
		fields["domain"] = domain
	}

	if ip := strings.TrimSpace(inp.PublicIP); ip != "" {
		if net.ParseIP(ip) == nil {
			return nil, apperr.Invalid("public_ip %q is not an ip address", ip)
		}
		fields["public_ip"] = ip
	}

	if inp.NodePort != nil {
		if *inp.NodePort < 1 || *inp.NodePort > 65535 {
			return nil, apperr.Invalid("node_port must be between 1 and 65535")
		}
		fields["node_port"] = *inp.NodePort
	}

	switch {
	case inp.AdminStatus != nil:
		if !inp.AdminStatus.Valid() {
			return nil, apperr.Invalid("admin_status must be one of active, maintenance, standby, retired")
		}
		fields["admin_status"] = string(*inp.AdminStatus)
	case creating:
		return nil, apperr.Invalid("admin_status is required: choose active, maintenance, standby or retired")
	}

	if inp.AdminNote != nil {
		note := strings.TrimSpace(*inp.AdminNote)
		if len([]rune(note)) > maxNoteLength {
			return nil, apperr.Invalid("admin_note must be at most %d characters", maxNoteLength)
		}
		fields["admin_note"] = note
	}

	if inp.NodeUUID != nil {
		fields["rw_node_uuid"] = strings.TrimSpace(*inp.NodeUUID)
	}
	if inp.ConfigProfile != nil {
		fields["config_profile"] = strings.TrimSpace(*inp.ConfigProfile)
	}

	return fields, nil
}

func (s *Service) SetAdminStatus(ctx context.Context, code string, inp AdminStatusReq) (*Response, error) {
	if !inp.AdminStatus.Valid() {
		return nil, apperr.Invalid("admin_status must be one of active, maintenance, standby, retired")
	}

	now := time.Now().UTC()
	fields := bson.M{
		"admin_status":     string(inp.AdminStatus),
		"admin_changed_at": now,
	}

	if inp.AdminNote != nil {
		note := strings.TrimSpace(*inp.AdminNote)
		if len([]rune(note)) > maxNoteLength {
			return nil, apperr.Invalid("admin_note must be at most %d characters", maxNoteLength)
		}
		fields["admin_note"] = note
	}

	updated, err := s.store.Update(ctx, strings.TrimSpace(code), fields, now)
	if err != nil {
		return nil, notFoundOr(err)
	}
	response := updated.Response()
	return &response, nil
}

func (s *Service) Delete(ctx context.Context, code string) error {
	return notFoundOr(s.store.Delete(ctx, strings.TrimSpace(code)))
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
	region := strings.ToLower(strings.TrimSpace(inp.Region))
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
		code := strings.ToLower(strings.TrimSpace(result.Code))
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

func conflictOr(err error) error {
	if errors.Is(err, storage.ErrDuplicate) {
		return apperr.Invalid("another server already uses this code or rw_node_uuid")
	}
	return notFoundOr(err)
}

package server

import (
	"fmt"
	"net"
	"time"
)

type AdminStatus string

const (
	AdminActive      AdminStatus = "active"
	AdminMaintenance AdminStatus = "maintenance"
	AdminStandby     AdminStatus = "standby"
	AdminRetired     AdminStatus = "retired"
)

func (s AdminStatus) Valid() bool {
	switch s {
	case AdminActive, AdminMaintenance, AdminStandby, AdminRetired:
		return true
	}
	return false
}

type Health string

const (
	HealthUp       Health = "up"
	HealthDegraded Health = "degraded"
	HealthDown     Health = "down"
	HealthUnknown  Health = "unknown"
)

type Status string

const (
	StatusAvailable   Status = "available"
	StatusDegraded    Status = "degraded"
	StatusMaintenance Status = "maintenance"
	StatusUnavailable Status = "unavailable"
	StatusUnknown     Status = "unknown"
)

type Probe struct {
	Region    string
	Reachable bool
	LatencyMS int
	Error     string
	CheckedAt time.Time
}

type Server struct {
	ID       string
	Code     string
	Name     string
	Provider string
	Domain   string
	PublicIP string
	NodePort int

	AdminStatus    AdminStatus
	AdminNote      string
	AdminChangedAt *time.Time

	Health          Health
	HealthReason    string
	HealthCheckedAt *time.Time

	NodeUUID      string
	ConfigProfile string

	Probes []Probe

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (s *Server) Status() Status {
	switch s.AdminStatus {
	case AdminMaintenance:
		return StatusMaintenance
	case AdminStandby, AdminRetired:
		return StatusUnavailable
	}

	switch s.Health {
	case HealthUp:
		return StatusAvailable
	case HealthDegraded:
		return StatusDegraded
	case HealthDown:
		return StatusUnavailable
	default:
		return StatusUnknown
	}
}

func (s *Server) host() string {
	if s.Domain != "" {
		return s.Domain
	}
	return s.PublicIP
}

type Public struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
}

func (s *Server) Public() Public {
	return Public{Name: s.Name, Status: s.Status()}
}

type ProbeResponse struct {
	Region    string    `json:"region"`
	Reachable bool      `json:"reachable"`
	LatencyMS int       `json:"latency_ms,omitempty"`
	Error     string    `json:"error,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

type Response struct {
	ID       string `json:"id"`
	Code     string `json:"code"`
	Name     string `json:"name"`
	Provider string `json:"provider,omitempty"`
	Domain   string `json:"domain,omitempty"`
	PublicIP string `json:"public_ip,omitempty"`
	NodePort int    `json:"node_port,omitempty"`

	AdminStatus    AdminStatus `json:"admin_status"`
	AdminNote      string      `json:"admin_note,omitempty"`
	AdminChangedAt *time.Time  `json:"admin_changed_at,omitempty"`

	Health          Health     `json:"health"`
	HealthReason    string     `json:"health_reason,omitempty"`
	HealthCheckedAt *time.Time `json:"health_checked_at,omitempty"`

	Status Status `json:"status"`

	NodeUUID      string `json:"rw_node_uuid,omitempty"`
	ConfigProfile string `json:"config_profile,omitempty"`

	Probes []ProbeResponse `json:"probes"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *Server) Response() Response {
	probes := make([]ProbeResponse, 0, len(s.Probes))
	for _, probe := range s.Probes {
		probes = append(probes, ProbeResponse{
			Region:    probe.Region,
			Reachable: probe.Reachable,
			LatencyMS: probe.LatencyMS,
			Error:     probe.Error,
			CheckedAt: probe.CheckedAt,
		})
	}

	return Response{
		ID:              s.ID,
		Code:            s.Code,
		Name:            s.Name,
		Provider:        s.Provider,
		Domain:          s.Domain,
		PublicIP:        s.PublicIP,
		NodePort:        s.NodePort,
		AdminStatus:     s.AdminStatus,
		AdminNote:       s.AdminNote,
		AdminChangedAt:  s.AdminChangedAt,
		Health:          s.Health,
		HealthReason:    s.HealthReason,
		HealthCheckedAt: s.HealthCheckedAt,
		Status:          s.Status(),
		NodeUUID:        s.NodeUUID,
		ConfigProfile:   s.ConfigProfile,
		Probes:          probes,
		CreatedAt:       s.CreatedAt,
		UpdatedAt:       s.UpdatedAt,
	}
}

func (s *Server) Problems() []string {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	if !codePattern.MatchString(s.Code) {
		add("code %q: 2-32 символа из строчных букв, цифр и дефисов", s.Code)
	}
	if !s.AdminStatus.Valid() {
		add("admin_status %q: ожидается active, maintenance, standby или retired", s.AdminStatus)
	}
	if len([]rune(s.Name)) > maxNameLength {
		add("name длиннее %d символов", maxNameLength)
	}
	if len([]rune(s.AdminNote)) > maxNoteLength {
		add("admin_note длиннее %d символов", maxNoteLength)
	}
	if s.Domain != "" && !hostPattern.MatchString(s.Domain) {
		add("domain %q не похож на имя хоста", s.Domain)
	}
	if s.PublicIP != "" && net.ParseIP(s.PublicIP) == nil {
		add("public_ip %q не разбирается как адрес", s.PublicIP)
	}
	if s.NodePort < 0 || s.NodePort > 65535 {
		add("node_port %d вне диапазона 1-65535", s.NodePort)
	}
	if s.host() == "" || s.NodePort == 0 {
		add("нет domain/public_ip или node_port: внешние проверяющие этот сервер не увидят")
	}

	for _, probe := range s.Probes {
		if !codePattern.MatchString(probe.Region) {
			add("probes.%s: имя региона сломает документ", probe.Region)
		}
	}
	return problems
}

type Target struct {
	Code string `json:"code"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

type ProbeResult struct {
	Code      string `json:"code"`
	Reachable bool   `json:"reachable"`
	LatencyMS int    `json:"latency_ms"`
	Error     string `json:"error"`
}

type ReportReq struct {
	Region  string        `json:"region"`
	Results []ProbeResult `json:"results"`
}

type ReportRes struct {
	Accepted int      `json:"accepted"`
	Unknown  []string `json:"unknown"`
}

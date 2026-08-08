package server

import "time"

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

func (h Health) Valid() bool {
	switch h {
	case HealthUp, HealthDegraded, HealthDown, HealthUnknown:
		return true
	}
	return false
}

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
	ID           string
	Code         string
	Name         string
	LocationCode string
	Provider     string
	Domain       string
	PublicIP     string
	NodePort     int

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
	ID           string `json:"id"`
	Code         string `json:"code"`
	Name         string `json:"name"`
	LocationCode string `json:"location_code,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Domain       string `json:"domain,omitempty"`
	PublicIP     string `json:"public_ip,omitempty"`
	NodePort     int    `json:"node_port,omitempty"`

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
		LocationCode:    s.LocationCode,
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

type Target struct {
	Code string `json:"code"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

type UpsertReq struct {
	Code          string       `json:"code"`
	Name          string       `json:"name"`
	LocationCode  string       `json:"location_code"`
	Provider      string       `json:"provider"`
	Domain        string       `json:"domain"`
	PublicIP      string       `json:"public_ip"`
	NodePort      *int         `json:"node_port"`
	AdminStatus   *AdminStatus `json:"admin_status"`
	AdminNote     *string      `json:"admin_note"`
	NodeUUID      *string      `json:"rw_node_uuid"`
	ConfigProfile *string      `json:"config_profile"`
}

type AdminStatusReq struct {
	AdminStatus AdminStatus `json:"admin_status"`
	AdminNote   *string     `json:"admin_note"`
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

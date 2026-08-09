package vpn

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
)

type Probe struct {
	Path      string
	Users     int
	HasUUID   bool
	HasShort  bool
	Keys      []string
	RawSample string
}

func (r *Remnawave) ProbeUsers(ctx context.Context) (Probe, error) {
	const path = "/api/users?size=1&start=0"

	body, _, err := r.api.raw(ctx, path)
	if err != nil {
		return Probe{Path: path}, err
	}

	probe := Probe{Path: path, RawSample: truncate(string(body))}

	var envelope struct {
		Response struct {
			Users []map[string]any `json:"users"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return probe, fmt.Errorf("vpn: probe: decode: %w", err)
	}

	probe.Users = len(envelope.Response.Users)
	if probe.Users == 0 {
		return probe, nil
	}

	first := envelope.Response.Users[0]
	for key := range first {
		probe.Keys = append(probe.Keys, key)
	}
	sort.Strings(probe.Keys)

	probe.HasUUID = nonEmptyString(first["uuid"])
	probe.HasShort = nonEmptyString(first["shortUuid"])
	if probe.HasUUID && probe.HasShort {
		probe.RawSample = ""
	}
	return probe, nil
}

func nonEmptyString(value any) bool {
	text, ok := value.(string)
	return ok && text != ""
}

package brief

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Investigation names the one question an additional investigator owns.
type Investigation struct {
	Focus    []uint32 `json:"focus"`
	Groups   []uint32 `json:"groups"`
	Question string   `json:"question"`
	Gap      string   `json:"gap"`
}

// Coverage is persisted as the structured summary until all assignments are durable.
type Coverage struct {
	Summary        string          `json:"summary"`
	Investigations []Investigation `json:"investigations"`
}

// ParseMap rejects incomplete returns before any specialist is dispatched.
func ParseMap(raw string) (Coverage, error) {
	var m Coverage
	if err := json.Unmarshal([]byte(raw), &m, json.RejectUnknownMembers(true)); err != nil {
		return m, fmt.Errorf("read coverage: %w", err)
	}
	if strings.TrimSpace(m.Summary) == "" || m.Investigations == nil {
		return m, errors.New("supply coverage summary and investigations")
	}
	seen := map[string]bool{}
	for _, q := range m.Investigations {
		key := strings.TrimSpace(q.Question)
		if key == "" || seen[key] || strings.TrimSpace(q.Gap) == "" || len(q.Groups) < 2 ||
			len(q.Focus) != len(q.Groups) {
			return m, errors.New(
				"each distinct question requires a coverage gap and at least two groups with corresponding primary indices",
			)
		}
		seen[key] = true
		groups := slices.Clone(q.Groups)
		slices.Sort(groups)
		if len(slices.Compact(groups)) != len(q.Groups) {
			return m, errors.New("duplicate group in investigation")
		}
	}
	return m, nil
}

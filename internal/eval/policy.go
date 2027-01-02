package eval

import (
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/joshsymonds/vada/internal/engine/codex"
	"github.com/joshsymonds/vada/internal/eval/native"
	"github.com/joshsymonds/vada/internal/hosts"
	"github.com/joshsymonds/vada/internal/roles"
)

// The CLI runs beside the isolated controller. Only the worktree mount is
// shared with the execution node. The deployment owns that mount boundary.
func (c config) policy() (string, error) {
	if !filepath.IsAbs(c.ControllerConfig) {
		return "", errors.New("specify the evaluation controller's absolute ControllerConfig (XDG_CONFIG_HOME)")
	}
	env := func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return c.ControllerConfig
		}
		return ""
	}
	fleet, err := hosts.Load(env)
	if err != nil || fleet.Name == "" ||
		!slices.ContainsFunc(fleet.Hosts, func(h hosts.Host) bool { return h.Name == c.Host }) {
		return "", errors.New("worker must be a separate evaluation node in the dedicated controller's hosts.toml")
	}
	file, err := roles.Read(env)
	if err != nil {
		return "", errors.New("cannot load evaluation roles")
	}
	routing, err := roles.LoadRouting(env)
	if err != nil {
		return "", errors.New("cannot load evaluation routing")
	}
	if selectionErr := c.checkSelections(file, routing); selectionErr != nil {
		return "", selectionErr
	}
	data, err := json.Marshal(
		[]any{fleet, file.Roles, routing},
		json.Deterministic(true),
		json.FormatNilSliceAsNull(true),
	)
	if err != nil {
		return "", fmt.Errorf("encode evaluation policy: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (c config) checkSelections(file roles.File, routing roles.Routing) error {
	for _, v := range c.Variants {
		if err := native.ValidateSelection(v.Agent, v.Harness, v.Model, v.Effort); err != nil {
			return fmt.Errorf("evaluation selection: %w", err)
		}
		if v.Agent == "" {
			continue // The controller binds this inline selection independently of routing.toml.
		}
		role, ok := file.Roles[v.Agent]
		if role.Harness == roles.HarnessCodex && role.Model == codex.SolDaybreak {
			return fmt.Errorf("role %q cannot select Daybreak", v.Agent)
		}
		h, m, routeErr := routing.Route(role.Harness, role.Model)
		if !ok || routeErr != nil || h != v.Harness || m != v.Model || role.Effort != v.Effort {
			return fmt.Errorf("role %q differs from the configured selection", v.Agent)
		}
	}
	return nil
}

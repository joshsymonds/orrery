package eval

import (
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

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
	for _, v := range c.Variants {
		role, ok := file.Roles[v.Agent]
		h, m, routeErr := routing.Route(role.Harness, role.Model)
		if !ok || routeErr != nil || h != v.Harness || m != v.Model || role.Effort != v.Effort {
			return "", fmt.Errorf("role %q differs from the configured selection", v.Agent)
		}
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

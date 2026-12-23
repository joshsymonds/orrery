package roles

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Routing is the controller's launch policy, separate from historical task assignments.
type Routing struct {
	Models     map[string]string `toml:"models"`
	Writer     string            `toml:"writer"`
	LeadWriter string            `toml:"lead_writer"`
}

// ReadRouting loads the optional policy beside the role definitions.
func ReadRouting(path string) (Routing, error) {
	var policy Routing
	meta, err := toml.DecodeFile(filepath.Join(filepath.Dir(path), "routing.toml"), &policy)
	if errors.Is(err, os.ErrNotExist) {
		return policy, nil
	}
	if err == nil && len(meta.Undecoded()) > 0 {
		return Routing{}, fmt.Errorf("unknown key in routing.toml: %s", meta.Undecoded()[0])
	}
	if err != nil {
		return Routing{}, fmt.Errorf("read routing.toml: %w", err)
	}
	return policy, nil
}

// Implementation applies the current writer selection to pending attempts too.
func (p Routing) Implementation(name string, direct bool) string {
	if direct && p.LeadWriter != "" {
		return p.LeadWriter
	}
	return cmp.Or(p.Writer, name)
}

// Route selects native Codex for the controller's ChatGPT registry and explicit GPT IDs.
func (p Routing) Route(harness, model string) (string, string, error) {
	// Antigravity also offers GPT IDs under its own subscription.
	if Bridged(harness) {
		return harness, model, nil
	}
	if p.Models != nil {
		if native := p.Models[model]; native != "" {
			return HarnessCodex, native, nil
		}
		if strings.HasPrefix(model, "chatgpt/") {
			return "", "", fmt.Errorf("unknown ChatGPT route %q in routing.toml", model)
		}
		if strings.HasPrefix(model, "gpt-") {
			return HarnessCodex, model, nil
		}
		for _, native := range p.Models {
			if native != "" && native == model {
				return HarnessCodex, model, nil
			}
		}
	}
	return harness, model, nil
}

// RouteLaunch resolves a new step or Director launch using the current registry.
func RouteLaunch(getenv func(string) string, harness, model string) (string, string, error) {
	if getenv("XDG_CONFIG_HOME") == "" && getenv("HOME") == "" {
		return harness, model, nil
	}
	path, err := Path(getenv)
	if err != nil {
		return "", "", err
	}
	policy, err := ReadRouting(path)
	if err != nil {
		return "", "", err
	}
	return policy.Route(harness, model)
}

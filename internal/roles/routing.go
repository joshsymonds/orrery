package roles

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Routing is the controller's model registry and optional default for new conversations.
type Routing struct {
	Models       map[string]string `toml:"models"`
	Conversation *struct {
		Harness string `toml:"harness"`
		Model   string `toml:"model"`
		Effort  string `toml:"effort"`
	} `toml:"conversation"`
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

// LoadRouting reads the controller's current policy for one launch.
func LoadRouting(getenv func(string) string) (Routing, error) {
	if getenv("XDG_CONFIG_HOME") == "" && getenv("HOME") == "" {
		return Routing{}, nil
	}
	path, err := Path(getenv)
	if err != nil {
		return Routing{}, err
	}
	return ReadRouting(path)
}

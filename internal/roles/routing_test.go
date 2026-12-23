package roles

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeRouting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "routing.toml")
	if err := os.WriteFile(file, []byte(`writer="only"
[models]
"chatgpt/a"="gpt-a"`), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := ReadRouting(filepath.Join(dir, "role-definitions.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"chatgpt/a", "gpt-a"} {
		if h, m, routeErr := policy.Route(
			HarnessAntigravity,
			model,
		); routeErr != nil || h != HarnessAntigravity ||
			m != model {
			t.Errorf("Antigravity subscription rerouted: %s %s %v", h, m, routeErr)
		}
		h, m, routeErr := policy.Route("claude", model)
		if routeErr != nil || h != "codex" || m != "gpt-a" {
			t.Errorf("%s %s %v", h, m, routeErr)
		}
	}
	if _, _, err = policy.Route("claude", "chatgpt/unknown"); err == nil {
		t.Error("unknown aliases must fail closed")
	}
	if policy.Implementation("prior", false) != "only" {
		t.Error("prior assignment bypassed current writer policy")
	}
}

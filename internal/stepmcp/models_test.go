package stepmcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/roles"
	"github.com/joshsymonds/vada/internal/roles/rolestest"
)

func TestModelListControllerRoles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("VADA_MODEL_CATALOG", `{"muse":[{"id":"ember"}],"antigravity":{"unavailable":"offline"}}`)
	file := rolestest.Write(t, dir,
		roles.Role{Name: "review", Harness: "claude", Model: "opus", Prompt: "private instructions"},
		roles.Role{Name: "astra-high", Harness: "codex", Model: "gpt-6.3-astra", Effort: "high"},
		roles.Role{Name: "alias", Harness: "claude", Model: "chatgpt/astra"},
		roles.Role{Name: "implicit", Harness: "codex", Model: "gpt-6-sol+daybreak"})
	if err := os.WriteFile(
		filepath.Join(filepath.Dir(file), "routing.toml"),
		[]byte("[models]\n\"chatgpt/astra\"=\"gpt-6.3-astra\"\n"),
		0600,
	); err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, startDaemon(t, &fakeSteps{}))
	got := p.tool("model_list", "{}")
	var models struct {
		Agents []struct{ Agent, Harness, Model, Effort string }
		Codex  []struct{ ID string }
	}
	if got.isError || json.Unmarshal([]byte(got.text), &models) != nil || len(models.Agents) != 3 ||
		len(models.Codex) != 1 {
		t.Fatal(got.text)
	}
	alias, astra, review := models.Agents[0], models.Agents[1], models.Agents[2]
	if models.Codex[0].ID != "gpt-6-sol+daybreak" || alias.Harness != "codex" || alias.Model != "gpt-6.3-astra" ||
		astra.Agent != "astra-high" || astra.Effort != "high" || review.Harness != "claude" {
		t.Fatal(got.text)
	}
	if strings.Contains(got.text, "private instructions") || !strings.Contains(got.text, "ember") ||
		!strings.Contains(got.text, "offline") {
		t.Fatal(got.text)
	}
	rolestest.Write(t, dir, roles.Role{Name: "updated", Harness: "claude"})
	next := p.tool("model_list", "{}")
	if !strings.Contains(next.text, "updated") || strings.Contains(next.text, "astra-high") {
		t.Fatal(next.text)
	}
}

func TestModelListPartialCatalog(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("VADA_MODEL_CATALOG", `{"muse":[{"id":"ember"}]}`)
	missing := newPeer(t, startDaemon(t, &fakeSteps{})).tool("model_list", "{}")
	if missing.isError || !strings.Contains(missing.text, "gpt-6-sol+daybreak") ||
		!strings.Contains(missing.text, "unavailable") {
		t.Fatal(missing.text)
	}
	offline := newPeer(t, startDaemon(t, nil)).tool("model_list", "{}")
	if offline.isError || !strings.Contains(offline.text, "ember") || strings.Contains(offline.text, "daybreak") ||
		!strings.Contains(offline.text, "unavailable") {
		t.Fatal(offline.text)
	}
}

func TestStepStartSolDaybreak(t *testing.T) {
	fake := &fakeSteps{startID: "step"}
	p := newPeer(t, startDaemon(t, fake))
	for _, bad := range []string{
		`"harness":"claude","model":"gpt-6-sol+daybreak"`,
		`"harness":"codex","model":"gpt-6-sol+daybreak","agent":"other"`,
		`"harness":"codex","model":"other+daybreak"`,
		`"harness":"codex","model":"gpt-6-sol+daybreak","effort":"-bad"`,
	} {
		if got := p.tool("step_start", `{"prompt":"read","workspace":"/work","readOnly":true,`+bad+`}`); !got.isError {
			t.Fatal(bad)
		}
	}
	got := p.tool(
		"step_start",
		`{"prompt":"read","workspace":"/work","readOnly":true,"harness":"codex","model":"gpt-6-sol+daybreak","effort":"high"}`,
	)
	if got.isError {
		t.Fatal(got.text)
	}
	starts := fake.calls().starts
	if len(starts) != 1 {
		t.Fatal(starts)
	}
	step := starts[0]
	var defs map[string]roles.Inline
	if err := json.Unmarshal([]byte(step.Agents), &defs); err != nil {
		t.Fatal(err)
	}
	role := defs[step.Agent]
	if role.Harness != "codex" || role.Model != "gpt-6-sol+daybreak" || role.Effort != "high" || !step.ReadOnly ||
		step.Schema == "" {
		t.Fatal(step)
	}
}

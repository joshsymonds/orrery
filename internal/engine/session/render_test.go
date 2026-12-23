package session

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/roles"
)

// testRole is a full claude role: a model, an effort, a prompt, an allow list and a deny list.
func testRole() roles.Role {
	return roles.Role{
		Name:        "helper",
		Harness:     roles.HarnessClaude,
		Model:       "opus",
		Effort:      "high",
		Prompt:      "Summarize the file.",
		Allow:       []string{"Read", "Grep"},
		Deny:        []string{"Bash"},
		Description: "Summarizes a file.",
	}
}

// wantDirectorArgs spells out the argument vector a Director started from testRole with model runs claude with.
func wantDirectorArgs(model string) []string {
	return append(wantSessionArgs(testClaude, testMode),
		"--model", model,
		"--effort", "high",
		"--append-system-prompt", "Summarize the file.",
		"--tools", "Read,Grep",
		"--disallowedTools", "Bash",
	)
}

func TestStepRoleFullDefinition(t *testing.T) {
	t.Parallel()
	agent, agents, err := StepAgents(testRole(), false)
	if err != nil {
		t.Fatalf("StepAgents: %v", err)
	}
	if agent != "helper" {
		t.Fatalf("agent = %q, want %q", agent, "helper")
	}
	want := `{"helper":{"description":"Summarizes a file.","disallowedTools":["Bash"],"effort":"high",` +
		`"model":"opus","prompt":"Summarize the file.","tools":["Read","Grep"]}}`
	if agents != want {
		t.Fatalf("agents = %s, want %s", agents, want)
	}
}

func TestStepRoleMinimalDefinitionDefaultsDescriptionAndKeepsPrompt(t *testing.T) {
	t.Parallel()
	_, agents, err := StepAgents(roles.Role{Name: "reader", Harness: roles.HarnessClaude}, false)
	if err != nil {
		t.Fatalf("StepAgents: %v", err)
	}
	want := `{"reader":{"description":"orrery role reader","prompt":""}}`
	if agents != want {
		t.Fatalf("agents = %s, want %s", agents, want)
	}
}

func TestStepRoleNonClaudeHarnessIsAnError(t *testing.T) {
	t.Parallel()
	role := testRole()
	role.Harness = "codex"
	if _, _, err := StepAgents(role, false); err == nil {
		t.Fatal("StepAgents for a non-claude harness returned no error")
	}
}

func TestStepRoleSchemaAddsStructuredOutputOnce(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		allow  []string
		schema bool
		want   string
	}{
		{
			name:   "schema adds it to an allow list",
			allow:  []string{"Read"},
			schema: true,
			want:   `{"helper":{"description":"orrery role helper","prompt":"","tools":["Read","StructuredOutput"]}}`,
		},
		{
			name:   "schema keeps an allow list that names it",
			allow:  []string{"StructuredOutput", "Read"},
			schema: true,
			want:   `{"helper":{"description":"orrery role helper","prompt":"","tools":["StructuredOutput","Read"]}}`,
		},
		{
			name:   "schema adds it to an empty allow list",
			allow:  []string{},
			schema: true,
			want:   `{"helper":{"description":"orrery role helper","prompt":"","tools":["StructuredOutput"]}}`,
		},
		{
			name:   "no schema leaves the allow list alone",
			allow:  []string{"Read"},
			schema: false,
			want:   `{"helper":{"description":"orrery role helper","prompt":"","tools":["Read"]}}`,
		},
		{
			name:   "no schema keeps an empty allow list empty",
			allow:  []string{},
			schema: false,
			want:   `{"helper":{"description":"orrery role helper","prompt":"","tools":[]}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			role := roles.Role{Name: "helper", Harness: roles.HarnessClaude, Allow: tt.allow}
			_, agents, err := StepAgents(role, tt.schema)
			if err != nil {
				t.Fatalf("StepAgents: %v", err)
			}
			if agents != tt.want {
				t.Fatalf("agents = %s, want %s", agents, tt.want)
			}
		})
	}
}

func TestStepRoleNoAllowListGivesNoToolsKey(t *testing.T) {
	t.Parallel()
	role := roles.Role{Name: "helper", Harness: roles.HarnessClaude}
	_, agents, err := StepAgents(role, true)
	if err != nil {
		t.Fatalf("StepAgents: %v", err)
	}
	want := `{"helper":{"description":"orrery role helper","prompt":""}}`
	if agents != want {
		t.Fatalf("agents = %s, want %s", agents, want)
	}
}

func TestStepRoleDenyListGivesDisallowedTools(t *testing.T) {
	t.Parallel()
	role := roles.Role{Name: "helper", Harness: roles.HarnessClaude, Deny: []string{"Bash", "Edit"}}
	_, agents, err := StepAgents(role, false)
	if err != nil {
		t.Fatalf("StepAgents: %v", err)
	}
	want := `{"helper":{"description":"orrery role helper","disallowedTools":["Bash","Edit"],"prompt":""}}`
	if agents != want {
		t.Fatalf("agents = %s, want %s", agents, want)
	}
}

func TestStepRoleCommandRunsAgentWithoutModel(t *testing.T) {
	t.Parallel()
	agent, agents, err := StepAgents(testRole(), false)
	if err != nil {
		t.Fatalf("StepAgents: %v", err)
	}
	cfg := testConfig()
	cfg.Agent = agent
	cfg.Agents = agents
	command, err := Command(cfg)
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	want := append(wantSessionArgs(testClaude, testMode),
		"--agents", agents,
		"--agent", "helper", "--strict-mcp-config",
	)
	if !slices.Equal(command.Args, want) {
		t.Fatalf("args = %q, want %q", command.Args, want)
	}
}

func TestDirectorRoleEmptyRoleKeepsCommandArgv(t *testing.T) {
	t.Parallel()
	for _, startModel := range []string{"", testModel} {
		t.Run("start model "+startModel, func(t *testing.T) {
			t.Parallel()
			base := testConfig()
			base.Model = startModel
			want, err := Command(base)
			if err != nil {
				t.Fatalf("Command: %v", err)
			}
			got, err := Command(DirectorConfig(testConfig(), roles.Role{}, startModel))
			if err != nil {
				t.Fatalf("Command with an empty role: %v", err)
			}
			if !slices.Equal(got.Args, want.Args) {
				t.Fatalf("args = %q, want %q", got.Args, want.Args)
			}
		})
	}
}

func TestDirectorRoleFullRoleGivesFlags(t *testing.T) {
	t.Parallel()
	command, err := Command(DirectorConfig(testConfig(), testRole(), ""))
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	if want := wantDirectorArgs("opus"); !slices.Equal(command.Args, want) {
		t.Fatalf("args = %q, want %q", command.Args, want)
	}
}

func TestDirectorRoleStartModelReplacesRoleModel(t *testing.T) {
	t.Parallel()
	command, err := Command(DirectorConfig(testConfig(), testRole(), testModel))
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	if want := wantDirectorArgs(testModel); !slices.Equal(command.Args, want) {
		t.Fatalf("args = %q, want %q", command.Args, want)
	}
}

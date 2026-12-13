package reviewers

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/roles"
)

// one merges a single entry and returns the reviewer it declares.
func one(t *testing.T, entry Entry) Reviewer {
	t.Helper()
	rs, err := Merge([]Entry{entry})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if len(rs) != 1 {
		t.Fatalf("Merge returned %d reviewers, want 1", len(rs))
	}
	return rs[0]
}

// modelEntry is a model reviewer that names every key a model reviewer may set.
func modelEntry() Entry {
	return Entry{
		Source:  project,
		Index:   0,
		Name:    "alpha",
		Stage:   []string{StageTask},
		Must:    []string{"the diff holds"},
		MustNot: []string{"the diff touches vendor/"},
		Prompt:  str("review it"),
		Model:   str("m-1"),
		Tools:   []string{"read", "grep"},
		Effort:  str("high"),
	}
}

func TestAgentName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		entry Entry
		want  string
	}{
		{name: "a model reviewer runs its orrery-named agent", entry: modelEntry(), want: "orrery-reviewer-alpha"},
		{name: "an agent reviewer runs the agent it names", entry: base(project, 0, "alpha"), want: "code-reviewer"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := one(t, tc.entry).AgentName(); got != tc.want {
				t.Errorf("AgentName() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProjectReviewerRoleReachesGate(t *testing.T) {
	t.Parallel()
	entries, err := ParseProject(project, []byte(`[[reviewers]]
name = "alpha"
model = "chatgpt/astra"
effort = "medium"
tools = ["Read", "Bash"]
prompt = "Review the interface."
`))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := Merge([]Entry{modelEntry()}, entries)
	if err != nil {
		t.Fatal(err)
	}
	r := merged[0]
	want := roles.Role{
		Name:        "orrery-reviewer-alpha",
		Description: "orrery reviewer alpha",
		Harness:     roles.HarnessClaude,
		Model:       "chatgpt/astra",
		Effort:      "medium",
		Prompt:      "Review the interface.",
		Allow:       []string{"Read", "Bash"},
	}
	if got := r.Role(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Role() = %+v, want %+v", got, want)
	}
	agent, definition, err := session.StepAgents(want, true)
	if err != nil {
		t.Fatal(err)
	}
	agents, err := r.Agents()
	if err != nil {
		t.Fatal(err)
	}
	if r.Gate().Agent != agent || agents != definition {
		t.Errorf("gate runs %q with %s, want %q with %s", r.Gate().Agent, agents, agent, definition)
	}
}

func TestProjectReviewerCodexInlineRole(t *testing.T) {
	t.Parallel()
	entries, err := ParseProject(project, []byte(`[[reviewers]]
name = "alpha"
harness = "codex"
model = "example-review"
tools = []
`))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := Merge([]Entry{modelEntry()}, entries)
	if err != nil {
		t.Fatal(err)
	}
	r := merged[0]
	want := roles.Role{
		Name: "orrery-reviewer-alpha", Description: "orrery reviewer alpha", Harness: roles.HarnessCodex,
		Model: "example-review", Effort: "high", Prompt: "review it", Allow: []string{},
	}
	if got := r.Role(); !reflect.DeepEqual(got, want) {
		t.Fatalf("role = %+v, want %+v", got, want)
	}
	definition, err := r.Agents()
	if err != nil {
		t.Fatal(err)
	}
	var defs map[string]map[string]any
	if err := json.Unmarshal([]byte(definition), &defs); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(defs[r.Gate().Agent], map[string]any{
		"harness": want.Harness, "model": want.Model, "effort": want.Effort, "prompt": want.Prompt, "tools": []any{},
	}) {
		t.Fatalf("inline definition = %s, want native role with explicit empty policy", definition)
	}
	named, err := Merge([]Entry{modelEntry()}, entries, []Entry{{Name: "alpha", Agent: str("review")}})
	if err != nil || named[0].AgentName() != "review" || !reflect.DeepEqual(named[0].Role(), roles.Role{}) {
		t.Fatalf("named reviewer over native role = %+v, %v", named, err)
	}
}

func TestCodexReviewKeepsExplicitToolsOnly(t *testing.T) {
	t.Parallel()
	for _, tools := range [][]string{nil, {}, {"Read", "Bash"}} {
		projectLayer := []Entry{{Source: project, Name: "floor", Tools: tools}}
		override := []Entry{{Name: "floor", Harness: str(roles.HarnessCodex), Model: str("example-review")}}
		merged, err := Merge(Defaults(), projectLayer, override)
		if err != nil {
			t.Fatal(err)
		}
		floor := merged[0]
		if !reflect.DeepEqual(floor.Tools, tools) {
			t.Errorf("project tools %#v, merged Codex reviewer tools %#v", tools, floor.Tools)
		}
		definition, err := floor.Agents()
		if err != nil {
			t.Fatal(err)
		}
		var defs map[string]roles.Inline
		if err := json.Unmarshal([]byte(definition), &defs); err != nil {
			t.Fatal(err)
		}
		if got := defs[floor.AgentName()]; got.Harness != roles.HarnessCodex || !reflect.DeepEqual(got.Tools, tools) {
			t.Errorf("inline role tools = %#v, want %#v", got.Tools, tools)
		}
	}
}

func TestProjectReviewerRefusesBadHarness(t *testing.T) {
	t.Parallel()
	for _, config := range []string{`harness = "mystery"`, `harness = ""`, "harness = \"codex\"\nagent = \"review\""} {
		entries, err := ParseProject(project, []byte("[[reviewers]]\nname = \"alpha\"\n"+config))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Merge([]Entry{modelEntry()}, entries); err == nil {
			t.Errorf("accepted invalid reviewer: %s", config)
		}
	}
}

func TestNamedReviewerReplacesInlineRole(t *testing.T) {
	t.Parallel()
	merged, err := Merge([]Entry{modelEntry()}, []Entry{{Name: "alpha", Agent: str("project-reviewer")}})
	if err != nil {
		t.Fatal(err)
	}
	r := merged[0]
	agents, err := r.Agents()
	if err != nil {
		t.Fatal(err)
	}
	if r.Gate().Agent != "project-reviewer" || agents != "" || !reflect.DeepEqual(r.Role(), roles.Role{}) {
		t.Errorf("named gate runs %q with role %+v and agents %q", r.Gate().Agent, r.Role(), agents)
	}
	if r.Prompt != "review it" {
		t.Errorf("named review lost the prompt for its step: %q", r.Prompt)
	}
}

func TestAgents(t *testing.T) {
	t.Parallel()
	bare := modelEntry()
	bare.Tools = nil
	bare.Effort = nil
	emptyTools := modelEntry()
	emptyTools.Tools = []string{}
	namesOutput := modelEntry()
	namesOutput.Tools = []string{"read", "StructuredOutput"}
	tests := []struct {
		name  string
		entry Entry
		// want is the decoded definition under the agent name; nil when the reviewer names an agent instead.
		want map[string]any
	}{
		{
			name:  "a model reviewer carries its prompt, model, tools with StructuredOutput, and effort",
			entry: modelEntry(),
			want: map[string]any{"orrery-reviewer-alpha": map[string]any{
				"description": "orrery reviewer alpha",
				"prompt":      "review it",
				"model":       "m-1",
				"tools":       []any{"read", "grep", "StructuredOutput"},
				"effort":      "high",
			}},
		},
		{
			name:  "tools and effort are absent when unset",
			entry: bare,
			want: map[string]any{"orrery-reviewer-alpha": map[string]any{
				"description": "orrery reviewer alpha",
				"prompt":      "review it",
				"model":       "m-1",
			}},
		},
		{
			name:  "an empty tools list that is set stays in the definition, holding StructuredOutput",
			entry: emptyTools,
			want: map[string]any{"orrery-reviewer-alpha": map[string]any{
				"description": "orrery reviewer alpha",
				"prompt":      "review it",
				"model":       "m-1",
				"tools":       []any{"StructuredOutput"},
				"effort":      "high",
			}},
		},
		{
			name:  "a tools list that names StructuredOutput keeps it once",
			entry: namesOutput,
			want: map[string]any{"orrery-reviewer-alpha": map[string]any{
				"description": "orrery reviewer alpha",
				"prompt":      "review it",
				"model":       "m-1",
				"tools":       []any{"read", "StructuredOutput"},
				"effort":      "high",
			}},
		},
		{name: "an agent reviewer has no inline definition", entry: base(project, 0, "alpha"), want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := one(t, tc.entry).Agents()
			if err != nil {
				t.Fatalf("Agents: %v", err)
			}
			if tc.want == nil {
				if got != "" {
					t.Errorf("Agents() = %q, want empty", got)
				}
				return
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(got), &decoded); err != nil {
				t.Fatalf("Agents() = %q is not JSON: %v", got, err)
			}
			if !reflect.DeepEqual(decoded, tc.want) {
				t.Errorf("Agents() decodes to %v, want %v", decoded, tc.want)
			}
		})
	}
}

func TestAgentsEncodingIsDeterministic(t *testing.T) {
	t.Parallel()
	got, err := one(t, modelEntry()).Agents()
	if err != nil {
		t.Fatalf("Agents: %v", err)
	}
	const want = `{"orrery-reviewer-alpha":{"description":"orrery reviewer alpha","effort":"high",` +
		`"model":"m-1","prompt":"review it","tools":["read","grep","StructuredOutput"]}}`
	if got != want {
		t.Errorf("Agents() = %s, want %s", got, want)
	}
}

func TestGate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		entry Entry
		want  gates.Gate
	}{
		{
			name:  "a model reviewer gates on its orrery agent with its limit and assertions in order",
			entry: func() Entry { e := modelEntry(); e.Limit = secs(120); return e }(),
			want: gates.Gate{
				Name:  "alpha",
				Agent: "orrery-reviewer-alpha",
				Limit: 120 * time.Second,
				Assertions: []gates.Assertion{
					{Text: "the diff holds", Kind: gates.KindMust},
					{Text: "the diff touches vendor/", Kind: gates.KindMustNot},
				},
			},
		},
		{
			name:  "an agent reviewer gates on the agent it names with the default limit",
			entry: base(project, 0, "alpha"),
			want: gates.Gate{
				Name:       "alpha",
				Agent:      "code-reviewer",
				Limit:      1800 * time.Second,
				Assertions: []gates.Assertion{{Text: "the diff holds", Kind: gates.KindMust}},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := one(t, tc.entry)
			got := r.Gate()
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Gate() = %+v, want %+v", got, tc.want)
			}
			var musts, mustNots []string
			for _, a := range got.Assertions {
				if a.Kind == gates.KindMust {
					musts = append(musts, a.Text)
				} else {
					mustNots = append(mustNots, a.Text)
				}
			}
			defined, err := gates.Define(gates.Definition{
				Name: r.Name, Limit: r.Limit, Agent: r.AgentName(), Must: musts, MustNot: mustNots,
			})
			if err != nil {
				t.Fatalf("gates.Define refuses the reviewer's gate: %v", err)
			}
			if !reflect.DeepEqual(got, defined) {
				t.Errorf("Gate() = %+v, gates.Define = %+v", got, defined)
			}
		})
	}
}

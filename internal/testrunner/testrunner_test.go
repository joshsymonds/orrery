package testrunner

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
)

// fakeEnv returns a getenv that reads vars and reports every other name as unset.
func fakeEnv(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// roleEnv returns a getenv whose XDG_CONFIG_HOME holds a role file with a table for each role named in names, each
// under the claude harness.
func roleEnv(t *testing.T, names ...string) func(string) string {
	t.Helper()
	xdg := t.TempDir()
	rs := make([]roles.Role, 0, len(names))
	for _, name := range names {
		rs = append(rs, roles.Role{Name: name, Harness: roles.HarnessClaude})
	}
	rolestest.Write(t, xdg, rs...)
	return fakeEnv(map[string]string{"XDG_CONFIG_HOME": xdg})
}

func TestTestRunnerRequestsRoleFromRolesFile(t *testing.T) {
	t.Parallel()
	getenv := roleEnv(t, "test_runner", "implementer")
	got, err := Agent(getenv)
	if err != nil {
		t.Fatalf("Agent: %v", err)
	}
	if got != "test_runner" {
		t.Fatalf("Agent = %q, want the test_runner role's name %q", got, "test_runner")
	}
}

func TestTestRunnerRequestsRoleFallsBackToImplementer(t *testing.T) {
	t.Parallel()
	got, err := Agent(roleEnv(t, "implementer"))
	if err != nil {
		t.Fatalf("Agent without a test_runner table: %v", err)
	}
	if got != "implementer" {
		t.Fatalf("Agent without a test_runner table = %q, want the implementer's role name %q", got, "implementer")
	}
	if _, err = Agent(roleEnv(t, "planner")); !errors.Is(err, roles.ErrNoRole) ||
		!strings.Contains(err.Error(), "it defines: planner") {
		t.Fatalf("Agent with only planner = %v, want roles.ErrNoRole listing planner", err)
	}
}

func TestTestRunnerRequestsStartIsScratchAtRevision(t *testing.T) {
	t.Parallel()
	getenv := roleEnv(t, "test_runner")
	req := Request{Command: "go test ./internal/x", Revision: "abc1234"}
	start, err := Start(getenv, "/repo", req)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	want := enginehost.StepStart{
		Agent:     "test_runner",
		Prompt:    Prompt(req),
		Schema:    Schema,
		Workspace: "/repo",
		Revision:  "abc1234",
		ReadOnly:  true,
		Scratch:   true,
		DoneValue: "done",
		Role:      "test-runner",
		Purpose:   "Reproduce at abc1234.",
	}
	if !reflect.DeepEqual(start, want) {
		t.Fatalf("Start = %+v, want %+v", start, want)
	}
	_, err = Start(fakeEnv(map[string]string{}), "/repo", req)
	if err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("Start without a role file: error %v, want a wrapped role error", err)
	}
}

func TestTestRunnerRequestsEmbeddedContractAndSchema(t *testing.T) {
	t.Parallel()
	var schema struct {
		Type                 string `json:"type"`
		AdditionalProperties *bool  `json:"additionalProperties"`
		Required             []string
		Properties           map[string]struct {
			Type string   `json:"type"`
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(Schema), &schema); err != nil {
		t.Fatalf("Schema does not parse as JSON: %v", err)
	}
	if schema.Type != "object" || schema.AdditionalProperties == nil || *schema.AdditionalProperties {
		t.Fatal("Schema must be an object with additionalProperties false")
	}
	required := slices.Clone(schema.Required)
	slices.Sort(required)
	if want := []string{"status", "summary"}; !slices.Equal(required, want) {
		t.Fatalf("Schema requires %v, want %v", required, want)
	}
	if got := schema.Properties["status"].Enum; !slices.Equal(got, []string{"done", "blocked"}) {
		t.Fatalf("Schema status enum = %v, want [done blocked]", got)
	}
	if got := schema.Properties["exit_code"].Type; got != "integer" {
		t.Fatalf("Schema exit_code type = %q, want integer", got)
	}
	if strings.TrimSpace(Contract) == "" {
		t.Fatal("Contract is empty")
	}
	req := Request{Command: "go test ./internal/x", Revision: "deadbeef"}
	prompt := Prompt(req)
	if !strings.HasPrefix(prompt, Contract) {
		t.Fatal("Prompt does not open with Contract")
	}
	for _, part := range []string{"Command: " + req.Command, "Revision: " + req.Revision} {
		if !strings.Contains(prompt, part) {
			t.Fatalf("Prompt does not carry %q", part)
		}
	}
}

// expectOutput fails t unless Output(result) is want.
func expectOutput(t *testing.T, result, want string) {
	t.Helper()
	if got := Output(result); got != want {
		t.Fatalf("Output = %q, want %q", got, want)
	}
}

func TestTestRunnerRequestsOutputOfReturn(t *testing.T) {
	t.Parallel()
	expectOutput(t,
		`{"status":"done","exit_code":3,"output":"line one\nline two","summary":"tests failed"}`,
		"exit 3: tests failed\nline one\nline two")
	expectOutput(t, `{"status":"blocked","summary":"missing tool"}`, "blocked: missing tool")
	expectOutput(t, `{"status":"blocked","exit_code":-1,"output":"","summary":"missing tool"}`,
		"exit -1: missing tool\n")
	expectOutput(t, "not a return", "unreadable test runner return: not a return")

	// A rendered return over 64 KiB keeps its tail and drops its head.
	long := "head-marker" + strings.Repeat("x", 70<<10) + "tail-marker"
	got := Output(`{"status":"done","exit_code":0,"output":"` + long + `","summary":"s"}`)
	if len(got) != 64<<10 || !strings.HasSuffix(got, "tail-marker") || strings.Contains(got, "head-marker") {
		t.Fatalf("long Output: len %d, want %d keeping the tail", len(got), 64<<10)
	}
	got = Output(long)
	if len(got) != 64<<10 || !strings.HasSuffix(got, "tail-marker") || strings.Contains(got, "head-marker") {
		t.Fatalf("long unreadable Output: len %d, want %d keeping the tail", len(got), 64<<10)
	}

	// A cut that lands inside a two-byte character moves forward, so the kept text stays valid UTF-8.
	multi := strings.Repeat("é", 40000) + "x"
	got = Output(`{"status":"done","exit_code":0,"output":"` + multi + `","summary":"s"}`)
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "x") || len(got) > 64<<10 {
		t.Fatalf("multi-byte Output: valid UTF-8 %t, len %d, want valid UTF-8 ending in x within 64 KiB",
			utf8.ValidString(got), len(got))
	}
}

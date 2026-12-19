package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/reviewers"
)

// wrong is a GreetingFile a writer may be handed that compiles and still prints the wrong greeting.
const wrong = `package main

func greeting() string {
	return "hullo"
}
`

// conform fails t unless raw matches schema, read with the keywords the production step schemas use: type, enum,
// required, properties, additionalProperties and items.
func conform(t *testing.T, schema string, raw []byte) {
	t.Helper()
	var node, value any
	if err := json.Unmarshal([]byte(schema), &node); err != nil {
		t.Fatalf("read the schema: %v", err)
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("return is not JSON: %v\n%s", err, raw)
	}
	if err := match("$", node, value); err != nil {
		t.Fatalf("return does not match its schema: %v\n%s", err, raw)
	}
}

// match checks value against the schema node at path.
func match(path string, node, value any) error {
	schema, ok := node.(map[string]any)
	if !ok {
		return fmt.Errorf("%s: schema is not an object", path)
	}
	if want, typed := schema["type"].(string); typed && !isType(want, value) {
		return fmt.Errorf("%s: not of type %s", path, want)
	}
	if enum, listed := schema["enum"].([]any); listed &&
		!slices.ContainsFunc(enum, func(e any) bool { return reflect.DeepEqual(e, value) }) {
		return fmt.Errorf("%s: %v is not one of %v", path, value, enum)
	}
	switch v := value.(type) {
	case map[string]any:
		properties, _ := schema["properties"].(map[string]any)
		required, _ := schema["required"].([]any)
		for _, name := range required {
			key, _ := name.(string)
			if _, present := v[key]; !present {
				return fmt.Errorf("%s: missing required %s", path, key)
			}
		}
		for key, field := range v {
			sub, known := properties[key]
			if !known {
				if schema["additionalProperties"] == false {
					return fmt.Errorf("%s: unknown property %s", path, key)
				}
				continue
			}
			if err := match(path+"."+key, sub, field); err != nil {
				return err
			}
		}
	case []any:
		if items, has := schema["items"]; has {
			for i, element := range v {
				if err := match(fmt.Sprintf("%s[%d]", path, i), items, element); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// isType reports whether value, decoded from JSON, is of the JSON schema type want.
func isType(want string, value any) bool {
	switch want {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "number", "integer":
		_, ok := value.(float64)
		return ok
	}
	return false
}

// project commits the project's files, with greeting as GreetingFile, to a private repository and returns a Call that
// runs there with a synthetic identity and no inherited git configuration, and the commit.
func project(t *testing.T, greeting string) (Call, string) {
	t.Helper()
	dir := t.TempDir()
	env := []string{
		"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_NAME=Journey Writer", "GIT_AUTHOR_EMAIL=writer@journey.invalid",
		"GIT_COMMITTER_NAME=Journey Writer", "GIT_COMMITTER_EMAIL=writer@journey.invalid",
	}
	call := func(input []byte, argv ...string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
		cmd.Dir, cmd.Env, cmd.Stdin = dir, env, bytes.NewReader(input)
		out, err := cmd.Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return out, fmt.Errorf("%v: %w: %s", argv, err, exit.Stderr)
		}
		if err != nil {
			return out, fmt.Errorf("%v: %w", argv, err)
		}
		return out, nil
	}
	files := map[string]string{"go.mod": GoMod, "main.go": Main, GreetingFile: greeting, TestFile: Test}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	for _, argv := range [][]string{
		{"git", "init", "--quiet", "--template=", "--initial-branch=main"},
		{"git", "add", "--all"},
		{"git", "commit", "--quiet", "--message", "Start the greeting"},
	} {
		if _, err := call(nil, argv...); err != nil {
			t.Fatalf("build the project: %v", err)
		}
	}
	return call, git(t, call, "rev-parse", "HEAD")
}

// git returns the trimmed output of git args through call.
func git(t *testing.T, call Call, args ...string) string {
	t.Helper()
	out, err := call(nil, append([]string{"git"}, args...)...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// TestPlannerReturnPassesTheProductionChecks holds the planner's return to the planner role's schema, its parser and
// its return check, with only Gate and Judge resolving, and to the one task the delivery needs.
func TestPlannerReturnPassesTheProductionChecks(t *testing.T) {
	t.Parallel()
	raw, err := Planner()
	if err != nil {
		t.Fatalf("Planner: %v", err)
	}
	conform(t, planner.Schema, raw)
	ret, err := planner.Parse(raw)
	if err != nil {
		t.Fatalf("planner.Parse: %v", err)
	}
	only := func(name string) func(string) error {
		return func(asked string) error {
			if asked != name {
				return fmt.Errorf("%q is not defined", asked)
			}
			return nil
		}
	}
	if refusals := planner.Check(ret, []string{Requirement}, nil, only(Gate), only(Judge)); len(refusals) != 0 {
		t.Fatalf("planner.Check refused the return:\n%s", strings.Join(refusals, "\n"))
	}
	if ret.Outcome != "complete" || len(ret.Tasks) != 1 {
		t.Fatalf("outcome %q with %d tasks, want a complete plan with one task", ret.Outcome, len(ret.Tasks))
	}
	task := ret.Tasks[0]
	var planned struct{ Verification string }
	if json.Unmarshal(raw, &planned) != nil || planned.Verification == "" || task.Evidence.Judge != "verifier" {
		t.Errorf("missing planned verification or independent verifier: %s", raw)
	}
	if task.Writer != Writer || strings.TrimSpace(task.WriterReason) == "" {
		t.Errorf("writer %q with reason %q, want %q with a reason", task.Writer, task.WriterReason, Writer)
	}
	if !slices.Equal(task.Files, []string{GreetingFile, TestFile}) ||
		!slices.Equal(task.TestChanges, []string{TestFile}) ||
		!slices.Equal(task.Requirements, []string{Requirement}) {
		t.Errorf(
			"files %v test changes %v claiming %v, want implementation and test claiming [%s]",
			task.Files,
			task.TestChanges,
			task.Requirements,
			Requirement,
		)
	}
	item := task.Evidence
	named := slices.ContainsFunc(item.Capture, func(arg string) bool { return strings.Contains(arg, TestName) })
	if item.Kind != evidence.KindTest || !slices.Equal(item.Tests, []string{TestFile}) || !named {
		t.Errorf("evidence %+v, want a test item of %s whose capture names %s", item, TestFile, TestName)
	}
}

// TestWriteCommitsTheGivenGreeting runs the writer on the project's first commit. It returns a done implementer return
// naming the commit it made, which adds a CLI example and changes GreetingFile to the given contents.
func TestWriteCommitsTheGivenGreeting(t *testing.T) {
	t.Parallel()
	call, base := project(t, Greeting)
	raw, err := Write(call, Fixed)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	conform(t, build.ImplementerSchema, raw)
	var ret struct {
		Status string `json:"status"`
		Commit string `json:"commit"`
	}
	if err = json.Unmarshal(raw, &ret); err != nil {
		t.Fatalf("decode the return: %v", err)
	}
	head := git(t, call, "rev-parse", "HEAD")
	if ret.Status != "done" || ret.Commit != head || head == base {
		t.Fatalf("status %q naming commit %q, want done naming the new HEAD %s over %s", ret.Status, ret.Commit, head,
			base)
	}
	if changed := git(t, call, "diff", "--name-only", base, head); changed != GreetingFile+"\n"+TestFile {
		t.Errorf("commit changes %q, want implementation and test", changed)
	}
	witness := git(t, call, "show", head+":"+TestFile)
	if !strings.HasPrefix(witness, Test) || !strings.Contains(witness, "func Example() {") ||
		!strings.Contains(witness, "// Output: hello") {
		t.Fatalf("missing CLI example or changed TestGreeting: %s", witness)
	}
	cache, cacheErr := exec.CommandContext(t.Context(), "go", "env", "GOCACHE").Output()
	if cacheErr != nil {
		t.Fatal(cacheErr)
	}
	if out, runErr := call(
		nil,
		"env", "GOCACHE="+strings.TrimSpace(string(cache)), "go",
		"test",
		"-v",
		"-run",
		"^Example$",
		".",
	); runErr != nil ||
		!strings.Contains(string(out), "--- PASS: Example") {
		t.Fatalf("example: %s %v", out, runErr)
	}
	if committed := git(t, call, "show", head+":"+GreetingFile); committed != strings.TrimSpace(Fixed) {
		t.Errorf("committed %s =\n%s\nwant\n%s", GreetingFile, committed, Fixed)
	}
	if dirty := git(t, call, "status", "--porcelain"); dirty != "" {
		t.Errorf("working tree left dirty: %s", dirty)
	}
}

// TestWriteRefusesAnUnexpectedStart runs the writer on a project whose greeting no longer returns "before". It fails
// and commits nothing.
func TestWriteRefusesAnUnexpectedStart(t *testing.T) {
	t.Parallel()
	call, base := project(t, Fixed)
	if _, err := Write(call, Fixed); err == nil {
		t.Error("Write accepted a project whose greeting does not return before")
	}
	if head := git(t, call, "rev-parse", "HEAD"); head != base {
		t.Errorf("HEAD moved from %s to %s", base, head)
	}
}

// TestReviewAcceptsOnlyTheGreetingBehavior reviews three changes under the default task-stage reviewer's assertions:
// the fixed greeting, a wrong greeting the writer committed as given, and no change at all. Only the first is accepted;
// the others fail with one finding per failed assertion. Every verdict matches the gate reviewer's schema.
func TestReviewAcceptsOnlyTheGreetingBehavior(t *testing.T) {
	t.Parallel()
	defaults := reviewers.Defaults()
	i := slices.IndexFunc(defaults, func(e reviewers.Entry) bool { return e.Name == "floor" })
	if i < 0 {
		t.Fatal("orrery's defaults hold no floor reviewer")
	}
	assertions := len(defaults[i].Must) + len(defaults[i].MustNot)
	for _, tc := range []struct {
		name   string
		write  string // the GreetingFile the writer commits; empty commits nothing
		accept bool
	}{
		{name: "fixed greeting", write: Fixed, accept: true},
		{name: "wrong greeting", write: wrong},
		{name: "no change"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			call, base := project(t, Greeting)
			commit := base
			if tc.write != "" {
				if _, err := Write(call, tc.write); err != nil {
					t.Fatalf("Write: %v", err)
				}
				commit = git(t, call, "rev-parse", "HEAD")
			}
			raw, err := Review(call, base, commit, assertions)
			if err != nil {
				t.Fatalf("Review: %v", err)
			}
			conform(t, gates.VerdictSchema, raw)
			var verdict struct {
				Status   string            `json:"status"`
				Findings []json.RawMessage `json:"findings"`
				Results  []struct {
					Result string `json:"result"`
				} `json:"results"`
			}
			if err = json.Unmarshal(raw, &verdict); err != nil {
				t.Fatalf("decode the verdict: %v", err)
			}
			if verdict.Status != "done" || len(verdict.Results) != assertions {
				t.Fatalf("status %q with %d results, want done with %d", verdict.Status, len(verdict.Results),
					assertions)
			}
			fails := 0
			for _, r := range verdict.Results {
				if r.Result == "fails" {
					fails++
				} else if r.Result != "holds" {
					t.Errorf("result %q, want holds or fails", r.Result)
				}
			}
			if accepted := fails == 0; accepted != tc.accept || len(verdict.Findings) != fails {
				t.Errorf("%d failed assertions with %d findings, want accepted %v with one finding per failure",
					fails, len(verdict.Findings), tc.accept)
			}
		})
	}
}

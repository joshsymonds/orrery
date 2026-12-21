package build

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// verifyStepID and verifyAgent are the id and agent the verifier steps in these tests are started under.
const (
	verifyStepID = "verify-id"
	verifyAgent  = "claude-verify"
)

// verifierEpic is an epic with three Requirements, the second of which the verified task does not cover.
func verifierEpic() store.ChangeRow {
	return store.ChangeRow{
		ID:    "repo/epic-x",
		Title: "Build the task",
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "one"},
			{ID: "R2", Text: "two"},
			{ID: "R3", Text: "three"},
		},
	}
}

// verifierTask is task T4 with Requirements R3 and R1 in that order, and one declared gate-needed change.
func verifierTask() store.ChangeTask {
	return store.ChangeTask{
		Seq:          4,
		Title:        "Render brief",
		Deliverable:  "brief.go",
		Requirements: []string{"R3", "R1"},
		GateChanges: []store.GateChange{
			{Path: "internal/enginehost/record.go", Reason: "check_changed fails on a -race report in stoppedTasks"},
		},
	}
}

// epicDeclared heads the gate-needed changes an epic's tasks declared in the prompts of its epic-stage reviewers and
// verifiers.
const epicDeclared = "Task claims of gate necessity (verify independently against the owner agreement):"

// verifierFinding is finding F7 of a review, with every field set to its own value.
func verifierFinding() store.TaskFinding {
	return store.TaskFinding{
		ID:       "F7",
		Claim:    "the brief drops a Requirement",
		Citation: "R3",
		Location: "internal/build/brief.go:42",
		Evidence: "requirementLines skips R3",
		VerifyBy: "go test ./internal/build -run Brief",
	}
}

func TestVerifierSchemaOffersOneDecision(t *testing.T) {
	t.Parallel()
	var schema struct {
		Required   []string `json:"required"`
		Properties struct {
			Status struct {
				Enum []string `json:"enum"`
			} `json:"status"`
			Result struct {
				Enum []string `json:"enum"`
			} `json:"result"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(VerifierSchema), &schema); err != nil {
		t.Fatalf("VerifierSchema does not parse: %v", err)
	}
	if want := []string{"status", "result", "evidence"}; !slices.Equal(schema.Required, want) {
		t.Errorf("required = %q, want %q", schema.Required, want)
	}
	if want := []string{"done", "blocked"}; !slices.Equal(schema.Properties.Status.Enum, want) {
		t.Errorf("status enum = %q, want %q", schema.Properties.Status.Enum, want)
	}
	want := []string{"confirmed", "dropped", "undetermined"}
	if got := schema.Properties.Result.Enum; !slices.Equal(got, want) {
		t.Errorf("result enum = %q, want %q", got, want)
	}
}

func TestVerifierPromptCarriesRoleTaskRequirementsRangeAndFinding(t *testing.T) {
	t.Parallel()
	got := VerifierPrompt(verifierEpic(), verifierTask(), "base111", "rev222", verifierFinding(), nil)
	want := strings.Join([]string{
		VerifierRole(),
		"Task T4 of epic repo/epic-x (Build the task): Render brief",
		"Deliverable: brief.go",
		"Owned files:", "- none", "Test changes:", "- none",
		reviewDeclared,
		"- internal/enginehost/record.go: check_changed fails on a -race report in stoppedTasks",
		"Requirements:",
		"- R3: three",
		"- R1: one",
		"The change is base111..rev222; this worktree is checked out at rev222.",
		"Finding F7: the brief drops a Requirement",
		"Citation: R3",
		"Location: internal/build/brief.go:42",
		"Evidence: requirementLines skips R3",
		"Verify by: go test ./internal/build -run Brief",
		"Return exactly one result, for F7.",
	}, "\n")
	if got != want {
		t.Fatalf("VerifierPrompt\n got:\n%s\nwant:\n%s", got, want)
	}
}

// checkVerifierStartFields fails t for each field of start that a verifier step carries at either stage: the id and
// agent it was started under, read-only at revision in repository, the verifier schema, its return check and the done
// value.
func checkVerifierStartFields(t *testing.T, start enginehost.StepStart, repository, revision string) {
	t.Helper()
	if start.ID != verifyStepID {
		t.Errorf("ID = %q, want %q", start.ID, verifyStepID)
	}
	if start.Agent != verifyAgent {
		t.Errorf("Agent = %q, want %q", start.Agent, verifyAgent)
	}
	if !start.ReadOnly {
		t.Error("ReadOnly = false, want a read-only step")
	}
	if start.Workspace != repository || start.Revision != revision {
		t.Errorf("Workspace, Revision = %s, %s, want %s, %s", start.Workspace, start.Revision, repository, revision)
	}
	if start.Schema != VerifierSchema {
		t.Error("Schema is not VerifierSchema")
	}
	if start.DoneValue != "done" {
		t.Errorf("DoneValue = %q, want done", start.DoneValue)
	}
	if start.ReturnCheck == nil {
		t.Fatal("ReturnCheck = nil, want VerifierCheck")
	}
	if got := start.ReturnCheck(t.Context(), json.RawMessage(`{"status":"done","results":[]}`)); len(got) == 0 {
		t.Error("ReturnCheck on no results = none, want a failure line")
	}
}

func TestVerifierStartEpicSubjectNamesEpicAndEveryRequirement(t *testing.T) {
	t.Parallel()
	epic := verifierEpic()
	epic.Repository = "/srv/orrery"
	failed := verifierTask()
	failed.Seq, failed.Status = 3, "failed"
	epic.Tasks = []store.ChangeTask{failed, verifierTask(), {Seq: 5, Status: "done"}}
	start := VerifierStart(
		Subject{Epic: epic, Base: "base111", Revision: "rev222"},
		verifierFinding(), nil, verifyStepID, verifyAgent,
	)
	checkVerifierStartFields(t, start, "/srv/orrery", "rev222")
	if start.Epic != "repo/epic-x" || start.Task != "" {
		t.Errorf("Epic, Task = %s, %q, want repo/epic-x and no task label", start.Epic, start.Task)
	}
	want := strings.Join([]string{
		VerifierRole(),
		"Epic repo/epic-x (Build the task)",
		"Requirements:",
		"- R1: one",
		"- R2: two",
		"- R3: three",
		epicDeclared,
		"- T4 internal/enginehost/record.go: check_changed fails on a -race report in stoppedTasks",
		"The change is base111..rev222; this worktree is checked out at rev222.",
		"Finding F7: the brief drops a Requirement",
		"Citation: R3",
		"Location: internal/build/brief.go:42",
		"Evidence: requirementLines skips R3",
		"Verify by: go test ./internal/build -run Brief",
		"Return exactly one result, for F7.",
	}, "\n")
	if start.Prompt != want {
		t.Fatalf("Prompt\n got:\n%s\nwant:\n%s", start.Prompt, want)
	}
}

func TestVerifierCheckAcceptsExactlyOneResult(t *testing.T) {
	t.Parallel()
	value := json.RawMessage(`{"status":"done","evidence":"brief.go:42","result":"confirmed"}`)
	if got := VerifierCheck(t.Context(), value); got != nil {
		t.Fatalf("VerifierCheck(t.Context(), one result) = %q, want nil", got)
	}
}

func TestVerifierCheckRefusesInvalidDecision(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"status":"done","results":[{"id":"another","result":"confirmed","evidence":"elsewhere"}]}`,
		`{"status":"done","result":"confirmed","evidence":" "}`,
		`{"status":"blocked","result":"confirmed","evidence":"missing input"}`,
	} {
		if got := VerifierCheck(t.Context(), json.RawMessage(raw)); len(got) == 0 {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestVerifierCheckNamesAValueThatDoesNotParse(t *testing.T) {
	t.Parallel()
	got := VerifierCheck(t.Context(), json.RawMessage(`{"status":"done","results":[`))
	if len(got) != 1 || !strings.Contains(got[0], "unexpected end of JSON input") {
		t.Fatalf("VerifierCheck(t.Context(), unparsable) = %q, want one line naming the parse error", got)
	}
}

// TestReadOnlyRolesForbidTheRecipesThatRewriteTrackedFiles asserts that the verifier's and the design judge's roles
// forbid the generators, formatters and checks that rewrite tracked files, which end a read-only step with no verdict
// when its checkout changes, and point at the repository's own instructions to name them rather than naming any one
// repository's recipes.
func TestReadOnlyRolesForbidTheRecipesThatRewriteTrackedFiles(t *testing.T) {
	t.Parallel()
	for name, role := range map[string]string{"verifier": VerifierRole(), "design judge": designJudgeRole} {
		for _, want := range []string{
			"Code generators, formatters and the recipes or scripts that run them rewrite tracked files, and so does a " +
				"check that runs one of them, such as a gate that regenerates code to compare it with what is committed",
			"the repository's own instructions, its CLAUDE.md, AGENTS.md or CONTRIBUTING.md, name them.",
			"Do not run them; to judge generated code, read it and compare it with `git diff` and `git show` instead.",
		} {
			if !strings.Contains(role, want) {
				t.Errorf("%s role lacks %q", name, want)
			}
		}
		if strings.Contains(role, "`just ") {
			t.Errorf("%s role names a just recipe of one repository", name)
		}
	}
}

func TestReviewScopeTravelsWithTheDecision(t *testing.T) {
	t.Parallel()
	epic, task := verifierEpic(), verifierTask()
	epic.Exclusions = []string{"never publish a preview"}
	epic.Decisions = []store.EpicDecision{
		{ID: "D1", Maker: store.Maker{By: store.MakerOwner}, Text: "keep the private mode"},
		{ID: "D2", Maker: store.Maker{By: store.MakerConversation}, Text: "unrelated internal report"},
	}
	for name, prompt := range map[string]string{
		"review": ReviewPrompt(epic, task, "floor", "base", "revision", store.StepCheck{}, nil),
		"task":   VerifierPrompt(epic, task, "base", "revision", verifierFinding(), nil),
		"epic":   epicVerifierPrompt(epic, "base", "revision", verifierFinding(), nil),
		"design": DesignJudgePrompt(epic, task),
	} {
		if !strings.Contains(prompt, "never publish a preview") || !strings.Contains(prompt, "keep the private mode") ||
			strings.Contains(prompt, "unrelated internal report") {
			t.Errorf("%s does not isolate the owner scope", name)
		}
	}
}

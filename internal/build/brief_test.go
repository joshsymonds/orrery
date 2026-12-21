package build

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// briefEpic is an epic with three Requirements, one exclusion, one epic decision, a turn with two decisions followed by
// a turn with none, one enabled task-stage reviewer, one disabled one and one epic-stage one.
func briefEpic() store.ChangeRow {
	return store.ChangeRow{
		ID:    "repo/epic-x",
		Title: "Build the task",
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "one"},
			{ID: "R2", Text: "two"},
			{ID: "R3", Text: "three"},
		},
		Exclusions: []string{"no network"},
		Decisions:  []store.EpicDecision{{Seq: 1, ID: "D1", Text: "use sqlite"}},
		Turns: []store.EpicTurn{
			{Seq: 1, Decisions: []string{"keep it simple", "split later"}},
			{Seq: 2},
		},
		Reviewers: []reviewers.Reviewer{
			{
				Name: "floor", Enabled: true, Stage: []string{reviewers.StageTask},
				Must: []string{"tests use fakes"}, MustNot: []string{"a real sleep"},
			},
			{Name: "off", Stage: []string{reviewers.StageTask}, Must: []string{"never shown"}},
			{Name: "whole", Enabled: true, Stage: []string{reviewers.StageEpic}, Must: []string{"never shown"}},
		},
	}
}

// briefTask is task T4 at base b4se with a capture whose last word needs quoting, two files, one test change, and
// Requirements R3 and R1 in that order, plus R9, which the epic does not have.
func briefTask() store.ChangeTask {
	return store.ChangeTask{
		Seq:          4,
		Title:        "Render brief",
		Deliverable:  "brief.go",
		Files:        []string{"internal/build/brief.go", "internal/build/brief_test.go"},
		TestChanges:  []string{"internal/build/brief_test.go"},
		Requirements: []string{"R3", "R9", "R1"},
		Gate:         "check",
		Evidence: evidence.Item{
			Capture:    []string{"scripts/in-devenv", "-c", "go test -run Brief ./internal/build/"},
			Conclusion: "the brief renders",
		},
		Build: store.TaskBuild{Base: "b4se"},
	}
}

// briefGate is the command gate check, whose last word needs quoting.
func briefGate() gates.Gate {
	return gates.Gate{Name: "check", Argv: []string{"scripts/in-devenv", "-c", "just remote just check"}}
}

// briefRules is the line every brief gives about files beyond the list.
const briefRules = "Change every file the Deliverable needs, including one beyond this list. Declare each file beyond " +
	"this list that you change in your return's declared_files, with the reason your work needs it: the file then " +
	"becomes this task's own.\n"

// briefGuardAndGate are the guard line and the gate line for briefGate, then the line on a gate-needed change.
const briefGuardAndGate = "Outside those test changes, orreryd's guard refuses a commit that changes a file a capture " +
	"runs.\n" +
	"Gate: check. After you return done, orreryd runs `scripts/in-devenv -c 'just remote just check'` on your commit. " +
	"Do not run the gate yourself. When it fails, orreryd sends you its output: fix the cause, commit the fix on top, " +
	"and return done again.\n" +
	"Gate-needed change: when the gate or the Capture cannot pass without a change the Deliverable does not name, " +
	"such as an existing test whose expectation your change rightly moves, or a race or flake the gate exposes in " +
	"code your change runs, make the smallest such change and declare it in gate_changes: each file it touches, with " +
	"the reason the gate or Capture needs it. When the Deliverable itself fixes a gate failure the Requirements do " +
	"not name, such as a flake the epic's gates failed on, declare each file it changes the same way. Reviewers judge " +
	"a declared gate-needed change in scope when the gate needs it and it is no larger than that need, and an " +
	"undeclared change the Deliverable does not ask for fails review. The guard still judges a gate-needed change: " +
	"it refuses a changed capture file, and a removed test, a lowered assertion or an added skip goes to the floor " +
	"reviewer. For a gate-needed change in a file outside the owned files, declare that file in declared_files with " +
	"its reason, as the owned files rule says.\n"

// reviewDeclared heads the declared gate-needed changes in the prompts of a task's reviewers and verifiers.
const reviewDeclared = "Gate-needed changes the implementer declared (each is in scope, though the Deliverable does not " +
	"name it, when the task's gate or evidence cannot pass without it and it is no larger than that need):"

// The lines of a brief, by position: the first headLines, the standing rules after them (standingLines long, the
// heading and its six bullets), and the last closingLines, the closing instructions. briefRest pins every other line
// exactly; TestBriefCarriesTaskAndStandingRules pins the standing and closing lines one by one.
const (
	headLines     = 2
	standingLines = 7
	closingLines  = 5
)

// briefClose is the first three lines of the closing of a brief for a task at base. The last five lines are asserted
// line by line by TestBriefCarriesTaskAndStandingRules.
func briefClose(base string) string {
	return "This worktree keeps any earlier work on this task. Read `git status` and `git log --oneline " + base +
		"..HEAD` first, and continue from what is there.\n" +
		"Work test first with focused tests. Confirm the intended failure, then verify the fix. " + writerChecks + "\n" +
		"Use the shell directly for lightweight inspection when permitted. Use command_start for builds, suites and substantial or uncertain load unless the owner explicitly authorizes direct execution within scope. Continue independently until command_end or block with command_wait, " +
		"then read command_result. Estimates guide admission only.\n" +
		"To stream scheduled work use `orrery command run --limit S " +
		"-- COMMAND ARGS...` from this worktree, with the command written as it is in a shell there and S its limit in " +
		"seconds. " +
		"`orrery command run` waits for a machine with room, prints the command's output and exits with the command's " +
		"exit status. A pipeline is `bash -c '...'`, since the command runs its arguments without a shell. " +
		"Estimate unfamiliar work before `--` with optional `--cores N --memory BYTES --gpus N --vram BYTES`; " +
		"omit unknowns and revise from prior pairs, completion errors (actual minus submitted) and `run_estimates`.\n" +
		"For a known sequence of related development commands, propose the remaining exact argv arrays in related on the first command_start. " +
		"In the same turn use the worktree root, same limit and credible common estimates for cores, memory, gpus and vram (explicit zeros for no GPU). Omit related for unknown demand, secrets or proof checks. " +
		"Only the first command starts. Submit each next command separately after the previous one ends, without related. Warden decides whether to cover the sequence." + "\n" +
		writerHistoryHint + "\n" + siblingHint + "\n" +
		"Finish every command before returning. Use command_wait for outstanding IDs. Start no background shell or monitor. " +
		"Ending your turn is your return.\n"
}

// briefLines splits a rendered brief into its lines by position, without their newlines.
func briefLines(t *testing.T, got string) []string {
	t.Helper()
	lines := strings.Split(got, "\n")
	if least := headLines + standingLines + closingLines; len(lines) < least {
		t.Fatalf("brief has %d lines, want at least %d; brief:\n%s", len(lines), least, got)
	}
	return lines
}

// briefRest returns the brief without its standing rules and its last five lines, each line followed by a newline. It
// cuts by position, never by text.
func briefRest(t *testing.T, got string) string {
	t.Helper()
	lines := briefLines(t, got)
	kept := slices.Concat(lines[:headLines], lines[headLines+standingLines:len(lines)-closingLines])
	return strings.Join(kept, "\n") + "\n"
}

// TestBriefEvidenceShown pins each whole brief exactly: a capture item's brief with every section in order, and a
// supplied item's brief with empty sections printing none. Each holds the line saying how its Evidence is judged.
func TestBriefEvidenceShown(t *testing.T) {
	t.Parallel()
	t.Run("the brief says how its Evidence is judged", func(t *testing.T) {
		t.Parallel()
		t.Run("capture item brief renders every section in order", func(t *testing.T) {
			t.Parallel()
			epic := briefEpic()
			epic.Decisions, epic.Turns = nil, nil
			red := store.EvidenceRun{Exit: 1, Verdict: "fails"}
			got := Brief(epic, briefTask(), briefGate(), red, []byte("first line\nlast line\n"), nil, "boom")
			want := "You implement task T4 of epic repo/epic-x (Build the task) in this worktree, whose task base is b4se.\n" +
				"Task: Render brief\n" +
				"Deliverable: brief.go\n" +
				"Owned files (change only these):\n" +
				"- internal/build/brief.go\n" +
				"- internal/build/brief_test.go\n" +
				briefRules +
				"Test changes this task may make to the guarded tests:\n" +
				"- internal/build/brief_test.go\n" +
				briefGuardAndGate +
				"Evidence: the brief renders\n" +
				"Capture: scripts/in-devenv -c 'go test -run Brief ./internal/build/'\n" +
				"The evidence judge reads only the Capture's exit and output, strictly: every clause of Evidence must be " +
				"visibly shown there, such as a named test the -v output shows passing.\n" +
				"Requirements:\n" +
				"- R3: three\n" +
				"- R1: one\n" +
				"Must Not Ship:\n" +
				"- no network\n" +
				"After the gate passes, reviewers judge your commit by these rules:\n" +
				"- floor must: tests use fakes\n" +
				"- floor must not: a real sleep\n" +
				"Red at the base: exit 1, verdict fails\n" +
				"Red log (last 8 KiB):\n" +
				"```\n" +
				"first line\nlast line\n" +
				"\n```\n" +
				"From your previous try on this task: boom\n" +
				briefClose(
					"b4se",
				)
			if rest := briefRest(t, got); rest != want {
				t.Fatalf("brief\n got:\n%s\nwant:\n%s", rest, want)
			}
		})
		t.Run("supplied item brief prints none for empty sections", func(t *testing.T) {
			t.Parallel()
			epic := store.ChangeRow{ID: "repo/epic-x", Title: "Build the task"}
			task := store.ChangeTask{
				Seq:         4,
				Title:       "Render brief",
				Deliverable: "brief.go",
				Gate:        "check",
				Evidence: evidence.Item{
					Supplied:   []string{"a/one.txt", "b/two.txt"},
					Conclusion: "the brief renders",
				},
				Build: store.TaskBuild{Base: "b4se"},
			}
			red := store.EvidenceRun{Exit: 0, Verdict: "holds"}
			got := Brief(epic, task, briefGate(), red, nil, nil, "")
			want := "You implement task T4 of epic repo/epic-x (Build the task) in this worktree, whose task base is b4se.\n" +
				"Task: Render brief\n" +
				"Deliverable: brief.go\n" +
				"Owned files (change only these):\n" +
				"- none\n" +
				briefRules +
				"Test changes this task may make to the guarded tests:\n" +
				"- none\n" +
				briefGuardAndGate +
				"Evidence: the brief renders\n" +
				"Supplied: a/one.txt, b/two.txt\n" +
				"The evidence judge reads only the Supplied files, strictly: every clause of Evidence must be visibly shown " +
				"in them.\n" +
				"Requirements:\n" +
				"- none\n" +
				"Must Not Ship:\n" +
				"- none\n" +
				"After the gate passes, reviewers judge your commit by these rules:\n" +
				"- none\n" +
				"Red at the base: exit 0, verdict holds\n" +
				"Red log (last 8 KiB):\n" +
				"```\n" +
				"\n```\n" +
				briefClose(
					"b4se",
				)
			if rest := briefRest(t, got); rest != want {
				t.Fatalf("brief\n got:\n%s\nwant:\n%s", rest, want)
			}
		})
	})
}

func TestBriefShellWordsQuoteOnlyWhatAShellWouldSplit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"go", "test", "./internal/build/"}, "go test ./internal/build/"},
		{[]string{"scripts/in-devenv", "-c", "just check"}, "scripts/in-devenv -c 'just check'"},
		{[]string{"sh", "-c", "echo 'hi'"}, `sh -c 'echo '\''hi'\'''`},
		{[]string{"printf", ""}, "printf ''"},
		{[]string{"echo", "$HOME"}, "echo '$HOME'"},
	}
	for _, tc := range cases {
		if got := shellWords(tc.argv); got != tc.want {
			t.Errorf("shellWords(%q) = %s, want %s", tc.argv, got, tc.want)
		}
	}
}

func TestBriefCutsRedLogToItsLastEightKiB(t *testing.T) {
	t.Parallel()
	tail := strings.Repeat("b", 8192)
	log := []byte(strings.Repeat("a", 100) + tail)
	got := Brief(briefEpic(), briefTask(), briefGate(), store.EvidenceRun{}, log, nil, "")
	if want := "Red log (last 8 KiB):\n```\n" + tail + "\n```\n"; !strings.Contains(got, want) {
		t.Fatalf("red log not cut to its last 8192 bytes; brief:\n%s", got)
	}
}

func TestBriefPrintsRedStderrAfterRedLog(t *testing.T) {
	t.Parallel()
	red := store.EvidenceRun{Exit: 1, Verdict: "fails"}
	got := Brief(
		briefEpic(),
		briefTask(),
		briefGate(),
		red,
		[]byte("first line\nlast line\n"),
		[]byte("panic: boom\n"),
		"boom",
	)
	want := "Red log (last 8 KiB):\n```\nfirst line\nlast line\n\n```\n" +
		"Red stderr (last 8 KiB):\n```\npanic: boom\n\n```\n" +
		"From your previous try on this task: boom\n"
	if !strings.Contains(got, want) {
		t.Fatalf("red stderr not printed after the red log; brief:\n%s", got)
	}
}

func TestBriefCutsRedStderrToItsLastEightKiB(t *testing.T) {
	t.Parallel()
	tail := strings.Repeat("b", 8192)
	stderr := []byte(strings.Repeat("a", 100) + tail)
	got := Brief(briefEpic(), briefTask(), briefGate(), store.EvidenceRun{}, nil, stderr, "")
	if want := "Red stderr (last 8 KiB):\n```\n" + tail + "\n```\n"; !strings.Contains(got, want) {
		t.Fatalf("red stderr not cut to its last 8192 bytes; brief:\n%s", got)
	}
}

func TestBriefWithoutRedStderrPrintsNoStderrBlock(t *testing.T) {
	t.Parallel()
	red := store.EvidenceRun{Exit: 1, Verdict: "fails"}
	got := Brief(briefEpic(), briefTask(), briefGate(), red, []byte("first line\n"), nil, "")
	if strings.Contains(got, "Red stderr") {
		t.Fatalf("brief for a red run with no stderr log prints a stderr block:\n%s", got)
	}
}

func TestReviewPromptNamesRangeFilesAndRequirements(t *testing.T) {
	t.Parallel()
	task := briefTask()
	task.TestChanges = nil
	got := ReviewPrompt(briefEpic(), task, "floor", "base1", "rev1", store.StepCheck{}, nil)
	want := "Task T4 of epic repo/epic-x (Build the task): Render brief\n" +
		"Deliverable: brief.go\n" +
		"Owned files:\n" +
		"- internal/build/brief.go\n" +
		"- internal/build/brief_test.go\n" +
		"Test changes:\n" +
		"- none\n" +
		reviewDeclared + "\n" +
		"- none\n" +
		"Requirements:\n" +
		"- R3: three\n" +
		"- R1: one\n" +
		reviewEvidenceHeading + "\n" +
		"- T4: the brief renders (capture: scripts/in-devenv -c 'go test -run Brief ./internal/build/')\n" +
		"The change under review is base1..rev1; this worktree is checked out at rev1. Inspect it with `git diff base1 rev1`."
	if got != want {
		t.Fatalf("review prompt\n got:\n%s\nwant:\n%s", got, want)
	}
}

// TestReviewPromptListsOnlyTheTasksOwnEvidence: a task reviewer's prompt lists, under Evidence, the task's own evidence
// item and nothing else, so a Requirement's contract capture, whether a capture, supplied files or a closure item, is
// not shown: the reviewer judges the task's change and its tests as a whole. The Requirements the task claims stay
// under Requirements, each with its text.
func TestReviewPromptListsOnlyTheTasksOwnEvidence(t *testing.T) {
	t.Parallel()
	epic := briefEpic()
	epic.Requirements = []store.ChangeRequirement{
		{ID: "R1", Text: "one", Item: evidence.Item{
			Capture:    []string{"grep", "-n", "Closed by decision", "docs/contract.md"},
			Conclusion: "docs/contract.md names the Closed by decision list",
		}},
		{ID: "R2", Text: "two", Item: evidence.Item{Supplied: []string{"shot.png"}, Conclusion: "the page shows it"}},
		{ID: "R3", Text: "three"},
		{ID: "R4", Text: "four", Item: evidence.Item{Kind: evidence.KindClosure, Conclusion: "F1 no longer holds"}},
	}
	task := briefTask()
	task.Evidence = evidence.Item{}
	task.Requirements = []string{"R1", "R9", "R2", "R3", "R4"}
	got := ReviewPrompt(epic, task, "floor", "base1", "rev1", store.StepCheck{}, nil)
	want := "Requirements:\n" +
		"- R1: one\n" +
		"- R2: two\n" +
		"- R3: three\n" +
		"- R4: four\n" +
		reviewEvidenceHeading + "\n" +
		"- none\n" +
		"The change under review"
	if !strings.Contains(got, want) {
		t.Fatalf("review prompt lists a Requirement's contract capture under Evidence\n got:\n%s\nwant a run of:\n%s",
			got, want)
	}
	for _, shown := range []string{"docs/contract.md", "shot.png", "F1 no longer holds"} {
		if strings.Contains(got, shown) {
			t.Errorf("review prompt shows a Requirement's contract capture (%q):\n%s", shown, got)
		}
	}
}

// TestReviewPromptFloorSaysWhatIsAlreadyProven: the floor reviewer's prompt ends the change with what the build's runs
// already proved: the gate the implementer's commit passed, and the red run at the base and the green run at the
// revision with their exits, verdicts and reasons. A run that has not ended and a gate check that did not pass are left
// out, and another reviewer's prompt has no such section.
func TestReviewPromptFloorSaysWhatIsAlreadyProven(t *testing.T) {
	t.Parallel()
	ended := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	task := briefTask()
	task.Red = &store.EvidenceRun{
		Revision: "base1", Exit: 1, Verdict: "fails", JudgeReason: "TestBrief fails", Ended: ended,
	}
	task.Green = &store.EvidenceRun{Revision: "rev1", Exit: 0, Verdict: "holds", JudgeReason: "TestBrief passes",
		Ended: ended}
	gate := store.StepCheck{Name: "gate", OK: true, Round: 2}
	got := ReviewPrompt(briefEpic(), task, "floor", "base1", "rev1", gate, nil)
	want := "Inspect it with `git diff base1 rev1`.\n" + floorProvenHeading + "\n" +
		"- the task's gate check passed on the implementer's commit in round 2\n" +
		"- the task's capture, red at the base base1: exit 1, verdict fails: TestBrief fails\n" +
		"- the task's capture, green at the revision rev1: exit 0, verdict holds: TestBrief passes"
	if !strings.HasSuffix(got, want) {
		t.Fatalf("floor review prompt\n got:\n%s\nwant it to end:\n%s", got, want)
	}

	task.Green.Ended = time.Time{}
	got = ReviewPrompt(briefEpic(), task, "floor", "base1", "rev1", store.StepCheck{Name: "gate", OK: false}, nil)
	if strings.Contains(got, "green at the revision") || strings.Contains(got, "passed on the implementer's commit") {
		t.Errorf("floor review prompt names an unended green run or a failed gate as proven:\n%s", got)
	}
	if other := ReviewPrompt(briefEpic(), task, "conformance", "base1", "rev1", gate, nil); strings.Contains(other,
		floorProvenHeading) {
		t.Errorf("a reviewer other than the floor is told what is already proven:\n%s", other)
	}
}

func TestReviewPromptEmptySectionsPrintNone(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{ID: "repo/epic-x", Title: "Build the task"}
	task := store.ChangeTask{Seq: 4, Title: "Render brief", Deliverable: "brief.go"}
	got := ReviewPrompt(epic, task, "floor", "base1", "rev1", store.StepCheck{}, nil)
	want := "Task T4 of epic repo/epic-x (Build the task): Render brief\n" +
		"Deliverable: brief.go\n" +
		"Owned files:\n" +
		"- none\n" +
		"Test changes:\n" +
		"- none\n" +
		reviewDeclared + "\n" +
		"- none\n" +
		"Requirements:\n" +
		"- none\n" +
		reviewEvidenceHeading + "\n" +
		"- none\n" +
		"The change under review is base1..rev1; this worktree is checked out at rev1. Inspect it with `git diff base1 rev1`."
	if got != want {
		t.Fatalf("review prompt\n got:\n%s\nwant:\n%s", got, want)
	}
}

// TestReviewersHaveNoRepository_TaskStageGateOutputReviewerOfAnyNameGetsBothSides: a task-stage reviewer that sets
// gate_output, whatever its name, ends its prompt with the gate output section: the candidate gate run the change
// passed, then each base run, each stream verbatim.
func TestReviewersHaveNoRepository_TaskStageGateOutputReviewerOfAnyNameGetsBothSides(t *testing.T) {
	t.Parallel()
	gate := store.StepCheck{
		Name: "gate", OK: true, Detail: "gate exited 0",
		Stdout: "ok  \tgithub.com/joshsymonds/orrery/internal/store\t41.2s\n",
		Stderr: "golangci-lint: 0 issues\n",
	}
	base := []reviewers.GateRun{
		{Label: "scripts/test-budget.sh ./internal/store", Stdout: "test-budget: cost internal/store 190.0\n"},
		{Label: "cost-2", Stderr: "warn: slow\n"},
	}
	wantSection := strings.Join([]string{
		"Gate output: the kept tails of each stream of the gates the change passed, " +
			"and of the same gates run at the epic's base, verbatim.",
		"candidate run: gate",
		"stdout:",
		"ok  \tgithub.com/joshsymonds/orrery/internal/store\t41.2s",
		"stderr:",
		"golangci-lint: 0 issues",
		"base run: scripts/test-budget.sh ./internal/store",
		"stdout:",
		"test-budget: cost internal/store 190.0",
		"stderr: (empty)",
		"base run: cost-2",
		"stdout: (empty)",
		"stderr:",
		"warn: slow",
	}, "\n")
	for _, name := range []string{"rigor", "alpha"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			epic := reviewEpic(name, true)
			got := ReviewPrompt(epic, briefTask(), name, "base1", "rev1", gate, base)
			plain := ReviewPrompt(epic, briefTask(), "plain", "base1", "rev1", gate, base)
			if want := plain + "\n" + wantSection; got != want {
				t.Fatalf("review prompt\n got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// TestReviewersHaveNoRepository_TaskStageNoRunSaysSo: a gate_output reviewer whose task has no passed gate run, or
// whose epic has no base run, is told so in place of those runs.
func TestReviewersHaveNoRepository_TaskStageNoRunSaysSo(t *testing.T) {
	t.Parallel()
	passed := store.StepCheck{Name: "gate", OK: true, Stdout: "PASS\n"}
	cases := []struct {
		name string
		gate store.StepCheck
		want string
	}{
		{
			name: "no passed gate run and no base run",
			want: "candidate: the change has no kept gate run.\n" +
				"base: the epic's base run did not run or has not ended.",
		},
		{
			name: "no base run",
			gate: passed,
			want: "candidate run: gate\nstdout:\nPASS\nstderr: (empty)\n" +
				"base: the epic's base run did not run or has not ended.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ReviewPrompt(reviewEpic("rigor", true), briefTask(), "rigor", "base1", "rev1", tc.gate, nil)
			if !strings.HasSuffix(got, "\n"+tc.want) {
				t.Fatalf("review prompt does not end with\n%s\nprompt:\n%s", tc.want, got)
			}
		})
	}
}

// TestReviewersHaveNoRepository_TaskStageReviewerWithoutGateOutputGetsNoSection: a reviewer that does not set
// gate_output gets no gate output section, whatever gate check and base runs it is given. The prompt is the one it has
// with neither, except that the floor reviewer's ends with the line that the gate passed, and none of its output.
func TestReviewersHaveNoRepository_TaskStageReviewerWithoutGateOutputGetsNoSection(t *testing.T) {
	t.Parallel()
	epic := reviewEpic("rigor", false)
	gate := store.StepCheck{Name: "gate", OK: true, Stdout: "test-budget: internal/store 212 cpu-s > 160 (+33%)\n"}
	base := []reviewers.GateRun{{Label: "cost", Stdout: "test-budget: cost internal/store 190.0\n"}}
	for _, tc := range []struct{ name, gateLines string }{
		{"floor", "\n" + floorProvenHeading + "\n- the task's gate check passed on the implementer's commit in round 0"},
		{"rigor", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ReviewPrompt(epic, briefTask(), tc.name, "base1", "rev1", gate, base)
			if strings.Contains(got, "Gate output:") || strings.Contains(got, "test-budget") {
				t.Fatalf("review prompt of %s carries the gate output:\n%s", tc.name, got)
			}
			want := ReviewPrompt(epic, briefTask(), tc.name, "base1", "rev1", store.StepCheck{}, nil) + tc.gateLines
			if got != want {
				t.Fatalf("review prompt of %s with the gate and base runs\n got:\n%s\nwant:\n%s", tc.name, got, want)
			}
		})
	}
}

// fixtureBrief is the brief of briefTask under briefEpic, with no red stderr and no previous try.
func fixtureBrief() string {
	return Brief(briefEpic(), briefTask(), briefGate(), store.EvidenceRun{}, nil, nil, "")
}

// assertLinesAt fails the test unless the brief's lines from position at are want, one line each.
func assertLinesAt(t *testing.T, lines []string, at int, want ...string) {
	t.Helper()
	if at < 0 || at+len(want) > len(lines) {
		t.Fatalf("brief has %d lines, so lines %d to %d do not exist", len(lines), at, at+len(want)-1)
	}
	if got := lines[at : at+len(want)]; !slices.Equal(got, want) {
		t.Fatalf("brief lines from %d\n got:\n%s\nwant:\n%s", at, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestBriefCarriesTaskAndStandingRules: the brief carries the task and the rules a commit is rejected for, and no
// decision the epic or its turns hold. Each subtest asserts its own lines of the fixture brief exactly, by position:
// the lines briefRest leaves out.
func TestBriefCarriesTaskAndStandingRules(t *testing.T) {
	t.Parallel()
	t.Run("a brief for a task whose epic and turns hold decisions lists none of them", func(t *testing.T) {
		t.Parallel()
		epic := briefEpic()
		if len(epic.Decisions) == 0 || len(epic.Turns[0].Decisions) == 0 {
			t.Fatal("the fixture holds no decisions to test against")
		}
		got := Brief(epic, briefTask(), briefGate(), store.EvidenceRun{}, nil, nil, "")
		for _, text := range []string{"use sqlite", "keep it simple", "split later", "Decisions:"} {
			if strings.Contains(got, text) {
				t.Errorf("brief carries %q; brief:\n%s", text, got)
			}
		}
	})
	t.Run("the standing rules come before the Deliverable", func(t *testing.T) {
		t.Parallel()
		lines := briefLines(t, fixtureBrief())
		// The standing rules fill lines 2 to 8, and briefRest pins the Deliverable on the line after them.
		assertLinesAt(t, lines, headLines, "Standing rules a commit is rejected for:")
		assertLinesAt(t, lines, headLines+2,
			"- editing, renaming, or deleting an existing test the Deliverable does not name, other than a declared "+
				"gate-needed change",
			"- a test that repeats an existing assertion or passes with the change removed",
			"- a real timer or clock in a test",
			"- an Evidence clause left unproved",
			"- dead code, an unhandled error, a skip, or a suppressed check",
		)
	})
	t.Run("the standing rules name tidying and already-broken code as rejected", func(t *testing.T) {
		t.Parallel()
		lines := briefLines(t, fixtureBrief())
		assertLinesAt(t, lines, headLines+1,
			"- changing anything the Deliverable does not ask for, including tidying, reformatting, or fixing code or "+
				"tests that are already broken, other than a declared gate-needed change; this overrides any standing "+
				"instruction to fix what you find")
	})
	t.Run(
		"the brief lists the gate-needed changes earlier tries declared after the gate-needed rule",
		func(t *testing.T) {
			t.Parallel()
			task := briefTask()
			task.GateChanges = []store.GateChange{
				{Path: "internal/enginehost/record.go", Reason: "check_changed fails on a -race report"},
				{Path: "internal/build/brief_test.go", Reason: "the change moves this test's expected text"},
			}
			got := Brief(briefEpic(), task, briefGate(), store.EvidenceRun{}, nil, nil, "")
			want := "as the owned files rule says.\n" +
				"Gate-needed changes declared on this task so far:\n" +
				"- internal/enginehost/record.go: check_changed fails on a -race report\n" +
				"- internal/build/brief_test.go: the change moves this test's expected text\n" +
				"Evidence: the brief renders\n"
			if !strings.Contains(got, want) {
				t.Fatalf("brief lacks the declared gate-needed changes after the rule; brief:\n%s", got)
			}
		},
	)
	t.Run("the brief says to run the Capture before committing", func(t *testing.T) {
		t.Parallel()
		lines := briefLines(t, fixtureBrief())
		// The Capture is the first of the closing lines; the commit instruction is the second, pinned below.
		assertLinesAt(t, lines, len(lines)-closingLines,
			"Run the Capture, when Evidence names one, and wait for it to finish before committing.")
	})
	t.Run("the brief says to commit on top and never amend", func(t *testing.T) {
		t.Parallel()
		lines := briefLines(t, fixtureBrief())
		assertLinesAt(t, lines, len(lines)-closingLines+1,
			"Commit your work on top of the start commit b4se, never amend or rewrite a commit, then return status "+
				"done with commit set to the full id of HEAD and a short summary.")
	})
	t.Run("the brief defines needs_context and blocked", func(t *testing.T) {
		t.Parallel()
		lines := briefLines(t, fixtureBrief())
		assertLinesAt(t, lines, len(lines)-closingLines+2,
			"needs_context means the work needs facts you do not have, named in summary. "+
				"blocked means the task cannot be done as written. Return one of them, with the reason in summary, when you "+
				"cannot finish.")
	})
	t.Run("the brief says to put anything asked in question", func(t *testing.T) {
		t.Parallel()
		lines := briefLines(t, fixtureBrief())
		assertLinesAt(t, lines, len(lines)-closingLines+3,
			"Anything you ask, a decision you cannot make yourself or a proposed design you want confirmed, goes in "+
				"question, whatever your status. The orchestrator decides the question before your commit is checked, so a "+
				"return with a question is not guarded.")
	})
	const takenOut = "the brief says files outside the owned files may be taken out or declared in declared_files"
	t.Run(takenOut, func(t *testing.T) {
		t.Parallel()
		lines := briefLines(t, fixtureBrief())
		assertLinesAt(t, lines, len(lines)-closingLines+4,
			"A commit that changes a file outside the owned files and not declared in declared_files "+
				"is sent back: take that file out of the commit, or declare it in declared_files "+
				"with its reason.")
	})
}

// TestStepSendBackReviewPromptCarriesTestChanges: the review a send-back's reviewers judge by names the task's test
// changes, after its files.
func TestStepSendBackReviewPromptCarriesTestChanges(t *testing.T) {
	t.Parallel()
	t.Run("ReviewPrompt carries the task's Test changes", func(t *testing.T) {
		t.Parallel()
		task := briefTask()
		task.TestChanges = []string{"internal/build/brief_test.go", "internal/build/floor_test.go"}
		got := ReviewPrompt(briefEpic(), task, "floor", "base1", "rev1", store.StepCheck{}, nil)
		want := "Owned files:\n" +
			"- internal/build/brief.go\n" +
			"- internal/build/brief_test.go\n" +
			"Test changes:\n" +
			"- internal/build/brief_test.go\n" +
			"- internal/build/floor_test.go\n" +
			reviewDeclared + "\n" +
			"- none\n" +
			"Requirements:\n"
		if !strings.Contains(got, want) {
			t.Fatalf("review prompt lacks the Test changes after Files; review prompt:\n%s", got)
		}
	})
	t.Run(
		"ReviewPrompt lists the gate-needed changes the implementer declared after the Test changes",
		func(t *testing.T) {
			t.Parallel()
			task := briefTask()
			task.GateChanges = []store.GateChange{
				{
					Path:   "cmd/orreryd/callerevent_wiring_test.go",
					Reason: "the wake moves the delivery this test expects",
				},
			}
			got := ReviewPrompt(briefEpic(), task, "floor", "base1", "rev1", store.StepCheck{}, nil)
			want := "- internal/build/brief_test.go\n" +
				reviewDeclared + "\n" +
				"- cmd/orreryd/callerevent_wiring_test.go: the wake moves the delivery this test expects\n" +
				"Requirements:\n"
			if !strings.Contains(got, want) {
				t.Fatalf("review prompt lacks the declared gate-needed changes; review prompt:\n%s", got)
			}
		},
	)
}

// bulletsUnder returns the bullet lines directly under the line heading of got, without their "- " prefix, and whether
// got holds heading as a line.
func bulletsUnder(got, heading string) ([]string, bool) {
	lines := strings.Split(got, "\n")
	at := slices.Index(lines, heading)
	if at < 0 {
		return nil, false
	}
	var items []string
	for _, line := range lines[at+1:] {
		item, bullet := strings.CutPrefix(line, "- ")
		if !bullet {
			break
		}
		items = append(items, item)
	}
	return items, true
}

// assertHeadedBy fails the test unless got holds heading as a line directly followed by the bullets want, and holds no
// line equal to old.
func assertHeadedBy(t *testing.T, got, heading string, want []string, old string) {
	t.Helper()
	items, ok := bulletsUnder(got, heading)
	if !ok {
		t.Fatalf("prompt lacks the line %q; prompt:\n%s", heading, got)
	}
	if !slices.Equal(items, want) {
		t.Fatalf("bullets under %q = %q, want %q; prompt:\n%s", heading, items, want, got)
	}
	if slices.Contains(strings.Split(got, "\n"), old) {
		t.Fatalf("prompt still holds the line %q; prompt:\n%s", old, got)
	}
}

// TestBriefPromptsTightened: the brief and the ReviewPrompt head a task's files as owned files, and the brief says
// Must Not Ship where it said Exclusions.
func TestBriefPromptsTightened(t *testing.T) {
	t.Parallel()
	t.Run("the brief heads the task's file list as owned files", func(t *testing.T) {
		t.Parallel()
		got := Brief(briefEpic(), briefTask(), briefGate(), store.EvidenceRun{}, nil, nil, "")
		assertHeadedBy(t, got, "Owned files (change only these):", briefTask().Files, "Change only these files:")
	})
	t.Run("the brief says Must Not Ship where it said Exclusions", func(t *testing.T) {
		t.Parallel()
		got := Brief(briefEpic(), briefTask(), briefGate(), store.EvidenceRun{}, nil, nil, "")
		assertHeadedBy(t, got, "Must Not Ship:", briefEpic().Exclusions, "Exclusions:")
	})
	t.Run("ReviewPrompt heads its file list as owned files", func(t *testing.T) {
		t.Parallel()
		got := ReviewPrompt(briefEpic(), briefTask(), "floor", "base1", "rev1", store.StepCheck{}, nil)
		assertHeadedBy(t, got, "Owned files:", briefTask().Files, "Files:")
	})
}

func TestImplementerSchemaRequiresStatusAndSummary(t *testing.T) {
	t.Parallel()
	var schema struct {
		Type       string   `json:"type"`
		Required   []string `json:"required"`
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(ImplementerSchema), &schema); err != nil {
		t.Fatalf("ImplementerSchema is not JSON: %v", err)
	}
	if schema.Type != "object" {
		t.Fatalf("type = %q, want object", schema.Type)
	}
	if want := []string{"status", "summary"}; !slices.Equal(schema.Required, want) {
		t.Fatalf("required = %v, want %v", schema.Required, want)
	}
	if want := []string{"done", "needs_context", "blocked"}; !slices.Equal(schema.Properties["status"].Enum, want) {
		t.Fatalf("status enum = %v, want %v", schema.Properties["status"].Enum, want)
	}
	if _, ok := schema.Properties["commit"]; !ok {
		t.Fatalf("properties lack commit: %v", schema.Properties)
	}
}

func TestWriterHistoryHints(t *testing.T) {
	t.Parallel()
	for _, prompt := range []string{fixtureBrief(), measuredPointer("project")} {
		for _, want := range []string{`command_metrics {"part":"writer"}`, "source", "proof"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("missing %q", want)
			}
		}
	}
}

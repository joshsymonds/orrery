package interpret

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestIntegrationReturnInterfaces(t *testing.T) {
	t.Parallel()
	for _, schema := range []string{TaskIntegratorSchema, TakeMainSchema, OrdinaryIntegratorSchema, releaseStepSchema, releaseJudgeSchema} {
		var shape struct {
			Properties           map[string]json.RawMessage
			AdditionalProperties *bool
		}
		if err := json.Unmarshal([]byte(schema), &shape); err != nil {
			t.Fatal(err)
		}
		if shape.AdditionalProperties == nil || *shape.AdditionalProperties {
			t.Error("open schema")
		}
		for _, field := range []string{"commit", "commits", "checks", "verdict"} {
			if _, found := shape.Properties[field]; found {
				t.Errorf("still requesting %s", field)
			}
		}
	}
}

func TestIntegrationReturnUsesCheckout(t *testing.T) {
	t.Parallel()
	c := newTaskClash(t)
	merge := c.start(t)
	check := taskCheckOf(t, merge)
	clash := []byte(`{"status":"clash","explanation":"two incompatible public interfaces"}`)
	if got := check(t.Context(), clash); len(got) > 0 {
		t.Errorf("clash refused %q", got)
	}
	resolveTaskMerge(t, merge.worktree, "both\n")
	taskMergeCommit(t, merge.worktree, c.revision)
	if got := check(t.Context(), []byte(`{"status":"done","explanation":"both inputs kept"}`)); len(got) > 0 {
		t.Errorf("merge refused %q", got)
	}
	for _, raw := range []string{
		`{"status":"done","explanation":" "}`,
		`{"status":"clash","explanation":"x","other_changes":[]}`,
		`{"status":"done","explanation":"x","other_changes":[{"path":"ghost","reason":"needed"}]}`,
	} {
		if got := check(t.Context(), []byte(raw)); len(got) == 0 {
			t.Errorf("accepted %s", raw)
		}
	}
	release, err := integratorCheck(t.Context(), hostexec.NewLocal(), merge, integratorFacts{})
	if err != nil {
		t.Fatal(err)
	}
	done := []byte(`{"status":"done","resolutions":[{"path":"notes","took":"both","kept":"both notes"},` +
		`{"path":"README","took":"both","kept":"both instructions"}],"evidence":"no interface changes"}`)
	if got := release(t.Context(), done); len(got) > 0 {
		t.Errorf("release merge refused %q", got)
	}
	for _, raw := range []string{
		`{"status":"blocked","evidence":"stop","gates":[]}`,
		`{"status":"blocked","unresolved":[{"path":"a","side":"candidate","origin":"rename","candidate":"edit","decision":" "}]}`,
	} {
		if got := release(t.Context(), []byte(raw)); len(got) == 0 {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestReleaseStepRejectsMovedCheckedHead(t *testing.T) {
	t.Parallel()
	repo := mergeRepo(t)
	start := nodeGit(t, repo, "rev-parse", "HEAD")
	row := store.StepRow{
		Schema:    releaseStepSchema,
		End:       "done",
		Status:    "done",
		Revision:  start,
		Workspace: repo,
		Result:    `{"status":"done","evidence":"observed target"}`,
		LoopRound: 1,
		Checks:    []store.StepCheck{{Round: 1, Name: "head", OK: true, Revision: start}},
	}
	check := func(want bool) {
		t.Helper()
		_, why, err := releaseStepEnd(t.Context(), hostexec.NewLocal(), repo, start, row, "")
		if err != nil || (why == "") != want || !want && !strings.Contains(why, "HEAD") {
			t.Errorf("accepted=%v want %v, reason %q err %v", why == "", want, why, err)
		}
	}
	check(true)
	commitIn(t, repo, "moved")
	check(false)
	row.LoopRound++
	check(false)
}

func TestReadoptTaskMergeChecksAssignment(t *testing.T) {
	t.Parallel()
	w := newRoundWorld(t)
	row, err := w.s.Step(t.Context(), w.roundID(1))
	if err != nil {
		t.Fatal(err)
	}
	readopt := ReadoptCheck(w.s, hostexec.LocalHosts())
	check, err := readopt(t.Context(), row)
	if err != nil || check == nil {
		t.Fatalf("lost task return check: %v", err)
	}
	if got := check(t.Context(), []byte(`{"status":"clash","explanation":" "}`)); len(got) == 0 {
		t.Error("blank clash accepted on restart")
	}
	row.Revision = w.second
	if _, err := readopt(t.Context(), row); err == nil {
		t.Error("readopted another assignment")
	}
}

func TestReleaseStepCheckedRangeAndJudge(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	mergeRemote(t, w.repo)
	nodeEpicBranch(t, w.repo, "epic.txt")
	w.createEpic(runEpic, store.PhaseClean, tagStep())
	w.pass()
	id := w.stepID(1)
	first := commitIn(t, w.stepWorktree(id), "one")
	second := commitIn(t, w.stepWorktree(id), "two")
	w.endStep(id, "done", "done", map[string]any{"status": "done", "evidence": "published external tag v1"})
	w.pass()
	runs := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartStep)
	if len(runs) != 1 || !runs[0].Passed || strings.Join(runs[0].Commits, ",") != first+","+second {
		t.Fatalf("wrong range: %+v", runs)
	}
	prompt := w.started(w.judgeID()).Prompt
	if !strings.Contains(prompt, first+", "+second) || !strings.Contains(prompt, "external tag v1") {
		t.Fatal("lost local commits or external evidence")
	}
}

func TestMergeHeadReceiptIsRoundBound(t *testing.T) {
	t.Parallel()
	row := store.StepRow{End: "done", LoopRound: 2, Checks: []store.StepCheck{
		{Round: 1, Name: "head", OK: true, Revision: "earlier"},
		{Round: 2, Name: "head", OK: true, Revision: "current"},
	}}
	if checkedHead(row) != "current" {
		t.Fatal("lost current round")
	}
	for _, extra := range []store.StepCheck{
		{Round: 2, Name: "clean", OK: false},
		{Round: 2, Name: "head", OK: true, Revision: "different"},
	} {
		copyRow := row
		copyRow.Checks = append(copyRow.Checks, extra)
		if checkedHead(copyRow) != "" {
			t.Fatal("credited failed or ambiguous round")
		}
	}
}

func TestReleaseLegacyJudgeAndStep(t *testing.T) {
	t.Parallel()
	answer := releaseJudgeResult{Released: true, Uncovered: []string{}}
	row := store.StepRow{
		Schema: legacyReleaseJudgeSchema,
		End:    "done",
		Result: `{"status":"done","released":true,"uncovered":[]}`,
	}
	if why := releaseJudgeReason(row, answer, ""); why != "" {
		t.Error(why)
	}
	row.Schema = releaseJudgeSchema
	if why := releaseJudgeReason(row, answer, ""); why == "" {
		t.Error("new judge supplied uncovered on success")
	}
}

func TestIntegrationReturnContext(t *testing.T) {
	t.Parallel()
	lines, err := integratorContract(store.ChangeRow{ID: "project/change"})
	if err != nil || !strings.Contains(strings.Join(lines, "\n"), "project/change") {
		t.Fatalf("missing change_get id: %q %v", lines, err)
	}
}

func TestEarlierReviewContinuation(t *testing.T) {
	t.Parallel()
	earlier := earlierReview{step: "review-id", ret: strings.Repeat("x", earlierReturnMax+1)}
	lines := earlierReviewLines([]earlierReview{earlier})
	if !strings.Contains(strings.Join(lines, "\n"), "step_result id review-id") {
		t.Fatalf("no way to recover full earlier verdict: %v", lines)
	}
}

// These are the raw schema literals stored by 540fbfae2, including their exact whitespace.
func legacySchemaFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/540fbfae2/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMergeLegacyVerdicts(t *testing.T) {
	t.Parallel()
	for _, role := range []struct{ name, current, digest string }{
		{"task_integrator", TaskIntegratorSchema, oldTaskSchema},
		{"takemain", TakeMainSchema, oldTakeMainSchema},
	} {
		t.Run(role.name, func(t *testing.T) {
			t.Parallel()
			schema := legacySchemaFixture(t, role.name)
			for _, want := range []struct{ verdict, commit string }{
				{verdictMerged, "original-head"}, {verdictClash, ""},
			} {
				row := store.StepRow{Schema: schema, End: "done", Status: "done",
					Result: `{"status":"done","verdict":"` + want.verdict + `","commit":"` + want.commit +
						`","explanation":"original","other_changes":[]}`}
				ret, reason := decodeTaskReturn(row, role.current, role.digest)
				if reason != "" || !ret.legacy || ret.Verdict != want.verdict || ret.Commit != want.commit {
					t.Fatalf("legacy %q: %+v %s", want.verdict, ret, reason)
				}
				row.Schema = role.current
				if _, refusal := decodeTaskReturn(row, role.current, role.digest); refusal == "" {
					t.Error("accepted legacy verdict on current offer")
				}
			}
		})
	}
}

func TestStoredLegacyReleaseIntegrator(t *testing.T) {
	t.Parallel()
	row := store.StepRow{Schema: legacySchemaFixture(t, "release_integrator"), End: "done", Status: "done",
		Result: `{"status":"done","commit":"original-head","resolutions":[],"other_changes":[],
			"checks":[{"command":"test","result":"passed"}],"gates":[],"reviews":[],"unresolved":[],"evidence":"merged"}`}
	ret, err := storedIntegratorReturn(row)
	if err != nil || !ret.legacy || ret.Commit != "original-head" || len(ret.Checks) != 1 ||
		ret.Checks[0].Result != "passed" {
		t.Fatalf("legacy release merge: %+v %v", ret, err)
	}
	row.Schema = OrdinaryIntegratorSchema
	if _, err = storedIntegratorReturn(row); err == nil {
		t.Error("accepted legacy commit and checks on current offer")
	}
}

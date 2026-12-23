package planner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// originSection returns the lines of the Origin section of prompt, and whether prompt has one.
func originSection(prompt string) ([]string, bool) {
	_, after, found := strings.Cut(prompt, "\n## Origin\n")
	if !found {
		return nil, false
	}
	section, _, _ := strings.Cut(after, "\n## ")
	return strings.Split(strings.TrimRight(section, "\n"), "\n"), true
}

// requireOrigin asserts that prompt holds an Origin section of exactly the lines want.
func requireOrigin(t *testing.T, prompt string, want ...string) {
	t.Helper()
	got, found := originSection(prompt)
	if !found {
		t.Fatalf("prompt has no Origin section, want %q", want)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Origin section = %q, want %q", got, want)
	}
}

// TestTakeMainActionCheck: a take_main action with an empty args object and a reason passes the return check, and one
// that names a field is refused, since the kind uses none.
func TestTakeMainActionCheck(t *testing.T) {
	t.Parallel()
	raw := handOverReturn(`{"kind":"take_main","args":"{}","reason":"main holds the new gate script"}`)
	if got := checkHandOverReturn(t, raw); len(got) != 0 {
		t.Errorf("Check of a take_main = %q, want none", got)
	}
	raw = handOverReturn(`{"kind":"take_main","args":"{\"task\": 1}","reason":"main holds the new gate script"}`)
	got := checkHandOverReturn(t, raw)
	if len(got) != 1 || !strings.HasPrefix(got[0], `actions[0] "take_main" task: `) {
		t.Errorf("Check of a take_main that names a task = %q, want one refusal of its task", got)
	}
}

// TestTakeMainRoleSaysWhatTheActionDoes: the role text lists take_main among the actions with its empty args, and says
// what the engine does for it: the merge, the checks on it, what moves, what a conflict and a failure cost, when it
// starts, what happens to a task building meanwhile, and where it is refused. It names the Origin section.
func TestTakeMainRoleSaysWhatTheActionDoes(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{
		"hand_over {}, take_main {}, change_approach",
		"take_main merges origin's default branch into the Change's stored base and runs every Done gate of the Change",
		"reproduces selected tests on the incoming base for independent review",
		"the Change's branch and stored base move to the merge and its base moves to the commit of origin's default " +
			"branch that was merged",
		"A merge that conflicts costs a resolver step",
		"moves nothing and wakes you with why, naming the conflicted paths",
		"the run stays open and integration waits",
		"Do not move the branch or queue another take_main",
		"It starts once no batch is being integrated, and a task building on the old stored base composes onto the " +
			"new one in its batch",
		"It is refused for a Change in release or in a final phase",
		"The Origin section says how many commits origin's default branch is past the Change's base",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}

// TestPlannerPromptCountsOriginPastTheBase: each turn reads origin's default branch through a real fetch, and its prompt
// says how many commits the branch is past the epic's base. The first turn's epic has no task, so its base is at
// origin's main: 0 commits. The epic then holds a task and keeps its base while origin's main moves on by one commit and
// then by a second, and the prompts of the turns that follow count 1 commit and 2 commits.
func TestPlannerPromptCountsOriginPastTheBase(t *testing.T) {
	t.Parallel()
	repo := newBaseStartRepo(t)
	s := openRunnerStore(t)
	createBaseStartEpic(t, s, repo)
	steps := newFakeSteps()
	steps.watchStore(s)
	runner := startKeptRunner(t, s, steps)

	first := endKeptTurn(t, s, steps, 1, validPlan)
	requireOrigin(t, first.Prompt,
		"Origin's default branch is at "+repo.base+", 0 commits past the epic's base "+repo.base+".")

	one := advanceOrigin(t, repo)
	kickBaseStartEpic(t, s, runner)
	second := endKeptTurn(t, s, steps, 2, emptyPlan)
	requireOrigin(t, second.Prompt,
		"Origin's default branch is at "+one+", 1 commit past the epic's base "+repo.base+".")

	two := advanceOrigin(t, repo)
	kickBaseStartEpic(t, s, runner)
	third := endKeptTurn(t, s, steps, 3, emptyPlan)
	requireOrigin(t, third.Prompt,
		"Origin's default branch is at "+two+", 2 commits past the epic's base "+repo.base+".")
	requireBaseAt(t, s, repo.base)
}

// TestPlannerPromptSaysWhenOriginWasNotRead: a fetch of origin's default branch that fails, or passes its time bound,
// leaves the count unknown, and the Origin section says so with why. The fetch is faked, and handed a bounded context.
func TestPlannerPromptSaysWhenOriginWasNotRead(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		fetch func(ctx context.Context, repository string) (string, error)
		why   string
	}{
		{"failed", func(context.Context, string) (string, error) {
			return "", errors.New("origin refused the fetch")
		}, "the fetch of origin's default branch failed: origin refused the fetch"},
		{"past its bound", func(ctx context.Context, _ string) (string, error) {
			if _, bounded := ctx.Deadline(); !bounded {
				return "", errors.New("the fetch has no time bound")
			}
			return "", context.DeadlineExceeded
		}, "the fetch of origin's default branch passed its time bound of 1m0s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := newBaseStartRepo(t)
			s := openRunnerStore(t)
			createBaseStartEpic(t, s, repo)

			started := runBaseStartTurn(t, s, tc.fetch)

			requireOrigin(t, started.Prompt,
				"How far origin's default branch is past the epic's base "+repo.base+" is not known: "+tc.why+".")
		})
	}
}

// TestPlannerPromptNamesATakeMainThatHasNotEnded: an epic with a request to take main whose run has not ended says so
// in the Origin section of its turn's prompt, so its planner asks for no second one. A runner with no OriginHead reads
// nothing of origin, so that line is the section's only one, and an epic with no request has no Origin section.
func TestPlannerPromptNamesATakeMainThatHasNotEnded(t *testing.T) {
	t.Parallel()
	repo := newBaseStartRepo(t)
	s := openRunnerStore(t)
	createBaseStartEpic(t, s, repo)
	maker := store.Maker{By: store.MakerOwner}
	if err := s.TakeMain(t.Context(), baseStartEpic, "main holds the new gate script", maker, claimedAt()); err != nil {
		t.Fatalf("TakeMain: %v", err)
	}

	started := runBaseStartTurn(t, s, nil)

	requireOrigin(t, started.Prompt, "A take main asked for has not ended: it starts once no batch is being "+
		"integrated, and its end is told to the epic.")
	if _, found := originSection(promptOf(t, syntheticEpic(), 2, syntheticTriggers())); found {
		t.Errorf("a prompt rendered with nothing read of origin has an Origin section, want none")
	}
}

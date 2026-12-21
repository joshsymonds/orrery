package planner

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// waitRoleNow is the fake clock the wait subtests prompt their turns at. Nothing in them reads the real time.
func waitRoleNow() time.Time {
	return time.Date(2026, time.November, 30, 9, 0, 0, 0, time.UTC)
}

// The sections and the park line the wait subtests look for in a prompt.
const (
	waitRoleSectionWait  = "\n## Wait\n"
	waitRoleSectionChain = "\n## Park chain\n"
)

// waitRoleWait returns the standing wait of the subtests: invented epic epic-2 and a repository, of which the ref
// condition last read a commit that does not hold. Its next check is 12 minutes after waitRoleNow and its deadline 3
// hours after it.
func waitRoleWait() store.Wait {
	return store.Wait{
		Epic: "epic-1", Seq: 4, For: "the release candidate to carry the fix",
		Until: []store.WaitCondition{
			{Epic: "epic-2"},
			{Repository: "/work/fixture-repo", Ref: "origin/release", Path: "VERSION"},
		},
		Decision: "decision-w4", Start: waitRoleNow().Add(-time.Hour),
		Check: store.DefaultWaitCheck, Max: store.DefaultWaitMax,
		NextCheck: waitRoleNow().Add(12 * time.Minute), Deadline: waitRoleNow().Add(3 * time.Hour),
		Checks: 6, Wakes: 2, State: "standing",
		Seen: []string{"", store.NotHeldReading("origin/release at 9c1d2e3")},
	}
}

// waitRoleHeld returns what the subtests' epic holds when a turn is prompted with a wait standing.
func waitRoleHeld() Held {
	return Held{Wait: waitRoleWait(), Waiting: true, At: waitRoleNow()}
}

// waitRolePrompt returns the prompt of turn of epic woken by triggers, holding held, and fails the test if it errs.
func waitRolePrompt(t *testing.T, epic store.ChangeRow, triggers []store.EpicTrigger, held Held) string {
	t.Helper()
	prompt, err := Prompt(epic, 3, triggers, nil, nil, held, store.ParkHistory{})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	return prompt
}

// waitRoleAsserts fails the test for each of wants that text lacks.
func waitRoleAsserts(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q", want)
		}
	}
}

// TestWaitRoleText asserts that the role text says how to wait, check and end a wait, and that every choice is carried
// out, and that the prompt shows a wait and a planner park to the turn that holds them.
func TestWaitRoleText(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	t.Run("role_gives_wait_action", func(t *testing.T) {
		t.Parallel()
		waitRoleAsserts(t, role,
			`wait {"for": "<the words it waits for>", "until": [<conditions>], `+
				`"check": "<a Go duration>", "max": "<a Go duration>"}`,
			"A wait holds the Change to conditions the engine reads",
			"You declare one with the wait action, or with a choice to wait.",
			"you choose other values when the case calls for it",
		)
	})
	t.Run("role_gives_defaults", func(t *testing.T) {
		t.Parallel()
		waitRoleAsserts(t, role,
			"check is 30m and max is 8h when a wait leaves them out",
			"with a check no longer than its max",
		)
	})
	t.Run("role_gives_conditions", func(t *testing.T) {
		t.Parallel()
		waitRoleAsserts(t, role,
			`{"epic": "<Change id>"}, which holds once that Change reaches an end phase `+
				`(released, done, ended_with_gaps or closed)`,
			`{"repository": "<absolute path>", "ref": "<origin ref>", "contains": "<commit id>"}, `+
				`which holds when the ref's commit contains that commit`,
			`{"repository", "ref", "path"}, which holds when the ref's tree has the path`,
			`{"repository", "ref", "path", "text"}, which holds when that path is a file with the text in it`,
			"A condition never names the Change the wait holds.",
			"A Change condition is judged on every wake of the engine.",
			"A ref condition is read when the wait is stored, at each check, after a release step passes, "+
				"when a Change reaches an end phase, and at orrery's start,",
			"so a ref moved outside any orrery release is seen at the wait's next check.",
		)
	})
	t.Run("role_gives_check_judgement", func(t *testing.T) {
		t.Parallel()
		waitRoleAsserts(t, role,
			"Each check wakes you with a trigger.",
			"At each check you judge whether the wait is done:",
			"revise_dependencies and split with dependents preserve the standing wait.",
			"Other non-wait actions end it when carried out.",
			"return complete with no actions, including any final tasks.",
			"Saving that turn ends the wait and overtakes its open deadline question together.",
			"you keep it by returning no action and outcome wait,",
			"or you change it with a new wait, which replaces the first and keeps its start, "+
				"so its deadline is that start plus the new max.",
		)
	})
	t.Run("role_gives_deadline", func(t *testing.T) {
		t.Parallel()
		waitRoleAsserts(t, role,
			"At the deadline the owner is asked, with the conditions as last read.",
			"When nothing but time is missing, you wait on your own judgement and ask the owner nothing:",
			"you ask only for an owner's call, as a catastrophe question.",
		)
	})
	t.Run("role_declares_waits_and_releases", func(t *testing.T) {
		t.Parallel()
		waitRoleAsserts(t, role,
			"A choice to wait declares waits,",
			"A choice to resume a release its judge stopped declares releases,",
			"Every other choice is one your next turn carries out with an action, "+
				"never one that asks the answerer to act elsewhere,",
			"its choice to resume declares releases, so its answer resumes the release, which runs the judge again.",
			"waits, the wait a choice to wait holds the Change to,",
			"releases, true on a choice to resume a release its judge stopped and false on every other choice;",
		)
	})
	t.Run("role_outcome_wait", func(t *testing.T) {
		t.Parallel()
		waitRoleAsserts(t, role,
			"wait only when this turn asks a catastrophe question or a question stands, or a wait stands.",
			"A complete plan holds no wait or unanswered planner question.",
			"while a wait stands a return with no action and no question keeps the park.",
		)
	})
	t.Run("role_names_no_count", func(t *testing.T) {
		t.Parallel()
		waitRoleAsserts(t, role+gapsRole,
			"A gap takes as many planner turns as it needs, and no count stops it",
			"A gap turn that changes nothing gets no further round:",
			"You judge whether a park is the same problem back, as its chain shows it,",
			"no count of parks makes it the owner's call.",
		)
		for _, gone := range []string{"park_recurs", "park_new", "two-turn", "two turns"} {
			if strings.Contains(role, gone) {
				t.Errorf("role text still names %q", gone)
			}
		}
	})
	t.Run("prompt_shows_wait_on_check", func(t *testing.T) {
		t.Parallel()
		triggers := []store.EpicTrigger{{
			ID: "wait-check:4:6", Cause: "Check 6 of wait 4, for \"the release candidate to carry the fix\".",
			State: "claimed", Turn: 3,
		}}
		prompt := waitRolePrompt(t, syntheticEpic(), triggers, waitRoleHeld())
		waitRoleAsserts(t, prompt,
			waitRoleSectionWait,
			"Waits for: the release candidate to carry the fix.",
			"Conditions as last read:\n- epic epic-2: not read yet\n"+
				"- ref origin/release of /work/fixture-repo, path VERSION: "+
				`last read "does not hold: origin/release at 9c1d2e3"`,
			"Changed since the last check:\n- none: no condition's reading woke the planner this turn",
			"Checks: 6; wakes: 2.",
			"Next check at 2026-11-30T09:12:00Z. Time left to it: 12m0s.",
			"Deadline at 2026-11-30T12:00:00Z. Time left to it: 3h0m0s.",
		)
	})
	t.Run("prompt_shows_wait_on_early_wake", func(t *testing.T) {
		t.Parallel()
		cause := `Waiting for "the release candidate to carry the fix", and its condition {epic: epic-2} holds: ` +
			"the epic is released. 2h59m0s left to the deadline."
		triggers := []store.EpicTrigger{{ID: "wait:4:1", Cause: cause, State: "claimed", Turn: 3}}
		prompt := waitRolePrompt(t, syntheticEpic(), triggers, waitRoleHeld())
		waitRoleAsserts(t, prompt,
			waitRoleSectionWait,
			"Changed since the last check:\n- "+cause,
		)
		idle := waitRolePrompt(t, syntheticEpic(), syntheticTriggers(), waitRoleHeld())
		waitRoleAsserts(t, idle, waitRoleSectionWait, "Waits for: the release candidate to carry the fix.")
		plain := waitRolePrompt(t, syntheticEpic(), syntheticTriggers(), Held{})
		if strings.Contains(plain, waitRoleSectionWait) {
			t.Errorf("a turn without a standing wait or wait wake has a Wait section")
		}
		none := waitRolePrompt(t, syntheticEpic(), triggers, Held{At: waitRoleNow()})
		waitRoleAsserts(t, none, "No wait stands for this epic: the wait this turn was woken for has ended.")
	})
	t.Run("prompt_shows_planner_park", func(t *testing.T) {
		t.Parallel()
		epic := syntheticEpic()
		epic.Parked = "node run R2 failed: its capture exited 1"
		epic.ParkClass = store.ParkClassNode
		history := store.ParkHistory{Seq: 1, Park: epic.Parked}
		prompt, err := Prompt(epic, 3, syntheticTriggers(), nil, nil, Held{}, history)
		if err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		waitRoleAsserts(t, prompt, waitRoleSectionChain+
			"Park: node run R2 failed: its capture exited 1\nClass: node\nThis park starts its chain.\n")

		plain := waitRolePrompt(t, syntheticEpic(), syntheticTriggers(), Held{})
		if strings.Contains(plain, waitRoleSectionChain) {
			t.Errorf("a turn holding no planner park has a Park chain section")
		}
	})
	t.Run("park_refusal_names_wait", func(t *testing.T) {
		t.Parallel()
		want := []string{
			"actions: the epic is parked (node run R2 failed); return an action for the park, a wait, " +
				"or a catastrophe question",
		}
		if got := checkPark(Return{}, "node run R2 failed", false); !slices.Equal(got, want) {
			t.Errorf("checkPark of a return with no answer = %q, want %q", got, want)
		}
		if got := checkPark(Return{}, "node run R2 failed", true); got != nil {
			t.Errorf("checkPark while a wait stands = %q, want none", got)
		}
	})
}

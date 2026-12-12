package enginehost

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// guidanceFleetBroker is the broker of the fleet warden guidance tests: it holds the fleet board the warden reads,
// and its other methods do nothing.
type guidanceFleetBroker struct {
	board grants.FleetBoard
}

// FleetBoard returns the board the test holds.
func (b guidanceFleetBroker) FleetBoard() grants.FleetBoard { return b.board }

// Status returns the zero status.
func (guidanceFleetBroker) Status() grants.Status { return grants.Status{} }

// SetInstances does nothing.
func (guidanceFleetBroker) SetInstances(string, []grants.FleetInstance, string) {}

// LaunchEnded does nothing.
func (guidanceFleetBroker) LaunchEnded(string, bool, string) {}

// guidanceEntry returns the entry a section holds for the guidance text of repository on the test host box: the line
// naming it, then the text.
func guidanceEntry(repository, text string) string {
	return "From " + repository + " on box:\n" + text
}

// newWardenGuidanceTest returns a warden whose board holds running and waiting, and whose steps run on the real Steps
// of f in home, so the repositories the board names are read by git.
func newWardenGuidanceTest(
	t *testing.T, f *guidanceFixture, home string, running []grants.BoardRun, waiting []grants.BoardWait,
) *Warden {
	t.Helper()
	w, fakes := newWardenTest(t)
	fakes.broker.running = running
	fakes.broker.waiting = waiting
	w.cfg.Steps = f.steps
	w.cfg.Home = func(context.Context) (string, error) { return home, nil }
	return w
}

// wardenGuidancePrompt starts the warden's step for a guidance wake of host box and returns the prompt the step started
// with. The test fails if no step starts.
func wardenGuidancePrompt(t *testing.T, f *guidanceFixture, w *Warden) string {
	t.Helper()
	id, err := w.start(t.Context(), "box", wardenTestWake(grants.WakeGuidance, "owner guidance changed"), "")
	if err != nil {
		t.Fatalf("warden start: %v", err)
	}
	if id == "" {
		t.Fatal("warden start started no step, want one")
	}
	return f.started(t, id).Prompt
}

// fleetGuidancePrompt returns the prompt the fleet warden's step starts with, over a fleet whose First waits are first,
// with home as its home. The fleet warden's start is recorded by fake steps rather than started on f's Steps, since
// Steps.Start refuses the fleet warden's schema (see fleetWardenSchema). The start's guidance is then added as
// Steps.Start adds it, by withGuidance on f's Steps, which reads the repositories by git. The test fails if no step
// starts.
func fleetGuidancePrompt(t *testing.T, f *guidanceFixture, home string, first []grants.BoardWait) string {
	t.Helper()
	steps := newWardenFakeSteps()
	fleet := NewFleetWarden(FleetWardenConfig{
		Broker:     guidanceFleetBroker{board: grants.FleetBoard{First: first}},
		Steps:      steps,
		Store:      f.store,
		Owner:      &wardenFakeOwner{at: wardenTestTime()},
		Home:       func(context.Context) (string, error) { return home, nil },
		Controller: wardenTestController,
		Getenv:     wardenTestGetenv(t),
		Now:        wardenTestTime,
		After:      func(time.Duration) <-chan time.Time { return make(chan time.Time) },
	})
	wake := grants.FleetWake{
		Reasons: []grants.FleetWakeReason{grants.FleetWakeNoRoom}, Why: "test wake", At: wardenTestTime(),
	}
	if _, err := fleet.start(t.Context(), wake, FleetOutcome{}); err != nil {
		t.Fatalf("fleet warden start: %v", err)
	}
	starts := steps.stepStarts()
	if len(starts) != 1 {
		t.Fatalf("%d fleet warden steps started, want 1", len(starts))
	}
	return f.steps.withGuidance(t.Context(), wardenTestController, hostexec.NewLocal(), starts[0]).Prompt
}

func TestWardenGuidance_WardenPromptEndsWithEachRepositorysGuidance(t *testing.T) {
	t.Parallel()
	f := newGuidanceFixture(t)
	repoA := guidanceRepo(t, map[string]string{guidancePath: "Ship small.\n"}, true)
	repoB := guidanceRepo(t, map[string]string{guidancePath: "Test first.\n"}, true)
	running := []grants.BoardRun{{
		Grant: "g1", Epic: "epic-a", Ref: "cap-1", Repository: repoB, RepositoryHost: "box",
		Kind: grants.KindCapture,
	}}
	waiting := []grants.BoardWait{{
		Request: "req-1", Epic: "epic-a", Ref: "cap-2", Repository: repoA, RepositoryHost: "box",
		Kind: grants.KindCapture,
	}}
	w := newWardenGuidanceTest(t, f, repoA, running, waiting)

	got := wardenGuidancePrompt(t, f, w)
	body := guidanceEntry(repoB, "Test first.\n") + "\n" + guidanceEntry(repoA, "Ship small.\n")
	if want := guidanceSection(body); !strings.HasSuffix(got, want) {
		t.Errorf("warden prompt does not end with the section of both repositories:\n%s\nwant suffix:\n%s", got, want)
	}
}

func TestWardenGuidance_FleetWardenPromptEndsWithEachRepositorysGuidance(t *testing.T) {
	t.Parallel()
	f := newGuidanceFixture(t)
	repoA := guidanceRepo(t, map[string]string{guidancePath: "Ship small.\n"}, true)
	repoB := guidanceRepo(t, map[string]string{guidancePath: "Test first.\n"}, true)
	first := []grants.BoardWait{
		{Request: "req-1", Ref: "gate-1", Repository: repoA, RepositoryHost: "box", Kind: grants.KindCapture},
		{Request: "req-2", Ref: "gate-2", Repository: repoB, RepositoryHost: "box", Kind: grants.KindCapture},
	}

	got := fleetGuidancePrompt(t, f, repoA, first)
	body := guidanceEntry(repoA, "Ship small.\n") + "\n" + guidanceEntry(repoB, "Test first.\n")
	if want := guidanceSection(body); !strings.HasSuffix(got, want) {
		t.Errorf("fleet warden prompt does not end with the section of both repositories:\n%s\nwant suffix:\n%s",
			got, want)
	}
}

func TestWardenGuidance_NoSectionWithoutRepositoryFile(t *testing.T) {
	t.Parallel()
	f := newGuidanceFixture(t)
	noFile := guidanceRepo(t, nil, true)
	waits := []grants.BoardWait{
		{Request: "req-1", Ref: "cap-1", RepositoryHost: "box", Kind: grants.KindCapture},
		{Request: "req-2", Ref: "cap-2", Repository: noFile, RepositoryHost: "box", Kind: grants.KindCapture},
	}

	w := newWardenGuidanceTest(t, f, noFile, nil, waits)
	if got := wardenGuidancePrompt(t, f, w); strings.Contains(got, guidanceHeading) {
		t.Errorf("warden prompt holds a guidance section, want none:\n%s", got)
	}
	if got := fleetGuidancePrompt(t, f, noFile, waits); strings.Contains(got, guidanceHeading) {
		t.Errorf("fleet warden prompt holds a guidance section, want none:\n%s", got)
	}
}

func TestWardenGuidance_LinkedWorktreesGiveGuidanceOnce(t *testing.T) {
	t.Parallel()
	f := newGuidanceFixture(t)
	repo := guidanceRepo(t, map[string]string{guidancePath: guidanceOwnerText}, true)
	first := stepWorktreeTestAddLinked(t, repo)
	second := stepWorktreeTestAddLinked(t, repo)
	running := []grants.BoardRun{{
		Grant: "g1", Epic: "epic-a", Ref: "cap-1", Repository: first, RepositoryHost: "box",
		Kind: grants.KindCapture,
	}}
	waiting := []grants.BoardWait{{
		Request: "req-1", Epic: "epic-a", Ref: "cap-2", Repository: second, RepositoryHost: "box",
		Kind: grants.KindCapture,
	}}
	w := newWardenGuidanceTest(t, f, first, running, waiting)

	got := wardenGuidancePrompt(t, f, w)
	if want := guidanceSection(guidanceEntry(first, guidanceOwnerText)); !strings.HasSuffix(got, want) {
		t.Errorf("warden prompt does not end with the repository's guidance once, under the first worktree:\n%s\n"+
			"want suffix:\n%s", got, want)
	}
}

func TestWardenGuidance_RoleTellsOwnerOfGuidance(t *testing.T) {
	t.Parallel()
	prompt := WardenPrompt(wardenTestInput(""))
	flat := strings.Join(strings.Fields(prompt), " ")
	want := "A step woken for owner guidance says once, through tell, " +
		"what in the guidance its choices cannot carry out."
	if !strings.Contains(flat, want) {
		t.Errorf("warden role text does not hold the owner guidance tell sentence %q:\n%s", want, prompt)
	}
}

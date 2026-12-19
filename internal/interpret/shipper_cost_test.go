package interpret

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperSharedOriginWake(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, nil)
	origin := mergeRemote(t, w.repo)
	w.createEpic(runEpic, store.PhaseClean, sourceCommand("deploy"))
	w.repo = mergeRepo(t)
	nodeGit(t, w.repo, "remote", "add", "origin", origin)
	w.createEpic(releaseSecondEpic, store.PhaseClean, sourceCommand("deploy"))
	host := &flakyHost{Host: hostexec.NewLocal()}
	w.runner.hosts = hostexec.Map{"": host}
	w.runner.afterFunc = func(time.Duration, func()) {}
	w.pass()
	if len(w.fakes.steps.calls) != 1 {
		t.Fatalf("expected one shared decision: %s", w.logs)
	}
	first := w.fakes.steps.calls[0]
	w.endStep(first.ID, "done", "done", map[string]any{
		"status": "done", "reason": "wait for interface", "members": []string{},
		"reconsider": runClock().Add(time.Hour).Unix(),
	})
	w.pass()
	wake := func() {
		t.Helper()
		before := host.runs()
		w.runner.passDrives(t.Context())
		if n := host.runs() - before; n != 1 {
			t.Errorf("shared origin read %d times in one wake, want 1", n)
		}
	}
	wake()
	if len(w.fakes.steps.calls) != 1 {
		t.Fatal("unchanged target reopened the wait")
	}
	head := mergeOriginCommit(t, origin, "interface")
	wake()
	calls := w.fakes.steps.calls
	if len(calls) != 2 || strings.Count(calls[1].Prompt, head) != 1 {
		t.Fatalf("expected one copy of the current head on the next wake: %s", w.logs)
	}
	// A checkout can leave the shared target during judgment. Its registered
	// destination alone is no longer enough to reuse the other's observation.
	other := t.TempDir()
	nodeGit(t, w.repo, "clone", "--bare", origin, other)
	nodeGit(t, w.repo, "remote", "set-url", "origin", other)
	newHead := mergeOriginCommit(t, other, "new-target")
	w.endStep(calls[1].ID, "done", "done", map[string]any{
		"status": "done", "reason": "ready", "members": []string{releaseSecondEpic},
	})
	w.pass()
	calls = w.fakes.steps.calls
	if len(calls) != 3 || !strings.Contains(calls[2].Prompt, newHead) ||
		!strings.Contains(calls[2].Prompt, head) || len(w.fakes.checks.calls) != 0 {
		t.Fatalf("lost one of the live targets or accepted a stale answer: %s", w.logs)
	}
}

func TestShipperQueueIndex(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	epic := w.flowOf(runEpic).Epic
	step := pushMainStep()
	render := func(detail string) string {
		t.Helper()
		epic.Decisions = []store.EpicDecision{{ID: "DL1", Text: detail, Maker: store.Maker{By: store.MakerOwner}}}
		epic.Turns = []store.EpicTurn{{Seq: 1, Decisions: []string{detail}}}
		step.Target = detail
		queue := []store.ShippingEntry{
			{
				ID:         runEpic,
				Phase:      store.PhaseReleasing,
				Path:       "release",
				Repository: w.repo,
				Host:       "builder",
				Tip:        "tip-of-offer",
				Title:      "API " + detail,
				Steps:      []store.EpicReleaseStep{step},
				Published:  1,
				Last:       store.Shipping{Reason: "resume tag"},
			},
			{ID: releaseSecondEpic, Phase: "building", Repository: w.repo, Title: "Client " + detail,
				Contract: "mobile", Version: 3, Plan: 2, Dependencies: detail, Blocked: true},
		}
		err := w.runner.startShipper(t.Context(), epic, Action{Path: releaseNodePath}, runClock(), queue,
			"prioritize the API", store.Shipping{ID: "index-" + detail[:1]}, "")
		if err != nil {
			t.Fatal(err)
		}
		calls := w.fakes.steps.calls
		return calls[len(calls)-1].Prompt
	}
	short := render(strings.Repeat("a", failureLineMax+1))
	long := render(strings.Repeat("b", failureLineMax*100))
	if len(long) != len(short) {
		t.Errorf("unbounded detail in the queue index: %d bytes grew to %d", len(short), len(long))
	}
	for _, fact := range []string{"Choose what to ship", "\n" + runEpic + " ready=true", "\n" + releaseSecondEpic + " ready=false",
		"tip=tip-of-offer", "API", "Client", "builder", "mobile", "published through step 1", "resume tag", "prioritize the API",
		"change_get by id, part contract", "tasks for the tip", "decisions and turns", "plan_get by change, part change with key", "offset"} {
		if !strings.Contains(long, fact) {
			t.Errorf("missing %q", fact)
		}
	}
}

func TestShipperSameHeadRetarget(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.runner.afterFunc = func(time.Duration, func()) {}
	w.pass()
	first := w.fakes.steps.calls[0]
	origin := nodeGit(t, w.repo, "remote", "get-url", "origin")
	other := t.TempDir()
	nodeGit(t, w.repo, "clone", "--bare", origin, other)
	nodeGit(t, w.repo, "remote", "set-url", "origin", other)
	wait := func(id string) {
		t.Helper()
		w.endStep(id, "done", "done", map[string]any{
			"status": "done", "reason": "await review", "members": []string{},
			"reconsider": runClock().Add(time.Hour).Unix(),
		})
		w.pass()
	}
	wait(first.ID)
	calls := w.fakes.steps.calls
	if len(calls) != 2 || calls[1].ID == first.ID || strings.Contains(calls[1].Prompt, other) {
		t.Fatalf("accepted a wait for a different origin or exposed its URL: %s", w.logs)
	}
	if !strings.Contains(calls[1].Prompt, "publication will stop") {
		t.Error("retargeted origin needs a warning before selection")
	}
	wait(calls[1].ID)
	if len(w.fakes.steps.calls) != 2 {
		t.Fatal("reopened the refreshed wait without an event")
	}
	nodeGit(t, w.repo, "remote", "set-url", "origin", origin)
	w.pass()
	if len(w.fakes.steps.calls) != 3 {
		t.Fatal("missed restoration of the original destination during the wait")
	}
}

func TestShipperDistinctMirrors(t *testing.T) {
	t.Parallel()
	got := shippingHeadIndex([]store.ShippingEntry{{ID: "a"}, {ID: "b"}}, map[string]store.Shipping{
		"a": {Destination: "secret1", Observed: "secret1", Branch: "main", Origin: "same"},
		"b": {Destination: "secret2", Observed: "secret2", Branch: "main", Origin: "same"},
	})
	if got != "a main at same\nb main at same\n" {
		t.Errorf("mirrors must be distinct without revealing destinations: %q", got)
	}
}

type transientOriginHost struct {
	hostexec.Host
	reads int
}

func (h *transientOriginHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if strings.Join(call.Args, " ") == "remote get-url origin" {
		h.reads++
		if h.reads == 1 {
			return nil, errors.New("temporary read failure")
		}
	}
	return h.Host.Git(ctx, call)
}

func TestShipperOriginRetry(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	host := &transientOriginHost{Host: hostexec.NewLocal()}
	w.runner.hosts = hostexec.Map{"": host}
	w.runner.afterFunc = func(_ time.Duration, f func()) { f() }
	_, err := w.runner.shippingHead(
		t.Context(),
		store.ShippingEntry{ID: runEpic, Repository: w.repo},
		make(map[[2]string]store.Shipping),
	)
	if err != nil || host.reads != 2 {
		t.Errorf("origin reads %d, err %v", host.reads, err)
	}
}

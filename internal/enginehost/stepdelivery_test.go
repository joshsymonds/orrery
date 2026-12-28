package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/engine/session"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// deliveryID is the execution id the delivery tests start with.
const deliveryID = "d123456789abcdef0123456789abcdef"

// deliveryOwned is the one path a writing delivery execution owns in these tests.
const deliveryOwned = "pkg/owned.txt"

// deliveryRig runs delivery executions as real processes. The files of script play the model (see fakeclaude.sh).
type deliveryRig struct {
	stepsRig
	script string
	repo   string
	gate   *deliveryGate
	// stored holds one wake once a Steps of the rig has stored an end or a limit, or sent a prompt (see StepsConfig.Stored).
	stored chan struct{}
}

func newDeliveryRig(t *testing.T) deliveryRig {
	t.Helper()
	script := t.TempDir()
	rig := deliveryRig{
		stepsRig: newStepsRig(t, "FAKE_DELIVERY="+script), script: script, repo: stepGitTestRepo(t),
		gate: &deliveryGate{}, stored: make(chan struct{}, 1),
	}
	rig.configure = func(cfg *StepsConfig) {
		cfg.DeliveryAllowed = rig.gate.allowed
		cfg.Stored = func() {
			select {
			case rig.stored <- struct{}{}:
			default:
			}
		}
	}
	rig.steps = newRigSteps(t, rig.stepsRig, rig.manager, rig.steps.writer, rig.environ, rig.steps.logger)
	return rig
}

// deliveryGate is the durable state a rig's Steps asks about each continuation. Its zero value allows every one.
type deliveryGate struct {
	mu     sync.Mutex
	closed bool
	asked  []string
}

// allowed is the StepsConfig.DeliveryAllowed of the rig.
func (g *deliveryGate) allowed(_ context.Context, id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, id)
	return !g.closed
}

// set closes the gate, as a pause, a withdrawal, a replacement or Delivered does, or opens it.
func (g *deliveryGate) set(closed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = closed
}

// asks returns the ids the gate was asked about.
func (g *deliveryGate) asks() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.asked)
}

// file writes one file of the script.
func (r deliveryRig) file(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.script, name), []byte(content), 0o600); err != nil {
		t.Fatalf("write script file %s: %v", name, err)
	}
}

// heldTurn is a turn of the script that waits on its FIFO until it is released.
type heldTurn struct {
	turn int
	open chan error
	fifo *os.File
}

// hold makes turn wait until the returned heldTurn releases it.
func (r deliveryRig) hold(t *testing.T, turn int) *heldTurn {
	t.Helper()
	path := filepath.Join(r.script, fmt.Sprintf("hold.%d", turn))
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("make turn hold: %v", err)
	}
	held := &heldTurn{turn: turn, open: make(chan error, 1)}
	go func() {
		// The open returns once the fake's read has opened the other side.
		fifo, err := os.OpenFile(path, os.O_WRONLY, 0)
		held.fifo = fifo
		held.open <- err
	}()
	return held
}

// await returns once the turn runs and has reached its wait.
func (h *heldTurn) await(t *testing.T) {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case err := <-h.open:
		if err != nil {
			t.Fatalf("open the hold of turn %d: %v", h.turn, err)
		}
	case <-guard:
		t.Fatalf("turn %d never reached its hold", h.turn)
	}
}

// release lets a turn that await has seen go on.
func (h *heldTurn) release(t *testing.T) {
	t.Helper()
	_, err := h.fifo.WriteString("go\n")
	if err = errors.Join(err, h.fifo.Close()); err != nil {
		t.Fatalf("release turn %d: %v", h.turn, err)
	}
}

// launches returns how many model processes started.
func (r deliveryRig) launches(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.script, "launches"))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("read launches: %v", err)
	}
	return strings.Count(string(data), "\n")
}

// prompt returns the text of the message that opened turn, and whether that turn ran.
func (r deliveryRig) prompt(t *testing.T, turn int) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.script, fmt.Sprintf("prompt.%d", turn)))
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatalf("read prompt of turn %d: %v", turn, err)
	}
	return string(data), true
}

// requireTurns fails the test unless the model ran exactly want turns.
func (r deliveryRig) requireTurns(t *testing.T, want int) {
	t.Helper()
	if _, ran := r.prompt(t, want); !ran {
		t.Errorf("turn %d never ran", want)
	}
	if text, ran := r.prompt(t, want+1); ran {
		t.Errorf("model ran turn %d, want %d turns; its prompt: %s", want+1, want, text)
	}
}

// deliverySchemaOf is the closed two-field return schema with the given status vocabulary.
func deliverySchemaOf(statuses ...string) string {
	enum, err := json.Marshal(statuses)
	if err != nil {
		return ""
	}
	return `{"type":"object","properties":{"status":{"type":"string","enum":` + string(enum) +
		`},"summary":{"type":"string"}},"required":["status","summary"],"additionalProperties":false}`
}

// reading is a read-only delivery start.
func (r deliveryRig) reading() StepStart {
	return StepStart{
		DeliveryID: deliveryID, Agent: returningAgent,
		Agents: agentsJSON(returningAgent, `"Read","StructuredOutput"`),
		Prompt: "Investigate the candidate", Purpose: "Review the candidate", Workspace: r.repo, ReadOnly: true,
		Schema: deliverySchemaOf("accepted", "changes_requested", "inconclusive"), DoneValue: "accepted",
	}
}

// writing is a writing delivery start in a fresh linked worktree of the rig's repository.
func (r deliveryRig) writing(t *testing.T) StepStart {
	t.Helper()
	workspace := filepath.Join(t.TempDir(), "work")
	stepGitTestRun(t, r.repo, "worktree", "add", "-q", "--detach", workspace, "HEAD")
	return StepStart{
		DeliveryID: deliveryID, Agent: returningAgent,
		Agents: agentsJSON(returningAgent, `"Read","StructuredOutput"`),
		Prompt: "Realize the change", Purpose: "Realize the change", Workspace: workspace,
		Owned: []string{deliveryOwned}, Schema: deliverySchemaOf("ready", "blocked"), DoneValue: "ready",
	}
}

// commitScript is the work of a turn that commits content at path.
func commitScript(path string) string {
	return "mkdir -p '" + filepath.Dir(path) + "'\necho changed > '" + path + "'\ngit add '" + path + "'\n" +
		"git -c user.name=T -c user.email=t@example.invalid -c commit.gpgsign=false commit -q -m change\n"
}

// start starts start and returns its id.
func (r deliveryRig) start(t *testing.T, start StepStart) string {
	t.Helper()
	id, err := r.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return id
}

// run starts start and waits for its end.
func (r deliveryRig) run(t *testing.T, start StepStart) store.StepRow {
	t.Helper()
	return r.awaitDelivery(t, r.start(t, start))
}

// awaitDelivery waits for the end of the step id.
func (r deliveryRig) awaitDelivery(t *testing.T, id string) store.StepRow {
	t.Helper()
	return r.awaitRow(t, id, "end", func(row store.StepRow) bool { return row.End != "" })
}

// awaitRow waits until the row of step id satisfies ok, reading it once for each wake of stored.
func (r deliveryRig) awaitRow(t *testing.T, id, what string, ok func(store.StepRow) bool) store.StepRow {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	for {
		row := stepRowOf(t, r.steps, id)
		if ok(row) {
			return row
		}
		select {
		case <-r.stored:
		case <-guard:
			t.Fatalf("delivery execution never reached its %s: %+v", what, row)
		}
	}
}

// requireDelivery fails the test unless row ended with end, status and the exact raw result.
func requireDelivery(t *testing.T, row store.StepRow, end, status, result string) {
	t.Helper()
	if row.End != end || row.Status != status || row.Result != result {
		t.Errorf("end %q status %q result %s\nwant end %q status %q result %s\nreason %q checks %+v",
			row.End, row.Status, row.Result, end, status, result, row.Reason, row.Checks)
	}
}

// restartDelivery restarts the rig's engine as orreryd does after a crash.
func (r deliveryRig) restartDelivery(t *testing.T) (*Manager, *Steps) {
	t.Helper()
	manager, steps := r.restart(t, r.environ, slog.New(slog.DiscardHandler))
	r.reconcile(t, manager, steps)
	return manager, steps
}

// reconcile re-adopts the open steps in the order orreryd does.
func (r deliveryRig) reconcile(t *testing.T, manager *Manager, steps *Steps) {
	t.Helper()
	if err := steps.Readopt(t.Context(), manager); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if err := manager.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the manager: %v", err)
	}
	if err := steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
}

func TestDeliveryStepControllerReconnect(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	hosts := map[string]Reacher{testHostName: fakePlacementHost{}}
	rig.steps.host = testHostName
	rig.steps.placement = NewPlacement(PlacementConfig{Controller: testHostName, Hosts: hosts})
	start := rig.reading()
	rig.file(t, "return.1", `{"status":"accepted","summary":"ok"}`)
	if id, err := rig.steps.Start(t.Context(), start); id != "" || !errors.Is(err, ErrHostUnreachable) {
		t.Fatalf("offline controller start = %q, %v", id, err)
	}
	hosts[testHostName] = fakePlacementHost{reachable: true}
	row := rig.run(t, start)
	if row.ID != start.DeliveryID || row.Host != testHostName || row.Status != "accepted" {
		t.Fatal(row)
	}
	if _, err := rig.steps.Start(t.Context(), start); !errors.Is(err, ErrDeliveryStarted) || rig.launches(t) != 1 {
		t.Fatalf("retry after reconnect = %v, launches = %d", err, rig.launches(t))
	}
}

func TestDeliveryStepReplayedStartLaunchesOnceAcrossRestart(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	const result = `{"status":"accepted","summary":"Tried three inputs."}`
	rig.file(t, "return.1", result)
	held := rig.hold(t, 1)
	id := rig.start(t, rig.reading())
	if id != deliveryID {
		t.Errorf("step id = %q, want the execution id %q", id, deliveryID)
	}
	replay := func(steps *Steps, when string) {
		t.Helper()
		if again, replayErr := steps.Start(t.Context(), rig.reading()); !errors.Is(replayErr, ErrDeliveryStarted) ||
			again != "" {
			t.Errorf("%s: replayed Start = %q, %v, want no id and ErrDeliveryStarted", when, again, replayErr)
		}
	}
	replay(rig.steps, "while the execution runs")
	if t.Failed() {
		return
	}
	held.await(t)

	rig.crash()
	manager, steps := rig.restart(t, rig.environ, slog.New(slog.DiscardHandler))
	replay(steps, "after a restart, before re-adoption")
	rig.reconcile(t, manager, steps)
	replay(steps, "after re-adoption")
	held.release(t)
	requireDelivery(t, rig.awaitDelivery(t, id), stepLoopEndDone, "accepted", result)
	replay(steps, "after the end")
	requireDelivery(t, stepRowOf(t, steps, id), stepLoopEndDone, "accepted", result)
	if n := rig.launches(t); n != 1 {
		t.Errorf("model processes started = %d, want 1", n)
	}
}

func TestDeliveryStepConcurrentStartsLaunchOnce(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	rig.file(t, "return.1", `{"status":"accepted","summary":"ok"}`)
	const starts = 6
	errs := make([]error, starts)
	var wg sync.WaitGroup
	for i := range starts {
		wg.Go(func() { _, errs[i] = rig.steps.Start(t.Context(), rig.reading()) })
	}
	wg.Wait()
	started := 0
	for _, err := range errs {
		switch {
		case err == nil:
			started++
		case !errors.Is(err, ErrDeliveryStarted):
			t.Errorf("concurrent Start: %v, want ErrDeliveryStarted", err)
		}
	}
	if started != 1 {
		t.Fatalf("starts accepted = %d, want 1", started)
	}
	rig.awaitDelivery(t, deliveryID)
	if n := rig.launches(t); n != 1 {
		t.Errorf("model processes started = %d, want 1", n)
	}
}

// TestDeliveryStepIDOfAnotherSessionIsRefused starts an execution under the id of a live session that is no step.
func TestDeliveryStepIDOfAnotherSessionIsRefused(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	if err := rig.store.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: deliveryID, Dir: "/work", State: "working"},
	}, time.Unix(1, 0)); err != nil {
		t.Fatalf("add session: %v", err)
	}
	if id, err := rig.steps.Start(t.Context(), rig.reading()); !errors.Is(err, ErrDeliveryStarted) || id != "" {
		t.Errorf("Start = %q, %v, want no id and ErrDeliveryStarted", id, err)
	}
	row, err := rig.store.EngineSession(t.Context(), deliveryID)
	if err != nil || row.State != "working" {
		t.Errorf("session state = %q, %v, want it untouched", row.State, err)
	}
	if n := rig.launches(t); n != 0 {
		t.Errorf("model processes started = %d, want 0", n)
	}
}

// TestDeliveryStepValidStatusesAreTerminal returns each status while a child step and a background agent still run,
// either of which holds an ordinary step's other statuses open.
func TestDeliveryStepValidStatusesAreTerminal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ done, status, end string }{
		{"accepted", "accepted", stepLoopEndDone},
		{"accepted", "changes_requested", stepLoopEndReturned},
		{"accepted", "inconclusive", stepLoopEndReturned},
		{"released", "released", stepLoopEndDone},
		{"released", "blocked", stepLoopEndReturned},
	} {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			rig := newDeliveryRig(t)
			result := `{"summary":"Duplicate receipt on replay?",  "status":"` + tc.status + `"}`
			rig.file(t, "return.1", result)
			rig.file(t, "agent.1", "")
			held := rig.hold(t, 1)
			start := rig.reading()
			start.DoneValue = tc.done
			start.Schema = deliverySchemaOf("accepted", "changes_requested", "inconclusive", "released", "blocked")
			id := rig.start(t, start)
			held.await(t)
			if err := rig.store.ApplyEngine(t.Context(), []store.EngineOp{
				store.EngineAdd{ID: stepLoopID, Dir: "/work", State: "working", Kind: store.KindStep},
				store.StepAdd{ID: stepLoopID, Agent: "reviewer", Prompt: "look", Caller: store.Caller{Session: id}},
			}, time.Unix(2, 0)); err != nil {
				t.Fatalf("add child step: %v", err)
			}
			held.release(t)
			requireDelivery(t, rig.awaitDelivery(t, id), tc.end, tc.status, result)
			rig.requireTurns(t, 1)
		})
	}
}

// TestDeliveryStepReadyNeedsNoNewCommit offers work that was already there.
func TestDeliveryStepReadyNeedsNoNewCommit(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	const result = `{"status":"ready","summary":"The base already behaves this way."}`
	rig.file(t, "return.1", result)
	start := rig.writing(t)
	row := rig.run(t, start)
	requireDelivery(t, row, stepLoopEndDone, "ready", result)
	rig.requireTurns(t, 1)
	base := stepGitTestRun(t, rig.repo, "rev-parse", "HEAD")
	if head := stepDoneCheck(t, row.Checks, stepGitHeadName); !head.OK || head.Detail != "HEAD is "+base {
		t.Errorf("head check = %+v, want the unchanged HEAD %s recorded", head, base)
	}
}

// TestDeliveryStepBlockedKeepsPartialWork blocks after one commit and one uncommitted edit, both in scope.
func TestDeliveryStepBlockedKeepsPartialWork(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	const result = `{"status":"blocked","summary":"I don't know."}`
	rig.file(t, "work.1", commitScript(deliveryOwned)+"echo more >> "+deliveryOwned+"\n")
	rig.file(t, "return.1", result)
	start := rig.writing(t)
	row := rig.run(t, start)
	requireDelivery(t, row, stepLoopEndReturned, "blocked", result)
	rig.requireTurns(t, 1)
	commit := stepGitTestRun(t, start.Workspace, "rev-parse", "HEAD")
	if commit == row.Revision {
		t.Fatal("the partial commit is gone")
	}
	if head := stepDoneCheck(t, row.Checks, stepGitHeadName); head.Detail != "HEAD is "+commit {
		t.Errorf("head check = %+v, want the partial commit %s", head, commit)
	}
	if clean := stepDoneCheck(t, row.Checks, stepGitCleanName); clean.OK ||
		!strings.Contains(clean.Detail, deliveryOwned) {
		t.Errorf("clean check = %+v, want the uncommitted path named", clean)
	}
	data, err := os.ReadFile(filepath.Join(start.Workspace, deliveryOwned))
	if err != nil || string(data) != "changed\nmore\n" {
		t.Errorf("uncommitted work = %q, %v, want it kept", data, err)
	}
}

// TestDeliveryStepInvalidWorkIsTerminalWithItsReturn returns well-formed claims over work the mechanical checks refuse.
func TestDeliveryStepInvalidWorkIsTerminalWithItsReturn(t *testing.T) {
	t.Parallel()
	const stray = "other/stray.txt"
	for _, tc := range []struct{ name, status, work, check, detail string }{
		{"ready outside scope", "ready", commitScript(stray), stepGitOwnedName, stray},
		{"blocked outside scope", "blocked", commitScript(stray), stepGitOwnedName, stray},
		{
			"blocked with uncommitted file outside scope", "blocked", "mkdir other\necho x > " + stray + "\n",
			stepGitOwnedName, stray,
		},
		{
			"blocked with staged file outside scope", "blocked",
			"mkdir other\necho x > " + stray + "\ngit add other\n", stepGitOwnedName, stray,
		},
		{"blocked after deleting outside scope", "blocked", "rm README\n", stepGitOwnedName, "README"},
		{
			"ready with uncommitted work", "ready", "mkdir -p pkg\necho x > " + deliveryOwned + "\n", stepGitCleanName,
			deliveryOwned,
		},
		{
			"ready on rewritten history", "ready",
			"git checkout -q --orphan elsewhere\n" +
				"git -c user.name=T -c user.email=t@example.invalid -c commit.gpgsign=false commit -q -m root\n",
			stepGitAncestryName, "is not an ancestor of HEAD",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newDeliveryRig(t)
			result := `{"status":"` + tc.status + `","summary":"See the worktree."}`
			rig.file(t, "work.1", tc.work)
			rig.file(t, "return.1", result)
			row := rig.run(t, rig.writing(t))
			requireDelivery(t, row, stepLoopEndChecksFailed, tc.status, result)
			rig.requireTurns(t, 1)
			if check := stepDoneCheck(t, row.Checks, tc.check); check.OK || !strings.Contains(check.Detail, tc.detail) {
				t.Errorf("%s check = %+v, want a failure naming %s", tc.check, check, tc.detail)
			}
			if !strings.Contains(row.Reason, tc.check+": ") || !strings.Contains(row.Reason, tc.detail) {
				t.Errorf("reason = %q, want the %s failure", row.Reason, tc.check)
			}
		})
	}
}

func TestDeliveryStepReadOnlyMoveIsTerminalWithItsReturn(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	const result = `{"status":"changes_requested","summary":"Reproduced with an edited README."}`
	rig.file(t, "work.1", "echo probe >> README\n")
	rig.file(t, "return.1", result)
	row := rig.run(t, rig.reading())
	requireDelivery(t, row, stepLoopEndChecksFailed, "changes_requested", result)
	rig.requireTurns(t, 1)
	if check, ok := stepCheckoutCheckIn(row.Checks); !ok || check.OK || !strings.Contains(check.Detail, "README") {
		t.Errorf("checks = %+v, want a failed checkout check naming README", row.Checks)
	}
}

func TestDeliveryStepMalformedReturnIsCorrectedOnce(t *testing.T) {
	t.Parallel()
	const valid = `{"status":"ready","summary":"Fixed."}`
	for _, tc := range []struct {
		name, first, second, detail string
		end, status                 string
	}{
		{"unknown status then valid", `{"status":"finished","summary":"x"}`, valid, "$.status", stepLoopEndDone, "ready"},
		{"missing then valid", "", valid, "missing return value", stepLoopEndDone, "ready"},
		{
			"duplicate name then valid", `{"status":"blocked","status":"ready","summary":"x"}`, valid, "duplicate",
			stepLoopEndDone, "ready",
		},
		{
			"two different faults", `{"status":"finished","summary":"x"}`, `{"status":"ready"}`, "$.status",
			stepLoopEndChecksFailed, "",
		},
		{
			"extra field twice", `{"status":"ready","summary":"x","commit":"abc"}`,
			`{"status":"ready","summary":"x","commit":"def"}`, "$.commit", stepLoopEndChecksFailed, "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newDeliveryRig(t)
			rig.file(t, "work.1", commitScript(deliveryOwned))
			// The model also changes a file on the correction, which makes an ordinary step's round new.
			rig.file(t, "work.2", "echo again >> "+deliveryOwned+"\n"+
				"git -c user.name=T -c user.email=t@example.invalid -c commit.gpgsign=false commit -qam again\n")
			if tc.first != "" {
				rig.file(t, "return.1", tc.first)
			}
			rig.file(t, "return.2", tc.second)
			rig.file(t, "return.3", valid)
			row := rig.run(t, rig.writing(t))
			requireDelivery(t, row, tc.end, tc.status, tc.second)
			rig.requireTurns(t, 2)
			correction, _ := rig.prompt(t, 2)
			for _, want := range []string{tc.detail, "Do not redo", `\"summary\"`} {
				if !strings.Contains(correction, want) {
					t.Errorf("correction lacks %q: %s", want, correction)
				}
			}
			if n := len(stepLoopRoundChecks(row.Checks, 1)); n != 1 {
				t.Errorf("round 1 checks = %+v, want the format failure alone", row.Checks)
			}
		})
	}
}

// TestDeliveryStepCorrectionIsCountedAcrossRestart crashes while the model answers its one correction.
func TestDeliveryStepCorrectionIsCountedAcrossRestart(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	rig.file(t, "return.1", `{"status":"finished","summary":"x"}`)
	rig.file(t, "return.2", `{"status":"ready"}`)
	rig.file(t, "return.3", `{"status":"ready","summary":"late"}`)
	held := rig.hold(t, 2)
	id := rig.start(t, rig.writing(t))
	held.await(t)
	if row := stepRowOf(t, rig.steps, id); len(row.LoopFailures) != 1 {
		t.Fatalf("rounds sent back = %+v, want the correction stored with its prompt", row.LoopFailures)
	}
	rig.crash()
	rig.restartDelivery(t)
	held.release(t)
	requireDelivery(t, rig.awaitDelivery(t, id), stepLoopEndChecksFailed, "", `{"status":"ready"}`)
	rig.requireTurns(t, 2)
}

// TestDeliveryStepReturnStoredBeforeCrashEndsAfterRestart crashes between the stored return and the stored end. The
// restart settles the return from the record, with no further model turn.
func TestDeliveryStepReturnStoredBeforeCrashEndsAfterRestart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, status, work, end string }{
		{"blocked", "blocked", commitScript(deliveryOwned) + "echo more >> " + deliveryOwned + "\n", stepLoopEndReturned},
		{"ready", "ready", commitScript(deliveryOwned), stepLoopEndDone},
		{"conversation", "done", "", stepLoopEndDone},
		{"ready outside scope", "ready", commitScript("other/stray.txt"), stepLoopEndChecksFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newDeliveryRig(t)
			result := `{"status":"` + tc.status + `","summary":"Kept."}`
			var start StepStart
			if tc.name == "conversation" {
				start = rig.reading()
				start.Conversation, start.Schema, start.DoneValue = true, "", "done"
				result = `{"status":"blocked","summary":"Example for the worker"}`
			} else {
				start = rig.writing(t)
				rig.file(t, "work.1", tc.work)
			}
			rig.file(t, "return.1", result)
			// The write that follows the stored return is lost, as a crash there loses it.
			returned := false
			lost := make(chan struct{})
			rig.applier.armOn(func(ops []store.EngineOp) bool {
				for _, op := range ops {
					switch op.(type) {
					case store.StepReturn:
						returned = true
					case store.StepEnd, store.EnginePrompt:
						if returned {
							close(lost)
							return true
						}
					}
				}
				return false
			})
			id, err := rig.steps.Start(t.Context(), start)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			<-lost
			rig.crash()
			if row := stepRowOf(t, rig.steps, id); row.End != "" || row.Result != result {
				t.Fatalf("before restart end %q result %s, want open with its return stored", row.End, row.Result)
			}
			manager, steps := rig.restart(t, rig.environ, slog.New(slog.DiscardHandler))
			// The step's process was stopped or left as the crash found it; either way the record alone settles the return.
			run, err := steps.readoptRun(t.Context(), stepRowOf(t, steps, id))
			if err != nil {
				t.Fatalf("rebuild run: %v", err)
			}
			run.run(t.Context())
			rig.reconcile(t, manager, steps)
			requireDelivery(t, stepRowOf(t, steps, id), tc.end, tc.status, result)
			rig.requireTurns(t, 1)
		})
	}
}

// TestDeliveryStepInterruptedTurnContinues ends a turn on an API error, which is no malformed return and uses no
// correction.
func TestDeliveryStepInterruptedTurnContinues(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	const result = `{"status":"ready","summary":"Recovered."}`
	rig.file(t, "error.1", "")
	rig.file(t, "return.2", `{"status":"finished","summary":"x"}`)
	rig.file(t, "return.3", result)
	row := rig.run(t, rig.writing(t))
	requireDelivery(t, row, stepLoopEndDone, "ready", result)
	rig.requireTurns(t, 3)
	if text, _ := rig.prompt(t, 2); !strings.Contains(text, "fake api error") {
		t.Errorf("prompt after the interruption = %s, want the error named", text)
	}
}

func TestDeliveryStepProcessDeathKeepsWorkAndInventsNoStatus(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	rig.file(t, "work.1", commitScript(deliveryOwned)+"exit 3\n")
	start := rig.writing(t)
	row := rig.run(t, start)
	requireDelivery(t, row, stepLoopEndFailed, "", "")
	if head := stepGitTestRun(t, start.Workspace, "rev-parse", "HEAD"); head == row.Revision {
		t.Error("the commit made before the death is gone")
	}
	if _, err := rig.steps.Start(t.Context(), start); !errors.Is(err, ErrDeliveryStarted) {
		t.Errorf("Start after the death: %v, want ErrDeliveryStarted", err)
	}
	if n := rig.launches(t); n != 1 {
		t.Errorf("model processes started = %d, want 1", n)
	}
}

// TestDeliveryStepFailedStartIsNotRepeated fails the launch once the row is stored. The row says so, and the same
// execution is not launched again.
func TestDeliveryStepFailedStartIsNotRepeated(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	f.sessions.startErr = errors.New("spawn lost")
	start := deliveryRig{repo: stepGitTestRepo(t)}.reading()
	id, err := f.steps.Start(t.Context(), start)
	if id != deliveryID || err == nil {
		t.Fatalf("Start = %q, %v, want the execution id with the launch error", id, err)
	}
	row := stepRowOf(t, f.steps, deliveryID)
	if row.End != stepLoopEndFailed || row.Fault != store.StepFaultStart {
		t.Errorf("end %q fault %q, want failed with the start fault", row.End, row.Fault)
	}
	if id, err = f.steps.Start(t.Context(), start); !errors.Is(err, ErrDeliveryStarted) || id != "" {
		t.Errorf("replayed Start = %q, %v, want no id and ErrDeliveryStarted", id, err)
	}
	if n := f.sessions.startCalls(); n != 1 {
		t.Errorf("launches = %d, want 1", n)
	}
}

// TestDeliveryStepExhaustedOutputRetriesUseTheCorrection ends turns as Claude Code does once the model has failed its
// own schema retries.
func TestDeliveryStepExhaustedOutputRetriesUseTheCorrection(t *testing.T) {
	t.Parallel()
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		cfg.delivery, cfg.schema, cfg.doneValue = true, deliverySchemaOf("ready", "blocked"), "ready"
	})
	_, done := f.start(t)
	for _, text := range []string{"no summary after 5 tries", "no status after 5 tries"} {
		f.run.Return(session.TurnEnded{IsError: true, Subtype: subtypeOutputRetries, Error: text})
	}
	waitRunEnd(t, done)
	row := f.row(t)
	if row.End != stepLoopEndChecksFailed || row.Status != "" || !strings.Contains(row.Reason, "no status after 5") {
		t.Errorf("end %q status %q reason %q, want checks_failed naming the second failure",
			row.End, row.Status, row.Reason)
	}
	texts := f.sessions.continuedTexts()
	if len(texts) != 1 || !strings.Contains(texts[0], "no summary after 5 tries") {
		t.Errorf("Continue texts = %q, want one correction naming the first failure", texts)
	}
}

// TestDeliveryStepStartsOverAbandonedCheckout leaves what a crash between the checkout and the stored row leaves, and
// starts the same execution again.
func TestDeliveryStepStartsOverAbandonedCheckout(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(t *testing.T, rig deliveryRig, wt string){
		"complete": func(t *testing.T, rig deliveryRig, wt string) {
			t.Helper()
			stepGitTestRun(t, rig.repo, "worktree", "add", "-q", "--detach", wt, "HEAD")
		},
		"half made": func(t *testing.T, rig deliveryRig, wt string) {
			t.Helper()
			stepGitTestRun(t, rig.repo, "worktree", "add", "-q", "--detach", "--lock", wt, "HEAD")
			if err := os.Remove(filepath.Join(wt, ".git")); err != nil {
				t.Fatal(err)
			}
		},
		"recorded only": func(t *testing.T, rig deliveryRig, wt string) {
			t.Helper()
			stepGitTestRun(t, rig.repo, "worktree", "add", "-q", "--detach", "--lock", wt, "HEAD")
			if err := os.RemoveAll(wt); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newDeliveryRig(t)
			const result = `{"status":"accepted","summary":"ok"}`
			rig.file(t, "return.1", result)
			leave(t, rig, filepath.Join(rig.worktrees, deliveryID))
			requireDelivery(t, rig.run(t, rig.reading()), stepLoopEndDone, "accepted", result)
		})
	}
}

// TestDeliveryStepLeavesForeignCheckout keeps a checkout another repository owns at the execution's path.
func TestDeliveryStepLeavesForeignCheckout(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	wt := filepath.Join(rig.worktrees, deliveryID)
	stepGitTestRun(t, stepGitTestRepo(t), "worktree", "add", "-q", "--detach", wt, "HEAD")
	stepGitTestWrite(t, wt, "keep", "mine\n")
	if id, err := rig.steps.Start(t.Context(), rig.reading()); err == nil || id != "" {
		t.Errorf("Start = %q, %v, want a refusal", id, err)
	}
	if data, err := os.ReadFile(filepath.Join(wt, "keep")); err != nil || string(data) != "mine\n" {
		t.Errorf("foreign checkout = %q, %v, want it kept", data, err)
	}
	if _, err := rig.steps.Status(t.Context(), deliveryID); !errors.Is(err, store.ErrNoStep) {
		t.Errorf("Status: %v, want no step stored", err)
	}
}

func TestDeliveryStepRefusesBadStarts(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	for name, change := range map[string]func(*StepStart){
		"short id":     func(s *StepStart) { s.DeliveryID = "abc" },
		"uppercase id": func(s *StepStart) { s.DeliveryID = strings.ToUpper(deliveryID) },
		"path id":      func(s *StepStart) { s.DeliveryID = "../" + deliveryID[3:] },
		"no purpose":   func(s *StepStart) { s.Purpose = " " },
		"a caller":     func(s *StepStart) { s.Caller = store.Caller{Session: stepLoopID} },
		"open schema":  func(s *StepStart) { s.Schema = stepLoopSchema },
		"free status": func(s *StepStart) {
			s.Schema = strings.Replace(s.Schema, `,"enum":["accepted","changes_requested","inconclusive"]`, "", 1)
		},
		"extra field": func(s *StepStart) {
			s.Schema = strings.Replace(s.Schema, `"summary":{`, `"commit":{"type":"string"},"summary":{`, 1)
		},
		"done value not in it": func(s *StepStart) { s.DoneValue = "ready" },
	} {
		start := rig.reading()
		change(&start)
		if id, err := rig.steps.Start(t.Context(), start); !errors.Is(err, ErrBadDelivery) || id != "" {
			t.Errorf("%s: Start = %q, %v, want no id and ErrBadDelivery", name, id, err)
		}
	}
	if n := rig.launches(t); n != 0 {
		t.Errorf("model processes started = %d, want 0", n)
	}
}

// TestDeliveryStepMarkIsRefusedFromPublicStart sends the done value a delivery row stores through the Steps service.
func TestDeliveryStepMarkIsRefusedFromPublicStart(t *testing.T) {
	t.Parallel()
	rig := newDeliveryRig(t)
	rig.file(t, "return.1", `{"status":"accepted","summary":"ok"}`)
	row := rig.run(t, rig.reading())
	if err := rig.store.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: stepLoopID, Dir: "/work", State: "working"},
	}, time.Unix(1, 0)); err != nil {
		t.Fatalf("add caller: %v", err)
	}
	req := connect.NewRequest(&v1.StartStepRequest{
		Agent: "reviewer", Prompt: "look", Schema: deliverySchemaOf("accepted"), Workspace: rig.repo, ReadOnly: true,
		DoneValue: row.DoneValue,
	})
	req.Header().Set(protocol.HeaderSession, stepLoopID)
	service := &stepService{steps: rig.steps}
	if _, err := service.StartStep(t.Context(), req); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("StartStep with done value %q: %v, want InvalidArgument", row.DoneValue, err)
	}
	if n := rig.launches(t); n != 1 {
		t.Errorf("model processes started = %d, want the delivery's one", n)
	}
}

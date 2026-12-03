package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// These tests check how a step's return carries upkeep findings into the failure ledger: each finding is recorded
// under the step's epic, and a return that carries one ends as the same return without it does. The step's epic is
// upkeepEpic, whose repository is upkeepRepo, and each run's clock reads upkeepClock, so no test reads a real clock.
const (
	upkeepEpic     = "orrery-7b8c9d0/upkeep-epic"
	upkeepRepo     = "/work/upkeep-repo"
	upkeepRevision = "rev-upkeep"
	upkeepPackage  = "example.com/upkeep/pkg"
	// upkeepPlain is a done return with no upkeep, which a test adds upkeep findings to.
	upkeepPlain = `{"status":"DONE"}`
	// upkeepFlakyEvidence and upkeepFlakyDescription describe the flake a finding names in TestFlaky.
	upkeepFlakyEvidence    = "--- FAIL: TestFlaky (30.00s)"
	upkeepFlakyDescription = "timed out under load"
)

// upkeepClock returns the reading every upkeep test's run and ledger write is made at.
func upkeepClock() time.Time {
	return time.Unix(1_700_000_100, 0)
}

// upkeepNoTimer arms a deadline timer that never fires, so no test waits on a real one.
func upkeepNoTimer(time.Duration) (<-chan time.Time, func() bool) {
	return make(chan time.Time), func() bool { return true }
}

// upkeepFlakyFindings returns the upkeep of one finding: a hang in TestFlaky, in the file and package of the flake.
func upkeepFlakyFindings() string {
	return fmt.Sprintf(
		`[{"package":%q,"test":"TestFlaky","file":"pkg/flaky_test.go","kind":"hang","description":%q,"evidence":%q}]`,
		upkeepPackage, upkeepFlakyDescription, upkeepFlakyEvidence,
	)
}

// upkeepFlakyIdentity is the identity of the finding upkeepFlakyFindings gives.
func upkeepFlakyIdentity() store.FailureIdentity {
	return store.FailureIdentity{
		Package: upkeepPackage, Test: "TestFlaky", File: "pkg/flaky_test.go", Kind: store.FailureKindHang,
		Description: upkeepFlakyDescription,
	}
}

// upkeepAppend returns value, a JSON object, with the upkeep member findings added after its own members.
func upkeepAppend(value json.RawMessage, findings string) json.RawMessage {
	return json.RawMessage(strings.TrimSuffix(string(value), "}") + `,"upkeep":` + findings + `}`)
}

// upkeepCreateEpic creates upkeepEpic as an accepted epic of upkeepRepo, with no contract.
func upkeepCreateEpic(t *testing.T, s *store.Store) {
	t.Helper()
	created := time.Unix(1_700_000_000, 0)
	if err := s.CreateEpic(t.Context(), store.EpicRow{
		ID: upkeepEpic, Repository: upkeepRepo, Title: "upkeep epic", Phase: "accepted", Created: created,
		Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", upkeepEpic, err)
	}
}

// newUpkeepFixture returns a step loop fixture whose step names upkeepEpic, records its upkeep in the fixture's store,
// and starts at upkeepRevision. configure, when not nil, changes the step's config before its run starts.
func newUpkeepFixture(t *testing.T, configure func(cfg *stepRunConfig)) *stepLoopFixture {
	t.Helper()
	f := newStepLoopFixture(t, nil)
	upkeepCreateEpic(t, f.store)
	cfg := f.run.stepRunConfig
	cfg.epic = upkeepEpic
	cfg.start = upkeepRevision
	cfg.now = upkeepClock
	cfg.upkeep = f.store
	if configure != nil {
		configure(&cfg)
	}
	f.run = newStepRun(cfg)
	return f
}

// upkeepDeliver hands value to the fixture's run as its return, waits for the run to end, and returns the row it
// stored.
func upkeepDeliver(t *testing.T, f *stepLoopFixture, value json.RawMessage) store.StepRow {
	t.Helper()
	_, done := f.start(t)
	f.run.Return(session.TurnEnded{StructuredOutput: value})
	waitRunEnd(t, done)
	return f.row(t)
}

// upkeepItems returns the items of the ledger of upkeepRepo, failing the test unless there are want of them.
func upkeepItems(t *testing.T, s *store.Store, want int) []store.FailureItem {
	t.Helper()
	items, err := s.FailureItems(t.Context(), upkeepRepo)
	if err != nil {
		t.Fatalf("FailureItems: %v", err)
	}
	if len(items) != want {
		t.Fatalf("ledger has %d items, want %d", len(items), want)
	}
	return items
}

// requireUpkeepOccurrence fails the test unless the ledger of upkeepRepo holds one item keyed by identity, with one
// occurrence: the upkeep of source at commit, under upkeepEpic, with evidence as its key lines.
func requireUpkeepOccurrence(t *testing.T, s *store.Store, identity store.FailureIdentity, source, commit string) {
	t.Helper()
	items := upkeepItems(t, s, 1)
	item, occurrences, err := s.FailureItemOccurrences(t.Context(), items[0].ID)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if item.Identity != identity {
		t.Errorf("item identity = %+v, want %+v", item.Identity, identity)
	}
	if len(occurrences) != 1 {
		t.Fatalf("item has %d occurrences, want 1", len(occurrences))
	}
	got := occurrences[0]
	if got.Epic != upkeepEpic || got.Source != source || got.Commit != commit ||
		got.Ruling != store.FailureRulingUpkeep || got.KeyLines != upkeepFlakyEvidence ||
		got.Description != identity.Description {
		t.Errorf("occurrence = %+v, want upkeep of %s at %s under %s with the finding's evidence",
			got, source, commit, upkeepEpic)
	}
}

// requireSameRow fails the test unless got stored the end, status, reason, result and checks want stored.
func requireSameRow(t *testing.T, got, want store.StepRow) {
	t.Helper()
	if got.End != want.End || got.Status != want.Status || got.Reason != want.Reason {
		t.Errorf("end %q status %q reason %q, want end %q status %q reason %q",
			got.End, got.Status, got.Reason, want.End, want.Status, want.Reason)
	}
	if got.Result != want.Result {
		t.Errorf("result = %s, want %s", got.Result, want.Result)
	}
	if !reflect.DeepEqual(got.Checks, want.Checks) {
		t.Errorf("checks = %+v, want %+v", got.Checks, want.Checks)
	}
}

// failingUpkeep is an UpkeepRecorder whose every write fails, and which counts the writes it is asked for.
type failingUpkeep struct {
	calls int
}

func (f *failingUpkeep) RecordFailure(context.Context, store.FailureRecord, time.Time) error {
	f.calls++
	return errors.New("ledger write refused")
}

// requireUpkeepOffered fails the test unless schema is a step schema that offers the optional root property upkeep: an
// array of objects with the six required strings, whose kind is one of store.FailureKinds, and whose description says
// the findings change nothing about the return.
func requireUpkeepOffered(t *testing.T, schema string) {
	t.Helper()
	root, err := schemaCompile(schema)
	if err != nil {
		t.Fatalf("offered schema does not compile: %v", err)
	}
	properties, _ := root["properties"].(map[string]any)
	node, ok := properties[upkeepKey].(map[string]any)
	if !ok {
		t.Fatalf("offered schema has no upkeep property: %s", schema)
	}
	if node["type"] != schemaArray {
		t.Errorf("upkeep type = %v, want array", node["type"])
	}
	if desc, _ := node["description"].(string); !strings.Contains(desc, "change nothing") {
		t.Errorf("upkeep description = %q, want it to say the findings change nothing", desc)
	}
	items, _ := node["items"].(map[string]any)
	wantRequired := []any{"package", "test", "file", "kind", "description", "evidence"}
	if got := items["required"]; !reflect.DeepEqual(got, wantRequired) {
		t.Errorf("upkeep items required = %v, want %v", got, wantRequired)
	}
	itemProperties, _ := items["properties"].(map[string]any)
	kind, _ := itemProperties["kind"].(map[string]any)
	wantKinds := make([]any, 0, len(store.FailureKinds()))
	for _, name := range store.FailureKinds() {
		wantKinds = append(wantKinds, name)
	}
	if got := kind["enum"]; !reflect.DeepEqual(got, wantKinds) {
		t.Errorf("upkeep kind enum = %v, want %v", got, wantKinds)
	}
	required, _ := root["required"].([]any)
	for _, name := range required {
		if name == upkeepKey {
			t.Errorf("root requires upkeep, want it optional: %s", schema)
		}
	}
}

// newUpkeepStartFixture returns a Steps over a real store whose clock reads upkeepClock and whose timers never fire,
// with fake sessions and its worktrees under t.TempDir().
func newUpkeepStartFixture(t *testing.T) *stepStartFixture {
	t.Helper()
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	sessions := &stepStartSessions{writer: writer}
	worktrees := t.TempDir()
	steps := NewSteps(StepsConfig{
		Sessions:     sessions,
		Store:        s,
		Writer:       writer,
		Worktrees:    worktrees,
		Environ:      []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Logger:       slog.New(slog.DiscardHandler),
		GateStateDir: gateShortStateDir(t),
		Now:          upkeepClock,
		NewTimer:     upkeepNoTimer,
		Upkeep:       s,
	})
	t.Cleanup(func() {
		steps.mu.Lock()
		defer steps.mu.Unlock()
		for _, cancel := range steps.loops {
			cancel()
		}
	})
	return &stepStartFixture{steps: steps, sessions: sessions, store: s, worktrees: worktrees}
}

// TestFailureLedgerRecordsUpkeepFindings_SchemaOffersUpkeep: a step session is given the schema with the optional
// upkeep property, while the step row stores the schema its caller gave. A schema that declares upkeep itself is
// refused.
func TestFailureLedgerRecordsUpkeepFindings_SchemaOffersUpkeep(t *testing.T) {
	t.Parallel()
	f := newUpkeepStartFixture(t)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")

	id, err := f.steps.Start(t.Context(), stepStartReadOnly(repo, revision))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	requireUpkeepOffered(t, f.sessions.first(t).Schema)
	row, err := f.store.Step(t.Context(), id)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if row.Schema != stepLoopSchema {
		t.Errorf("stored schema = %s, want the caller's %s", row.Schema, stepLoopSchema)
	}

	verdict, err := upkeepSchema(gates.VerdictSchema)
	if err != nil {
		t.Fatalf("upkeepSchema of the verdict schema: %v", err)
	}
	requireUpkeepOffered(t, verdict)

	const declared = `{"type":"object","properties":{"status":{"type":"string"},"upkeep":{"type":"string"}}}`
	if _, err = upkeepSchema(declared); !errors.Is(err, ErrBadSchema) {
		t.Errorf("upkeepSchema of a schema that declares upkeep = %v, want an error matching ErrBadSchema", err)
	}
}

// TestFailureLedgerRecordsUpkeepFindings_StepReturnRecorded: an implementer-style writing step's done return carries a
// finding, which is recorded under the step's epic, from the step, at the commit the step started on.
func TestFailureLedgerRecordsUpkeepFindings_StepReturnRecorded(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	f := newUpkeepFixture(t, stepDoneWriting(dir, start, nil, time.Minute, &fakeGatePools{}))

	row := upkeepDeliver(t, f, upkeepAppend(stepDoneReturn(commit).StructuredOutput, upkeepFlakyFindings()))

	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	requireUpkeepOccurrence(t, f.store, upkeepFlakyIdentity(), stepLoopID, start)
}

// TestFailureLedgerRecordsUpkeepFindings_ReviewerVerdictRecorded: an agent gate's verdict carries a finding, which is
// recorded the same way a step's return is.
func TestFailureLedgerRecordsUpkeepFindings_ReviewerVerdictRecorded(t *testing.T) {
	t.Parallel()
	gate := stepAgentGate("reviewer")
	f := newUpkeepFixture(t, func(cfg *stepRunConfig) {
		cfg.schema = gates.VerdictSchema
		cfg.doneValue = stepDefaultDone
		cfg.agentGate = &gate
	})
	verdict := verdictTestJSON(t, "done", verdictTestHolds(), nil)

	row := upkeepDeliver(t, f, upkeepAppend(verdict, upkeepFlakyFindings()))

	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done for a verdict that holds", row.End)
	}
	requireUpkeepOccurrence(t, f.store, upkeepFlakyIdentity(), stepLoopID, upkeepRevision)
}

// TestFailureLedgerRecordsUpkeepFindings_JoinsTriageItem: a finding joins the open item a triage's record made under
// the same subject and kind, whatever description the triage gave it, and the occurrence keeps the finding's own
// description.
func TestFailureLedgerRecordsUpkeepFindings_JoinsTriageItem(t *testing.T) {
	t.Parallel()
	f := newUpkeepFixture(t, nil)
	triaged := upkeepFlakyIdentity()
	triaged.Description = "a triage ruled the flake an environment failure"
	if err := f.store.RecordFailure(t.Context(), store.FailureRecord{
		Epic: upkeepEpic, Source: "triage:upkeep", Commit: upkeepRevision, Ruling: kinds.TriageEnvironment,
		KeyLines: "triaged key lines", Identity: triaged,
	}, upkeepClock()); err != nil {
		t.Fatalf("RecordFailure of the triage: %v", err)
	}

	upkeepDeliver(t, f, upkeepAppend(json.RawMessage(upkeepPlain), upkeepFlakyFindings()))

	items := upkeepItems(t, f.store, 1)
	_, occurrences, err := f.store.FailureItemOccurrences(t.Context(), items[0].ID)
	if err != nil {
		t.Fatalf("FailureItemOccurrences: %v", err)
	}
	if len(occurrences) != 2 {
		t.Fatalf("item has %d occurrences, want the triage's and the upkeep's", len(occurrences))
	}
	if occurrences[0].Ruling != kinds.TriageEnvironment {
		t.Errorf("oldest occurrence ruling = %q, want the triage's %q", occurrences[0].Ruling, kinds.TriageEnvironment)
	}
	newest := occurrences[1]
	if newest.Ruling != store.FailureRulingUpkeep || newest.Source != stepLoopID || newest.Epic != upkeepEpic {
		t.Errorf("newest occurrence = %+v, want upkeep from %s under %s", newest, stepLoopID, upkeepEpic)
	}
	if newest.Description != upkeepFlakyDescription {
		t.Errorf("newest occurrence description = %q, want the finding's %q",
			newest.Description, upkeepFlakyDescription)
	}
}

// TestFailureLedgerRecordsUpkeepFindings_ChangesNoOutcome: a return that carries upkeep stores the same result, checks,
// end and status as the same return without it, and its findings are recorded in the ledger.
func TestFailureLedgerRecordsUpkeepFindings_ChangesNoOutcome(t *testing.T) {
	t.Parallel()
	with := newUpkeepFixture(t, nil)
	without := newUpkeepFixture(t, nil)

	got := upkeepDeliver(t, with, upkeepAppend(json.RawMessage(upkeepPlain), upkeepFlakyFindings()))
	want := upkeepDeliver(t, without, json.RawMessage(upkeepPlain))

	requireSameRow(t, got, want)
	if got.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done", got.End)
	}
	upkeepItems(t, with.store, 1)
	upkeepItems(t, without.store, 0)
}

// TestFailureLedgerRecordsUpkeepFindings_ReturnWithoutUpkeepReadAsToday: a return with no upkeep is stored as it was
// given, and records nothing in the ledger.
func TestFailureLedgerRecordsUpkeepFindings_ReturnWithoutUpkeepReadAsToday(t *testing.T) {
	t.Parallel()
	f := newUpkeepFixture(t, nil)

	row := upkeepDeliver(t, f, json.RawMessage(upkeepPlain))

	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	if row.Result != upkeepPlain {
		t.Errorf("result = %s, want the return as given, %s", row.Result, upkeepPlain)
	}
	if names := stepDoneNames(row.Checks); !reflect.DeepEqual(names, []string{stepLoopSchemaName}) {
		t.Errorf("checks = %v, want only the schema check", names)
	}
	upkeepItems(t, f.store, 0)
}

// TestFailureLedgerRecordsUpkeepFindings_FailedWriteChangesNothing: when the ledger refuses a finding's write, the
// write is logged and the return ends as the same return without upkeep does.
func TestFailureLedgerRecordsUpkeepFindings_FailedWriteChangesNothing(t *testing.T) {
	t.Parallel()
	refused := &failingUpkeep{}
	f := newUpkeepFixture(t, func(cfg *stepRunConfig) { cfg.upkeep = refused })

	got := upkeepDeliver(t, f, upkeepAppend(json.RawMessage(upkeepPlain), upkeepFlakyFindings()))
	want := upkeepDeliver(t, newUpkeepFixture(t, nil), json.RawMessage(upkeepPlain))

	if refused.calls != 1 {
		t.Errorf("RecordFailure called %d times, want once for the one finding", refused.calls)
	}
	requireSameRow(t, got, want)
	upkeepItems(t, f.store, 0)
}

// TestFailureLedgerRecordsUpkeepFindings_ReadoptedStepRecorded: a step started under an epic is rebuilt by a restart,
// and a return it makes after the restart carries a finding, which is recorded under the step's epic as a step started
// in this controller's life records it.
func TestFailureLedgerRecordsUpkeepFindings_ReadoptedStepRecorded(t *testing.T) {
	t.Parallel()
	haiku := NewHaiku(HaikuConfig{
		Claude:  haikuWriteFake(t, haikuDir(t), haikuFake{stdout: stepReadoptMetLine}),
		Environ: haikuEnviron(),
	})
	rig := newStepsRig(t, haiku)
	upkeepCreateEpic(t, rig.store)
	start := stepStartReadOnly(stepGitTestRepo(t), "")
	start.Epic = upkeepEpic
	id := rig.startStalled(t, start)
	pid := fakePID(t, filepath.Join(rig.worktrees, id))

	rig.crash()
	restarted, steps := rig.restart(t, rig.environ, slog.New(slog.DiscardHandler))
	// The restarted Steps records upkeep in the store, as StepsConfig.Upkeep sets it for the Steps of a controller.
	steps.upkeep = rig.store
	if err := steps.Readopt(t.Context(), restarted); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if err := restarted.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the manager: %v", err)
	}
	if err := steps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
	requireProcessRunning(t, pid)
	if !restarted.StepLive(id) {
		t.Fatalf("step %s is not live after the restart", id)
	}

	run := stepsRunOf(t, steps, id)
	withUpkeep := upkeepAppend(json.RawMessage(`{"status":"done"}`), upkeepFlakyFindings())
	run.Return(session.TurnEnded{StructuredOutput: withUpkeep})
	stepStartAwait(t, engineOf(rig.manager, rig.steps, restarted, steps, run), "step "+id+" to end", func() bool {
		row, err := steps.Status(t.Context(), id)
		return err == nil && row.End != ""
	})

	row, err := steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if row.End != stepDefaultDone || row.Status != stepDefaultDone {
		t.Fatalf("end = %q status %q, want done done", row.End, row.Status)
	}
	requireUpkeepOccurrence(t, rig.store, upkeepFlakyIdentity(), id, row.Revision)
}

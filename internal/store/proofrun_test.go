package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

type runFixture struct {
	traceFixture
	runs  *ProofRunStore
	event proof.RunEvent
	set   proof.MemberSet
}

func runFixtures(t *testing.T) (runFixture, runFixture) {
	t.Helper()
	a, b := traceStore(t)
	runs := &ProofRunStore{Ledger: a.store}
	prepare := func(f traceFixture) runFixture {
		defs := f.definitions(t)
		manifest := defs[1].GetManifest()
		members := []string{"open", "close"}
		manifest.Coverage = &v1.ProofRecord_Coverage{Kind: "suite", Members: members}
		ex := &v1.ProofRecord_Execution{
			ManifestId: defs[1].Id,
			Consumers:  []*proofConsumer{f.primary},
			Members:    members,
			Generation: 1,
		}
		req := f.node("request")
		req.RequestId = req.Id
		req.Payload = &v1.ProofRecord_Request_{
			Request: &v1.ProofRecord_Request{
				Receiver:  f.primary,
				Operation: &v1.ProofRecord_Request_Execution{Execution: ex},
			},
		}
		auth := proof.RunAuthority{Access: new(traceAccess).access(), Isolation: "workspace"}
		auth.Access.Principal.ID = "writer"
		event := proof.RunEvent{Authority: auth, Write: f.submission("reserve", 0, append(defs, req)...)}
		set := proof.MemberSet{
			RequestID: req.Id,
			Execution: ex,
			Inputs: proof.ResolvedInputs{
				InputRequest: proof.InputRequest{Receiver: f.primary, Requested: manifest},
				Actual:       manifest,
			},
		}
		return runFixture{f, runs, event, set}
	}
	return prepare(a), prepare(b)
}

func (f *runFixture) next(t *testing.T, id string, records ...*proof.Record) proof.RunEvent {
	t.Helper()
	var seq int64
	if err := f.runs.Ledger.read.QueryRowContext(t.Context(), "SELECT max(seq) FROM proof_writes WHERE change_id=$1", f.scope.Change).
		Scan(&seq); err != nil {
		t.Fatal(err)
	}
	e := f.event
	e.Write = f.submission(id, seq, records...)
	return e
}

func (f *runFixture) reserve(t *testing.T) proof.Reservation {
	t.Helper()
	r, err := f.runs.ReserveOrJoin(t.Context(), f.event, f.set)
	if err != nil {
		t.Fatal(err)
	}
	f.event.Fence = r.Work.Fence
	return r
}

func (f *runFixture) recoverOne(t *testing.T) proof.RunWork {
	t.Helper()
	work, err := f.runs.Recoverable(t.Context(), f.event.Authority)
	if err != nil || len(work) != 1 {
		t.Fatalf("recover: %v %v", work, err)
	}
	return work[0]
}

// Recovery reads a consistent snapshot without queuing behind the store writer.
func TestProofRunRecoverableWhileWriterBusy(t *testing.T) {
	f, _ := runFixtures(t)
	f.reserve(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- f.runs.Ledger.writeDB(t.Context(), func(sqlcgen.DBTX) error {
			close(entered)
			<-release
			return nil
		})
	}()
	defer func() {
		close(release)
		if err := <-done; err != nil {
			t.Errorf("hold writer: %v", err)
		}
	}()
	<-entered

	work, err := f.runs.Recoverable(t.Context(), f.event.Authority)
	if err != nil {
		t.Fatalf("recover while writer busy: %v", err)
	}
	if len(work) != 1 || work[0].Fence != f.event.Fence {
		t.Fatalf("recover while writer busy: got %v, want reserved work %v", work, f.event.Fence)
	}
}

func (f *runFixture) startReport(t *testing.T) []*proof.Record {
	t.Helper()
	f.reserve(t)
	records := f.physical(t, "1", f.primary)
	a, obs := records[0], records[1]
	obs.GetObservation().Members = obs.GetObservation().Members[:1]
	if err := f.runs.Start(t.Context(), f.next(t, "start", a), a.GetAttempt()); err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Retain(t.Context(), f.next(t, "retain", obs), obs.Id, obs.GetObservation()); err != nil {
		t.Fatal(err)
	}
	return records
}

func (f *runFixture) finish(t *testing.T, records []*proof.Record) (proof.RunEvent, *v1.ProofRecord_Executed) {
	t.Helper()
	a := records[0].GetAttempt()
	d, r := f.node("decision"), f.node("result")
	d.RequestId, r.RequestId = f.set.RequestID, f.set.RequestID
	d.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: f.set.RequestID,
			Operation: &v1.ProofRecord_Decision_Execution{
				Execution: &v1.ProofRecord_ExecutionDecision{Action: "run", Attempt: a},
			},
		},
	}
	done := &v1.ProofRecord_Executed{Attempt: a, ObservationIds: []string{records[1].Id}}
	r.Payload = &v1.ProofRecord_Result_{
		Result: &v1.ProofRecord_Result{DecisionId: d.Id, Operation: &v1.ProofRecord_Result_Execution{Execution: done}},
	}
	return f.next(t, "complete", d, r), done
}

func (f *runFixture) reopen(t *testing.T) {
	t.Helper()
	path := filepath.Join(filepath.Dir(filepath.Dir(f.runs.Ledger.proofReads.blobs)), "orrery.db")
	if err := f.runs.Ledger.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(t.Context(), path, noSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	f.runs.Ledger = db
}

func TestProofReservationFences(t *testing.T) {
	t.Run("concurrent_join", func(t *testing.T) {
		a, b := runFixtures(t)
		type answer struct {
			r   proof.Reservation
			err error
		}
		ch := make(chan answer, 2)
		for _, f := range []runFixture{a, b} {
			go func() { r, err := f.runs.ReserveOrJoin(t.Context(), f.event, f.set); ch <- answer{r, err} }()
		}
		x, y := <-ch, <-ch
		if x.err != nil || y.err != nil || x.r.Created == y.r.Created || x.r.Work.Fence != y.r.Work.Fence {
			t.Fatalf("reservations: %+v %+v", x, y)
		}
		w := a.recoverOne(t)
		if len(w.Owners) != 2 || w.Owners[0].Receiver.Scope.Change == w.Owners[1].Receiver.Scope.Change ||
			w.WardenRequest == "" {
			t.Fatal(w)
		}
	})
	t.Run("replay", func(t *testing.T) {
		a, _ := runFixtures(t)
		original := a.event
		created := a.reserve(t)
		replay, err := a.runs.ReserveOrJoin(t.Context(), original, a.set)
		if err != nil || replay.Created || replay.Work.Fence != created.Work.Fence || len(replay.Work.Owners) != 1 {
			t.Fatal(replay, err)
		}
		original.Authority.Independent = true
		if _, retryErr := a.runs.ReserveOrJoin(t.Context(), original, a.set); !errors.Is(retryErr, proof.ErrConflict) {
			t.Fatal(retryErr)
		}
	})
	t.Run("member_reports", func(t *testing.T) {
		a, _ := runFixtures(t)
		records := a.startReport(t)
		second := proto.CloneOf(records[1])
		second.Id = "second"
		obs := second.GetObservation()
		obs.Members = []*v1.ProofRecord_Member{{Name: "close", State: traceOK}}
		if err := a.runs.Retain(
			t.Context(),
			a.next(t, "double", second),
			second.Id,
			obs,
		); !errors.Is(
			err,
			proof.ErrConflict,
		) {
			t.Fatal(err)
		}
		obs.Cost = nil
		if err := a.runs.Retain(t.Context(), a.next(t, "second", second), second.Id, obs); err != nil {
			t.Fatal(err)
		}
		if w := a.recoverOne(t); len(w.Remaining) != 0 || len(w.Observations) != 2 {
			t.Fatal(w)
		}
	})
	t.Run("isolated", func(t *testing.T) {
		for _, edit := range []func(*runFixture){
			func(f *runFixture) { f.event.Authority.Isolation = "elsewhere" },
			func(f *runFixture) { f.event.Authority.Independent = true },
			func(f *runFixture) { f.event.Authority.Fresh = true; f.event.Authority.FreshnessID = "new" },
			func(f *runFixture) { f.set.Inputs.Unknowns = []string{"dependency"} },
			func(f *runFixture) { f.set.Inputs.Actual.Tree = "other" },
		} {
			a, b := runFixtures(t)
			a.reserve(t)
			edit(&b)
			if !b.reserve(t).Created {
				t.Fatal("joined non-equivalent work")
			}
		}
	})
	t.Run("unauthorized", func(t *testing.T) {
		a, b := runFixtures(t)
		a.reserve(t)
		b.event.Authority.Access.Authorizer = &traceAccess{deny: a.scope.Change}
		if _, err := b.runs.ReserveOrJoin(t.Context(), b.event, b.set); !errors.Is(err, proof.ErrForbidden) {
			t.Fatal(err)
		}
		if len(a.recoverOne(t).Owners) != 1 {
			t.Fatal("unauthorized owner persisted")
		}
	})
	t.Run("detach", func(t *testing.T) {
		a, b := runFixtures(t)
		a.reserve(t)
		b.reserve(t)
		detach := func(f *runFixture) {
			e := f.next(t, "cancel", f.edge("cancel", f.primary, f.prefix+"read", f.prefix+"opens"))
			if err := f.runs.DetachConsumer(t.Context(), e, f.primary); err != nil {
				t.Fatal(err)
			}
		}
		detach(&a)
		if w := b.recoverOne(t); len(w.Owners) != 1 || !proto.Equal(w.Owners[0].Receiver, b.primary) {
			t.Fatal(w)
		}
		detach(&b)
		if work, err := a.runs.Recoverable(t.Context(), a.event.Authority); err != nil || len(work) != 0 {
			t.Fatal(work, err)
		}
	})
	t.Run("reopen_completion", func(t *testing.T) {
		a, b := runFixtures(t)
		records := a.startReport(t)
		b.reserve(t)
		e, done := a.finish(t, records)
		a.reopen(t)
		if w := a.recoverOne(t); w.State != "running" || len(w.Observations) != 1 {
			t.Fatal(w)
		}
		if err := a.runs.Complete(t.Context(), e, done); err != nil {
			t.Fatal(err)
		}
		a.reopen(t)
		if err := a.runs.Complete(t.Context(), e, done); err != nil {
			t.Fatal(err)
		}
		if w := a.recoverOne(t); !proto.Equal(w.Completed, done) || len(w.Owners) != 2 || len(w.Observations) != 1 {
			t.Fatal(w)
		}
		b.store = a.runs.Ledger
		edge := b.edge("delivery", b.primary, "bread", records[1].Id)
		b.append(t, b.next(t, "deliver", edge).Write)
		if runRowCount(t, b.store, "proof_run_results") != 1 {
			t.Fatal("duplicate physical report")
		}
	})
	t.Run("cancel_before_delivery", func(t *testing.T) {
		a, b := runFixtures(t)
		records := a.startReport(t)
		b.reserve(t)
		e, done := a.finish(t, records)
		if err := a.runs.Complete(t.Context(), e, done); err != nil {
			t.Fatal(err)
		}
		cancel := b.next(t, "cancel", b.edge("cancel", b.primary, "bread", "bopens"))
		if err := b.runs.DetachConsumer(t.Context(), cancel, b.primary); err != nil {
			t.Fatal(err)
		}
		b.refuse(t, b.next(t, "late", b.edge("late", b.primary, "bread", records[1].Id)).Write)
		if w := a.recoverOne(t); w.Completed == nil || len(w.Owners) != 1 {
			t.Fatal(w)
		}
	})
	t.Run("stale_generation", func(t *testing.T) {
		a, _ := runFixtures(t)
		records := a.startReport(t)
		e, done := a.finish(t, records)
		e.Fence.Generation++
		if err := a.runs.Complete(t.Context(), e, done); !errors.Is(err, proof.ErrStale) {
			t.Fatal(err)
		}
		e.Fence.Generation--
		forged := proto.CloneOf(done)
		forged.Attempt.WardenAttempt = "foreign"
		if err := a.runs.Complete(t.Context(), e, forged); !errors.Is(err, proof.ErrStale) {
			t.Fatal(err)
		}
		if a.recoverOne(t).Completed != nil {
			t.Fatal("stale completion")
		}
	})
	t.Run("selective_replacement", testRunReplacement)
	t.Run("atomic_rollback", func(t *testing.T) {
		a, _ := runFixtures(t)
		proofExec(
			t,
			a.store,
			"ALTER TABLE proof_run_events ADD CONSTRAINT reject_event CHECK (false) NOT VALID",
		)
		if _, err := a.runs.ReserveOrJoin(t.Context(), a.event, a.set); err == nil {
			t.Fatal("event accepted")
		}
		for _, table := range []string{"proof_writes", "proof_records", "proof_runs", "proof_run_consumers"} {
			if runRowCount(t, a.store, table) != 0 {
				t.Fatal(table)
			}
		}
		proofExec(t, a.store, "ALTER TABLE proof_run_events DROP CONSTRAINT reject_event")
		if !a.reserve(t).Created {
			t.Fatal("failed write held reservation")
		}
	})
	t.Run("legacy_reader", func(t *testing.T) {
		a, b := runFixtures(t)
		records := a.startReport(t)
		legacy := b.physical(t, "2", b.primary)
		open, err := a.store.OpenEvidenceRuns(t.Context())
		if err != nil || len(open) != 1 || open[0].ID != legacy[0].GetAttempt().Run {
			t.Fatal(open, err)
		}
		if owned, readErr := a.store.ProofOwnsRun(t.Context(), records[0].GetAttempt().Run); readErr != nil || !owned {
			t.Fatal(owned, readErr)
		}
	})
}

func interruptedRun(t *testing.T) (runFixture, []*proof.Record, *proof.Record, *proof.Record) {
	t.Helper()
	a, _ := runFixtures(t)
	a.reserve(t)
	records := a.physical(t, "1", a.primary)
	if err := a.runs.Start(t.Context(), a.next(t, "start", records[0]), records[0].GetAttempt()); err != nil {
		t.Fatal(err)
	}
	if err := a.runs.Retain(
		t.Context(),
		a.next(t, "retain", records[1]),
		records[1].Id,
		records[1].GetObservation(),
	); err != nil {
		t.Fatal(err)
	}
	a.append(t, a.next(t, "review", a.review(a.primary, records[1].Id, traceMissing)...).Write)
	req, d := a.node("recovery"), a.node("replace")
	req.RequestId, d.RequestId = req.Id, req.Id
	attempt := records[0].GetAttempt()
	rec := &v1.ProofRecord_Recovery{
		AttemptId:      attempt.AttemptId,
		Generation:     1,
		Consumers:      attempt.Consumers,
		ObservationIds: []string{records[1].Id},
		Interruption:   "lost",
	}
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  a.primary,
			Operation: &v1.ProofRecord_Request_Recovery{Recovery: rec},
		},
	}
	decision := &v1.ProofRecord_RecoveryDecision{
		Action:             "replace",
		PriorAttemptId:     attempt.AttemptId,
		ExpectedGeneration: 1,
		Consumers:          attempt.Consumers,
	}
	d.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation:       &v1.ProofRecord_Decision_Recovery{Recovery: decision},
		},
	}
	return a, records, req, d
}

func testRunReplacement(t *testing.T) {
	a, records, req, d := interruptedRun(t)
	decision := d.GetDecision().GetRecovery()
	lost := proto.CloneOf(d)
	lost.Id = "lost"
	lost.GetDecision().GetRecovery().Action = "lost"
	interrupted, lossErr := a.runs.Recover(t.Context(), a.next(t, "lost", req, lost), lost.GetDecision().GetRecovery())
	if lossErr != nil || interrupted.State != "lost" || len(interrupted.Observations) != 1 {
		t.Fatal(interrupted, lossErr)
	}
	next := proto.CloneOf(a.event.Write.Records[len(a.event.Write.Records)-1])
	next.Id, next.RequestId = "next", "next"
	next.GetRequest().GetExecution().Generation = 2
	next.GetRequest().GetExecution().Members = []string{"close"}
	w, err := a.runs.Recover(t.Context(), a.next(t, "replace", d, next), decision)
	if err != nil || w.Generation != 2 || w.Attempt != nil || len(w.Remaining) != 1 || w.Remaining[0] != "close" ||
		len(w.Observations) != 1 {
		t.Fatal(w, err)
	}
	testNarrowCheckpoint(t, a.store, w)
	e, done := a.finish(t, records)
	if err = a.runs.Complete(t.Context(), e, done); !errors.Is(err, proof.ErrStale) {
		t.Fatal(err)
	}
	if got := a.detail(t, "areadresult").
		GetResult().
		GetReview(); got.Execution.Outcome != traceOK ||
		got.Assertion.Outcome != traceMissing {
		t.Fatal(got)
	}
}

func runRowCount(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.read.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestProofRecoverIgnoresOtherFreshness(t *testing.T) {
	f, _ := runFixtures(t)
	f.reserve(t)
	proofExec(t, f.store, "DROP TRIGGER proof_records_update ON proof_records")
	proofExec(t, f.store, "UPDATE proof_records SET record_pb=decode('ff','hex') WHERE id=$1", f.set.RequestID)
	foreign := f.event.Authority
	foreign.FreshnessID = "other"
	works, err := f.runs.Recoverable(t.Context(), foreign)
	if err != nil || len(works) != 0 {
		t.Fatalf("read unrelated run: %v", err)
	}
	if _, err = f.runs.Recoverable(t.Context(), f.event.Authority); err == nil {
		t.Fatal("missed invalid own source")
	}
}
func TestPlannerHandoff(t *testing.T) {
	t.Parallel()
	a, _, req, d := interruptedRun(t)
	decision := d.GetDecision().GetRecovery()
	decision.Action = "cancel"
	decision.Instructions = "resolve missing toolchain"
	event := a.next(t, "cancel", req, d)
	for range 2 {
		if _, err := a.runs.Recover(t.Context(), event, decision); err != nil {
			t.Fatal(err)
		}
	}
	triggers, err := a.store.fixtureQueries().ListEpicTriggers(t.Context(), a.primary.Scope.Change)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, item := range triggers {
		if strings.Contains(item.Cause, "resolve missing toolchain") && strings.Contains(item.Cause, "close") {
			n++
		}
	}
	if n != 1 {
		t.Fatal(triggers)
	}
}

func TestProofRunRefreshFence(t *testing.T) {
	f, _ := runFixtures(t)
	fence := f.reserve(t).Work.Fence
	auth := f.event.Authority
	w, err := f.runs.RecoverableRun(t.Context(), auth, fence)
	if err != nil || w.Fence != fence || w.Source.RequestID != f.set.RequestID || len(w.Owners) != 1 {
		t.Fatalf("authorized refresh: %v, %v", w, err)
	}
	stale := fence
	stale.Generation++
	foreign := auth
	foreign.FreshnessID = "different"
	for _, tc := range []struct {
		auth  proof.RunAuthority
		fence proof.Fence
	}{{auth, stale}, {foreign, fence}} {
		if _, err = f.runs.RecoverableRun(t.Context(), tc.auth, tc.fence); !errors.Is(err, proof.ErrStale) {
			t.Fatalf("refresh accepted stale or foreign run: %v", err)
		}
	}
}

// Startup issues the lookup for each distinct authority. Even a search on
// isolation alone would repeatedly decode every reservation for a repository.
func TestProofRecoveryLookupPlan(t *testing.T) {
	t.Parallel()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "proof.db"))
	plan := strings.Join(planDetails(t, s.db.DB, "recoveryLookup", recoveryLookup+" ORDER BY work_id"), "\n")
	if !strings.Contains(plan, "SEARCH proof_runs USING INDEX proof_runs_recovery") ||
		!strings.Contains(plan, "isolation = $1") || !strings.Contains(plan, "{stage}") ||
		!strings.Contains(plan, "= $2") || !strings.Contains(plan, "{freshness}") || !strings.Contains(plan, "= $3") {
		t.Errorf("startup must seek by isolation, stage and freshness:\n%s", plan)
	}
	if !strings.Contains(plan, "SEARCH proof_run_events USING INDEX") ||
		!strings.Contains(plan, "work_id = r.work_id") || !strings.Contains(plan, "generation = r.generation") {
		t.Errorf("completion lookup must seek the matching generation:\n%s", plan)
	}
}

func testNarrowCheckpoint(t *testing.T, s *Store, w proof.RunWork) {
	t.Helper()
	const capture = "old-capture"
	proofExec(t, s, "INSERT INTO proof_placements(work_id,generation,capture,checkpoint) VALUES($1,$2,$3,$4)",
		w.WorkID, w.Generation, capture, []byte("old"))
	narrow := func(run, id, prior string) error {
		return s.NarrowProofPlacement(t.Context(), w.Fence, run, id, []byte(prior), []byte("new"))
	}
	for _, err := range []error{
		narrow("another", capture, "old"),
		narrow(w.WardenRequest, "other", "old"),
		narrow(w.WardenRequest, capture, "changed"),
	} {
		if !errors.Is(err, proof.ErrStale) {
			t.Fatalf("accepted mismatched checkpoint: %v", err)
		}
	}
	if err := narrow(w.WardenRequest, capture, "old"); err != nil {
		t.Fatal(err)
	}
	if err := narrow(w.WardenRequest, capture, "old"); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("second write: %v", err)
	}
	if got, err := s.ProofPlacement(t.Context(), w.Fence); err != nil || string(got) != "new" {
		t.Fatal(string(got), err)
	}
}

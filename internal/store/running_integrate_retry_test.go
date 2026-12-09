package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// runningRetryGate is the Done gate the running-retry tests give integrateEpic, so a check of it is one of the epic's
// Done gate checks.
const runningRetryGate = "lint"

// runningRetryReason is the reason of the triage a retry of the running integrate run records, for a retry the owner
// made.
const runningRetryReason = "the owner's retry of node integrate reran the run before the triage of its failed Done " +
	"gate " + runningRetryGate + " started, so the failure is recorded a change and the run fails"

// openRunningRetryStore opens integrateEpic as openIntegrateStore does, with runningRetryGate as its one Done gate.
func openRunningRetryStore(t *testing.T) *Store {
	t.Helper()
	s := openEpicStore(t)
	row := fullEpic(integrateEpic)
	row.Base = integrationBase
	row.DoneGates = []string{runningRetryGate}
	createEpic(t, s, row)
	return s
}

// startRunningRetryRun starts the integrate run at retryLatestBatch as attempt 1 of a run whose Done gate is running:
// it is prepared at rev-1, with its result recorded and its refs checked.
func startRunningRetryRun(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	startIntegrateRuns(t, s, NodeRun{Path: retryLatestBatch, ID: "id-s2", Node: "integrate", Kind: "integrate",
		Attempt: 1})
	if err := s.PrepareNode(ctx, integrateEpic, retryLatestBatch, 1, "rev-1", "refs-1"); err != nil {
		t.Fatalf("PrepareNode: %v", err)
	}
	if err := s.RecordNodeResult(ctx, integrateEpic, retryLatestBatch, 1, retryComposed); err != nil {
		t.Fatalf("RecordNodeResult: %v", err)
	}
	if err := s.CheckNodeRefs(ctx, integrateEpic, retryLatestBatch, 1, nil, integrateEndedAt()); err != nil {
		t.Fatalf("CheckNodeRefs: %v", err)
	}
}

// endRunningRetryGate stores the first run of the Done gate of the running run at retryLatestBatch, at rev-1, and ends
// it with exit, as its holder does. It returns the id of the check.
func endRunningRetryGate(t *testing.T, s *Store, exit int) string {
	t.Helper()
	ctx := context.Background()
	id := NodeWorkID("id-s2", 1, "done 1")
	if err := s.AddNodeCheck(ctx, NodeCheck{
		ID: id, Epic: integrateEpic, Path: retryLatestBatch, Revision: "rev-1", Argv: []string{"./bin/lint"},
		Limit: 60, Gate: runningRetryGate,
	}, integrateStartedAt()); err != nil {
		t.Fatalf("AddNodeCheck %s: %v", id, err)
	}
	if err := s.EndNodeCheck(ctx, id, NodeCheckEnd{Exit: exit, Stderr: "lint failed"}, integrateEndedAt()); err != nil {
		t.Fatalf("EndNodeCheck %s: %v", id, err)
	}
	return id
}

// requireRunningRetryTriage fails unless the only triage of integrateEpic is the change of check recorded at path with
// the running-retry reason, at the second created.
func requireRunningRetryTriage(t *testing.T, s *Store, check, path string, created time.Time) {
	t.Helper()
	triages, err := s.GateTriages(context.Background(), integrateEpic)
	if err != nil {
		t.Fatalf("GateTriages: %v", err)
	}
	want := []GateTriage{{
		Check: check, Path: path, Step: NodeWorkID("id-s2", 1, "triage done 1"), Verdict: "change",
		Reason: runningRetryReason, Created: created,
	}}
	if !reflect.DeepEqual(triages, want) {
		t.Errorf("triages of epic %s = %+v, want %+v", integrateEpic, triages, want)
	}
}

// TestRunningIntegrateRetryRecordsTheTriageOfItsFailedGate checks that RetryNode naming a running integrate run by its
// node id, whose failed Done gate has no triage, records that check's triage as a change naming the retry, in the same
// write. The run stays running for the flow to end, and the epic is unparked.
func TestRunningIntegrateRetryRecordsTheTriageOfItsFailedGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunningRetryStore(t)
	startRunningRetryRun(t, s)
	check := endRunningRetryGate(t, s, 1)
	parkIntegrateEpic(t, s)

	retried := time.Unix(1700000000, 0)
	if err := s.RetryNode(ctx, integrateEpic, "integrate", Maker{By: MakerOwner}, retried); err != nil {
		t.Fatalf("RetryNode of a running integrate run: %v", err)
	}
	requireRunningRetryTriage(t, s, check, retryLatestBatch, retried)
	requireIntegrateRun(t, s, retryLatestBatch, NodeRun{
		Path: retryLatestBatch, ID: "id-s2", Node: "integrate", Kind: "integrate", Attempt: 1,
		Revision: "rev-1", Refs: "refs-1", Result: retryComposed, RefsChecked: true,
		State: NodeRunning, Started: integrateStartedAt(),
	})
	requireParkOfIntegrateEpic(t, s, "")
}

// TestRunningIntegrateRetryNamedByItsPathRecordsTheTriage checks that RetryNode naming the same running integrate run
// by its path records the triage of its failed Done gate, as RetryNode by its node id does.
func TestRunningIntegrateRetryNamedByItsPathRecordsTheTriage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunningRetryStore(t)
	startRunningRetryRun(t, s)
	check := endRunningRetryGate(t, s, 1)

	retried := time.Unix(1700000000, 0)
	if err := s.RetryNode(ctx, integrateEpic, retryLatestBatch, Maker{By: MakerOwner}, retried); err != nil {
		t.Fatalf("RetryNode of running integrate run %s by its path: %v", retryLatestBatch, err)
	}
	requireRunningRetryTriage(t, s, check, retryLatestBatch, retried)
}

// TestRunningIntegrateRetryRefusesARunningRunWithNoFailedCheck checks that RetryNode of a running integrate run with no
// check of its Done gate is a RefusalError that changes nothing: no triage is recorded and the run stays as it was.
func TestRunningIntegrateRetryRefusesARunningRunWithNoFailedCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunningRetryStore(t)
	startRunningRetryRun(t, s)
	parkIntegrateEpic(t, s)

	requireRefusal(
		t,
		s.RetryNode(ctx, integrateEpic, "integrate", Maker{By: MakerOwner}, time.Unix(1700000000, 0)),
		retryNotParked,
	)
	if triages, err := s.GateTriages(ctx, integrateEpic); err != nil || len(triages) != 0 {
		t.Errorf("triages of epic %s = %+v (err %v), want none", integrateEpic, triages, err)
	}
	requireIntegrateRun(t, s, retryLatestBatch, NodeRun{
		Path: retryLatestBatch, ID: "id-s2", Node: "integrate", Kind: "integrate", Attempt: 1,
		Revision: "rev-1", Refs: "refs-1", Result: retryComposed, RefsChecked: true,
		State: NodeRunning, Started: integrateStartedAt(),
	})
	requireParkOfIntegrateEpic(t, s, retryParkReason)
}

// TestRunningIntegrateRetryRefusesARunningRunWithAPassedCheck checks that RetryNode of a running integrate run whose
// Done gate check passed is a RefusalError that changes nothing, since that check has no failure to triage.
func TestRunningIntegrateRetryRefusesARunningRunWithAPassedCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunningRetryStore(t)
	startRunningRetryRun(t, s)
	endRunningRetryGate(t, s, 0)
	parkIntegrateEpic(t, s)

	requireRefusal(
		t,
		s.RetryNode(ctx, integrateEpic, "integrate", Maker{By: MakerOwner}, time.Unix(1700000000, 0)),
		retryNotParked,
	)
	if triages, err := s.GateTriages(ctx, integrateEpic); err != nil || len(triages) != 0 {
		t.Errorf("triages of epic %s = %+v (err %v), want none", integrateEpic, triages, err)
	}
	requireParkOfIntegrateEpic(t, s, retryParkReason)
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func (mutation *runMutation) readWork(ctx context.Context) error {
	fence := mutation.fence
	work := proof.RunWork{Fence: fence}
	var source, key, event string
	var attempt sql.NullString
	var seq int64
	err := mutation.tx.QueryRowContext(ctx, `SELECT source_id,reservation,attempt_id,warden_request,state,
 COALESCE((SELECT event_id FROM proof_run_events e WHERE e.work_id=r.work_id AND e.generation=r.generation
 AND (event_id LIKE 'lost:%' OR event_id LIKE 'resume:%' OR event_id LIKE 'complete:%') ORDER BY write_seq DESC LIMIT 1),''),
 COALESCE((SELECT max(write_seq) FROM proof_run_events e WHERE e.work_id=r.work_id AND e.generation=r.generation AND event_id LIKE 'complete:%'),0)
 FROM proof_runs r WHERE work_id=$1 AND generation=$2 AND isolation=$3`, fence.WorkID, fence.Generation, mutation.auth.Isolation).
		Scan(&source, &key, &attempt, &work.WardenRequest, &work.State, &event, &seq)
	if errors.Is(err, sql.ErrNoRows) {
		return proof.ErrStale
	}
	if err != nil {
		return fmt.Errorf("read reservation: %w", err)
	}
	if opErr := mutation.restoreSource(ctx, &work, source, key); opErr != nil {
		return opErr
	}
	if priorErr := mutation.restorePrior(ctx, &work); priorErr != nil {
		return priorErr
	}
	work.Attempt = mutation.nodes[attempt.String].GetAttempt()
	if attempt.Valid && work.Attempt == nil {
		return proof.ErrIntegrity
	}
	if opErr := mutation.restoreEvent(ctx, &work, event, seq); opErr != nil {
		return opErr
	}
	if opErr := mutation.restoreFleet(ctx, &work); opErr != nil {
		return opErr
	}
	if opErr := mutation.restoreOwners(ctx, &work); opErr != nil {
		return opErr
	}
	if opErr := mutation.restoreReplacement(ctx, &work); opErr != nil {
		return opErr
	}
	if opErr := mutation.restoreReports(ctx, &work); opErr != nil {
		return opErr
	}
	if opErr := mutation.restoreJudgment(ctx, &work); opErr != nil {
		return opErr
	}
	mutation.work = work
	return nil
}

// restoreJudgment finds the committed resume or lost judgment that most recently ended on this generation. Its decision
// is the predecessor of any later judgment, so the engine can give that judgment its own identity in the ledger.
func (mutation *runMutation) restoreJudgment(ctx context.Context, work *proof.RunWork) error {
	var seq int64
	if err := mutation.tx.QueryRowContext(ctx, `SELECT COALESCE(max(write_seq),0) FROM proof_run_events e
 WHERE e.work_id=$1 AND e.generation=$2 AND (event_id LIKE 'lost:%' OR event_id LIKE 'resume:%')`,
		work.WorkID, work.Generation).Scan(&seq); err != nil {
		return fmt.Errorf("read judgment: %w", err)
	}
	if seq == 0 {
		return nil
	}
	var id string
	if err := mutation.tx.QueryRowContext(ctx, "SELECT id FROM proof_records WHERE write_seq=$1 AND kind='decision'", seq).
		Scan(&id); err != nil {
		return fmt.Errorf("read judgment decision: %w", err)
	}
	work.Judgment = mutation.nodes[id]
	if work.Judgment == nil {
		return proof.ErrIntegrity
	}
	return nil
}

// restoreEvent applies the latest completion or loss on this generation to the work it reads.
func (mutation *runMutation) restoreEvent(ctx context.Context, work *proof.RunWork, event string, seq int64) error {
	if strings.HasPrefix(event, "complete:") {
		var id string
		if opErr := mutation.tx.QueryRowContext(ctx, "SELECT id FROM proof_records WHERE write_seq=$1 AND kind='result'", seq).
			Scan(&id); opErr != nil {
			return fmt.Errorf("read completion: %w", opErr)
		}
		work.Completed = mutation.nodes[id].GetResult().GetExecution()
		if work.Completed == nil {
			return proof.ErrIntegrity
		}
		work.State = "completed"
	} else if strings.HasPrefix(event, "lost:") && work.State != "retired" {
		work.State = proofLost
	}
	return nil
}

func (mutation *runMutation) restoreSource(ctx context.Context, work *proof.RunWork, id, key string) error {
	req := mutation.nodes[id].GetRequest()
	if req.GetExecution() == nil || mutation.retired[id] || mutation.retired[req.GetExecution().ManifestId] {
		return proof.ErrStale
	}
	if err := mutation.endpoint(ctx, req.Receiver); err != nil {
		return err
	}
	var identity reservationIdentity
	if err := json.Unmarshal([]byte(key), &identity); err != nil {
		return fmt.Errorf("decode reservation: %w", err)
	}
	if identity.Freshness != mutation.auth.FreshnessID || identity.Stage != mutation.auth.Access.Stage.Key() {
		return proof.ErrForbidden
	}
	in := proof.ResolvedInputs{Unknowns: identity.Unknowns}
	in.Receiver = req.Receiver
	in.Requested = new(v1.ProofRecord_Manifest)
	if err := proto.Unmarshal(identity.Requested, in.Requested); err != nil {
		return fmt.Errorf("requested inputs: %w", err)
	}
	if len(identity.Actual) > 0 {
		in.Actual = new(v1.ProofRecord_Manifest)
		if err := proto.Unmarshal(identity.Actual, in.Actual); err != nil {
			return fmt.Errorf("resolved inputs: %w", err)
		}
	}
	work.Source = proof.MemberSet{RequestID: id, Execution: req.GetExecution(), Inputs: in}
	work.Remaining = slices.Clone(identity.Members)
	return nil
}

func (mutation *runMutation) restoreOwners(ctx context.Context, work *proof.RunWork) error {
	rows, err := mutation.q.ProofRunOwners(
		ctx,
		sqlcgen.ProofRunOwnersParams{WorkID: work.WorkID, Generation: work.Generation},
	)
	if err != nil {
		return fmt.Errorf("read owners: %w", err)
	}
	indices := make(map[string]int)
	for _, row := range rows {
		key := string(row.ConsumerKey)
		i, ok := indices[key]
		if !ok {
			consumer := new(proofConsumer)
			if opErr := proto.Unmarshal(row.ConsumerKey, consumer); opErr != nil {
				return fmt.Errorf("decode consumer: %w", opErr)
			}
			if mutation.retired[row.RequestRecord] ||
				!containsConsumer(
					mutation.nodes[row.RequestRecord].GetRequest().GetExecution().GetConsumers(),
					consumer,
				) {
				return proof.ErrStale
			}
			if opErr := mutation.endpoint(ctx, consumer); opErr != nil {
				return opErr
			}
			i = len(work.Owners)
			indices[key] = i
			owner := proof.Ownership{Receiver: consumer, Request: mutation.nodes[row.RequestRecord]}
			if ownerErr := mutation.restoreObligation(&owner); ownerErr != nil {
				return ownerErr
			}
			work.Owners = append(work.Owners, owner)
		}
		work.Owners[i].Members = append(work.Owners[i].Members, row.Member)
	}
	return nil
}

func (mutation *runMutation) restoreReports(ctx context.Context, work *proof.RunWork) error {
	seen := make(map[string]bool)
	for generation := int64(1); generation <= work.Generation; generation++ {
		rows, err := mutation.q.ProofRunResults(
			ctx,
			sqlcgen.ProofRunResultsParams{WorkID: work.WorkID, Generation: generation},
		)
		if err != nil {
			return fmt.Errorf("read reports: %w", err)
		}
		for _, row := range rows {
			record := mutation.nodes[row.ObservationID]
			if record.GetObservation() == nil {
				return proof.ErrIntegrity
			}
			if !seen[record.Id] {
				if accessErr := mutation.reportAccess(ctx, record); accessErr != nil {
					return accessErr
				}
				work.Observations = append(work.Observations, record)
				seen[record.Id] = true
			}
			if reportedMember(record.GetObservation(), row.Member) {
				work.Remaining = slices.DeleteFunc(work.Remaining, func(name string) bool { return name == row.Member })
			}
		}
	}
	return nil
}

// Keep the completion probe correlated. A hashed subplan would read all
// completion events once per authority during startup.
const recoveryLookup = `SELECT work_id,generation,record_pb FROM proof_runs r JOIN proof_records p ON p.id=r.source_id
 WHERE isolation=$1 AND COALESCE((r.reservation::json #>> '{stage}'),'')=$2
 AND (r.reservation::json #>> '{freshness}')=$3 AND (state<>'retired' OR EXISTS(SELECT 1 FROM proof_run_events e
 WHERE e.work_id=r.work_id AND e.generation=r.generation AND event_id LIKE 'complete:%' OFFSET 0))`

// Recoverable includes physically completed work for idempotent receiver delivery.
func (s *ProofRunStore) Recoverable(ctx context.Context, auth proof.RunAuthority) ([]proof.RunWork, error) {
	return s.recoverable(ctx, auth, nil)
}

// RecoverableRun applies the same authorization and ownership checks as the
// startup sweep, restricted to the requested generation before decoding.
func (s *ProofRunStore) RecoverableRun(
	ctx context.Context,
	auth proof.RunAuthority,
	fence proof.Fence,
) (proof.RunWork, error) {
	works, err := s.recoverable(ctx, auth, &fence)
	if err != nil {
		return proof.RunWork{}, err
	}
	if len(works) != 1 {
		return proof.RunWork{}, proof.ErrStale
	}
	return works[0], nil
}

type recoveryCandidate struct {
	fence proof.Fence
	data  []byte
}

// Load and close the cursor before issuing nested queries on this connection.
func recoveryCandidates(
	ctx context.Context,
	db sqlcgen.DBTX,
	query string,
	args []any,
) (pending []recoveryCandidate, readErr error) {
	rows, err := db.QueryContext(ctx, query+" ORDER BY work_id", args...)
	if err != nil {
		return nil, fmt.Errorf("list proof work: %w", err)
	}
	defer func() { readErr = errors.Join(readErr, rows.Close()) }()
	for rows.Next() {
		var c recoveryCandidate
		if scanErr := rows.Scan(&c.fence.WorkID, &c.fence.Generation, &c.data); scanErr != nil {
			return nil, fmt.Errorf("read proof work: %w", scanErr)
		}
		pending = append(pending, c)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("proof candidates: %w", err)
	}
	return pending, nil
}

func (s *ProofRunStore) recoverable(
	ctx context.Context,
	auth proof.RunAuthority,
	target *proof.Fence,
) ([]proof.RunWork, error) {
	query := recoveryLookup
	args := []any{auth.Isolation, auth.Access.Stage.Key(), auth.FreshnessID}
	if target != nil {
		query += " AND r.work_id=$4 AND r.generation=$5"
		args = append(args, target.WorkID, target.Generation)
	}
	var out []proof.RunWork
	err := readEngineDBTx(ctx, s.Ledger.recoveryRead, func(db sqlcgen.DBTX) error {
		pending, err := recoveryCandidates(ctx, db, query, args)
		if err != nil {
			return err
		}
		bound, release := s.Ledger.bindProofTx(ctx, db)
		defer release()
		for _, c := range pending {
			work, workErr := s.recoverRun(bound, proofReader{db, s.Ledger.proofReads.history}, auth, c.fence, c.data)
			if errors.Is(workErr, proof.ErrForbidden) || errors.Is(workErr, proof.ErrStale) {
				continue
			}
			if workErr != nil {
				return workErr
			}
			if len(work.Owners) > 0 {
				out = append(out, work)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("recover proof runs: %w", err)
	}
	return out, nil
}

// Recover applies a filed decision. A replacement execution request identifies
// the unresolved subset selected by the responder.
func (s *ProofRunStore) Recover(
	ctx context.Context,
	event proof.RunEvent,
	decision *v1.ProofRecord_RecoveryDecision,
) (proof.RunWork, error) {
	if decision == nil {
		return proof.RunWork{}, proof.ErrInvalid
	}
	result, err := s.mutate(ctx, event, decision.Action, decision, func(mutation *runMutation) error {
		work := mutation.work
		if work.Attempt == nil || work.Attempt.AttemptId != decision.PriorAttemptId ||
			work.Generation != decision.ExpectedGeneration {
			return proof.ErrStale
		}
		if !slices.ContainsFunc(
			mutation.in.Records,
			func(record *proof.Record) bool { return proto.Equal(record.GetDecision().GetRecovery(), decision) },
		) {
			return proof.ErrForbidden
		}
		switch decision.Action {
		case proofLost:
			return nil
		case "resume":
			return mutation.warden(ctx, work.Attempt)
		case "cancel":
			if err := mutation.exec(
				ctx,
				"UPDATE proof_run_consumers SET detached=1 WHERE work_id=$1 AND generation=$2",
				work.WorkID,
				work.Generation,
			); err != nil {
				return err
			}
			if err := mutation.retire(ctx); err != nil {
				return err
			}
			return mutation.handBack(ctx, decision, time.Now())
		case "replace":
			return mutation.replace(ctx)
		default:
			return proof.ErrInvalid
		}
	})
	return result.Work, err
}

func (mutation *runMutation) replace(ctx context.Context) error {
	work := mutation.work
	set, selectErr := work.Replacement("")
	if selectErr != nil {
		return fmt.Errorf("replacement members: %w", selectErr)
	}
	var found bool
	for _, record := range mutation.in.Records {
		ex := record.GetRequest().GetExecution()
		if ex == nil {
			continue
		}
		if found || !proto.Equal(ex, set.Execution) ||
			!proto.Equal(record.GetRequest().Receiver, set.Inputs.Receiver) {
			return proof.ErrInvalid
		}
		found = true
		set.Execution, set.RequestID = ex, record.Id
	}
	if !found {
		return proof.ErrInvalid
	}
	var key string
	if err := mutation.tx.QueryRowContext(ctx, "SELECT reservation FROM proof_runs WHERE work_id=$1 AND generation=$2", work.WorkID, work.Generation).
		Scan(&key); err != nil {
		return fmt.Errorf("replacement key: %w", err)
	}
	var identity reservationIdentity
	if err := json.Unmarshal([]byte(key), &identity); err != nil {
		return fmt.Errorf("decode prior key: %w", err)
	}
	identity.Members = set.Execution.Members
	identity.Private = set.RequestID
	data, err := json.Marshal(identity)
	if err != nil {
		return fmt.Errorf("encode replacement: %w", err)
	}
	if opErr := mutation.retire(ctx); opErr != nil {
		return opErr
	}
	mutation.fence.Generation++
	if opErr := mutation.insertRun(ctx, set, string(data), identity.Members); opErr != nil {
		return opErr
	}
	return mutation.exec(ctx, `INSERT INTO proof_run_consumers
 SELECT c.work_id,$1,c.member,c.consumer_key,c.request_record,0 FROM proof_run_consumers c
 JOIN proof_run_members n ON n.work_id=c.work_id AND n.generation=$2 AND n.member=c.member
 WHERE c.work_id=$3 AND c.generation=$4 AND c.detached=0`, mutation.fence.Generation, mutation.fence.Generation, work.WorkID, work.Generation)
}

// Submission, grant and physical outcome are already durable in the fleet
// ledger. Read that history in this snapshot, including the gap before Start.
func (mutation *runMutation) restoreFleet(ctx context.Context, work *proof.RunWork) error {
	row, err := mutation.q.GetFleetRequest(ctx, work.WardenRequest)
	if errors.Is(err, sql.ErrNoRows) {
		if work.Attempt.GetWardenRequest() != "" {
			return proof.ErrIntegrity
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read submitted work: %w", err)
	}
	history, err := readFleetHistory(ctx, mutation.q, row)
	if err != nil {
		return err
	}
	rev := history.Request.GetPins().GetCodeRevision()
	manifest := mutation.nodes[work.Source.Execution.ManifestId].GetManifest()
	if rev.GetCommit() != work.Source.Inputs.Receiver.Scope.Candidate || rev.GetTree() != manifest.Tree ||
		!slices.Equal(history.Request.Argv, manifest.Argv) {
		return proof.ErrIntegrity
	}
	if work.State == "reserved" {
		work.State = "submitted"
	}
	restoreFleetRecords(work, history.Records)
	if work.Attempt == nil {
		return nil
	}
	if work.Attempt.WardenRequest != work.WardenRequest {
		return proof.ErrStale
	}
	if work.Attempt.WardenAttempt == work.WardenAttempt {
		return nil
	}
	return mutation.verifyReoffer(ctx, work)
}
func (mutation *runMutation) verifyReoffer(ctx context.Context, work *proof.RunWork) error {
	// A broker reoffer keeps the proof attempt. Only the exact committed
	// replacement placement may now supply observations for it.
	var data []byte
	err := mutation.tx.QueryRowContext(ctx, "SELECT checkpoint FROM proof_placements WHERE work_id=$1 AND generation=$2 AND capture=$3", work.WorkID, work.Generation, work.Attempt.Capture).
		Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return proof.ErrStale
	}
	if err != nil {
		return fmt.Errorf("restore reoffer: %w", err)
	}
	var saved struct {
		Initial *v1.ProofRecord_Attempt `json:"initial"`
		Current *v1.ProofRecord_Attempt `json:"current"`
	}
	if err = json.Unmarshal(data, &saved); err != nil {
		return fmt.Errorf("decode reoffer: %w", err)
	}
	if !proto.Equal(saved.Initial, work.Attempt) || saved.Current.GetWardenAttempt() != work.WardenAttempt ||
		saved.Current.GetAttemptId() != work.Attempt.AttemptId ||
		saved.Current.GetWardenRequest() != work.WardenRequest {
		return proof.ErrStale
	}
	return nil
}

func (s *ProofRunStore) recoverRun(
	ctx context.Context,
	db sqlcgen.DBTX,
	auth proof.RunAuthority,
	fence proof.Fence,
	data []byte,
) (proof.RunWork, error) {
	var err error
	record, decodeErr := proof.Decode(data)
	if decodeErr != nil {
		return proof.RunWork{}, fmt.Errorf("decode proof work: %w", decodeErr)
	}
	graph := s.graph(db, proof.Append{Actor: auth.Access.Principal.ID, Scope: record.Scope}, auth)
	graph.delivery, err = readDelivery(ctx, db, &v1.DeliveryGetRequest{Change: record.Scope.Change})
	if err != nil {
		return proof.RunWork{}, err
	}
	if auth.Access.Stage != (proof.StageKey{}) {
		if loadErr := graph.loadApplication(ctx); loadErr != nil {
			return proof.RunWork{}, loadErr
		}
	} else if opErr := graph.load(ctx); opErr != nil {
		return proof.RunWork{}, opErr
	}
	mutation := runMutation{proofGraph: graph, auth: auth, fence: fence}

	err = mutation.readWork(ctx)
	return mutation.work, err
}

func restoreFleetRecords(work *proof.RunWork, records []*fleetv1.FleetRecord) {
	for _, record := range records {
		switch {
		case record.GetLease() != nil:
			work.WardenGrant = record.GetLease().GrantId
		case record.GetAttempt() != nil:
			work.WardenAttempt = record.RecordId
			work.WardenResult = ""
		case record.GetResult() != nil && record.GetResult().AttemptId == work.WardenAttempt:
			work.WardenResult = record.GetResult().Outcome.String()
		}
	}
}

// A report can explicitly describe a gap. Preserve the observation without
// consuming that member's place in a replacement request.
func reportedMember(obs *v1.ProofRecord_Observation, name string) bool {
	for _, part := range obs.Members {
		if part.Name == name {
			switch part.State {
			case v1.ProofRecord_OUTCOME_MISSING,
				v1.ProofRecord_OUTCOME_CONTRADICTORY, v1.ProofRecord_OUTCOME_SKIPPED,
				v1.ProofRecord_OUTCOME_PENDING,
				v1.ProofRecord_OUTCOME_UNKNOWN,
				v1.ProofRecord_OUTCOME_UNAVAILABLE:
				return false
			default:
				return true
			}
		}
	}
	return false
}

func (mutation *runMutation) reportAccess(ctx context.Context, record *proof.Record) error {
	for _, out := range observationOutputs(record.GetObservation()) {
		if opErr := mutation.authorize(ctx, mutation.auth.Access, record.Scope, out); opErr != nil {
			return opErr
		}
	}
	return nil
}

func (mutation *runMutation) restorePrior(ctx context.Context, work *proof.RunWork) error {
	fence := work.Fence
	if fence.Generation == 1 {
		return nil
	}
	if err := mutation.tx.QueryRowContext(ctx, "SELECT attempt_id FROM proof_runs WHERE work_id=$1 AND generation=$2", fence.WorkID, fence.Generation-1).
		Scan(&work.PriorAttemptID); err != nil {
		return fmt.Errorf("prior attempt: %w", err)
	}
	return nil
}

func (mutation *runMutation) restoreObligation(owner *proof.Ownership) error {
	for id, node := range mutation.nodes {
		if !mutation.retired[id] && proto.Equal(node.GetObligation().GetConsumer(), owner.Receiver) {
			if owner.Obligation != nil {
				return proof.ErrConflict
			}
			owner.Obligation = node
			ids := node.GetObligation().ExpectationIds
			if len(ids) == 1 && !mutation.retired[ids[0]] {
				owner.Expectation = mutation.nodes[ids[0]]
			}
		}
	}
	return nil
}

// StageRunAuthorities enumerates durable identities, without conferring access.
// Recoverable rechecks each actor, snapshot, activation and placement separately.
//
// The sweep works one Change at a time, in one snapshot. stageGroupsQuery discovers, through the recovery index's own
// expressions, each isolation, stage and freshness that an attached run holds. A paused Change or one with no active activation is
// skipped, as before. For the others, every run with a stage is checked with the same fields the sweep has always read,
// and the Change's pin is decoded once for all of its activations. A malformed run, activation or pin fails the sweep,
// whichever stage it names.
func (s *Store) StageRunAuthorities(ctx context.Context) ([]proof.RunAuthority, error) {
	var out []proof.RunAuthority
	err := readEngineDBTx(ctx, s.read, func(db sqlcgen.DBTX) error {
		groups, err := stageGroupsByChange(ctx, db)
		if err != nil {
			return err
		}
		for _, change := range sortedKeys(groups) {
			found, changeErr := changeStageRuns(ctx, db, change, groups[change])
			if changeErr != nil {
				return changeErr
			}
			out = append(out, found...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// stageGroup is one isolation, stage and freshness that an attached run of a Change holds. Stage is empty for a run
// with no stage, and freshness is NULL when the reservation has none.
type stageGroup struct {
	isolation, stage string
	freshness        sql.NullString
}

// stageGroupsQuery discovers the isolation, stage and freshness of every attached run, each with its Change. The
// stage, isolation and freshness are the recovery index's own expressions, so no reservation is parsed to name them.
const stageGroupsQuery = `SELECT DISTINCT r.isolation,COALESCE((r.reservation::json #>> '{stage}'),''),
 (r.reservation::json #>> '{freshness}'),w.change_id
 FROM proof_runs r JOIN proof_records source ON source.id=r.source_id JOIN proof_writes w ON w.seq=source.write_seq
 WHERE EXISTS(SELECT 1 FROM proof_run_consumers c WHERE c.work_id=r.work_id AND c.generation=r.generation AND c.detached=0)`

// stageGroupsByChange returns the groups of each Change, from stageGroupsQuery.
func stageGroupsByChange(ctx context.Context, db sqlcgen.DBTX) (groups map[string][]stageGroup, err error) {
	rows, err := db.QueryContext(ctx, stageGroupsQuery)
	if err != nil {
		return nil, fmt.Errorf("list stage owners: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	groups = make(map[string][]stageGroup)
	for rows.Next() {
		var g stageGroup
		var change string
		if err = rows.Scan(&g.isolation, &g.stage, &g.freshness, &change); err != nil {
			return nil, fmt.Errorf("read stage owner: %w", err)
		}
		groups[change] = append(groups[change], g)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("scan stage owners: %w", err)
	}
	return groups, nil
}

// activeActivationQuery checks eligibility for the startup sweep only. A pause
// must survive restart without hiding the reservations from scoped inspection,
// retirement, or a later explicit resume.
const activeActivationQuery = `SELECT EXISTS(SELECT 1 FROM proof_activations WHERE change_id=$1 AND retired_reason IS NULL)
 AND NOT EXISTS(SELECT 1 FROM epics WHERE id=$1 AND paused<>0)`

// stageGroupRowsQuery reads the runs of one group of a Change that name a stage, with the fields the sweep checks. The
// stage is tested with IS NOT NULL on the raw value, so an explicit empty stage is read too. The freshness is compared
// with IS, so a group with no freshness is read and fails its scan, as it always has.
const stageGroupRowsQuery = `SELECT DISTINCT r.isolation,(r.reservation::json #>> '{stage}'),
 (r.reservation::json #>> '{freshness}'),(r.reservation::jsonb -> 'fresh')::boolean,(r.reservation::json #>> '{private}')<>''
 FROM proof_runs r JOIN proof_records source ON source.id=r.source_id JOIN proof_writes w ON w.seq=source.write_seq
 WHERE r.isolation=$1 AND COALESCE((r.reservation::json #>> '{stage}'),'')=$2 AND (r.reservation::json #>> '{freshness}') IS NOT DISTINCT FROM $3
 AND w.change_id=$4 AND (r.reservation::json #>> '{stage}') IS NOT NULL
 AND EXISTS(SELECT 1 FROM proof_run_consumers c WHERE c.work_id=r.work_id AND c.generation=r.generation AND c.detached=0)`

// stageRow is one attached run's fields, as the sweep reads them.
type stageRow struct {
	isolation, stage, freshness string
	fresh, private              bool
}

// changeStageRuns reads the authorities of one Change's stage runs, for the activations it has.
func changeStageRuns(
	ctx context.Context,
	db sqlcgen.DBTX,
	change string,
	groups []stageGroup,
) ([]proof.RunAuthority, error) {
	var active bool
	if err := db.QueryRowContext(ctx, activeActivationQuery, change).Scan(&active); err != nil {
		return nil, fmt.Errorf("list stage activations: %w", err)
	}
	if !active {
		return nil, nil
	}
	var rows []stageRow
	for _, g := range groups {
		read, err := readStageGroup(ctx, db, change, g)
		if err != nil {
			return nil, err
		}
		rows = append(rows, read...)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	owners, err := changeStageOwners(ctx, db, change)
	if err != nil {
		return nil, err
	}
	// The task controller owns rejected returns through the planner's
	// decision and subsequent delivery of the diagnostic on retry_task.
	assessments, err := taskAssessments(ctx, db, change)
	if err != nil {
		return nil, err
	}
	var out []proof.RunAuthority
	for _, owner := range owners {
		stage := owner.spec.TaskStage
		if (stage == witnessStage || stage == candidateStage) && assessments[owner.spec.Task] == stage {
			continue
		}
		for _, row := range rows {
			key, ok := owner.stages[row.stage]
			if !ok {
				continue
			}
			auth := proof.RunAuthority{
				Isolation:   row.isolation,
				FreshnessID: row.freshness,
				Fresh:       row.fresh,
				Independent: row.private,
			}
			auth.Access.Principal.ID = owner.spec.Actor
			auth.Access.Stage = key
			out = append(out, auth)
		}
	}
	return out, nil
}

func taskAssessments(ctx context.Context, db sqlcgen.DBTX, change string) (stages map[string]string, err error) {
	rows, err := db.QueryContext(
		ctx,
		`SELECT seq,no_verdicts FROM epic_tasks WHERE epic=$1 AND stage='green' AND no_verdicts<>''`,
		change,
	)
	if err != nil {
		return nil, fmt.Errorf("list parked assessments: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	stages = make(map[string]string)
	for rows.Next() {
		var seq int64
		var raw []byte
		if err = rows.Scan(&seq, &raw); err != nil {
			return nil, fmt.Errorf("read parked assessment: %w", err)
		}
		var entries []struct {
			Assessment struct {
				Stage string `json:"stage"`
			} `json:"assessment"`
		}
		if json.Unmarshal(raw, &entries) != nil {
			continue // Like the build controller, treat an undecodable set as empty.
		}
		for _, entry := range entries {
			if entry.Assessment.Stage != "" {
				stages[taskSubject(seq)] = entry.Assessment.Stage
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("scan parked assessments: %w", err)
	}
	return stages, nil
}

// readStageGroup reads the stage-bearing runs of one group of a Change.
func readStageGroup(ctx context.Context, db sqlcgen.DBTX, change string, g stageGroup) (rows []stageRow, err error) {
	result, err := db.QueryContext(ctx, stageGroupRowsQuery, g.isolation, g.stage, g.freshness, change)
	if err != nil {
		return nil, fmt.Errorf("list stage reservations: %w", err)
	}
	defer func() { err = errors.Join(err, result.Close()) }()
	for result.Next() {
		var row stageRow
		if err = result.Scan(&row.isolation, &row.stage, &row.freshness, &row.fresh, &row.private); err != nil {
			return nil, fmt.Errorf("read stage reservation: %w", err)
		}
		rows = append(rows, row)
	}
	if err = result.Err(); err != nil {
		return nil, fmt.Errorf("scan stage reservations: %w", err)
	}
	return rows, nil
}

// activeStageOwnersQuery reads the active activations of one Change with its pin. Each row repeats the pin, so the
// pin is decoded once, from the first row, for the whole Change.
const activeStageOwnersQuery = `SELECT a.activation_key,a.identity_json,p.pin_json
 FROM proof_activations a JOIN proof_pins p ON p.change_id=a.change_id
 WHERE a.change_id=$1 AND a.retired_reason IS NULL`

// changeStageOwners decodes every active activation of one Change against the Change's pin. A malformed activation or
// pin fails the sweep for that Change, whichever stage the activation binds.
func changeStageOwners(ctx context.Context, db sqlcgen.DBTX, change string) (owners []activationStages, err error) {
	rows, err := db.QueryContext(ctx, activeStageOwnersQuery, change)
	if err != nil {
		return nil, fmt.Errorf("list stage activations: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var pin *changePin
	for rows.Next() {
		var activationKey string
		var identity, pinJSON []byte
		if err = rows.Scan(&activationKey, &identity, &pinJSON); err != nil {
			return nil, fmt.Errorf("read stage activation: %w", err)
		}
		if pin == nil {
			decoded, decodeErr := decodeChangePin(pinJSON)
			if decodeErr != nil {
				return nil, decodeErr
			}
			pin = &decoded
		}
		owner, ownerErr := pin.activation(activationKey, identity)
		if ownerErr != nil {
			return nil, ownerErr
		}
		owner.change = change
		owners = append(owners, owner)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("scan stage activations: %w", err)
	}
	return owners, nil
}

// activationStages is one activation's identity with the stage keys of its pin's bindings.
type activationStages struct {
	spec   proof.ActivationSpec
	change string
	stages map[string]proof.StageKey
}

// changePin is one Change's pin, decoded once for each of its activations. A policy that fails is reported to an
// activation only after that activation's own identity has been checked.
type changePin struct {
	bindings  []proof.StageBinding
	policyErr error
}

// decodeChangePin checks a Change's pin and reads its stage bindings.
func decodeChangePin(pinJSON []byte) (changePin, error) {
	var frozen proof.Pin
	var pin struct {
		Stages *proof.StagePin `json:"stages"`
	}
	if json.Unmarshal(pinJSON, &frozen) != nil || json.Unmarshal(pinJSON, &pin) != nil || pin.Stages == nil {
		return changePin{}, proof.ErrIntegrity
	}
	policy, err := pin.Stages.Policy(&frozen)
	if err != nil {
		return changePin{policyErr: fmt.Errorf("recover policy: %w", err)}, nil
	}
	return changePin{bindings: policy.Bindings}, nil
}

// activation checks an activation's durable identity against its key and this pin, then names each binding's key.
func (pin changePin) activation(activationKey string, identity []byte) (activationStages, error) {
	var spec proof.ActivationSpec
	if json.Unmarshal(identity, &spec) != nil {
		return activationStages{}, proof.ErrIntegrity
	}
	activation, freezeErr := proof.FreezeActivation(spec)
	if freezeErr != nil || activation.Key() != activationKey {
		return activationStages{}, proof.ErrIntegrity
	}
	if pin.policyErr != nil {
		return activationStages{}, pin.policyErr
	}
	stages := make(map[string]proof.StageKey, len(pin.bindings))
	for _, b := range pin.bindings {
		key := proof.StageKey{Activation: activation, Stage: b.Stage, Gate: b.Gate}
		stages[key.Key()] = key
	}
	return activationStages{spec: spec, stages: stages}, nil
}

// decodeActivationStages checks an activation's durable identity against its key and pin, then names each binding's key.
func decodeActivationStages(activationKey string, identity, pinJSON []byte) (activationStages, error) {
	pin, err := decodeChangePin(pinJSON)
	if err != nil {
		return activationStages{}, err
	}
	return pin.activation(activationKey, identity)
}

// activationOwnerQuery reads one activation by its exact key, with the pin of its change.
const activationOwnerQuery = `SELECT a.identity_json,a.change_id,a.retired_reason IS NOT NULL,p.pin_json
 FROM proof_activations a JOIN proof_pins p ON p.change_id=a.change_id WHERE a.activation_key=$1`

// stageRunsQuery reads the reservations of the given stages, in one isolation or in every isolation. The
// reservation is decoded only for a row that the isolation and stage seek, through proof_runs_recovery, has
// reached, and only for the change of the activation. The sweep's conditions remain: a stage's run is counted only
// while a receiver is attached and not detached, whatever its state, so completed delivery still recovers.
const stageRunColumns = `SELECT DISTINCT r.isolation,(r.reservation::json #>> '{stage}'),(r.reservation::json #>> '{freshness}'),
 (r.reservation::jsonb -> 'fresh')::boolean,(r.reservation::json #>> '{private}')<>''
 FROM proof_runs r JOIN proof_records source ON source.id=r.source_id JOIN proof_writes w ON w.seq=source.write_seq
 WHERE `

const stageRunConditions = ` AND COALESCE((r.reservation::json #>> '{stage}'),'') = ANY($2::text[])
 AND w.change_id=$3 AND EXISTS(SELECT 1 FROM proof_run_consumers c WHERE c.work_id=r.work_id AND c.generation=r.generation AND c.detached=0)`

// Use a separate statement for cross-isolation reads so PostgreSQL can
// plan an equality search on the leading key for scoped reads.
const stageRunsSQL = stageRunColumns + "r.isolation=$1" + stageRunConditions
const stageRunsAllSQL = stageRunColumns + "$1::text=''" + stageRunConditions

// StageRunAuthoritiesFor enumerates the durable identities of one stage's reservations in one isolation, without
// conferring access. Resume uses it, so only that stage's reservations in that isolation are read.
func (s *Store) StageRunAuthoritiesFor(
	ctx context.Context,
	key proof.StageKey,
	isolation string,
) ([]proof.RunAuthority, error) {
	if isolation == "" || key.Key() == "" {
		return nil, proof.ErrInvalid
	}
	owner, retired, err := s.activationStagesOf(ctx, key.Activation)
	if err != nil {
		return nil, err
	}
	if _, ok := owner.stages[key.Key()]; !ok {
		return nil, proof.ErrInvalid
	}
	if retired {
		return nil, nil
	}
	return s.stageRuns(ctx, owner, isolation, []string{key.Key()})
}

// ActivationRunAuthorities enumerates the durable identities of every stage of one activation, in every isolation,
// without conferring access. Retirement uses it, so only that activation's reservations are read.
func (s *Store) ActivationRunAuthorities(
	ctx context.Context,
	activation proof.Activation,
) ([]proof.RunAuthority, error) {
	owner, retired, err := s.activationStagesOf(ctx, activation)
	if err != nil || retired {
		return nil, err
	}
	keys := make([]string, 0, len(owner.stages))
	for key := range owner.stages {
		keys = append(keys, key)
	}
	return s.stageRuns(ctx, owner, "", keys)
}

// activationStagesOf reads one activation by its exact key. retired reports whether the activation has been retired.
func (s *Store) activationStagesOf(
	ctx context.Context,
	activation proof.Activation,
) (activationStages, bool, error) {
	if activation.Key() == "" {
		return activationStages{}, false, proof.ErrInvalid
	}
	var identity, pinJSON []byte
	var change string
	var retired bool
	if err := s.read.QueryRowContext(ctx, activationOwnerQuery, activation.Key()).Scan(
		&identity, &change, &retired, &pinJSON,
	); err != nil {
		return activationStages{}, false, proofLookupError(err)
	}
	owner, err := decodeActivationStages(activation.Key(), identity, pinJSON)
	if err != nil {
		return activationStages{}, false, err
	}
	owner.change = change
	return owner, retired, nil
}

// stageRuns reads the reservations of the given stage keys of one activation, in isolation or in every isolation
// when isolation is empty.
func (s *Store) stageRuns(
	ctx context.Context,
	owner activationStages,
	isolation string,
	stages []string,
) ([]proof.RunAuthority, error) {
	return readStageRuns(ctx, s.read, owner, isolation, stages)
}

// readStageRuns reads the reservations of the given stage keys of one activation's Change, in db's snapshot.
func readStageRuns(
	ctx context.Context,
	db sqlcgen.DBTX,
	owner activationStages,
	isolation string,
	stages []string,
) (out []proof.RunAuthority, err error) {
	if len(stages) == 0 {
		return nil, nil
	}
	query := stageRunsSQL
	if isolation == "" {
		query = stageRunsAllSQL
	}
	rows, err := db.QueryContext(ctx, query, isolation, stages, owner.change)
	if err != nil {
		return nil, fmt.Errorf("list stage reservations: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var auth proof.RunAuthority
		var stage string
		if err = rows.Scan(&auth.Isolation, &stage, &auth.FreshnessID, &auth.Fresh, &auth.Independent); err != nil {
			return nil, fmt.Errorf("read stage reservation: %w", err)
		}
		key, ok := owner.stages[stage]
		if !ok {
			continue
		}
		auth.Access.Principal.ID = owner.spec.Actor
		auth.Access.Stage = key
		out = append(out, auth)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("scan stage reservations: %w", err)
	}
	return out, nil
}

// File the planner work in the same transaction as retirement, including every
// still attached Change. A replay of the event cannot create another turn.
func (mutation *runMutation) handBack(
	ctx context.Context,
	decision *v1.ProofRecord_RecoveryDecision,
	at time.Time,
) error {
	w := mutation.work
	id := fmt.Sprintf("proof-recovery/%s/%d", w.WorkID, w.Generation)
	cause := fmt.Sprintf(
		"Proof attempt %s retired with unresolved members %q. Inspect retained results and correct the blocker before offering work again. Recovery judgment: %s",
		decision.PriorAttemptId,
		w.Remaining,
		decision.Instructions,
	)
	for _, owner := range w.Owners {
		if err := insertTriggerOnce(ctx, mutation.q, owner.Receiver.GetScope().GetChange(), id, cause, at); err != nil {
			return err
		}
	}
	return nil
}

// A saved pre-start launch is bound to the registered receivers, including
// any cancelled since registration. Looking only at live owners would change
// an existing placement on each cancellation.
func (mutation *runMutation) restoreReplacement(ctx context.Context, work *proof.RunWork) error {
	consumers := work.Source.Execution.Consumers
	if work.Generation <= 1 || len(consumers) <= 1 || mutation.auth.Access.Stage.Key() == "" {
		return nil
	}
	registered := make(map[string]bool, len(consumers))
	if work.Attempt != nil {
		if len(work.Attempt.Consumers) == len(consumers) {
			return nil
		}
		for _, c := range work.Attempt.Consumers {
			key, err := proof.RunConsumerKey(c)
			if err != nil {
				return fmt.Errorf("restore launch consumer: %w", err)
			}
			registered[key] = true
		}
	} else {
		keys, err := mutation.registeredConsumers(ctx, work.Fence)
		if err != nil {
			return err
		}
		registered = keys
	}
	if err := work.RestoreReplacement(registered); err != nil {
		return fmt.Errorf("restore replacement: %w", err)
	}
	return nil
}

func (mutation *runMutation) registeredConsumers(
	ctx context.Context,
	fence proof.Fence,
) (keys map[string]bool, err error) {
	rows, err := mutation.tx.QueryContext(ctx, `SELECT DISTINCT consumer_key FROM proof_run_consumers
 WHERE work_id=$1 AND generation=$2`, fence.WorkID, fence.Generation)
	if err != nil {
		return nil, fmt.Errorf("replacement registrations: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	keys = map[string]bool{}
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return nil, fmt.Errorf("registration key: %w", err)
		}
		keys[string(b)] = true
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("registration keys: %w", err)
	}
	return keys, nil
}

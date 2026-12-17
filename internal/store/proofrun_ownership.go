package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ReserveOrJoin returns launch authority only on the first successful insert.
func (s *ProofRunStore) ReserveOrJoin(
	ctx context.Context,
	event proof.RunEvent,
	set proof.MemberSet,
) (proof.Reservation, error) {
	return s.mutate(ctx, event, "reserve", set, func(mutation *runMutation) error {
		key, err := mutation.identity(ctx, set)
		if err != nil {
			return err
		}
		row, err := mutation.q.LiveProofReservation(
			ctx,
			sqlcgen.LiveProofReservationParams{Isolation: mutation.auth.Isolation, Reservation: key},
		)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if createErr := mutation.create(ctx, event.Fence, set, key); createErr != nil {
				return createErr
			}
		case err != nil:
			return fmt.Errorf("find live reservation: %w", err)
		default:
			mutation.fence = proof.Fence{WorkID: row.WorkID, Generation: row.Generation}
			if opErr := mutation.readWork(ctx); opErr != nil {
				return opErr
			}
			if event.Fence.Generation != 0 && event.Fence.Generation != row.Generation ||
				event.Fence.WorkID != "" && event.Fence.WorkID != row.WorkID {
				return proof.ErrStale
			}
			if mutation.work.State == proofLost {
				return proof.ErrStale
			}
		}
		return mutation.admit(ctx, set)
	})
}

// admit checks a set against the grouping rules and the stage's live runs, then binds its receivers.
func (mutation *runMutation) admit(ctx context.Context, set proof.MemberSet) error {
	if err := mutation.checkGroup(set); err != nil {
		return err
	}
	if err := mutation.overlap(ctx, set); err != nil {
		return err
	}
	return mutation.attach(ctx, set)
}

// groupMarker sits between a stage key and the request record of a grouped execution the engine built for that stage
// invocation: "<stage key>/group/<member requests>".
const groupMarker = "/group/"

// stageKeyPrefix opens every stage key, as proof.StageKey.Key renders one.
const stageKeyPrefix = "stage-v1-"

// minGroupedGates is the fewest consumers that make one shared execution a grouped set.
const minGroupedGates = 2

// claimsGroup reports whether a request names a stage group: a stage key, then the group marker, then the member
// requests. The engine builds such an ID. An ID that merely contains the marker's text claims nothing.
func claimsGroup(requestID string) bool {
	head, _, found := strings.Cut(requestID, groupMarker)
	return found && strings.HasPrefix(head, stageKeyPrefix)
}

// grouped reports whether set binds each consumer only to its own witness member. A set that claims a stage group is
// grouped only in that stage. Any other set of at least two consumers is grouped when every consumer carries a task,
// as it always was. A plain unmarked set keeps the cross product of its consumers and members.
func (mutation *runMutation) grouped(set proof.MemberSet) bool {
	consumers := set.Execution.GetConsumers()
	if len(consumers) < minGroupedGates {
		return false
	}
	if claimsGroup(set.RequestID) {
		stage := mutation.auth.Access.Stage.Key()
		return stage != "" && strings.HasPrefix(set.RequestID, stage+groupMarker)
	}
	for _, consumer := range consumers {
		if consumer.GetTask() == "" {
			return false
		}
	}
	return true
}

// checkGroup admits a grouped set only as one clean shared execution inside its stage. It never coalesces fresh,
// independent or unresolved work. A multi-consumer set that claims a stage group it is not in, of another stage or of
// no stage, is refused rather than run as a cross product.
func (mutation *runMutation) checkGroup(set proof.MemberSet) error {
	ex := set.Execution
	claimed := claimsGroup(set.RequestID)
	if !mutation.grouped(set) {
		if claimed && len(ex.GetConsumers()) >= minGroupedGates {
			return proof.ErrForbidden
		}
		return nil
	}
	if mutation.auth.Access.Stage.Key() == "" {
		return proof.ErrForbidden
	}
	fresh, err := mutation.freshWork(ex)
	if err != nil {
		return err
	}
	if fresh || mutation.auth.Fresh || mutation.auth.Independent || len(set.Inputs.Unknowns) > 0 ||
		!resolvedManifest(set.Inputs.Actual, ex.Members) {
		return proof.ErrForbidden
	}
	return mutation.checkWitnesses(ex, claimed)
}

// checkWitnesses requires distinct obligations that share one gate identity, and whose witness members are exactly
// the members the execution names. A claimed stage group also requires each witness member to serve one receiver
// alone.
func (mutation *runMutation) checkWitnesses(ex *v1.ProofRecord_Execution, claimed bool) error {
	first := ex.Consumers[0]
	obligations := make(map[string]bool, len(ex.Consumers))
	witnesses := make([]string, 0, len(ex.Consumers))
	for _, consumer := range ex.Consumers {
		if obligations[consumer.Obligation] || !sameGate(first, consumer) {
			return proof.ErrInvalid
		}
		obligations[consumer.Obligation] = true
		_, witness, err := mutation.obligation(consumer)
		if err != nil {
			return err
		}
		witnesses = append(witnesses, witness.Member)
	}
	witnessed := sortedSet(witnesses)
	if claimed && len(witnessed) != len(witnesses) || !slices.Equal(witnessed, sortedSet(ex.Members)) {
		return proof.ErrInvalid
	}
	return nil
}

// sameGate reports whether two consumers name one gate: the same task, try, version, requirement and phase. A plain
// stage's consumers carry no task, so for them it compares the requirement and phase alone.
func sameGate(a, b *proofConsumer) bool {
	return a.Task == b.Task && a.TaskVersion == b.TaskVersion && a.TaskTry == b.TaskTry &&
		a.Requirement == b.Requirement && a.Phase == b.Phase
}

func sortedSet(names []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(names)))
}

// overlap refuses a grouped set whose receiver already holds live work in this stage, and a singleton whose receiver
// sits in a live grouped run. Detached rows and other stages never block. Singleton runs still share receivers with
// each other, as they always have. The check reads committed rows, so it also holds across restart.
func (mutation *runMutation) overlap(ctx context.Context, set proof.MemberSet) error {
	grouped := mutation.grouped(set)
	for _, consumer := range set.Execution.Consumers {
		widths, err := mutation.liveWidths(ctx, consumer)
		if err != nil {
			return err
		}
		for _, width := range widths {
			if grouped || width > 1 {
				return proof.ErrConflict
			}
		}
	}
	return nil
}

// liveWidths returns, for each live run of this stage and isolation that holds consumer, how many distinct receivers
// that run serves. Detached rows are not live.
func (mutation *runMutation) liveWidths(
	ctx context.Context,
	consumer *proofConsumer,
) (widths []int64, err error) {
	key, err := proof.RunConsumerKey(consumer)
	if err != nil {
		return nil, fmt.Errorf("consumer identity: %w", err)
	}
	rows, err := mutation.tx.QueryContext(
		ctx,
		`SELECT (SELECT count(DISTINCT x.consumer_key) FROM proof_run_consumers x
  WHERE x.work_id=c.work_id AND x.generation=c.generation)
 FROM proof_run_consumers c JOIN proof_runs r ON r.work_id=c.work_id AND r.generation=c.generation
 WHERE c.consumer_key=$1 AND c.detached=0 AND c.work_id<>$2 AND r.isolation=$3 AND r.state<>'retired'
 AND COALESCE((r.reservation::json #>> '{stage}'),'')=$4`,
		[]byte(key),
		mutation.fence.WorkID,
		mutation.auth.Isolation,
		mutation.auth.Access.Stage.Key(),
	)
	if err != nil {
		return nil, fmt.Errorf("find overlapping run: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var width int64
		if err = rows.Scan(&width); err != nil {
			return nil, fmt.Errorf("read overlapping run: %w", err)
		}
		widths = append(widths, width)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read overlapping run: %w", err)
	}
	return widths, nil
}

func (mutation *runMutation) insertRun(ctx context.Context, set proof.MemberSet, key string, members []string) error {
	fence := mutation.fence
	request := fmt.Sprintf("proof:%q:%d", fence.WorkID, fence.Generation)
	if err := mutation.exec(
		ctx,
		`INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,warden_request,state)
 VALUES($1,$2,$3,$4,$5,$6,$7,'reserved')`,
		fence.WorkID,
		fence.Generation,
		mutation.auth.Isolation,
		key,
		set.RequestID,
		set.Execution.ManifestId,
		request,
	); err != nil {
		return err
	}
	for _, member := range members {
		if err := mutation.exec(
			ctx,
			"INSERT INTO proof_run_members VALUES($1,$2,$3)",
			fence.WorkID,
			fence.Generation,
			member,
		); err != nil {
			return err
		}
	}
	return nil
}

func (mutation *runMutation) attach(ctx context.Context, set proof.MemberSet) error {
	grouped := mutation.grouped(set)
	for _, consumer := range set.Execution.Consumers {
		key, err := proof.RunConsumerKey(consumer)
		if err != nil {
			return fmt.Errorf("consumer identity: %w", err)
		}
		members := set.Execution.Members
		if grouped {
			_, witness, obErr := mutation.obligation(consumer)
			if obErr != nil {
				return obErr
			}
			members = []string{witness.Member}
		}
		for _, member := range members {
			if opErr := mutation.exec(
				ctx,
				`INSERT INTO proof_run_consumers(work_id,generation,member,consumer_key,request_record)
 VALUES($1,$2,$3,$4,$5)`,
				mutation.fence.WorkID,
				mutation.fence.Generation,
				member,
				[]byte(key),
				set.RequestID,
			); opErr != nil {
				return opErr
			}
		}
	}
	return nil
}

// Start binds the exact launch to the immutable source and its Warden request.
func (s *ProofRunStore) Start(ctx context.Context, event proof.RunEvent, attempt *v1.ProofRecord_Attempt) error {
	_, err := s.mutate(ctx, event, "start", attempt, func(mutation *runMutation) error {
		work := mutation.work
		if attempt.GetGeneration() != work.Generation || work.Attempt != nil ||
			attempt.ManifestId != work.Source.Execution.ManifestId ||
			!proto.Equal(
				mutation.record(attempt.AttemptId).GetAttempt(),
				attempt,
			) ||
			!containsConsumer(attempt.Consumers, work.Source.Inputs.Receiver) {
			return proof.ErrStale
		}
		for _, consumer := range attempt.Consumers {
			if !containsConsumer(work.Source.Execution.Consumers, consumer) {
				return proof.ErrForbidden
			}
		}
		if attempt.WardenRequest != "" && attempt.WardenRequest != work.WardenRequest {
			return proof.ErrForbidden
		}
		if work.Generation > 1 {
			var prior string
			if err := mutation.tx.QueryRowContext(ctx, "SELECT attempt_id FROM proof_runs WHERE work_id=$1 AND generation=$2", work.WorkID, work.Generation-1).
				Scan(&prior); err != nil {
				return fmt.Errorf("prior attempt: %w", err)
			}
			if !slices.Contains(mutation.record(attempt.AttemptId).SupersedesIds, prior) {
				return proof.ErrStale
			}
		}
		return mutation.exec(
			ctx,
			`UPDATE proof_runs SET state='running',attempt_id=$1,warden_work=$2,warden_attempt=$3,run=NULLIF($4,'')
 WHERE work_id=$5 AND generation=$6`,
			attempt.AttemptId,
			attempt.WardenWork,
			attempt.WardenAttempt,
			attempt.Run,
			work.WorkID,
			work.Generation,
		)
	})
	return err
}

// Retain files a disjoint member report. Cost can occur on only one report.
func (s *ProofRunStore) Retain(
	ctx context.Context,
	event proof.RunEvent,
	id string,
	obs *v1.ProofRecord_Observation,
) error {
	_, err := s.mutate(ctx, event, "retain", []any{id, obs}, func(mutation *runMutation) error {
		work := mutation.work
		if obs == nil || work.State != proofRunning || obs.GetAttemptId() != work.Attempt.GetAttemptId() ||
			!proto.Equal(obs, mutation.record(id).GetObservation()) ||
			len(obs.Members) == 0 {
			return proof.ErrStale
		}
		for _, prior := range work.Observations {
			if prior.GetObservation().AttemptId == obs.AttemptId && obs.Cost != nil &&
				prior.GetObservation().Cost != nil {
				return proof.ErrConflict
			}
		}
		for _, part := range obs.Members {
			if !slices.Contains(work.Remaining, part.Name) || filedMember(work, part.Name) {
				return proof.ErrConflict
			}
			if err := mutation.exec(
				ctx,
				"INSERT INTO proof_run_results VALUES($1,$2,$3,$4)",
				work.WorkID,
				work.Generation,
				part.Name,
				id,
			); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

// Complete retires physical work. Receiver application remains a separate append.
func (s *ProofRunStore) Complete(ctx context.Context, event proof.RunEvent, done *v1.ProofRecord_Executed) error {
	_, err := s.mutate(ctx, event, "complete", done, func(mutation *runMutation) error {
		work := mutation.work
		if work.State != proofRunning || !proto.Equal(work.Attempt, done.GetAttempt()) {
			return proof.ErrStale
		}
		if _, err := mutation.physical(ctx, work.Attempt); err != nil {
			return err
		}
		if !slices.ContainsFunc(
			mutation.in.Records,
			func(record *proof.Record) bool { return proto.Equal(record.GetResult().GetExecution(), done) },
		) {
			return proof.ErrInvalid
		}
		for _, obs := range work.Observations {
			if obs.GetObservation().AttemptId == work.Attempt.AttemptId &&
				!slices.Contains(done.ObservationIds, obs.Id) {
				return proof.ErrInvalid
			}
		}
		return mutation.retire(ctx)
	})
	return err
}

func (mutation *runMutation) retire(ctx context.Context) error {
	return mutation.exec(
		ctx,
		"UPDATE proof_runs SET state='retired' WHERE work_id=$1 AND generation=$2",
		mutation.fence.WorkID,
		mutation.fence.Generation,
	)
}

// DetachConsumer counts remaining memberships only after persisting cancellation.
func (s *ProofRunStore) DetachConsumer(ctx context.Context, event proof.RunEvent, consumer *proofConsumer) error {
	_, err := s.mutate(ctx, event, "detach", consumer, func(mutation *runMutation) error {
		if !proto.Equal(consumer.GetScope(), mutation.in.Scope) ||
			!slices.ContainsFunc(
				mutation.work.Owners,
				func(o proof.Ownership) bool { return proto.Equal(o.Receiver, consumer) },
			) {
			return proof.ErrForbidden
		}
		key, err := proof.RunConsumerKey(consumer)
		if err != nil {
			return fmt.Errorf("detach key: %w", err)
		}
		fence := mutation.fence
		if opErr := mutation.exec(
			ctx,
			"UPDATE proof_run_consumers SET detached=1 WHERE work_id=$1 AND generation=$2 AND consumer_key=$3",
			fence.WorkID,
			fence.Generation,
			[]byte(key),
		); opErr != nil {
			return opErr
		}
		owners, err := mutation.q.ProofRunOwners(
			ctx,
			sqlcgen.ProofRunOwnersParams{WorkID: fence.WorkID, Generation: fence.Generation},
		)
		if err != nil {
			return fmt.Errorf("remaining owners: %w", err)
		}
		if len(owners) == 0 && mutation.work.Completed == nil {
			return mutation.retire(ctx)
		}
		return nil
	})
	return err
}

func (mutation *runMutation) create(ctx context.Context, fence proof.Fence, set proof.MemberSet, key string) error {
	mutation.fence = proof.Fence{WorkID: set.RequestID, Generation: 1}
	if fence.WorkID != "" {
		mutation.fence.WorkID = fence.WorkID
	}
	if fence.Generation > 1 || fence.Generation < 0 {
		return proof.ErrStale
	}
	mutation.created = true
	return mutation.insertRun(ctx, set, key, set.Execution.Members)
}

func filedMember(work proof.RunWork, name string) bool {
	for _, record := range work.Observations {
		obs := record.GetObservation()
		if obs.AttemptId == work.Attempt.AttemptId &&
			slices.ContainsFunc(obs.Members, func(part *v1.ProofRecord_Member) bool { return part.Name == name }) {
			return true
		}
	}
	return false
}

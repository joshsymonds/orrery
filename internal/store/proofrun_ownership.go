package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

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
		return mutation.attach(ctx, set)
	})
}

func (mutation *runMutation) insertRun(ctx context.Context, set proof.MemberSet, key string, members []string) error {
	fence := mutation.fence
	request := fmt.Sprintf("proof:%q:%d", fence.WorkID, fence.Generation)
	if err := mutation.exec(
		ctx,
		`INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,warden_request,state)
 VALUES(?,?,?,?,?,?,?,'reserved')`,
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
			"INSERT INTO proof_run_members VALUES(?,?,?)",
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
	for _, consumer := range set.Execution.Consumers {
		key, err := proof.RunConsumerKey(consumer)
		if err != nil {
			return fmt.Errorf("consumer identity: %w", err)
		}
		for _, member := range set.Execution.Members {
			if opErr := mutation.exec(
				ctx,
				`INSERT INTO proof_run_consumers(work_id,generation,member,consumer_key,request_record)
 VALUES(?,?,?,?,?)`,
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
			if err := mutation.tx.QueryRowContext(ctx, "SELECT attempt_id FROM proof_runs WHERE work_id=? AND generation=?", work.WorkID, work.Generation-1).
				Scan(&prior); err != nil {
				return fmt.Errorf("prior attempt: %w", err)
			}
			if !slices.Contains(mutation.record(attempt.AttemptId).SupersedesIds, prior) {
				return proof.ErrStale
			}
		}
		return mutation.exec(
			ctx,
			`UPDATE proof_runs SET state='running',attempt_id=?,warden_work=?,warden_attempt=?,run=NULLIF(?,'')
 WHERE work_id=? AND generation=?`,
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
				"INSERT INTO proof_run_results VALUES(?,?,?,?)",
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
		"UPDATE proof_runs SET state='retired' WHERE work_id=? AND generation=?",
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
			"UPDATE proof_run_consumers SET detached=1 WHERE work_id=? AND generation=? AND consumer_key=?",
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

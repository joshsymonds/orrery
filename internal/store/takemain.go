package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// TakeMainKind is the kind, and the node name, of the node run that carries out a request that an epic take origin's
// default branch.
const TakeMainKind = "take_main"

// MainTake is one request that an epic take origin's default branch, numbered from 1 in the order they were asked for:
// a planner's take_main action or a call of change_take_main. Path is the path of the node run that carries it out
// (TakeMainPath), and Created when it was asked for. A request is settled once the node run at its path has ended.
type MainTake struct {
	Seq     int64
	Path    string
	Created time.Time
}

// TakeMainPath returns the path of the node run that carries out request seq of an epic: M and the seq, then
// /take_main. A workflow node's id starts with a lower-case letter, so no node of a workflow has a run at this path or
// at the M<seq> before it.
func TakeMainPath(seq int64) string {
	return fmt.Sprintf("M%d/%s", seq, TakeMainKind)
}

// InRelease reports whether phase is one of a release under way: releasing, stopped or verifying. A release merges
// origin's default branch into its candidate itself, so an epic in one of them takes no merge of it into its branch.
func InRelease(phase string) bool {
	switch phase {
	case PhaseReleasing, PhaseStopped, PhaseVerifying:
		return true
	}
	return false
}

// TakeMainRefusal returns why an epic in phase takes no merge of origin's default branch, or "" when it takes one: an
// epic in a final phase (FinalPhase) has no work left to merge it into, and a release under way (InRelease) merges it
// itself. Each refusal says what the epic does instead.
func TakeMainRefusal(epic, phase string) string {
	switch {
	case FinalPhase(phase):
		return fmt.Sprintf(
			"epic %s is %s, a final phase, so it has no work left to merge origin's default branch into; a new epic "+
				"starts from origin's default branch as it stands then",
			epic, phase,
		)
	case InRelease(phase):
		return fmt.Sprintf(
			"epic %s is %s, in release, and its release merges origin's default branch into its candidate itself; "+
				"a release sent back to planning takes a merge again",
			epic, phase,
		)
	}
	return ""
}

// requestMainTake records, in the caller's write, a request that epic take origin's default branch, as its next seq,
// asked for at at. An unknown epic is ErrNoEpic. An epic whose phase TakeMainRefusal refuses is a RefusalError with
// that text, and nothing is written. Any other epic takes the request whatever it is doing: the interpreter carries
// it out at the epic's next quiet point.
func requestMainTake(ctx context.Context, queries *sqlcgen.Queries, epic string, at time.Time) (MainTake, error) {
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return MainTake{}, err
	}
	if refusal := TakeMainRefusal(epic, head.Phase); refusal != "" {
		return MainTake{}, RefusalError(refusal)
	}
	highest, err := queries.MaxEpicMainTakeSeq(ctx, epic)
	if err != nil {
		return MainTake{}, fmt.Errorf("read the take main requests of epic %s: %w", epic, err)
	}
	take := MainTake{Seq: highest + 1, Path: TakeMainPath(highest + 1), Created: time.Unix(at.Unix(), 0)}
	if err = queries.InsertEpicMainTake(ctx, sqlcgen.InsertEpicMainTakeParams{
		Epic: epic, Seq: take.Seq, Path: take.Path, Created: at.Unix(),
	}); err != nil {
		return MainTake{}, fmt.Errorf("insert take main request %d of epic %s: %w", take.Seq, epic, err)
	}
	return take, nil
}

// TakeMain records a request that epic take origin's default branch, made by maker for reason at at, in one write, as
// a planner's take_main action records one (requestMainTake), with the same refusals. The request is recorded with a
// decision that holds reason and maker as who made it.
func (s *Store) TakeMain(ctx context.Context, epic, reason string, maker Maker, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		take, err := requestMainTake(ctx, queries, epic, at)
		if err != nil {
			return err
		}
		owed, err := ownerRecipient(ctx, queries, epic, maker)
		if err != nil {
			return err
		}
		id := fmt.Sprintf("take-main:%d", take.Seq)
		_, err = appendDecision(ctx, queries, epic, id, "take main: "+reason, 0, maker, owed, at)
		return err
	})
}

// MainTakes returns the requests that epic take origin's default branch, in seq order.
func (s *Store) MainTakes(ctx context.Context, epic string) ([]MainTake, error) {
	return readMainTakes(ctx, sqlcgen.New(s.read), epic)
}

// readMainTakes returns the requests that epic take origin's default branch as queries read them, in seq order.
func readMainTakes(ctx context.Context, queries *sqlcgen.Queries, epic string) ([]MainTake, error) {
	rows, err := queries.ListEpicMainTakes(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list take main requests of epic %s: %w", epic, err)
	}
	return mapInOrder(rows, func(row sqlcgen.EpicMainTake) MainTake {
		return MainTake{Seq: row.Seq, Path: row.Path, Created: time.Unix(row.Created, 0)}
	}), nil
}

// EpicsTakingMain returns the ids of the epics that hold a request to take origin's default branch which is not
// settled: no node run is stored at its path, or the one stored has not ended.
func (s *Store) EpicsTakingMain(ctx context.Context) (map[string]bool, error) {
	ids, err := sqlcgen.New(s.read).ListEpicsTakingMain(ctx)
	if err != nil {
		return nil, fmt.Errorf("list epics taking main: %w", err)
	}
	taking := make(map[string]bool, len(ids))
	for _, id := range ids {
		taking[id] = true
	}
	return taking, nil
}

// TakeMainProof returns the live proof registration of the take main run attempt that spec names, at spec's candidate
// and effective agreement. Only the digest of the changing task and evidence inputs may differ. It grants
// nothing: the caller inspects the registration, which checks its authority and evidence again. An attempt with no
// live registration is proof.ErrStale.
func (s *Store) TakeMainProof(ctx context.Context, spec proof.ActivationSpec) (proof.ActivationSpec, error) {
	var key string
	var identity []byte
	err := s.read.QueryRowContext(ctx, `SELECT activation_key, identity_json FROM proof_activations
 WHERE change_id=$1 AND candidate=$2 AND retired_reason IS NULL
 AND (convert_from(identity_json,'UTF8')::json #>> '{node}')=$3
 AND (convert_from(identity_json,'UTF8')::json #>> '{attempt}')::bigint=$4
 AND (convert_from(identity_json,'UTF8')::json #>> '{round}')::bigint=$5
 AND (convert_from(identity_json,'UTF8')::json #>> '{generation}')::bigint=$6
 AND (convert_from(identity_json,'UTF8')::json #>> '{effective,version}')::bigint=$7
 AND (convert_from(identity_json,'UTF8')::json #>> '{effective,plan}')::bigint=$8`,
		spec.Change, spec.Candidate, spec.Node, spec.Attempt, spec.Round, spec.Generation, spec.Effective.Version,
		spec.Effective.Plan).Scan(&key, &identity)
	if errors.Is(err, sql.ErrNoRows) {
		return proof.ActivationSpec{}, fmt.Errorf("no live proof of %s attempt %d: %w", spec.Node, spec.Attempt,
			proof.ErrStale)
	}
	if err != nil {
		return proof.ActivationSpec{}, fmt.Errorf("read the proof of %s of epic %s: %w", spec.Node, spec.Change, err)
	}
	var held proof.ActivationSpec
	if err = json.Unmarshal(identity, &held); err != nil {
		return proof.ActivationSpec{}, fmt.Errorf("decode the proof of %s of epic %s: %w", spec.Node, spec.Change, err)
	}
	activation, err := proof.FreezeActivation(held)
	if err != nil || activation.Key() != key {
		return proof.ActivationSpec{}, fmt.Errorf("proof %s of %s: %w", key, spec.Node, proof.ErrIntegrity)
	}
	// Compare the whole identity, including future fields. The same sibling
	// progress that caused the conflict can only vary the input digest.
	spec.InputDigest = held.InputDigest
	expected, err := proof.FreezeActivation(spec)
	if err != nil || expected != activation {
		return proof.ActivationSpec{}, proof.ErrStale
	}
	return held, nil
}

// TakeMainEnd is how the node run of a request to take origin's default branch ends: the run at Path at Attempt ends
// with Outcome and Output. A passed end that names a Merge moves the epic: From is the stored base the merge was made
// on, Merge the merge commit the stored base moves to, Origin the commit of origin's default branch it merged, which
// the base moves to, and Candidate the epic's candidate joined with Merge, "" when the epic then holds none. Held is
// that candidate as it was read for the join: one cleared since (clearedSince) leaves the epic with none. An end with no
// Merge moves nothing. Trigger, when not nil, is added pending to wake the planner, and Tell, when not "", is told to the
// epic's steerer.
type TakeMainEnd struct {
	Path      string
	Attempt   int64
	Outcome   string
	Output    string
	From      string
	Merge     string
	Origin    string
	Candidate string
	Held      string
	Trigger   *NodeTrigger
	Tell      string
}

// EndTakeMain ends the running run end names, and for a passed end that names a merge moves the epic's stored base to
// the merge and its base to the origin commit merged, with its candidate, all in one write: the base and the stored
// base never move apart. The move is made only while the stored base is still end's From, the commit the merge was made
// on, and a stored base that has moved since is an error that writes nothing. The end's trigger and tell are written
// with it. A run at another attempt and a run that is not running change nothing, so a repeat moves nothing and adds
// neither.
func (s *Store) EndTakeMain(ctx context.Context, epic string, end TakeMainEnd, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		ended, err := queries.EndEpicNodeRunAttempt(ctx, sqlcgen.EndEpicNodeRunAttemptParams{
			Outcome: end.Outcome, Ended: at.Unix(), Output: capNodeOutput(end.Output), Epic: epic, Path: end.Path,
			Attempt: end.Attempt,
		})
		if err != nil {
			return fmt.Errorf("end node run %s of epic %s: %w", end.Path, epic, err)
		}
		if ended == 0 {
			return nil
		}
		if end.Outcome == nodePassedOutcome && end.Merge != "" {
			if moveErr := saveMainMerge(ctx, queries, epic, end); moveErr != nil {
				return moveErr
			}
		}
		if end.Tell != "" {
			err = insertTellTo(ctx, queries, epic, end.Tell, TellSteerer, at)
			if err != nil {
				return err
			}
		}
		if end.Trigger == nil {
			return nil
		}
		return insertTriggerOnce(ctx, queries, epic, end.Trigger.ID, end.Trigger.Cause, at)
	})
}

func saveMainMerge(ctx context.Context, queries *sqlcgen.Queries, epic string, end TakeMainEnd) error {
	candidate := end.Candidate
	if candidate != "" && end.Held != "" {
		head, err := epicHead(ctx, queries, epic)
		if err != nil {
			return err
		}
		if clearedSince(end.Held, head) {
			candidate = ""
		}
	}
	moved, moveErr := queries.TakeEpicMain(ctx, sqlcgen.TakeEpicMainParams{
		Base: end.Origin, StoredBase: end.Merge, Candidate: candidate, ID: epic, FromStoredBase: end.From,
	})
	if moveErr != nil {
		return fmt.Errorf("move the bases of epic %s: %w", epic, moveErr)
	}
	if moved == 0 {
		return fmt.Errorf(
			"the stored base of epic %s is no longer %s, which the merge %s was made on", epic, end.From,
			end.Merge,
		)
	}
	return nil
}

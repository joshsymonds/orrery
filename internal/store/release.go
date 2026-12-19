package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The parts a release run records: the candidate the release starts from, a release step, the judge's verdict, a verify
// run, which records that origin's main was not in a candidate and so the candidate was prepared again, a round of the
// release integrator, which made and verified a merge of origin's commit, a replan, which sends the release back to
// planning for a change to its candidate that a blocked round or a refusing review asked for, a review, which records
// whether a release reviewer held the candidate before the first release step started from it, a rereview, which
// records that a release reviewer reviews a candidate prepared again with the change since the candidate it last
// reviewed, a stop, which records that the owner stopped the release at an attempt, so no further step of it starts,
// and an after-release check, which records whether a Requirement marked after_release held at the released commit,
// with the evidence run that showed it.
const (
	ReleasePartCandidate    = "candidate"
	ReleasePartStep         = "release"
	ReleasePartJudge        = "judge"
	ReleasePartVerify       = "verify"
	ReleasePartIntegrator   = "integrator"
	ReleasePartReplan       = "replan"
	ReleasePartReview       = "review"
	ReleasePartRereview     = "rereview"
	ReleasePartStop         = "stop"
	ReleasePartAfterRelease = "afterrelease"
)

// ReleaseCarriedEnd is the end of a review release run that no step of its own decided: the release integrator found
// that the reviewer's verdict on the candidate it last reviewed still stands for a candidate prepared again, so the
// verdict is carried to it. Its Start is that earlier candidate and its Head the candidate prepared again.
const ReleaseCarriedEnd = "carried"

// The phases an epic's release moves through: clean until its release starts, releasing while its release runs, and
// stopped when a release step stops it. Clean is also the phase an epic whose frozen review found it clean ends in, and
// EndEpic stores the epic's stored base as its review's clean revision then. Verifying is a landed epic whose after-release
// check its judge could not yet tell (VerifyRelease): it is not a stop, and it counts as released for a wait and for an
// epic that starts after it, until its checks hold.
const (
	PhaseClean     = "clean"
	PhaseReleasing = "releasing"
	PhaseStopped   = "stopped"
	PhaseVerifying = "verifying"
)

// ReleaseEndUndetermined is the end an after-release check's record holds when its judge ruled that the check cannot be
// told yet, as the evidence verdict undetermined names it. That check verifies the epic (VerifyRelease); any other failed
// check stops the release.
const ReleaseEndUndetermined = "undetermined"

// releaseStopOutcome is the outcome a stopped release's node run parks with.
const releaseStopOutcome = "failed"

// ReleaseRun is one record of an epic's release. Part is the ReleasePart it belongs to and Position numbers it within
// its part. Attempt is the attempt of the release node run it was recorded under. Step names the release step, or for a
// review the release reviewer that ran it, Start, Head and End are the revisions it recorded, and Commits the commits it
// made. Evidence names the evidence it ran, and Passed and Reason say whether it passed and why not. At is the time it
// was recorded, stored at whole seconds. Tag is the release tag a passed tag step named, which the epic stores as its
// release tag, and "" for any other run.
type ReleaseRun struct {
	Part     string
	Position int64
	Attempt  int64
	Step     string
	Start    string
	Head     string
	End      string
	Commits  []string
	Evidence string
	Passed   bool
	Reason   string
	Tag      string
	At       time.Time
}

// Approves reports whether this reviewer approved the candidate or the integrator
// carried its approval to it. Older records can mark interrupted reviews passed.
func (r ReleaseRun) Approves(reviewer, candidate string) bool {
	return r.Part == ReleasePartReview && r.Step == reviewer && r.Head == candidate && r.Passed &&
		(r.End == judgeEndDone || r.End == ReleaseCarriedEnd)
}

// RecordRelease stores run as a release run of epic, in one write. A run with the same part, position and attempt as
// one stored already changes nothing, so a repeat is a no-op.
func (s *Store) RecordRelease(ctx context.Context, epic string, run ReleaseRun) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return recordRelease(ctx, queries, epic, run)
	})
}

// recordRelease stores run as a release run of epic in the caller's write, as RecordRelease does. A run that names a
// tag also stores it as the epic's release tag in that write.
func recordRelease(ctx context.Context, queries *sqlcgen.Queries, epic string, run ReleaseRun) error {
	commits, err := encodeList(run.Commits)
	if err != nil {
		return fmt.Errorf("encode commits of release run %s of epic %s: %w", run.Part, epic, err)
	}
	if err = queries.InsertEpicReleaseRun(ctx, sqlcgen.InsertEpicReleaseRunParams{
		Epic: epic, Part: run.Part, Position: run.Position, Attempt: run.Attempt, Step: run.Step,
		Start: run.Start, Head: run.Head, Finish: run.End, Commits: commits, Evidence: run.Evidence,
		Passed: run.Passed, Reason: run.Reason, At: run.At.Unix(),
	}); err != nil {
		return fmt.Errorf("insert release run %s of epic %s: %w", run.Part, epic, err)
	}
	if run.Tag != "" {
		if err = queries.SetEpicReleaseTag(ctx, sqlcgen.SetEpicReleaseTagParams{
			ReleaseTag: run.Tag, ID: epic,
		}); err != nil {
			return fmt.Errorf("set release tag of epic %s: %w", epic, err)
		}
	}
	return nil
}

// RecordCandidate stores run as a candidate run of epic, in one write, at the next position among the candidate runs epic
// holds at run's attempt. A candidate prepared again at the attempt of the one it replaces is numbered after it, and is
// not dropped as a repeat of its key, as RecordRelease would drop it.
func (s *Store) RecordCandidate(ctx context.Context, epic string, run ReleaseRun) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		run.Part = ReleasePartCandidate
		// A resume clears the node result. Keep its exact bytes with the merge
		// selection because they are part of the admitted check's identity.
		// A Git ref cannot contain a newline, so the first line still names
		// generation, origin and target for both old and new selections.
		if run.Passed && run.Evidence != "" && len(run.Commits) != 0 {
			node, err := runningReleaseRun(ctx, queries, epic)
			if err != nil {
				return err
			}
			if node.Attempt != run.Attempt || node.Revision != run.Head || node.Result == "" {
				return proof.ErrStale
			}
			run.Evidence += "\n" + node.Result
		}
		return appendRelease(ctx, queries, epic, run)
	})
}

// MarkCandidateStale records, in one write, that origin's main is not in the candidate head of the running release run
// at path and attempt of epic. It stores a verify run of that attempt that did not pass, with reason, and clears the
// run's revision and result, so the run prepares its candidate again at this attempt. A run that is not running changes
// nothing, and so records nothing.
func (s *Store) MarkCandidateStale(
	ctx context.Context, epic, path string, attempt int64, head, reason string, at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		cleared, err := queries.ClearEpicNodeRevision(ctx, sqlcgen.ClearEpicNodeRevisionParams{
			Epic: epic, Path: path, Attempt: attempt,
		})
		if err != nil {
			return fmt.Errorf("clear revision of node run %s of epic %s: %w", path, epic, err)
		}
		if cleared == 0 {
			return nil
		}
		return appendRelease(ctx, queries, epic, ReleaseRun{
			Part: ReleasePartVerify, Attempt: attempt, Head: head, Reason: reason, At: at,
		})
	})
}

// appendRelease stores run as a release run of epic in the caller's write, at the next position of its part among the
// release runs epic holds at run's attempt. A candidate and a mark of an attempt are stored this way, so a second one of
// the attempt is numbered after the first and is not dropped as a repeat of its key.
func appendRelease(ctx context.Context, queries *sqlcgen.Queries, epic string, run ReleaseRun) error {
	stored, err := readReleaseRuns(ctx, queries, epic)
	if err != nil {
		return err
	}
	if run.Part == ReleasePartCandidate && run.Evidence != "" {
		run.Evidence = fmt.Sprintf("%d %s", ReleaseGeneration(stored, run.Attempt), run.Evidence)
	}
	run.Position = 0
	for _, prior := range stored {
		if prior.Part == run.Part && prior.Attempt == run.Attempt {
			run.Position++
		}
	}
	return recordRelease(ctx, queries, epic, run)
}

// StartRelease moves epic from clean to releasing, in one write, so its release runs at once. An epic in any other
// phase is left as it is. It returns an error matching ErrNoEpic when no epic has the id.
func (s *Store) StartRelease(ctx context.Context, epic string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := queries.GetEpic(ctx, epic); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("epic %s: %w", epic, ErrNoEpic)
		} else if err != nil {
			return fmt.Errorf("get epic %s: %w", epic, err)
		}
		if err := queries.StartEpicRelease(
			ctx,
			sqlcgen.StartEpicReleaseParams{PhaseAt: at.Unix(), ID: epic},
		); err != nil {
			return fmt.Errorf("start release of epic %s: %w", epic, err)
		}
		return nil
	})
}

// StopRelease stops the release of epic at the running node run at path and attempt, in one write. The run parks with
// outcome failed and reason as its output, the epic parks with reason as the class releaseStopClass gives, and the epic
// moves from releasing to stopped. A run at another attempt and a run that is not running change nothing and add no
// tell, so a repeat is a no-op.
func (s *Store) StopRelease(ctx context.Context, epic, path string, attempt int64, reason string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		parked, err := queries.ParkEpicNodeRun(ctx, sqlcgen.ParkEpicNodeRunParams{
			Outcome: releaseStopOutcome, Output: capNodeOutput(reason), Epic: epic, Path: path, Attempt: attempt,
		})
		if err != nil {
			return fmt.Errorf("park node run %s of epic %s: %w", path, epic, err)
		}
		if parked == 0 {
			return nil
		}
		class, err := releaseStopClass(ctx, queries, epic, attempt)
		if err != nil {
			return err
		}
		return stopEpicRelease(ctx, queries, epic, class, reason, at)
	})
}

// VerifyRelease moves epic from releasing to verifying in one write, for the after-release check that the release run at
// attempt recorded as undetermined (ReleaseEndUndetermined). Its landing stands and its release node run keeps running,
// and the planner's trigger verifying:<attempt> carries reason, the judge's reason, to wake the planner. Nothing else is
// stored: no park, no tell and no question, since a verifying release is not a stop and the owner is asked nothing. A
// resume reads its checks again (resumeVerifying). An epic in any other phase is left as it is, so a repeat is a no-op.
// It returns an error matching ErrNoEpic when no epic has the id.
func (s *Store) VerifyRelease(ctx context.Context, epic string, attempt int64, reason string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		head, err := epicHead(ctx, queries, epic)
		if err != nil {
			return err
		}
		if head.Phase != PhaseReleasing {
			return nil
		}
		return moveToVerifying(ctx, queries, epic, attempt, reason, at)
	})
}

// moveToVerifying stores the verifying of epic in the caller's write, as VerifyRelease does for an epic that releases: its
// phase becomes verifying, and the planner's trigger verifying:<attempt> carries reason.
func moveToVerifying(
	ctx context.Context, queries *sqlcgen.Queries, epic string, attempt int64, reason string, at time.Time,
) error {
	if err := setEpicPhase(ctx, queries, epic, PhaseVerifying, at); err != nil {
		return err
	}
	return insertTriggerOnce(ctx, queries, epic, fmt.Sprintf("verifying:%d", attempt), verifyingCause(reason), at)
}

// verifyingCause is the cause of the trigger a verifying release adds: the judge's reason, and what the planner may do
// about it, which is to wait, then resume the release to read its checks again.
func verifyingCause(reason string) string {
	return "the release is verifying: " + reason + ". Its checks are read again when resume_release is carried out, " +
		"so a wait may hold the epic until the running system can tell them."
}

// releaseStopClass returns the class of the park a release of epic stopped at attempt takes, from the store's rows. It is
// release_owner_stop when the owner stopped the release at attempt, and release_step otherwise: a stop at a release step,
// at the judge or at the candidate, and a release reviewer's refusal of the candidate, are the planner's to answer.
func releaseStopClass(ctx context.Context, queries *sqlcgen.Queries, epic string, attempt int64) (ParkClass, error) {
	runs, err := readReleaseRuns(ctx, queries, epic)
	if err != nil {
		return "", err
	}
	if ownerStoppedAt(runs, attempt) {
		return ParkClassReleaseOwnerStop, nil
	}
	return ParkClassReleaseStep, nil
}

// ownerStoppedAt reports whether runs hold the owner's stop of the release at attempt: a stop run of that attempt.
func ownerStoppedAt(runs []ReleaseRun, attempt int64) bool {
	return slices.ContainsFunc(runs, func(run ReleaseRun) bool {
		return run.Part == ReleasePartStop && run.Attempt == attempt
	})
}

// releaseParkSubject is the subject of the park a stopped release makes: the release, whatever its node path.
const releaseParkSubject = "release"

// stopEpicRelease parks epic with reason as class, then moves epic from releasing to stopped, in the caller's write.
func stopEpicRelease(
	ctx context.Context, queries *sqlcgen.Queries, epic string, class ParkClass, reason string, at time.Time,
) error {
	if err := parkEpicAs(ctx, queries, epic, class, releaseParkSubject, reason, at); err != nil {
		return err
	}
	if err := queries.StopEpicRelease(withEpicEvent(ctx), sqlcgen.StopEpicReleaseParams{
		PhaseAt: at.Unix(), ID: epic,
	}); err != nil {
		return fmt.Errorf("stop release of epic %s: %w", epic, err)
	}
	return nil
}

// readReleaseRuns returns the release runs of epic as queries read them, ordered by attempt, part and position.
func readReleaseRuns(ctx context.Context, queries *sqlcgen.Queries, epic string) ([]ReleaseRun, error) {
	stored, err := queries.ListEpicReleaseRuns(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list release runs of epic %s: %w", epic, err)
	}
	var runs []ReleaseRun
	for _, row := range stored {
		var commits []string
		if commits, err = decodeList[string](row.Commits); err != nil {
			return nil, fmt.Errorf("decode commits of release run %s of epic %s: %w", row.Part, epic, err)
		}
		runs = append(runs, ReleaseRun{
			Part: row.Part, Position: row.Position, Attempt: row.Attempt, Step: row.Step, Start: row.Start,
			Head: row.Head, End: row.Finish, Commits: commits, Evidence: row.Evidence, Passed: row.Passed,
			Reason: row.Reason, At: time.Unix(row.At, 0),
		})
	}
	return runs, nil
}

// The states a release step reads as in its ReleaseProof.
const (
	ReleaseWaiting = "waiting"
	ReleaseRunning = "running"
	ReleasePassed  = "passed"
	ReleaseFailed  = "failed"
)

// ReleaseProof is one contract release step of an epic with the state its stored release runs give it. Position
// numbers the step from 1 in contract order, and Step, Target and Undo are the step as the contract names it. State
// is one of the ReleaseWaiting, ReleaseRunning, ReleasePassed and ReleaseFailed constants. Evidence, Reason, Attempt
// and At are those of the run that decides the state, and are empty and zero when no run does.
type ReleaseProof struct {
	Position                                    int64
	Step, Target, Undo, State, Evidence, Reason string
	Attempt                                     int64
	At                                          time.Time
}

// ReleaseProofs returns each contract release step of flow's epic in contract order, with the state its release runs
// give it. For a position p, the step passed when a release run of part `release` at p passed, the latest passed run
// deciding. Otherwise it is running when the running release node run has a work step for `release p` with no end. Its
// work step is the one ReleaseStepWorkID names for the run and p. Otherwise it failed when a release run at p did not
// pass, the highest-attempt run deciding. Otherwise it is waiting.
func ReleaseProofs(flow EpicFlow) []ReleaseProof {
	proofs := make([]ReleaseProof, 0, len(flow.Epic.ReleaseSteps))
	for i, step := range flow.Epic.ReleaseSteps {
		proofs = append(proofs, releaseProofOf(flow, int64(i+1), step))
	}
	return proofs
}

// releaseProofOf decides the proof of the release step at position of flow's epic, as ReleaseProofs describes.
func releaseProofOf(flow EpicFlow, position int64, step EpicReleaseStep) ReleaseProof {
	proof := ReleaseProof{
		Position: position, Step: step.Step, Target: step.Target, Undo: step.Undo, State: ReleaseWaiting,
	}
	runs := releaseStepRuns(flow.Releases, position)
	if run, ok := highestAttempt(runs, func(r ReleaseRun) bool { return r.Passed }); ok {
		return decidedProof(proof, ReleasePassed, run)
	}
	if runningStep(flow, position) {
		proof.State = ReleaseRunning
		return proof
	}
	if run, ok := highestAttempt(runs, func(r ReleaseRun) bool { return !r.Passed }); ok {
		return decidedProof(proof, ReleaseFailed, run)
	}
	return proof
}

// releaseStepRuns returns the release runs of part `release` at position, in the order of runs.
func releaseStepRuns(runs []ReleaseRun, position int64) []ReleaseRun {
	var matched []ReleaseRun
	for _, run := range runs {
		if run.Part == ReleasePartStep && run.Position == position {
			matched = append(matched, run)
		}
	}
	return matched
}

// highestAttempt returns the run of runs that keep accepts with the highest attempt, and whether one is accepted.
func highestAttempt(runs []ReleaseRun, keep func(ReleaseRun) bool) (ReleaseRun, bool) {
	var best ReleaseRun
	var found bool
	for _, run := range runs {
		if keep(run) && (!found || run.Attempt > best.Attempt) {
			best, found = run, true
		}
	}
	return best, found
}

// ReleaseGatedID returns the id the work of the release node run runID runs under at generation: runID itself at
// generation 0, and an id that carries the generation after it at any later one, so the release integrator, reviewers
// and first step of the candidate a candidate prepared again replaces cannot decide its own.
func ReleaseGatedID(runID string, generation int64) string {
	if generation > 0 {
		return fmt.Sprintf("%s-generation-%d", runID, generation)
	}
	return runID
}

// ReleaseGeneration returns the generation of the candidate attempt holds: how many candidates of attempt origin's main
// was found not in, each a verify run of attempt that did not pass. Each is a candidate the attempt has prepared again.
func ReleaseGeneration(runs []ReleaseRun, attempt int64) int64 {
	var count int64
	for _, run := range runs {
		if run.Part == ReleasePartVerify && !run.Passed && run.Attempt == attempt {
			count++
		}
	}
	return count
}

// ReplacedCandidate returns the candidate that the candidate of attempt at generation replaces: the head of the
// generation-th verify run of attempt that did not pass, each a candidate origin's main was found not in. It reports
// false at generation 0, which replaces none, and when runs hold no such verify run.
func ReplacedCandidate(runs []ReleaseRun, attempt, generation int64) (string, bool) {
	var count int64
	for _, run := range runs {
		if run.Part != ReleasePartVerify || run.Passed || run.Attempt != attempt {
			continue
		}
		count++
		if count == generation {
			return run.Head, true
		}
	}
	return "", false
}

// ReleaseIntegratorPosition returns the position of the release run that records the round of the release integrator of
// the candidate at generation: generation + 1. Each generation's round has a position after the one before it, so every
// round of an attempt has a position of its own.
func ReleaseIntegratorPosition(generation int64) int64 {
	return generation + 1
}

// ReleaseReviewPosition returns the position of the review run of the release reviewer at index, counted from 1 among
// the n enabled release reviewers, which reviews the candidate of generation. Each generation numbers its reviews after
// those of the generation before it, as ReleaseIntegratorPosition numbers the release integrator's round of each
// generation, so every review of an attempt has a position of its own. A rereview run of the reviewer at that
// generation has the same position.
func ReleaseReviewPosition(generation, n, index int64) int64 {
	return generation*n + index
}

// ReleaseReviewWorkID returns the id of the step of the release reviewer named reviewer, which reviews the candidate
// of the release node run runID at attempt and generation: the work `review <reviewer>` under the id ReleaseGatedID
// gives the run at that generation.
func ReleaseReviewWorkID(runID string, attempt, generation int64, reviewer string) string {
	return NodeWorkID(ReleaseGatedID(runID, generation), attempt, "review "+reviewer)
}

// ReleaseStepWorkID returns the id the release step at position is recorded under, for the release node run run whose
// release runs are runs. Step 1 is recorded under the run's id at generation 0, and under the id ReleaseGatedID gives
// the run at the generation of its candidate once that candidate was prepared again. Every other step is recorded under
// the run's id. It is the first run of the step's work, ReleaseStepRunID at 0.
func ReleaseStepWorkID(run NodeRun, runs []ReleaseRun, position int64) string {
	return ReleaseStepRunID(run, runs, position, 0)
}

// ReleaseStepRunID returns the id the k-th run of the work of the release step at position is recorded under, for the
// release node run run whose release runs are runs, as ReleaseStepWorkID places each step. The first run's work is
// `release position`, and each rerun adds a rerun to it, as kinds' runWork builds it: `release N rerun` for the first
// rerun, `release N rerun rerun` for the second.
func ReleaseStepRunID(run NodeRun, runs []ReleaseRun, position int64, k int) string {
	id := run.ID
	if position == 1 {
		id = ReleaseGatedID(run.ID, ReleaseGeneration(runs, run.Attempt))
	}
	work := fmt.Sprintf("release %d", position)
	for range k {
		work += " rerun"
	}
	return NodeWorkID(id, run.Attempt, work)
}

// runningStep reports whether a running release node run of flow's epic has the work for `release position` at its
// attempt, and that work has not ended: the agent step of a step with no kind, which has no end yet, or the check of a
// step that names a kind, which is still running. Each run of that work has its own id (ReleaseStepRunID), so the walk
// goes through the ids from the first run on, and stops at the first id that has no step or check: a rerun of the step
// is running while its check runs, as the step itself is.
func runningStep(flow EpicFlow, position int64) bool {
	for _, run := range flow.Runs {
		if run.Kind != releaseKind || run.State != NodeRunning {
			continue
		}
		for k := 0; ; k++ {
			id := ReleaseStepRunID(run, flow.Releases, position, k)
			known := slices.ContainsFunc(flow.Steps, func(step StepRow) bool { return step.ID == id }) ||
				slices.ContainsFunc(flow.Checks, func(check NodeCheck) bool { return check.ID == id })
			if !known {
				break
			}
			if slices.ContainsFunc(flow.Steps, func(step StepRow) bool { return step.ID == id && step.End == "" }) ||
				slices.ContainsFunc(flow.Checks, func(check NodeCheck) bool {
					return check.ID == id && check.State == NodeRunning
				}) {
				return true
			}
		}
	}
	return false
}

// decidedProof returns proof in state, with the evidence, reason, attempt and time of run, the run that decides it.
func decidedProof(proof ReleaseProof, state string, run ReleaseRun) ReleaseProof {
	proof.State = state
	proof.Evidence = run.Evidence
	proof.Reason = run.Reason
	proof.Attempt = run.Attempt
	proof.At = run.At
	return proof
}

// ReleasePolicy reads the reviewed stage document from the execution pin.
// An older declaration alone never opts an execution into stage enforcement.
func (s *Store) ReleasePolicy(ctx context.Context, change string) ([]byte, error) {
	row, err := s.accessQueries(ctx).GetProofPin(ctx, change)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read release policy: %w", err)
	}
	var pin struct {
		Stages *struct {
			Original []byte `json:"original"`
			SHA256   string `json:"sha256"`
		} `json:"stages"`
	}
	if err = json.Unmarshal(row.PinJson, &pin); err != nil {
		return nil, fmt.Errorf("decode release policy: %w", err)
	}
	if pin.Stages == nil {
		return nil, nil
	}
	if pin.Stages.SHA256 != fmt.Sprintf("%x", sha256.Sum256(pin.Stages.Original)) {
		return nil, errors.New("release policy digest mismatch")
	}
	if len(pin.Stages.Original) == 0 {
		return nil, errors.New("empty release policy")
	}
	return pin.Stages.Original, nil
}

// ReleaseSelection binds the integration parents and the current head to the
// append-only rows that selected them, including same-head step transitions.
type ReleaseSelection struct {
	// Candidate is the commit selected before publishing. Head includes
	// the contiguous chain of successful writing steps since selection.
	Candidate, Head, Tip, Origin, Target, Digest string
	Next                                         int64
	// The selected candidate can predate the running attempt. Only its
	// own prepare and integrator commit can identify the original merge.
	CandidateAttempt int64
	Prepare          string
	IntegratorCommit bool
}

// ReleaseSelection reads the selection belonging to this exact running node.
func (flow *EpicFlow) ReleaseSelection(path string, attempt, round, mark int64) (ReleaseSelection, error) {
	for _, run := range flow.Runs {
		if run.Path == path {
			a := ReleaseAuthority{Run: run, Releases: flow.Releases}
			return a.ReleaseSelection(path, attempt, round, mark)
		}
	}
	return ReleaseSelection{}, proof.ErrStale
}

// ReleaseProofSelection reconstructs the running node's publishing head from
// the ordered release history. Only earlier attempts may supply a missing revision.
func ReleaseProofSelection(runs []ReleaseRun, attempt int64, revision string) (ReleaseSelection, error) {
	if ownerStoppedAt(runs, attempt) {
		return ReleaseSelection{}, proof.ErrStale
	}
	selection, err := releaseProgress(runs, attempt, revision)
	if err != nil {
		return selection, err
	}
	rows := make([][]any, 0, len(runs))
	for _, row := range runs {
		rows = append(rows, []any{row.Part, row.Position, row.Attempt, row.Step, row.Start, row.Head,
			row.End, row.Commits, row.Evidence, row.Passed, row.Reason, row.At.Unix()})
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return selection, fmt.Errorf("release inputs: %w", err)
	}
	selection.Digest = proofHash(data)
	return selection, nil
}

// releaseProgress reconstructs facts only. A stop prevents authorization
// through ReleaseProofSelection but cannot undo an effect already observed.
func releaseProgress(runs []ReleaseRun, attempt int64, revision string) (ReleaseSelection, error) {
	since := LastReplan(runs)
	var candidate ReleaseRun
	for _, row := range runs {
		if row.Attempt > attempt {
			return ReleaseSelection{}, proof.ErrStale
		}
		if row.Part == ReleasePartCandidate && row.Passed && row.Attempt > since {
			candidate = row
		}
	}
	selection, err := candidateSelection(runs, candidate, attempt, revision)
	if err != nil {
		return selection, err
	}
	head, next, err := publishedSteps(runs, since, selection.Head)
	if err != nil {
		return selection, err
	}
	selection.Head, selection.Next = head, next
	return selection, nil
}

func candidateSelection(
	runs []ReleaseRun,
	candidate ReleaseRun,
	attempt int64,
	revision string,
) (ReleaseSelection, error) {
	header, prepare, _ := strings.Cut(candidate.Evidence, "\n")
	generation, parents, _ := strings.Cut(header, " ")
	origin, target, ok := strings.Cut(parents, " ")
	if !ok || origin == "" || target == "" || candidate.Head == "" || candidate.Start == "" ||
		generation != strconv.FormatInt(ReleaseGeneration(runs, candidate.Attempt), 10) ||
		(candidate.Attempt == attempt || revision != "") && revision != candidate.Head ||
		candidate.Attempt != attempt && ReleaseGeneration(runs, attempt) != 0 {
		return ReleaseSelection{}, proof.ErrStale
	}
	return ReleaseSelection{
		Tip: candidate.Start, Origin: origin, Target: target, Candidate: candidate.Head, Head: candidate.Head,
		CandidateAttempt: candidate.Attempt, Prepare: prepare,
		IntegratorCommit: slices.Equal(candidate.Commits, []string{candidate.Head}),
	}, nil
}

func publishedSteps(runs []ReleaseRun, since int64, revision string) (string, int64, error) {
	position := int64(1)
	for _, row := range runs {
		if row.Part != ReleasePartStep || !row.Passed || row.Attempt <= since {
			continue
		}
		if row.Position != position || row.Start != revision || row.Head == "" {
			return "", 0, proof.ErrStale
		}
		revision = row.Head
		position++
	}
	return revision, position, nil
}

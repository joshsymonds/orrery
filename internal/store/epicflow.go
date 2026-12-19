package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// agentKind is the kind of an agent node, whose node runs record the step they ran under.
const agentKind = "agent"

// releaseKind is the kind of a release node, whose node runs record the step of each release step and of the judge.
const releaseKind = "release"

// loopKind is the kind of a loop node, whose parked run takes one more round from a retry of its epic with no node.
const loopKind = "loop"

// judgePart is the part of a release node run's work the judge ran under.
const judgePart = "judge"

// flowReviewKind, flowClosureKind and flowRerunKind are the kinds of the review, closure and rerun nodes, whose node
// runs label their steps with their path. A release node run labels its release integrator's steps with its path too.
const (
	flowReviewKind  = "review"
	flowClosureKind = "closure"
	flowRerunKind   = "rerun"
)

// EpicFlow is one epic's rows as the interpreter decides from them: the epic as Epic returns it, its review as
// EpicReview returns it with any preparation failure, its node runs as NodeRuns returns them, its checks as
// NodeChecks returns them, its evidence runs as EvidenceRuns returns them, less the runs whose kept spec is no longer
// current with the item now stored under their Item, its steps, its release runs as ReleaseRuns returns them, how many
// of its triggers and of its
// amend_evidence actions are pending, and how many of its planner actions are pending.
// GapTurns, Unresolvable and Reruns hold its gap turns, its unresolvable gaps and its review reruns as GapTurns,
// UnresolvableGaps and ReviewReruns return them. Rounds holds its integrate rounds as readIntegrateRounds reads them,
// Rulings the rulings on its reproductions as ReproRulings returns them, and Triages its gate triages as GateTriages
// returns them.
// Takes holds its requests to take origin's default branch as MainTakes returns them.
// Steps holds the steps its agent and release node runs ran under as Step returns them, for the runs that have them,
// then every step labeled with the epic and the path of one of its review, closure or release node runs, in the order
// of the runs. Underway holds its work that has not ended, as Underway gives it. Waiting reports whether the epic holds
// a standing wait, as StandingWait reports it.
type EpicFlow struct {
	Epic     ChangeRow
	Review   Review
	Runs     []NodeRun
	Checks   []NodeCheck
	Evidence []EvidenceRun
	Steps    []StepRow
	Releases []ReleaseRun
	Pending  int
	// AmendActions counts the epic's amend_evidence planner actions that are still pending, and Actions every planner
	// action of the epic that is still pending, those among it.
	AmendActions int
	Actions      int
	GapTurns     []GapTurn
	Unresolvable []GapDeclaration
	Reruns       []ReviewRerun
	Rounds       []IntegrateRound
	Rulings      []ReproRuling
	Triages      []GateTriage
	Takes        []MainTake
	Underway     Underway
	Waiting      bool
}

// Underway is the work of an epic that has not ended, whatever it is for. Steps holds the id of every step labeled with
// the epic whose end is not stored, whatever its task label, ordered by start time then id. Evidence holds the id of
// every evidence run of the epic that has not ended and that something works on, whether or not its kept spec is
// current, in the order EvidenceRuns gives. Unserved holds each run of the epic that has not ended and that nothing in
// the store works on, the gathering ones, then the waiting ones, then the judging ones, each in the order they were
// filed (see UnservedRun).
// EpicFlow's own Steps hold only the steps of the node runs a decision reads, and its Evidence only the current runs,
// so the step of a task integrator, a build, an evidence judge, a planner turn or a conversation's start for the epic,
// and a run whose item has changed since it started, are in Underway alone.
type Underway struct {
	Steps    []string
	Evidence []string
	Unserved []UnservedRun
}

// UnservedRun is an evidence run of an epic that has not ended and that nothing in the store works on. Either its brief
// is gathering, held by a gatherer whose end is recorded, or by a step no gatherer is recorded under, and no capture in
// flight answers it, none running and none ended whose briefs are not yet settled and whose end is not yet delivered
// (see Store.UnservedBriefsOf); or it is a captured run that waits, Waiting, filed before the epic's last failed
// gatherer start, which no gatherer has started since, while no gatherer of the epic runs (see
// Store.RecordGathererStartFailure); or it is a judging run, Judging, that holds no judge step whose end is not stored:
// none is recorded, or the one recorded has ended, or is not stored. Any other run that waits is the gatherers' to
// take, or a supplied run's read, and a judging run whose judge step has not ended is that judge's, so neither is
// unserved. A judge's start runs in orreryd before its step is stored, and on a remote host it can take minutes, so the
// store cannot tell a judging run whose judge is starting from one nothing judges: the stall check asks the evidence
// runner which it is (see interpret.Config.Judges). Gatherer is the step that holds a gathering run, Recorded whether a
// gatherer is recorded under that step, and GathererEnd how that gatherer ended, as EvidenceGatherer.EndReason gives
// it. StartFailed and StartFailure are when the failed start of a waiting run failed and why.
type UnservedRun struct {
	ID           string
	Item         string
	Phase        string
	Revision     string
	Gatherer     string
	Recorded     bool
	GathererEnd  string
	Waiting      bool
	Judging      bool
	StartFailed  time.Time
	StartFailure string
}

// EpicFlow returns the stored epic with id with its review, node runs, checks, evidence runs, steps, release runs,
// integrate rounds and gate triages, and its pending trigger and planner action counts. All of them are read in one read
// transaction, so they describe one state of the store. It returns an error matching ErrNoEpic when no epic has that id.
func (s *Store) EpicFlow(ctx context.Context, id string) (EpicFlow, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return EpicFlow{}, fmt.Errorf("begin epic read: %w", err)
	}
	flow, err := readEpicFlow(ctx, sqlcgen.New(tx), id)
	if err != nil {
		return EpicFlow{}, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return EpicFlow{}, fmt.Errorf("end epic read: %w", err)
	}
	return flow, nil
}

// readEpicFlow reads the epic with id, its review, node runs, checks, evidence runs, steps, release runs, integrate
// rounds and gate triages and its pending trigger and planner action counts with queries.
func readEpicFlow(ctx context.Context, queries *sqlcgen.Queries, id string) (EpicFlow, error) {
	epic, err := readEpic(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	review, err := readReview(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	runs, err := readNodeRuns(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	review.PrepareFailure = reviewFailure(review, runs)
	checks, err := readNodeChecks(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	stored, err := readEvidenceRuns(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	steps, err := readRunSteps(ctx, queries, runs, len(epic.ReleaseSteps))
	if err != nil {
		return EpicFlow{}, err
	}
	releases, err := readReleaseRuns(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	labeled, err := readLabeledSteps(ctx, queries, id, runs)
	if err != nil {
		return EpicFlow{}, err
	}
	steps = append(steps, labeled...)
	pending, amends, actions, err := readPendingCounts(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	gapTurns, unresolvable, reruns, err := readGapRecords(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	rounds, rulings, triages, err := readCheckRecords(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	takes, err := readMainTakes(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	underway, err := readUnderway(ctx, queries, id, stored)
	if err != nil {
		return EpicFlow{}, err
	}
	_, waiting, err := standingWaitRow(ctx, queries, id)
	if err != nil {
		return EpicFlow{}, err
	}
	return EpicFlow{
		Epic: epic, Review: review, Runs: runs, Checks: checks, Evidence: currentRuns(stored, epic), Steps: steps,
		Releases: releases, Pending: pending, AmendActions: amends, Actions: actions,
		GapTurns: gapTurns, Unresolvable: unresolvable, Reruns: reruns, Rounds: rounds, Rulings: rulings,
		Triages: triages, Takes: takes, Underway: underway, Waiting: waiting,
	}, nil
}

// An unfrozen review has no review row. Keep its last preparation error on the
// flow until a gap round freezes a review with the required evidence.
func reviewFailure(review Review, runs []NodeRun) string {
	if review.Frozen != "" {
		return ""
	}
	var latest time.Time
	var reason string
	for _, run := range runs {
		if run.Kind == flowReviewKind && run.State == NodeEnded && run.Revision == "" && run.Ended.After(latest) {
			reason, latest = run.Output, run.Ended
		}
	}
	return reason
}

// readPendingCounts returns how many of epic id's triggers are pending, how many of its amend_evidence planner actions
// are pending, and how many of its planner actions are pending, as the counts of readEpicFlow.
func readPendingCounts(ctx context.Context, queries *sqlcgen.Queries, id string) (int, int, int, error) {
	pending, err := queries.CountPendingEpicTriggers(ctx, id)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("count pending triggers of epic %s: %w", id, err)
	}
	amends, err := queries.CountPendingAmendActions(ctx, id)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("count pending amend actions of epic %s: %w", id, err)
	}
	actions, err := queries.CountPendingEpicPlannerActions(ctx, id)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("count pending planner actions of epic %s: %w", id, err)
	}
	return int(pending), int(amends), int(actions), nil
}

// readUnderway returns the work of epic that has not ended (Underway): its steps whose end is not stored, read by their
// epic label among the open steps in one query (openEpicSteps), those of stored, its evidence runs, that have not ended
// and that something works on, and the runs that nothing in the store works on (UnservedRun): the gathering ones, read
// in one query (ListUnservedEpicBriefs), then the waiting ones, read in another (ListWaitingBriefsPastFailedStart), then
// the judging ones that hold no judge step whose end is not stored, read in a third (ListUnjudgedEpicRuns).
func readUnderway(ctx context.Context, queries *sqlcgen.Queries, epic string, stored []EvidenceRun) (Underway, error) {
	steps, err := openEpicSteps(ctx, queries, epic)
	if err != nil {
		return Underway{}, err
	}
	rows, err := queries.ListUnservedEpicBriefs(ctx, epic)
	if err != nil {
		return Underway{}, fmt.Errorf("list unserved evidence runs of epic %s: %w", epic, err)
	}
	var unserved []UnservedRun
	ids := make(map[string]bool, len(rows))
	for _, row := range rows {
		ids[row.ID] = true
		unserved = append(unserved, UnservedRun{
			ID: row.ID, Item: row.Item, Phase: row.Phase, Revision: row.Revision, Gatherer: row.Gatherer,
			Recorded: row.GathererStep != "", GathererEnd: row.GathererEnd,
		})
	}
	waiting, err := queries.ListWaitingBriefsPastFailedStart(ctx, epic)
	if err != nil {
		return Underway{}, fmt.Errorf("list waiting evidence runs of epic %s: %w", epic, err)
	}
	for _, row := range waiting {
		ids[row.ID] = true
		unserved = append(unserved, UnservedRun{
			ID: row.ID, Item: row.Item, Phase: row.Phase, Revision: row.Revision, Waiting: true,
			StartFailed: time.Unix(row.FailedAt, 0), StartFailure: row.Failure,
		})
	}
	unjudged, err := queries.ListUnjudgedEpicRuns(ctx, epic)
	if err != nil {
		return Underway{}, fmt.Errorf("list judging evidence runs with no open judge of epic %s: %w", epic, err)
	}
	for _, row := range unjudged {
		ids[row.ID] = true
		unserved = append(unserved, UnservedRun{
			ID: row.ID, Item: row.Item, Phase: row.Phase, Revision: row.Revision, Judging: true,
		})
	}
	var served []string
	for _, run := range stored {
		if run.State != runEnded && !ids[run.ID] {
			served = append(served, run.ID)
		}
	}
	return Underway{Steps: steps, Evidence: served, Unserved: unserved}, nil
}

// readCheckRecords returns the integrate rounds, the rulings on the reproductions and the gate triages of epic as queries
// read them, in one read: the records of the judgements the epic's checks were given, which readIntegrateRounds,
// readReproRulings and readGateTriages read.
func readCheckRecords(
	ctx context.Context, queries *sqlcgen.Queries, epic string,
) ([]IntegrateRound, []ReproRuling, []GateTriage, error) {
	rounds, err := readIntegrateRounds(ctx, queries, epic)
	if err != nil {
		return nil, nil, nil, err
	}
	rulings, err := readReproRulings(ctx, queries, epic)
	if err != nil {
		return nil, nil, nil, err
	}
	triages, err := readGateTriages(ctx, queries, epic)
	if err != nil {
		return nil, nil, nil, err
	}
	return rounds, rulings, triages, nil
}

// readGapRecords returns the gap turns, unresolvable gaps and review reruns of epic as queries read them, in one
// read: the three helpers GapTurns, UnresolvableGaps and ReviewReruns read through.
func readGapRecords(
	ctx context.Context, queries *sqlcgen.Queries, id string,
) ([]GapTurn, []GapDeclaration, []ReviewRerun, error) {
	gapTurns, err := readGapTurns(ctx, queries, id)
	if err != nil {
		return nil, nil, nil, err
	}
	unresolvable, err := readUnresolvable(ctx, queries, id)
	if err != nil {
		return nil, nil, nil, err
	}
	reruns, err := readReviewReruns(ctx, queries, id)
	if err != nil {
		return nil, nil, nil, err
	}
	return gapTurns, unresolvable, reruns, nil
}

// readEvidenceRuns returns the evidence runs of epic as queries read them, ordered by created, then id, each with its
// artifacts. It issues two queries, one for the runs and one for the artifacts of all of them.
func readEvidenceRuns(ctx context.Context, queries *sqlcgen.Queries, epic string) ([]EvidenceRun, error) {
	stored, err := queries.ListEvidenceRuns(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list evidence runs of epic %s: %w", epic, err)
	}
	artifacts, err := queries.ListEpicEvidenceArtifacts(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list evidence artifacts of epic %s: %w", epic, err)
	}
	return evidenceRunsOf(stored, artifacts)
}

// currentRuns preserves run order and matches specs only within the named Requirement or task.
// All proofs of a task share its T<seq> label.
func currentRuns(runs []EvidenceRun, epic ChangeRow) []EvidenceRun {
	items := make(map[string][]evidence.Item, len(epic.Requirements)+len(epic.Tasks))
	for _, requirement := range epic.Requirements {
		items[requirement.ID] = []evidence.Item{requirement.Item}
	}
	for _, task := range epic.Tasks {
		items[fmt.Sprintf("T%d", task.Seq)] = append([]evidence.Item{task.Evidence}, task.AdditionalEvidence...)
	}
	var current []EvidenceRun
	for _, run := range runs {
		if slices.ContainsFunc(
			items[run.Item],
			func(item evidence.Item) bool { return evidence.Current(run.Spec, item) },
		) {
			current = append(current, run)
		}
	}
	return current
}

// readRunSteps returns, in the order of runs, each step a node run has: for each part workParts gives the run's kind,
// the step stored under NodeWorkID of the run's id and attempt, when one is stored. A part with no step, and a run of
// a kind with no parts, has none here.
func readRunSteps(ctx context.Context, queries *sqlcgen.Queries, runs []NodeRun, releaseSteps int) ([]StepRow, error) {
	var steps []StepRow
	for _, run := range runs {
		for _, part := range workParts(run.Kind, releaseSteps) {
			row, err := requireStep(ctx, queries, NodeWorkID(run.ID, run.Attempt, part))
			if errors.Is(err, ErrNoStep) {
				continue
			}
			if err != nil {
				return nil, err
			}
			step, err := toStepRow(row)
			if err != nil {
				return nil, err
			}
			steps = append(steps, step)
		}
	}
	return steps, nil
}

// workParts returns, in order, the parts of the work a node run of kind records steps under: `step` for an agent run,
// `release <n>` for each of the releaseSteps release steps numbered from 1 and then `judge` for a release run, and none
// for any other kind.
func workParts(kind string, releaseSteps int) []string {
	switch kind {
	case agentKind:
		return []string{"step"}
	case releaseKind:
		parts := make([]string, 0, releaseSteps+1)
		for n := range releaseSteps {
			parts = append(parts, fmt.Sprintf("release %d", n+1))
		}
		return append(parts, judgePart)
	default:
		return nil
	}
}

// readLabeledSteps returns, in the order of runs, the steps labeled with epic and the path of each review, closure or
// release, closure or rerun node run, each run's steps ordered by start time then id. They are read in one search of
// the steps by their labels, and none is read when runs has no such run. Node run paths are unique to an epic, so each
// step is read once. A release run's release steps and judge carry no path label, so only its release integrator's
// steps are read here.
func readLabeledSteps(ctx context.Context, queries *sqlcgen.Queries, epic string, runs []NodeRun) ([]StepRow, error) {
	var paths []string
	for _, run := range runs {
		if run.Kind == flowReviewKind || run.Kind == flowClosureKind || run.Kind == flowRerunKind ||
			run.Kind == releaseKind {
			paths = append(paths, run.Path)
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	rows, err := queries.ListEpicTaskSteps(ctx, sqlcgen.ListEpicTaskStepsParams{Epic: epic, Tasks: paths})
	if err != nil {
		return nil, fmt.Errorf("list steps of the review, closure, rerun and release runs of epic %s: %w", epic, err)
	}
	byPath := make(map[string][]sqlcgen.StepDetail, len(paths))
	for _, row := range rows {
		byPath[row.Task] = append(byPath[row.Task], row)
	}
	var steps []StepRow
	for _, path := range paths {
		labeled, convErr := toStepRows(byPath[path])
		if convErr != nil {
			return nil, convErr
		}
		steps = append(steps, labeled...)
	}
	return steps, nil
}

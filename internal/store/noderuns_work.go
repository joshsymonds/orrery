package store

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// NodeOutputMax is the most bytes of a node run's output the store keeps.
const NodeOutputMax = 4096

// workNamespace starts the parts every node work id hashes, so the ids are this package's and not NodeRunID's.
const workNamespace = "orrery-workflow-work"

// LostAtRestart is the text a lost node check's NotRun and a lost evidence capture's NotCaptured carry: the gate that
// ran it cannot be readopted at a restart.
const LostAtRestart = "lost at a restart"

// NodeWorkID returns the id of part of the work of the node run runID at attempt, such as the check or step the work
// records under that id. It is the first 32 hex digits of the lowercase hex sha256 of the work namespace, runID, attempt
// and part joined with NUL, so the same inputs give the same id.
func NodeWorkID(runID string, attempt int64, part string) string {
	return nodeHash(workNamespace, runID, strconv.FormatInt(attempt, 10), part)
}

// PrepareNode stores revision and refs as the revision and refs of the running run at path of epic at attempt, in one
// write. A run that already has a revision, a run at another attempt and a run that is not running change nothing, so
// a repeat is a no-op.
func (s *Store) PrepareNode(ctx context.Context, epic, path string, attempt int64, revision, refs string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.PrepareEpicNodeRun(ctx, sqlcgen.PrepareEpicNodeRunParams{
			Revision: revision, Refs: refs, Epic: epic, Path: path, Attempt: attempt,
		}); err != nil {
			return fmt.Errorf("prepare node run %s of epic %s: %w", path, epic, err)
		}
		return nil
	})
}

// RecordNodeResult stores result as the result of the running run at path of epic at attempt, in one write. A run that
// already has a result, a run at another attempt and a run that is not running change nothing, so a repeat is a no-op.
func (s *Store) RecordNodeResult(ctx context.Context, epic, path string, attempt int64, result string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.RecordEpicNodeResult(ctx, sqlcgen.RecordEpicNodeResultParams{
			Result: result, Epic: epic, Path: path, Attempt: attempt,
		}); err != nil {
			return fmt.Errorf("record result of node run %s of epic %s: %w", path, epic, err)
		}
		return nil
	})
}

// CheckNodeRefs records, in one write, that the refs of the running run at path of epic at attempt were checked, and
// adds each of tells as a tell for its audience. A run whose refs were checked already, a run at another attempt and a
// run that is not running change nothing, so a repeat adds no tell.
func (s *Store) CheckNodeRefs(
	ctx context.Context, epic, path string, attempt int64, tells []Tell, at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		checked, err := queries.CheckEpicNodeRefs(ctx, sqlcgen.CheckEpicNodeRefsParams{
			Epic: epic, Path: path, Attempt: attempt,
		})
		if err != nil {
			return fmt.Errorf("check refs of node run %s of epic %s: %w", path, epic, err)
		}
		if checked == 0 {
			return nil
		}
		return insertTellsOf(ctx, queries, epic, tells, at)
	})
}

// ParkNode parks the running run at path of epic at attempt with outcome and output, and parks epic with reason as class,
// in one write. A question class adds reason as a tell, and a planner class wakes the planner. Output is cut to
// NodeOutputMax bytes and reason to TurnReasonMax. A run at another attempt and a run that is not running change nothing
// and add no tell, so a repeat is a no-op.
func (s *Store) ParkNode(
	ctx context.Context, epic, path string, attempt int64, outcome, output string, class ParkClass, reason string,
	at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return parkNodeRun(ctx, queries, epic, path, attempt, outcome, output, class, reason, at)
	})
}

// parkNodeRun parks the running run at path of epic at attempt with outcome and output, and parks epic with reason as
// class, in the caller's write. A question class's park question names the run. A planner park's row has the run's path
// as its subject, so the park joins the chain of the run's earlier parks.
func parkNodeRun(
	ctx context.Context, queries *sqlcgen.Queries, epic, path string, attempt int64, outcome, output string,
	class ParkClass, reason string, at time.Time,
) error {
	parked, err := parkRunningRun(ctx, queries, epic, path, attempt, outcome, output)
	if err != nil || !parked {
		return err
	}
	question, err := parkEpicQuestion(ctx, queries, epic, class, path, reason, at)
	if err != nil || question == 0 {
		return err
	}
	return insertParkQuestionRun(ctx, queries, epic, question, path)
}

// insertParkQuestionRun stores that the park question with seq question of epic names the run at path, in the caller's
// write.
func insertParkQuestionRun(
	ctx context.Context, queries *sqlcgen.Queries, epic string, question int64, path string,
) error {
	if err := queries.InsertEpicParkQuestionRun(ctx, sqlcgen.InsertEpicParkQuestionRunParams{
		Epic: epic, Question: question, Path: path,
	}); err != nil {
		return fmt.Errorf("store the run of park question %d of epic %s: %w", question, epic, err)
	}
	return nil
}

// parkRunningRun parks the running run at path of epic at attempt with outcome and output, in the caller's write, and
// reports whether it parked one. A run at another attempt and a run that is not running are not parked.
func parkRunningRun(
	ctx context.Context, queries *sqlcgen.Queries, epic, path string, attempt int64, outcome, output string,
) (bool, error) {
	parked, err := queries.ParkEpicNodeRun(ctx, sqlcgen.ParkEpicNodeRunParams{
		Outcome: outcome, Output: capNodeOutput(output), Epic: epic, Path: path, Attempt: attempt,
	})
	if err != nil {
		return false, fmt.Errorf("park node run %s of epic %s: %w", path, epic, err)
	}
	return parked != 0, nil
}

// rerunParkedRun turns the parked run at path of epic running at its next attempt, in the caller's write, with its work
// cleared as retryParkedNode clears it. It reports whether it reran a run: a run that is not parked, and a loop, which
// RetryEpic grants a round instead, change nothing.
func rerunParkedRun(ctx context.Context, queries *sqlcgen.Queries, epic, path string) (bool, error) {
	rerun, err := queries.RetryEpicNodeRun(ctx, sqlcgen.RetryEpicNodeRunParams{Epic: epic, Path: path})
	if err != nil {
		return false, fmt.Errorf("rerun node run %s of epic %s: %w", path, epic, err)
	}
	return rerun != 0, nil
}

// EndNodesWaking ends each running node run of epic at the path of ends with its outcome and output, and adds trigger
// pending, in one write. A trigger whose id is stored in any state is not added, so a repeat changes nothing.
func (s *Store) EndNodesWaking(
	ctx context.Context,
	epic string,
	ends []NodeEnd,
	trigger NodeTrigger,
	at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := endNodeRuns(ctx, queries, epic, ends, at); err != nil {
			return err
		}
		return insertTriggerOnce(ctx, queries, epic, trigger.ID, trigger.Cause, at)
	})
}

// integrateKind is the kind of an integrate node, whose node runs batch accepted tasks onto the candidate, and
// nodeFailedOutcome and nodePassedOutcome are the outcomes of a node run that ended failed and passed.
const (
	integrateKind     = "integrate"
	nodeFailedOutcome = "failed"
	nodePassedOutcome = "passed"
)

// RetryNode reruns node of epic under its next attempt and unparks epic, in one write. node names either a run, by the
// path a park reason or a failed node's trigger gives it, or a node, by its id. A parked run whose path is node turns
// running on its own. Otherwise each parked run of node turns running with its outcome, output, revision, refs, refs
// checked, result and end cleared. When node has no parked run and its latest integrate run ended failed, that run
// turns running with its outcome, output, refs checked and end cleared, keeping its revision and result, so its work
// decides again on the same candidate. An integrate run named by its path is that run: it is rerun when it is its
// node's latest and ended failed, and an earlier one is refused, naming the latest. The latest integrate run is the one
// in the newest settle walk of the plan (latestIntegrateRun). A running latest integrate run whose failed Done gate has
// no triage recorded, as when that gate's triage never started, gets the triage recorded as a change, naming the retry,
// in the same write, so the flow fails the run and a later retry reruns it (recordRetriedTriage). The park ends as
// RetryEpic ends it, and each open park question of epic is answered retry. A node with nothing to rerun is a
// RefusalError, which changes nothing. So is the release node, which only ReleaseEpic resumes: retried here, it would
// run while the phase stays stopped and wait for good. The write appends one retry action made by maker at at.
func (s *Store) RetryNode(ctx context.Context, epic, node string, maker Maker, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := rerunNodeIn(ctx, queries, epic, node, retryOf{by: retrierOf(maker), at: at}); err != nil {
			return err
		}
		_, err := appendEpicAction(ctx, queries, epic, ActionRetry, maker, "", "", at)
		return err
	})
}

// retryOf is who retries a node, as the reason of a triage the retry records names it, and when the retry is made.
type retryOf struct {
	by string
	at time.Time
}

// retrierOf names the maker of a RetryNode in the reason of a triage it records: the owner's retry, or another maker's.
func retrierOf(maker Maker) string {
	if maker.By == MakerOwner {
		return "the owner's retry"
	}
	return "a retry by " + maker.By
}

// rerunNodeIn reruns node of epic in the caller's write, as RetryNode does. The parked run whose path is node is rerun
// alone when there is one. An integrate run whose path is node is rerun when it is its node's latest failed run, or has
// its failed gate's triage recorded when it is running (retryFailedIntegrate). Otherwise node is a node id, and its
// parked runs, or its latest integrate run, are rerun. retry names who retries and when.
func rerunNodeIn(ctx context.Context, queries *sqlcgen.Queries, epic, node string, retry retryOf) error {
	runs, err := readNodeRuns(ctx, queries, epic)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.Kind == releaseKind && (run.Node == node || run.Path == node) {
			return RefusalError(fmt.Sprintf(
				"node %s of epic %s is the release; resume it with orrery change release %s", node, epic, epic))
		}
	}
	rerun, err := rerunParkedRun(ctx, queries, epic, node)
	if err != nil {
		return err
	}
	if rerun {
		return unparkRetried(ctx, queries, epic)
	}
	if i := slices.IndexFunc(runs, func(run NodeRun) bool {
		return run.Path == node && run.Kind == integrateKind
	}); i >= 0 {
		return retryFailedIntegrate(ctx, queries, epic, runs[i].Node, runs[i].Path, runs, retry)
	}
	parked, err := retryParkedNode(ctx, queries, epic, node)
	if err != nil || parked {
		return err
	}
	return retryFailedIntegrate(ctx, queries, epic, node, "", runs, retry)
}

// retryNode turns the parked run of node in epic running at its next attempt, answers each open park question of epic
// retry and unparks epic, in the caller's write, as RetryNode does. A node with no parked run is a RefusalError.
func retryNode(ctx context.Context, queries *sqlcgen.Queries, epic, node string) error {
	parked, err := retryParkedNode(ctx, queries, epic, node)
	if err != nil {
		return err
	}
	if !parked {
		return notParkedRefusal(ctx, queries, epic, node)
	}
	return nil
}

// retryParkedNode turns each parked run of node in epic running at its next attempt and unparks epic, in the caller's
// write. It reports false, and changes nothing, when no run of node is parked.
func retryParkedNode(ctx context.Context, queries *sqlcgen.Queries, epic, node string) (bool, error) {
	retried, err := queries.RetryEpicNode(ctx, sqlcgen.RetryEpicNodeParams{Epic: epic, Node: node})
	if err != nil {
		return false, fmt.Errorf("retry node %s of epic %s: %w", node, epic, err)
	}
	if retried == 0 {
		return false, nil
	}
	return true, unparkRetried(ctx, queries, epic)
}

// retryFailedIntegrate reruns the latest integrate run of node in epic when it ended failed, and unparks epic, in the
// caller's write. The latest run when it is running has the triage of its failed Done gate recorded when that triage
// never started (recordRetriedTriage). Any other run of node is a RefusalError, so an integrate run that passed, or an
// earlier failed run that a later run of node superseded, changes nothing. path, when not empty, is the run the caller
// named: a latest run at another path refuses it, naming the latest, since the named run was superseded.
func retryFailedIntegrate(
	ctx context.Context, queries *sqlcgen.Queries, epic, node, path string, runs []NodeRun, retry retryOf,
) error {
	stored, err := queries.ListEpicIntegrateRunPaths(
		ctx,
		sqlcgen.ListEpicIntegrateRunPathsParams{Epic: epic, Node: node},
	)
	if err != nil {
		return fmt.Errorf("list integrate runs of node %s of epic %s: %w", node, epic, err)
	}
	run, ok := latestIntegrateRun(runs, stored)
	if ok && path != "" && run.Path != path {
		return RefusalError(fmt.Sprintf(
			"integrate run %s of epic %s is superseded by %s of its node %s", path, epic, run.Path, node))
	}
	named := node
	if path != "" {
		named = path
	}
	if ok && run.State == NodeRunning {
		return recordRetriedTriage(ctx, queries, epic, run, named, retry)
	}
	if !ok || run.State != NodeEnded || run.Outcome != nodeFailedOutcome {
		return notParkedRefusal(ctx, queries, epic, named)
	}
	rerun, err := queries.RetryFailedEpicIntegrateRun(ctx, sqlcgen.RetryFailedEpicIntegrateRunParams{
		Epic: epic, Path: run.Path,
	})
	if err != nil {
		return fmt.Errorf("retry integrate run %s of epic %s: %w", run.Path, epic, err)
	}
	if rerun == 0 {
		return notParkedRefusal(ctx, queries, epic, named)
	}
	return unparkRetried(ctx, queries, epic)
}

// recordRetriedTriage records, in the caller's write, the triage of the failed Done gate that the running integrate run
// run waits on, as a change naming retry, and unparks epic. The triage is the one the flow would have started for the
// check: its step is the first try of the triage. The flow then fails the run, since the check's triage is a change. A
// run with no such check (untriagedGateCheck) is refused as notParkedRefusal refuses it, naming named.
func recordRetriedTriage(
	ctx context.Context, queries *sqlcgen.Queries, epic string, run NodeRun, named string, retry retryOf,
) error {
	check, work, found, err := untriagedGateCheck(ctx, queries, epic, run)
	if err != nil {
		return err
	}
	if !found {
		return notParkedRefusal(ctx, queries, epic, named)
	}
	return storeTriageAndUnpark(ctx, queries, epic, GateTriage{
		Check: check.ID, Path: run.Path, Step: NodeWorkID(run.ID, run.Attempt, "triage "+work),
		Verdict: triageChange,
		Reason: fmt.Sprintf(
			"%s of node %s reran the run before the triage of its failed Done gate %s started, so the failure is "+
				"recorded a change and the run fails", retry.by, run.Node, check.Gate),
	}, retry.at)
}

// storeTriageAndUnpark records triage of epic at the second at, and unparks epic, in the caller's write.
func storeTriageAndUnpark(
	ctx context.Context, queries *sqlcgen.Queries, epic string, triage GateTriage, at time.Time,
) error {
	if err := insertGateTriage(ctx, queries, epic, triage, at); err != nil {
		return err
	}
	return unparkRetried(ctx, queries, epic)
}

// untriagedGateCheck returns the check of run that its Done gates wait on for a triage that is not recorded: in the
// order of the epic's Done gates, the first whose last check at run's attempt ended failed with no triage of it stored.
// It returns that check, the work its id derives from, and whether there is one.
func untriagedGateCheck(
	ctx context.Context, queries *sqlcgen.Queries, epic string, run NodeRun,
) (NodeCheck, string, bool, error) {
	gates, err := queries.ListEpicDoneGates(ctx, epic)
	if err != nil {
		return NodeCheck{}, "", false, fmt.Errorf("list done gates of epic %s: %w", epic, err)
	}
	checks, err := readNodeChecks(ctx, queries, epic)
	if err != nil {
		return NodeCheck{}, "", false, err
	}
	triages, err := readGateTriages(ctx, queries, epic)
	if err != nil {
		return NodeCheck{}, "", false, err
	}
	byID := make(map[string]NodeCheck, len(checks))
	for _, check := range checks {
		byID[check.ID] = check
	}
	triaged := make(map[string]bool, len(triages))
	for _, triage := range triages {
		triaged[triage.Check] = true
	}
	for n := 1; n <= len(gates); n++ {
		check, work, ok := lastDoneCheck(run, n, byID)
		failed := check.State == NodeEnded && check.NotRun == "" && (check.TimedOut || check.Exit != 0)
		if ok && failed && !triaged[check.ID] {
			return check, work, true, nil
		}
	}
	return NodeCheck{}, "", false, nil
}

// lastDoneCheck returns the last check stored among checks, by id, for Done gate n of epic, counted from 1, at run's
// attempt, with the work its id derives from, and whether one is stored. The work follows kinds' donePart and runWork:
// the first run of the gate's part, then each rerun the walk over the gate's reruns reaches, each adding " rerun".
func lastDoneCheck(run NodeRun, n int, checks map[string]NodeCheck) (NodeCheck, string, bool) {
	var last NodeCheck
	var work string
	found := false
	for part := fmt.Sprintf("done %d", n); ; part += " rerun" {
		check, stored := checks[NodeWorkID(run.ID, run.Attempt, part)]
		if !stored {
			return last, work, found
		}
		last, work, found = check, part, true
	}
}

// latestIntegrateRun returns the run among runs that sits in the newest settle or late walk, and whether there is one.
// stored is the paths of the node's integrate runs in the order the store wrote them, which is the order they started,
// since a run is written when it starts. A walk starts only once the walks before it have ended, so the newest is the
// run written last, whatever the seq of its walk: a late walk, which integrates a task that waited on others, starts
// after the settle walk it follows. A run that ended passed with no revision moved nothing, an empty batch, so it does
// not count: a failed run whose candidate never reached the branch stays the latest behind it. A running run does count.
func latestIntegrateRun(runs []NodeRun, stored []string) (NodeRun, bool) {
	for i := len(stored) - 1; i >= 0; i-- {
		if _, ok := settleSeq(stored[i]); !ok {
			continue
		}
		if j := slices.IndexFunc(runs, func(run NodeRun) bool { return run.Path == stored[i] }); j >= 0 &&
			!emptyPassedBatch(runs[j]) {
			return runs[j], true
		}
	}
	return NodeRun{}, false
}

// emptyPassedBatch reports whether run is an integrate run that ended passed with no revision, a batch that had nothing
// to integrate.
func emptyPassedBatch(run NodeRun) bool {
	return run.State == NodeEnded && run.Outcome == nodePassedOutcome && run.Revision == ""
}

// settleSeq returns the seq of the settle walk or late walk that holds the node run at path: the N of the S<N>, L<N> or
// L<N>g<G> segment just above the run's own node, the last the late walk of a task at reopen generation G. It returns
// false when path sits in no such walk.
func settleSeq(path string) (uint64, bool) {
	i := strings.LastIndex(path, "/")
	if i < 0 {
		return 0, false
	}
	parent := path[:i]
	segment := parent[strings.LastIndex(parent, "/")+1:]
	walk, found := strings.CutPrefix(segment, "S")
	if !found {
		walk, found = strings.CutPrefix(segment, "L")
		if late, generation, reopened := strings.Cut(walk, "g"); found && reopened {
			if _, err := strconv.ParseUint(generation, 10, 64); err != nil {
				return 0, false
			}
			walk = late
		}
	}
	if !found {
		return 0, false
	}
	seq, err := strconv.ParseUint(walk, 10, 64)
	return seq, err == nil
}

// unparkRetried answers each open park question of epic retry and unparks epic, in the caller's write.
func unparkRetried(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	if _, err := epicHead(ctx, queries, epic); err != nil {
		return err
	}
	err := closeParkQuestions(ctx, queries, epic)
	if err != nil {
		return err
	}
	highest, err := queries.MaxEpicTurnSeq(ctx, epic)
	if err != nil {
		return fmt.Errorf("read turn count of epic %s: %w", epic, err)
	}
	if err = queries.RetryEpic(ctx, sqlcgen.RetryEpicParams{Retried: highest, ID: epic}); err != nil {
		return fmt.Errorf("unpark epic %s: %w", epic, err)
	}
	return nil
}

// notParkedRefusal returns the refusal of a retry of node in epic that has no run to rerun, read in the caller's write.
// The refusal names what a retry can do instead (retryableRuns): the runs a retry by path reruns, and the parked loops
// a retry of the epic with no node grants one more round, or says there is nothing, so the caller picks one of those. A
// read that fails is returned as that error.
func notParkedRefusal(ctx context.Context, queries *sqlcgen.Queries, epic, node string) error {
	runs, err := readNodeRuns(ctx, queries, epic)
	if err != nil {
		return err
	}
	rerun, loops, err := retryableRuns(ctx, queries, epic, runs)
	if err != nil {
		return err
	}
	var instead []string
	if len(rerun) != 0 {
		instead = append(instead, "a retry of one of these paths reruns it: "+strings.Join(rerun, ", "))
	}
	if len(loops) != 0 {
		instead = append(instead, "a retry of the epic with no node grants one more round to the parked loop "+
			strings.Join(loops, ", "))
	}
	if len(instead) == 0 {
		return RefusalError(fmt.Sprintf("node %s of epic %s is not parked, and no run of the epic is parked or its "+
			"node's latest failed integrate run, so no retry reruns anything", node, epic))
	}
	return RefusalError(fmt.Sprintf("node %s of epic %s is not parked; %s", node, epic, strings.Join(instead, "; ")))
}

// RetryableRuns returns what a retry of epic can rerun, as the refusal of a retry with nothing to rerun names it
// (retryableRuns): each run a retry by its path reruns, as `<path> (parked)` or `<path> (failed integrate)`, and the path
// of each parked loop run a retry of the epic with no node grants a round.
func (s *Store) RetryableRuns(ctx context.Context, epic string) (rerun, loops []string, err error) {
	queries := sqlcgen.New(s.read)
	runs, err := readNodeRuns(ctx, queries, epic)
	if err != nil {
		return nil, nil, err
	}
	return retryableRuns(ctx, queries, epic, runs)
}

// retryableRuns returns what a retry of epic can rerun, from runs in the order they list them. rerun holds each run a
// retry by its path reruns: a parked run that is neither the release's, which only ReleaseEpic resumes, nor a loop's,
// as `<path> (parked)`, and the latest integrate run of each integrate node when it ended failed (latestIntegrateRun),
// as `<path> (failed integrate)`. loops holds the path of each parked loop run, which a retry of the epic with no node
// grants a round (grantParkedLoops).
func retryableRuns(
	ctx context.Context, queries *sqlcgen.Queries, epic string, runs []NodeRun,
) (rerun, loops []string, err error) {
	latest := make(map[string]string)
	for _, run := range runs {
		if run.Kind != integrateKind {
			continue
		}
		if _, read := latest[run.Node]; read {
			continue
		}
		stored, listErr := queries.ListEpicIntegrateRunPaths(
			ctx, sqlcgen.ListEpicIntegrateRunPathsParams{Epic: epic, Node: run.Node},
		)
		if listErr != nil {
			return nil, nil, fmt.Errorf("list integrate runs of node %s of epic %s: %w", run.Node, epic, listErr)
		}
		latest[run.Node] = ""
		if last, ok := latestIntegrateRun(runs, stored); ok && last.State == NodeEnded &&
			last.Outcome == nodeFailedOutcome {
			latest[run.Node] = last.Path
		}
	}
	for _, run := range runs {
		switch {
		case run.State == NodeParked && run.Kind == loopKind:
			loops = append(loops, run.Path)
		case run.State == NodeParked && run.Kind != releaseKind:
			rerun = append(rerun, run.Path+" (parked)")
		case run.Kind == integrateKind && latest[run.Node] == run.Path:
			rerun = append(rerun, run.Path+" (failed integrate)")
		}
	}
	return rerun, loops, nil
}

// capNodeOutput returns output cut to NodeOutputMax bytes, keeping its head, the lines before the stream it quotes, and
// its end (cutKeepingEnd), since the output of a run that failed ends with how it failed.
func capNodeOutput(output string) string {
	return cutKeepingEnd(displayText(output), NodeOutputMax)
}

// RebuildTask turns the build run at path of epic, which ended at attempt, running at its next attempt with its outcome,
// output, revision, refs, refs checked, result and end cleared, in one write, so its task builds again. A send_back that
// reopens a done task leaves its build run ended, and a plan starts no second run at a stored path. A run at another
// attempt, a run that is not ended and a run of another kind change nothing, so a repeat is a no-op.
func (s *Store) RebuildTask(ctx context.Context, epic, path string, attempt int64) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := queries.RebuildEpicTaskRun(ctx, sqlcgen.RebuildEpicTaskRunParams{
			Epic: epic, Path: path, Attempt: attempt,
		}); err != nil {
			return fmt.Errorf("rebuild node run %s of epic %s: %w", path, epic, err)
		}
		return nil
	})
}

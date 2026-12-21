package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// roleIntegrator is the role the release integrator runs under. A role file with no table for it runs the integrator
// under the release role (roles.GetOr).
const roleIntegrator = "integrator"

// integratorPart names the directory of a release run's integrator worktree: store.NodeWorkID of the run's id, its
// attempt and this part. The round of each generation of the attempt runs in that one directory, in a worktree added
// afresh.
const integratorPart = "integrator"

// integratorStepName is the step a release integrator's release run records.
const integratorStepName = "release integrator"

// OrdinaryIntegratorSchema asks the integrator to select gates. The controller
// must obtain an admitted result for each selection on the committed merge.
const OrdinaryIntegratorSchema = `{
  "title": "Release integrator return",
  "type": "object",
  "additionalProperties": false,
  "required": ["status"],
  "properties": {
    "status": {"type": "string", "enum": ["done", "blocked"]},
    "resolutions": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["path", "took", "kept"],
        "properties": {
          "path": {"type": "string"},
          "took": {"type": "string", "enum": ["both", "origin", "candidate", "regenerated"]},
          "kept": {
            "type": "string",
            "description": "What stayed from each side; when took is origin or candidate, why the other side loses nothing."
          }
        }
      }
    },
    "other_changes": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["path", "change"],
        "properties": {"path": {"type": "string"}, "change": {"type": "string"}}
      }
    },
    "gates": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["gate", "run", "reason"],
        "properties": {
          "gate": {"type": "string", "description": "The Done gate's name."},
          "run": {"type": "boolean", "description": "true to request an engine check on the committed merge, false to skip it."},
          "reason": {
            "type": "string",
            "description": "Why to request this gate or why a skip is safe, naming any covering gate."
          }
        }
      }
    },
    "reviews": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["reviewer", "stands", "reason"],
        "properties": {
          "reviewer": {"type": "string", "description": "A release reviewer Earlier reviews lists."},
          "stands": {"type": "boolean", "description": "true when its earlier verdict still stands for the merge you made."},
          "reason": {"type": "string", "description": "What in origin's change since that review bears on its verdict, or why nothing does."}
        }
      }
    },
    "unresolved": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["path", "candidate", "origin", "decision", "side"],
        "properties": {
          "path": {"type": "string"},
          "candidate": {"type": "string"},
          "origin": {"type": "string"},
          "decision": {"type": "string", "description": "The decision that would settle this path."},
          "side": {
            "type": "string",
            "enum": ["candidate", "merge"],
            "description": "candidate when the decision is a change to the epic's own candidate, made before the merge; merge when it is how to resolve the merge itself."
          }
        }
      }
    },
    "evidence": {"type": "string", "description": "On done, what inspection established and remaining risks. On blocked without unresolved paths, the blocker and evidence."}
  }
}`

// IntegratorSchema is the release integrator's return schema.
const IntegratorSchema = OrdinaryIntegratorSchema

// integratorReturn is the structured return of a release integrator, as the step stores it.
type integratorReturn struct {
	Status      string `json:"status"`
	Commit      string `json:"commit"`
	Resolutions []struct {
		Path string `json:"path"`
		Took string `json:"took"`
		Kept string `json:"kept"`
	} `json:"resolutions"`
	OtherChanges []integratorChange `json:"-"`
	legacy       bool
	Checks       []struct {
		Command string `json:"command"`
		Result  string `json:"result"`
	} `json:"checks"`
	Gates      []kinds.GateChoice     `json:"gates"`
	Reviews    []integratorReview     `json:"reviews"`
	Unresolved []integratorUnresolved `json:"unresolved"`
	Evidence   string                 `json:"evidence"`
}

// integratorReview is a release integrator's word on the earlier verdict of one release reviewer that its prompt lists:
// the reviewer, whether the verdict still stands for the merge the integrator made, and why.
type integratorReview struct {
	Reviewer string `json:"reviewer"`
	Stands   bool   `json:"stands"`
	Reason   string `json:"reason"`
}

// storedIntegratorReturn binds the choice to the controller's own receipt.
// Gate launch, recovery and publication all read the same binding.
func storedIntegratorReturn(row store.StepRow) (integratorReturn, error) {
	legacy := priorSchema(row.Schema, oldIntegratorSchema)
	if !legacy && row.Schema != OrdinaryIntegratorSchema {
		return integratorReturn{}, errors.New("unknown merge assignment")
	}
	ret, err := parseIntegratorReturn([]byte(row.Result))
	ret.legacy = legacy
	if !legacy && err == nil {
		if ret.Commit != "" || ret.Checks != nil {
			return ret, errors.New("unexpected commit or checks in merge answer")
		}
		if row.End == releaseDone {
			ret.Commit = checkedHead(row)
			if ret.Commit == "" || ret.Status != releaseDone {
				return ret, errors.New("missing checked HEAD for the completed merge")
			}
		}
	}
	return ret, err
}

func parseIntegratorReturn(raw []byte) (integratorReturn, error) {
	var ret integratorReturn
	if err := decodeMergeAnswer(raw, &ret, &ret.OtherChanges); err != nil {
		return ret, err
	}
	return ret, nil
}

// integratorChange is one change a release integrator made outside the conflicts: the path and what changed.
type integratorChange struct {
	Path   string `json:"path"`
	Change string `json:"change"`
}

// integratorUnresolved is one path a release integrator stopped on: what the candidate meant, what origin meant, the
// decision that would settle it, and its side: candidate when the decision is a change to the epic's own candidate, and
// merge when it is how to resolve the merge.
type integratorUnresolved struct {
	Path      string `json:"path"`
	Candidate string `json:"candidate"`
	Origin    string `json:"origin"`
	Decision  string `json:"decision"`
	Side      string `json:"side"`
}

// namesDecisions reports whether ret, a blocked return, names at least one unresolved path, on either side. Such a
// return sends the release back to planning with its decisions; a blocked return that names none stops it.
func namesDecisions(ret integratorReturn) bool {
	return len(ret.Unresolved) > 0
}

// integratorMerge is the merge a release integrator makes: the repository, the worktree the merge is in, the release
// tip, origin's commit and the paths git's merge of the two conflicts in, none for a clean merge. held is set when the
// tip already holds origin's commit, so the round makes no merge and its commit, on the tip alone, renumbers the tip's
// migrations. migrations is how its commit is checked for migration collisions, none when the project declares no
// migrations.
type integratorMerge struct {
	repo, worktree, tip, origin string
	conflicts                   []string
	held                        bool
	migrations                  migrationCheck
}

// releaseMerge returns the merge the release integrator of a release run whose prepare recorded result makes in
// worktree of repo. A result whose tip is not behind origin's commit holds it, so the merge is held. Its commit is
// checked against origin's commit for migration collisions in the directory the result names.
func releaseMerge(repo, worktree string, result kinds.ReleaseResult) integratorMerge {
	return integratorMerge{
		repo: repo, worktree: worktree, tip: result.Tip, origin: result.Origin, conflicts: result.Conflicts,
		held:       !result.Behind,
		migrations: migrationCheck{dir: result.Migrations, origin: result.Origin},
	}
}

// The limits of what the prompt of a release integrator lists: the commits of each side, the commits of each side that
// touched one conflicted path, and the paths each side changed.
const (
	integratorLogLimit    = 200
	integratorPathLimit   = 20
	integratorChangeLimit = 200
)

// integratorMarkers matches, as a git grep -E pattern, the conflict-marker lines no path the merge commit changes may
// hold: one that opens with seven < and a space, one of seven = alone, and one that opens with seven > and a space.
const integratorMarkers = "^(<<<<<<< |=======$|>>>>>>> )"

// grepNoMatch is the exit status of git grep when no line matches, which is an answer and not a failure.
const grepNoMatch = 1

// integratorDir returns the directory the release integrator worktree of run is under, which is named by the run's id
// and attempt under the release worktrees directory. A runner with no state directory has none, so it is an error.
func (r *Runner) integratorDir(run store.NodeRun) (string, error) {
	return r.releaseStepDir(store.NodeWorkID(run.ID, run.Attempt, integratorPart))
}

// removeIntegrator removes the release integrator worktree of run, whose Result names the merge it made. A Result that
// merges no origin commit ran no integrator, and a runner with no state directory added no worktree, so neither has one
// to remove.
func (r *Runner) removeIntegrator(ctx context.Context, epic store.ChangeRow, run store.NodeRun) error {
	if !mergesOrigin(run) || r.stateDir == "" {
		return nil
	}
	dir, err := r.integratorDir(run)
	if err != nil {
		return err
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return err
	}
	if err = build.RemoveWorktrees(ctx, host, epic.Repository, dir); err != nil {
		return fmt.Errorf("remove release integrator worktree of epic %s: %w", epic.ID, err)
	}
	return nil
}

// mergesOrigin reports whether run's Result records origin's commit, so the release integrator makes the candidate: the
// merge of that commit into the release tip, whether the merge conflicts or not, or the renumber of a tip that already
// holds it. A Result that does not decode records none: the release kind stops the run on it.
func mergesOrigin(run store.NodeRun) bool {
	result, err := kinds.ParseReleaseResult(run.Result)
	return err == nil && result.Origin != ""
}

// integratorFacts is what a round of the release integrator decides beyond its merge: the epic's Done gates as their
// checks resolve them, each of which its done return names once, and the earlier verdicts of the release reviewers it
// decides on (earlierReviews), none when every reviewer reviews the new candidate in full.
type integratorFacts struct {
	gates   []resolvedGate
	earlier []earlierReview
}

// integratorFactsOf returns the facts of the round of the release integrator of run, whose prepare recorded result,
// from the epic's rows flow: its Done gates resolved on the epic's host (resolveDoneGates) and the earlier verdicts the
// rows hold.
func (r *Runner) integratorFactsOf(
	ctx context.Context, epic store.ChangeRow, flow store.EpicFlow, run store.NodeRun, result kinds.ReleaseResult,
) integratorFacts {
	return integratorFacts{gates: r.resolveDoneGates(ctx, epic), earlier: earlierReviews(flow, run, result)}
}

// startIntegrator starts the round of the release integrator act names, as an unowned writing step in the run's
// integrator worktree. The worktree is added afresh at the release tip, and the merge of origin's commit is started
// there with merge.conflictStyle zdiff3, leaving any conflicts in place, unless the tip already holds that commit
// (startMerge). Its prompt carries the migration collisions the prepare recorded, the Done gates and the earlier
// verdicts of the release reviewers it decides on (integratorFactsOf). The step is labeled with the epic and the run's
// path, and carries the integrator's return check (integratorCheck), which holds it to the same facts. A role, rows,
// worktree, merge, prompt or return check that fails, or a start refused for good, records the round as failed at
// once, and the release stops at it on its next decision.
func (r *Runner) startIntegrator(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	position, err := strconv.ParseInt(act.Items[0], 10, 64)
	if err != nil {
		return releaseRefused(act)
	}
	id := act.IDs[0]
	result, err := kinds.ParseReleaseResult(act.Run.Result)
	if err != nil {
		return fmt.Errorf("read result of node %s: %w", act.Path, err)
	}
	dir, err := r.integratorDir(act.Run)
	if err != nil {
		return err
	}
	merge := releaseMerge(epic.Repository, filepath.Join(dir, releaseWorktree), result)
	fail := func(cause error) error { return r.failIntegrator(ctx, epic, act, position, merge, at, cause) }
	role, err := roles.GetOr(r.getenv, roleIntegrator, roleRelease)
	if err != nil {
		return fail(err)
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return fail(err)
	}
	flow, err := r.store.EpicFlow(ctx, epic.ID)
	if err != nil {
		return fail(fmt.Errorf("read epic %s: %w", epic.ID, err))
	}
	facts := r.integratorFactsOf(ctx, epic, flow, act.Run, result)
	if err = startMerge(ctx, host, merge, dir); err != nil {
		return fail(err)
	}
	prompt, err := r.integratorPrompt(ctx, host, epic, flow, merge, result, facts)
	if err != nil {
		return fail(err)
	}
	check, err := integratorCheck(ctx, host, merge, facts)
	if err != nil {
		return fail(err)
	}
	purpose := fmt.Sprintf("Merge main into %s's release candidate.", build.Slug(epic.ID))
	if merge.held {
		purpose = fmt.Sprintf("Renumber %s's migrations after main's.", build.Slug(epic.ID))
	}
	_, err = r.steps.Start(ctx, enginehost.StepStart{
		ID: id, Agent: role.Name, Prompt: prompt, Schema: OrdinaryIntegratorSchema, Workspace: merge.worktree,
		Revision: merge.tip, Unowned: true, DoneValue: releaseDone, Epic: epic.ID, Task: act.Path,
		ReturnCheck: check, Purpose: purpose, Role: "release-integrator",
	})
	if err == nil {
		return nil
	}
	if !refusedForGood(err) {
		return fmt.Errorf("start release integrator %s: %w", id, err)
	}
	return fail(err)
}

// failIntegrator records the round of the release integrator at position as a failed run of act's attempt, with the
// merge it makes (integratorReason) and the reason the round did not start.
func (r *Runner) failIntegrator(
	ctx context.Context, epic store.ChangeRow, act Action, position int64, merge integratorMerge, at time.Time,
	cause error,
) error {
	run := store.ReleaseRun{
		Part: store.ReleasePartIntegrator, Position: position, Attempt: act.Run.Attempt, Step: integratorStepName,
		Start:  merge.tip,
		Reason: integratorReason(merge) + "; the release integrator did not start: " + cause.Error(),
		At:     at,
	}
	if err := r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record release integrator of epic %s: %w", epic.ID, err)
	}
	return nil
}

// startMerge adds the worktree of merge afresh under dir, detached at the release tip, after removing any worktree an
// earlier start left there, and runs the merge of origin's commit in it with merge.conflictStyle zdiff3 and neither a
// fast-forward nor a commit. A clean merge stops before its commit, and a merge that conflicts leaves its conflicts in
// place: git's exit for a merge that conflicts is no error. A merge that is not in progress afterwards is an error. A
// held merge runs no merge: the tip already holds origin's commit, so the worktree is the tip alone.
func startMerge(ctx context.Context, host hostexec.Host, merge integratorMerge, dir string) error {
	if err := build.RemoveWorktrees(ctx, host, merge.repo, dir); err != nil {
		return fmt.Errorf("remove the worktree an earlier start left: %w", err)
	}
	if err := build.AddWorktree(ctx, host, merge.repo, merge.worktree, merge.tip); err != nil {
		return fmt.Errorf("add the release integrator worktree: %w", err)
	}
	if merge.held {
		return nil
	}
	_, err := gitOutput(
		ctx,
		host,
		merge.worktree,
		"-c",
		// A shared rerere cache can rewrite and stage conflicts before the integrator sees them.
		"rerere.enabled=false",
		"-c",
		"merge.conflictStyle=zdiff3",
		"merge",
		"--no-ff",
		"--no-commit",
		merge.origin,
	)
	var gitErr *hostexec.GitError
	if err != nil && (!errors.As(err, &gitErr) || gitErr.ExitCode != mergeConflict) {
		return err
	}
	if _, err = gitOutput(ctx, host, merge.worktree, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); err != nil {
		return fmt.Errorf("the merge of origin's commit %s is not in progress in %s: %w", merge.origin, merge.worktree,
			err)
	}
	return nil
}

// pinIntegrator pins head, the commit of the release integrator's merge, under run's release ref on the epic's host.
func (r *Runner) pinIntegrator(ctx context.Context, epic store.ChangeRow, run store.NodeRun, head string) error {
	host, err := r.hostOf(epic)
	if err != nil {
		return fmt.Errorf("pin release integrator merge: %w", err)
	}
	if err = build.Pin(ctx, host, epic.Repository, runPin(epic, run), head); err != nil {
		return fmt.Errorf("pin release integrator merge: %w", err)
	}
	return nil
}

// recordIntegrator records the round of the release integrator act names once its step's end is stored. The round
// passes only when the step ended done and passIntegrator passes it. A round that does not pass is recorded failed: a
// blocked return with its report (blockedReason), and any other end with the merge (integratorReason) and how the step
// ended. A failed round records the requested gates without claiming they ran. A blocked return that names at
// least one unresolved path, on either side (namesDecisions), asks for a replan, which the store records with the round
// (store.Store.RecordIntegratorRound), and so are the reviews a passed round settles, in the same write.
func (r *Runner) recordIntegrator(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	position, err := strconv.ParseInt(act.Items[1], 10, 64)
	if err != nil {
		return releaseRefused(act)
	}
	flow, err := r.store.EpicFlow(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("read epic %s: %w", epic.ID, err)
	}
	result, err := kinds.ParseReleaseResult(act.Run.Result)
	if err != nil {
		return fmt.Errorf("read result of node %s: %w", act.Path, err)
	}
	if result.Shipment != "" {
		return r.checkShipment(ctx, flow, act.Run, result, position, at)
	}
	return r.recordMergeRound(ctx, epic, flow, act, result, position, at)
}

func (r *Runner) recordMergeRound(
	ctx context.Context, epic store.ChangeRow, flow store.EpicFlow, act Action, result kinds.ReleaseResult,
	position int64, at time.Time,
) error {
	row, err := stepIn(flow, act.IDs[0])
	if err != nil {
		return err
	}
	merge := releaseMerge(epic.Repository, row.Workspace, result)
	ret, decodeErr := storedIntegratorReturn(row)
	run := store.ReleaseRun{
		Part: store.ReleasePartIntegrator, Position: position, Attempt: act.Run.Attempt, Step: integratorStepName,
		Start: merge.tip, End: row.End, Evidence: ret.Evidence, At: at,
	}
	assignmentMatches := r.matchesIntegrator(flow, act, row, merge.tip)
	if !ret.legacy && decodeErr == nil {
		decodeErr = storedMergeShape(row, ret, merge.conflicts)
	}
	replan := false
	var reviews []store.ReleaseRun
	switch {
	case !assignmentMatches:
		run.Reason = "Release stopped because the stored merge assignment changed. The merge has no verified checks."
	case row.End == releaseDone && decodeErr == nil:
		facts := r.integratorFactsOf(ctx, epic, flow, act.Run, result)
		if run, reviews, err = r.passIntegrator(ctx, flow, act, merge, ret, facts, run); err != nil {
			return err
		}
	case row.End == stepReturned && ret.Status == releaseBlocked && decodeErr == nil:
		run.Reason = blockedReason(merge, ret)
		replan = namesDecisions(ret)
	case decodeErr != nil && (row.End == releaseDone || row.End == stepReturned):
		run.Reason = integratorReason(merge) + "; " + decodeErr.Error()
	default:
		run.Reason = integratorReason(merge) + "; " + releaseEndReason("release integrator", row)
	}
	if !run.Passed {
		run.Reason = withLines(run.Reason, failedAssignmentLines(assignmentMatches, decodeErr, ret))
	}
	return r.saveIntegratorRound(ctx, epic.ID, run, replan, reviews)
}

func (r *Runner) matchesIntegrator(flow store.EpicFlow, act Action, row store.StepRow, tip string) bool {
	if row.Revision != tip || row.Epic != flow.Epic.ID || row.Task != act.Path || row.ReadOnly ||
		row.ID != kinds.IntegratorStepID(act.Run, flow.Releases) {
		return false
	}
	if priorSchema(row.Schema, oldIntegratorSchema) {
		return true
	}
	dir, err := r.integratorDir(act.Run)
	return err == nil && row.Schema == OrdinaryIntegratorSchema && row.Workspace == filepath.Join(dir, releaseWorktree)
}

func storedMergeShape(row store.StepRow, ret integratorReturn, conflicts []string) error {
	if row.Status != ret.Status || (row.End == stepReturned) != (ret.Status == releaseBlocked) {
		return errors.New("stored end and merge status disagree")
	}
	if failures := integratorShape(ret, conflicts); len(failures) > 0 {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

// Only an intact return for this assignment can explain a failed merge's gate choices.
func failedAssignmentLines(matches bool, decodeErr error, ret integratorReturn) []string {
	if !matches || decodeErr != nil {
		return nil
	}
	return givenGateLines(ret)
}

func (r *Runner) saveIntegratorRound(
	ctx context.Context,
	change string,
	run store.ReleaseRun,
	replan bool,
	reviews []store.ReleaseRun,
) error {
	if err := r.store.RecordIntegratorRound(ctx, change, run, replan, reviews); err != nil {
		return fmt.Errorf("record release integrator of epic %s: %w", change, err)
	}
	return nil
}

// passIntegrator settles run, the round of the release integrator act names, whose step ended done with ret, for the
// merge it made with facts, and returns it with the reviews its write stores. The round passes only when its gate
// choice holds code's floors again (kinds.GateChoiceFailures) and its commit passes the engine's checks again
// (integratorFailures), as the return check held them; a round that does not is returned failed with the merge and the
// lines it failed on. A passing commit is pinned under the run's release ref and recorded as the round's head. Its
// reason records the round's choice: each Done gate, in Done gate order, as run or skipped with its reason and the floor
// that held it (kinds.SettleGates, kinds.VerificationLines), then what the round settled for each release reviewer whose
// earlier verdict its prompt listed (settleReviews).
func (r *Runner) passIntegrator(
	ctx context.Context, flow store.EpicFlow, act Action, merge integratorMerge, ret integratorReturn,
	facts integratorFacts, run store.ReleaseRun,
) (store.ReleaseRun, []store.ReleaseRun, error) {
	epic := flow.Epic
	done := doneGatesOf(facts.gates)
	if refused := kinds.GateChoiceFailures(done, ret.Gates); len(refused) > 0 {
		run.Reason = integratorReason(merge) + "; the release integrator's gate choice was refused: " +
			strings.Join(refused, "; ")
		return run, nil, nil
	}
	if !ret.legacy {
		if refused := reviewChoiceFailures(ret, reviewerNames(facts.earlier), false); len(refused) > 0 {
			run.Reason = integratorReason(merge) + "; " + strings.Join(refused, "; ")
			return run, nil, nil
		}
	}
	head, failures, err := r.integratorCommitOf(ctx, epic, merge, ret)
	if err != nil {
		return run, nil, err
	}
	if len(failures) > 0 {
		run.Reason = integratorReason(merge) + "; the release integrator's commit was refused: " +
			strings.Join(failures, "; ")
		return run, nil, nil
	}
	reason, checkErr := r.checkMerge(ctx, flow, act.Run, head, facts.gates)
	if checkErr != nil || reason != "" {
		run.Reason = reason
		return run, nil, checkErr
	}
	if pinErr := r.pinIntegrator(ctx, epic, act.Run, head); pinErr != nil {
		return run, nil, pinErr
	}
	reviews, lines, err := r.settleReviews(ctx, epic, act.Run, merge, ret, facts.earlier, head, run.At)
	if err != nil {
		return run, nil, err
	}
	settled, _ := kinds.SettleGates(done, ret.Gates)
	chosen := kinds.VerificationLines(kinds.Verification{Step: act.IDs[0], Gates: settled})
	run.Head, run.Commits, run.Passed = head, []string{head}, true
	run.Reason = strings.Join(slices.Concat(chosen, lines), "\n")
	return run, reviews, nil
}

// A blocked or refused return can explain a selection but cannot attest execution.
func givenGateLines(ret integratorReturn) []string {
	lines := make([]string, 0, len(ret.Gates))
	for _, choice := range ret.Gates {
		action := "skipped"
		if choice.Run {
			action = "requested"
		}
		lines = append(lines, fmt.Sprintf("verification %s Done gate %s: %s", action, choice.Gate, choice.Reason))
	}
	return lines
}

// withLines returns reason followed by lines, each on a line of its own, or reason alone when there are none.
func withLines(reason string, lines []string) string {
	if len(lines) == 0 {
		return reason
	}
	return reason + "\n" + strings.Join(lines, "\n")
}

// integratorReason is the merge a round of the release integrator of merge makes, as the reason of a round that did not
// pass opens with it: the merge of origin's commit into the release tip, with the paths it conflicts in when git's
// merge of the two conflicts (conflictMessage). A clean merge is not named as conflicting, and a held one is named as
// the renumber of the tip's migrations.
func integratorReason(merge integratorMerge) string {
	if merge.held {
		return fmt.Sprintf("renumber of the migrations of release tip %s after origin's commit %s", merge.tip,
			merge.origin)
	}
	if len(merge.conflicts) == 0 {
		return fmt.Sprintf("merge of origin's commit %s into %s", merge.origin, merge.tip)
	}
	return conflictMessage(merge.tip, merge.origin, merge.conflicts)
}

// stepReturned is the end of a step that returned a status other than its done value, and releaseBlocked the status
// a release integrator that stopped returns.
const (
	stepReturned   = "returned"
	releaseBlocked = "blocked"
)

// integratorCommitOf is integratorCommit on the host the epic lives on.
func (r *Runner) integratorCommitOf(
	ctx context.Context, epic store.ChangeRow, merge integratorMerge, ret integratorReturn,
) (string, []string, error) {
	host, err := r.hostOf(epic)
	if err != nil {
		return "", nil, fmt.Errorf("check the release integrator's commit: %w", err)
	}
	return integratorCommit(ctx, host, merge, ret)
}

// integratorCommit resolves the checked commit of ret in the worktree of merge on host, and runs the engine's
// checks on it again before it is pinned. It returns the commit and each check it fails.
func integratorCommit(
	ctx context.Context, host hostexec.Host, merge integratorMerge, ret integratorReturn,
) (string, []string, error) {
	tree, err := mergeTreeOf(ctx, host, merge)
	if err != nil {
		return "", nil, err
	}
	failures := integratorFailures(ctx, host, merge, tree, ret)
	if len(failures) > 0 {
		return "", failures, nil
	}
	if !ret.legacy {
		if why := checkoutFailure(ctx, host, merge.worktree, ret.Commit); why != "" {
			return "", []string{"head: " + why}, nil
		}
	}
	return ret.Commit, nil, nil
}

// mergeTreeOf returns the tree git's merge of origin's commit into the release tip writes on host, with the conflicted
// paths holding their conflict markers.
func mergeTreeOf(ctx context.Context, host hostexec.Host, merge integratorMerge) (string, error) {
	out, _, err := mergeTree(ctx, host, merge.repo, merge.tip, merge.origin)
	if err != nil {
		return "", err
	}
	tree, _ := mergedTree(out)
	return tree, nil
}

// integratorCheck returns the return check of a release integrator step on host that finishes merge with facts. Each
// return is checked for its shape (integratorShape), a done return's gate choice and reviews against facts
// (integratorChoiceShape), and a done return's commit by integratorFailures. Each failure is one line, which the step
// loop sends back to the integrator, so a round that ends done holds a complete choice within code's floors. The tree
// git's own merge writes is computed once, here.
func integratorCheck(
	ctx context.Context, host hostexec.Host, merge integratorMerge, facts integratorFacts,
) (func(context.Context, json.RawMessage) []string, error) {
	return releaseMergeCheck(ctx, host, merge, facts, false)
}

func releaseMergeCheck(
	ctx context.Context, host hostexec.Host, merge integratorMerge, facts integratorFacts, legacy bool,
) (func(context.Context, json.RawMessage) []string, error) {
	tree, err := mergeTreeOf(ctx, host, merge)
	if err != nil {
		return nil, err
	}
	gates, listed := doneGatesOf(facts.gates), reviewerNames(facts.earlier)
	return func(ctx context.Context, value json.RawMessage) []string {
		ret, decodeErr := parseIntegratorReturn(value)
		if decodeErr != nil {
			return []string{"release integrator return: " + decodeErr.Error()}
		}
		ret.legacy = legacy
		if !legacy && (ret.Commit != "" || ret.Checks != nil) {
			return []string{"omit commit and checks, the controller records both"}
		}
		if !legacy && ret.Status == releaseDone {
			head, headErr := mergeHead(ctx, host, merge.worktree)
			if headErr != nil {
				return []string{"head: " + headErr.Error()}
			}
			ret.Commit = head
		}
		failures := integratorShape(ret, merge.conflicts)
		if ret.Status != releaseDone {
			return failures
		}
		failures = append(failures, integratorChoiceShape(ret, gates, listed)...)
		return append(failures, integratorFailures(ctx, host, merge, tree, ret)...)
	}, nil
}

// integratorChoiceShape returns the lines on which the choice of ret, a done return, fails code's floors. Its Done gate
// choice holds kinds.GateChoiceFailures: every Done gate of gates named once with a reason, an always gate run, an
// unknown gate refused, and no gate that does not resolve. Its reviews give exactly one entry, with a reason, for each
// release reviewer of listed, the reviewers whose earlier verdicts the prompt lists, and none for any other reviewer,
// so a prompt that lists none takes none.
func integratorChoiceShape(ret integratorReturn, gates []kinds.DoneGate, listed []string) []string {
	return append(kinds.GateChoiceFailures(gates, ret.Gates), reviewChoiceFailures(ret, listed, true)...)
}

// A live offer requires a decision for every earlier review. A missing
// stored decision never carries a verdict forward. settleReviews reruns it.
func reviewChoiceFailures(ret integratorReturn, listed []string, requireAll bool) []string {
	var failures []string
	counts := make(map[string]int, len(ret.Reviews))
	for _, review := range ret.Reviews {
		if !slices.Contains(listed, review.Reviewer) {
			failures = append(failures, fmt.Sprintf(
				"reviews: Earlier reviews lists no verdict of %s, so reviews has no entry for it", review.Reviewer))
			continue
		}
		counts[review.Reviewer]++
	}
	for _, name := range listed {
		i := slices.IndexFunc(ret.Reviews, func(review integratorReview) bool { return review.Reviewer == name })
		switch {
		case i < 0 && !requireAll:
			continue
		case i < 0:
			failures = append(failures, fmt.Sprintf(
				"reviews: release reviewer %s is not named; say whether its earlier verdict stands for the merge, "+
					"and why", name))
		case counts[name] > 1:
			failures = append(failures, fmt.Sprintf("reviews: release reviewer %s is named %d times; name it once",
				name, counts[name]))
		case strings.TrimSpace(ret.Reviews[i].Reason) == "":
			failures = append(failures, fmt.Sprintf(
				"reviews: release reviewer %s gives no reason; say what in origin's change since the candidate it "+
					"reviewed bears on its verdict, or why nothing does", name))
		}
	}
	return failures
}

// An interaction may need a candidate change even on a clean merge.
// Unresolved decisions therefore need not be Git conflict paths.
func blockedFailures(ret integratorReturn) []string {
	var failures []string
	if ret.Commit != "" {
		failures = append(failures, "commit: a blocked return names no commit")
	}
	if len(ret.Unresolved) == 0 && strings.TrimSpace(ret.Evidence) == "" {
		failures = append(failures, "unresolved: a blocked return names each path it stopped on, or gives evidence")
	}
	if ret.legacy {
		return failures
	}
	if ret.Resolutions != nil || ret.OtherChanges != nil || ret.Gates != nil || ret.Reviews != nil ||
		ret.Checks != nil {
		failures = append(failures, "blocked: omit resolutions, other_changes, gates, reviews and checks")
	}
	return append(failures, unresolvedFailures(ret.Unresolved)...)
}

func unresolvedFailures(unresolved []integratorUnresolved) []string {
	var failures []string
	seen := make(map[string]bool)
	for _, u := range unresolved {
		if seen[u.Path] || strings.TrimSpace(u.Path) == "" || strings.TrimSpace(u.Candidate) == "" ||
			strings.TrimSpace(u.Origin) == "" || strings.TrimSpace(u.Decision) == "" ||
			(u.Side != "merge" && u.Side != "candidate") {
			failures = append(failures, "unresolved: give each path once with both intents, decision and side")
		}
		seen[u.Path] = true
	}
	return failures
}

func integratorShape(ret integratorReturn, conflicts []string) []string {
	if ret.Status == releaseBlocked {
		return blockedFailures(ret)
	}
	if ret.Status != releaseDone {
		return []string{"status: return done or blocked"}
	}
	var failures []string
	if ret.legacy && strings.TrimSpace(ret.Commit) == "" {
		failures = append(failures, "commit: a done return names the full id of the merge commit")
	}
	failures = append(failures, resolutionFailures(ret, conflicts)...)
	if ret.legacy && len(ret.Checks) == 0 {
		failures = append(failures, "checks: a done return lists each command it ran to verify the merged tree")
	}
	if len(ret.Unresolved) > 0 || (!ret.legacy && ret.Unresolved != nil) {
		failures = append(failures, "unresolved: omit this field on done")
	}
	if strings.TrimSpace(ret.Evidence) == "" {
		failures = append(failures, "evidence: a done return gives an account of the merge")
	}
	return failures
}

func resolutionFailures(ret integratorReturn, conflicts []string) []string {
	var failures []string
	counts := make(map[string]int, len(ret.Resolutions))
	for _, resolution := range ret.Resolutions {
		counts[resolution.Path]++
		if !ret.legacy && strings.TrimSpace(resolution.Kept) == "" {
			failures = append(failures, "resolutions: explain what each side kept for "+resolution.Path)
		}
	}
	for _, path := range conflicts {
		switch counts[path] {
		case 0:
			failures = append(failures, fmt.Sprintf("resolutions: conflicted path %s has no resolution", path))
		case 1:
		default:
			failures = append(failures, fmt.Sprintf("resolutions: conflicted path %s has %d resolutions, want one",
				path, counts[path]))
		}
	}
	for _, resolution := range ret.Resolutions {
		if !slices.Contains(conflicts, resolution.Path) {
			failures = append(failures, fmt.Sprintf(
				"resolutions: %s is not a conflicted path; list a change outside the conflicts in other_changes",
				resolution.Path))
		}
	}
	return failures
}

// integratorFailures returns the lines on which the commit bound to ret fails the engine's checks, in the
// worktree of merge on host, against tree, the tree git's own merge writes. HEAD is the commit. The commit's parents are
// exactly the release tip and then origin's commit, or the tip alone for a held merge, so it is one commit on the tip
// and the only one. git ls-files -u lists no path. No path the commit changes from either parent holds a conflict-marker
// line. Every path where the commit differs from tree is a conflicted path or is listed in other_changes. No new
// migration of the commit has a version origin's main uses for another file, when merge checks its migrations. A check
// git cannot make fails with git's error.
func integratorFailures(
	ctx context.Context, host hostexec.Host, merge integratorMerge, tree string, ret integratorReturn,
) []string {
	commit, err := gitOutput(
		ctx,
		host,
		merge.worktree,
		"rev-parse",
		"--verify",
		"--end-of-options",
		ret.Commit+"^{commit}",
	)
	if err != nil {
		return []string{fmt.Sprintf("commit: %q does not name a commit: %v", ret.Commit, err)}
	}
	commit = strings.TrimSpace(commit)
	if ret.Commit != commit {
		return []string{fmt.Sprintf("commit: return the full commit ID %s", commit)}
	}
	var failures []string
	head, err := gitOutput(ctx, host, merge.worktree, "rev-parse", "--verify", "HEAD^{commit}")
	switch {
	case err != nil:
		failures = append(failures, fmt.Sprintf("head: HEAD cannot be read: %v", err))
	case strings.TrimSpace(head) != commit:
		failures = append(failures, fmt.Sprintf("head: HEAD is %s, not the commit %s", strings.TrimSpace(head), commit))
	}
	for _, check := range []func(
		context.Context, hostexec.Host, integratorMerge, string, string, integratorReturn,
	) string{
		parentsFailure, unmergedFailure, markerFailure, unlistedFailure, migrationFailure,
	} {
		if failure := check(ctx, host, merge, commit, tree, ret); failure != "" {
			failures = append(failures, failure)
		}
	}
	return failures
}

// parentsFailure names a commit whose parents are not exactly the release tip and then origin's commit, or, for a held
// merge, not the release tip alone.
func parentsFailure(
	ctx context.Context, host hostexec.Host, merge integratorMerge, commit, _ string, _ integratorReturn,
) string {
	out, err := gitOutput(ctx, host, merge.worktree, "rev-list", "--parents", "-n", "1", commit)
	if err != nil {
		return fmt.Sprintf("parents: %v", err)
	}
	parents := strings.Fields(out)[1:]
	if merge.held {
		if slices.Equal(parents, []string{merge.tip}) {
			return ""
		}
		return fmt.Sprintf(
			"parents: commit %s has parents [%s], want exactly the release tip %s, which already holds origin's "+
				"commit %s, in one commit and no other", commit, strings.Join(parents, " "), merge.tip, merge.origin)
	}
	if slices.Equal(parents, []string{merge.tip, merge.origin}) {
		return ""
	}
	return fmt.Sprintf(
		"parents: commit %s has parents [%s], want exactly the release tip %s and then origin's commit %s, in one "+
			"commit and no other", commit, strings.Join(parents, " "), merge.tip, merge.origin)
}

// unmergedFailure names the paths git ls-files -u lists in the worktree.
func unmergedFailure(
	ctx context.Context, host hostexec.Host, merge integratorMerge, _, _ string, _ integratorReturn,
) string {
	paths, err := unmergedPaths(ctx, host, merge.worktree)
	if err != nil {
		return fmt.Sprintf("unmerged: %v", err)
	}
	if len(paths) == 0 {
		return ""
	}
	return "unmerged: git ls-files -u lists " + listPaths(paths)
}

// unmergedPaths returns the paths git ls-files -u lists in dir on host, each once: the paths the index leaves unmerged.
func unmergedPaths(ctx context.Context, host hostexec.Host, dir string) ([]string, error) {
	out, err := gitOutput(ctx, host, dir, "ls-files", "-u", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, record := range strings.Split(out, "\x00") {
		_, path, found := strings.Cut(record, "\t")
		if found && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// markerFailure names each path that commit changes from either parent and that holds a conflict-marker line at commit.
func markerFailure(
	ctx context.Context, host hostexec.Host, merge integratorMerge, commit, _ string, _ integratorReturn,
) string {
	changed, err := changedPaths(ctx, host, merge.worktree, merge.tip, commit)
	if err != nil {
		return fmt.Sprintf("markers: %v", err)
	}
	fromOrigin, err := changedPaths(ctx, host, merge.worktree, merge.origin, commit)
	if err != nil {
		return fmt.Sprintf("markers: %v", err)
	}
	changed = append(changed, fromOrigin...)
	out, err := gitOutput(ctx, host, merge.worktree, "grep", "-l", "-z", "-I", "-E", "-e", integratorMarkers, commit)
	var gitErr *hostexec.GitError
	if errors.As(err, &gitErr) && gitErr.ExitCode == grepNoMatch {
		return ""
	}
	if err != nil {
		return fmt.Sprintf("markers: %v", err)
	}
	var marked []string
	for _, record := range strings.Split(out, "\x00") {
		path := strings.TrimPrefix(record, commit+":")
		if record != "" && slices.Contains(changed, path) && !slices.Contains(marked, path) {
			marked = append(marked, path)
		}
	}
	if len(marked) == 0 {
		return ""
	}
	return "markers: conflict-marker lines remain in " + listPaths(marked)
}

// unlistedFailure names each path where commit differs from tree, the tree git's own merge writes, that is neither a
// conflicted path nor listed in other_changes.
func unlistedFailure(
	ctx context.Context, host hostexec.Host, merge integratorMerge, commit, tree string, ret integratorReturn,
) string {
	differ, err := changedPaths(ctx, host, merge.worktree, tree, commit)
	if err != nil {
		return fmt.Sprintf("other_changes: %v", err)
	}
	if !ret.legacy {
		seen := make(map[string]bool)
		for _, change := range ret.OtherChanges {
			if seen[change.Path] || !slices.Contains(differ, change.Path) ||
				slices.Contains(merge.conflicts, change.Path) ||
				strings.TrimSpace(change.Change) == "" {
				return fmt.Sprintf(
					"other_changes: list each changed non-conflict path once with its reason, check %q",
					change.Path,
				)
			}
			seen[change.Path] = true
		}
	}
	var unlisted []string
	for _, path := range differ {
		listed := slices.ContainsFunc(ret.OtherChanges, func(change integratorChange) bool {
			return change.Path == path
		})
		if !listed && !slices.Contains(merge.conflicts, path) {
			unlisted = append(unlisted, path)
		}
	}
	if len(unlisted) == 0 {
		return ""
	}
	return "other_changes: the commit changes what git merged without conflict in " + listPaths(unlisted) +
		", and other_changes does not list it"
}

// changedPaths returns the paths that differ between from and to in dir on host, both sides of a rename included.
func changedPaths(ctx context.Context, host hostexec.Host, dir, from, to string) ([]string, error) {
	out, err := gitOutput(ctx, host, dir, "diff", "--name-only", "-z", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, path := range strings.Split(out, "\x00") {
		if path != "" {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// listPaths joins paths with commas, naming at most integratorPathLimit of them and how many more there are.
func listPaths(paths []string) string {
	shown := paths
	if len(paths) > integratorPathLimit {
		shown = paths[:integratorPathLimit]
	}
	list := strings.Join(shown, ", ")
	if left := len(paths) - len(shown); left > 0 {
		list += fmt.Sprintf(" and %d more", left)
	}
	return list
}

// blockedReason returns the reason a release integrator that returned blocked stops the release with: the merge it
// stopped, then each path it stopped on, with the side its decision is on, the decision that would settle it, what the
// candidate meant and what origin meant, or its evidence when it named no path. The reason fits store.TurnReasonMax, the most of it an epic's
// park keeps: each path gets an equal share of what the merge's line leaves, at least minShare bytes, cut at its end,
// and the paths no share is left for are counted in a last line that room is always kept for. A held merge's line names
// the renumber it stopped (integratorReason).
func blockedReason(merge integratorMerge, ret integratorReturn) string {
	head := fmt.Sprintf("the release integrator stopped the merge of origin's commit %s into release tip %s",
		merge.origin, merge.tip)
	if merge.held {
		head = "the release integrator stopped the " + integratorReason(merge)
	}
	entries := make([]string, 0, len(ret.Unresolved))
	for _, path := range ret.Unresolved {
		entries = append(entries, fmt.Sprintf("\n- %s: side: %s; decision: %s; candidate: %s; origin: %s",
			path.Path, path.Side, path.Decision, path.Candidate, path.Origin))
	}
	if len(entries) == 0 {
		return cutText(head+": "+ret.Evidence, store.TurnReasonMax)
	}
	const minShare, moreRoom = 160, 32
	budget := store.TurnReasonMax - len(head) - 1 - moreRoom
	share := max(budget/len(entries), minShare)
	reason := head + ":"
	for i, entry := range entries {
		room := store.TurnReasonMax - len(reason) - moreRoom
		if room < min(share, len(entry)) {
			return reason + fmt.Sprintf("\npaths not shown: %d", len(entries)-i)
		}
		reason += cutText(entry, min(share, room))
	}
	return reason
}

// cutText returns text cut to at most limit bytes at a character boundary, ending in an ellipsis when it was cut.
func cutText(text string, limit int) string {
	const ellipsis = "..."
	if len(text) <= limit {
		return text
	}
	cut := max(limit-len(ellipsis), 0)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + ellipsis
}

// ReadoptCheck returns the return check a re-adopted step row of the interpreter is restored with: the check its start
// gave it. A release integrator step's is rebuilt from the running release run the row's Task label names and the
// Result that run recorded, whether that merge conflicts or not, with the facts its start read (integratorFacts): the
// epic's Done gates, resolved on the host the row's epic names in hosts at the epic's base commit as a runner resolves
// them, and the earlier verdicts of the release reviewers the epic's rows hold. Its git runs on that host. A gate
// triage step's is kinds.TriageFailures against the check it triages, read from the store as its start read it
// (readoptTriageCheck). Task and TakeMain merges restore their current round (readoptMergeCheck).
// Any other row gets a nil check. A release run that is not running, an integrator row whose id
// is not the id the run's round has at its attempt and generation (kinds.IntegratorStepID), such as a step an earlier
// orreryd started under an earlier work part, a Result that merges no origin commit into the row's revision, and a
// triage step whose check is not stored are errors, so the row is not re-adopted and ends engine_restarted: no second
// round shares its worktree.
func ReadoptCheck(
	epics interface {
		EpicFlow(ctx context.Context, id string) (store.EpicFlow, error)
	},
	hosts hostexec.Hosts,
) func(ctx context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
	return func(ctx context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
		switch row.Schema {
		case ClosureSchema:
			return closureCheck, nil
		case wrappedClosureSchema:
			return build.WrappedVerifierCheck, nil
		case stepTriageSchema:
			// The parent step owns the failed gate output in memory. Never resume without that binding.
			return nil, fmt.Errorf("step gate triage %s needs its original parent check", row.ID)
		case TriageSchema, unscopedTriageSchema:
			return readoptTriageCheck(ctx, epics, row)
		}
		legacy := priorSchema(row.Schema, oldIntegratorSchema)
		task := row.Schema == TaskIntegratorSchema || row.Schema == TakeMainSchema
		if row.Schema != OrdinaryIntegratorSchema && !legacy && !task {
			return nil, nil
		}
		flow, err := epics.EpicFlow(ctx, row.Epic)
		if err != nil {
			return nil, fmt.Errorf("read epic %s: %w", row.Epic, err)
		}
		if task {
			return readoptMergeCheck(ctx, hosts, flow, row)
		}
		return readoptIntegratorCheck(ctx, hosts, flow, row, legacy)
	}
}

func readoptIntegratorCheck(
	ctx context.Context, hosts hostexec.Hosts, flow store.EpicFlow, row store.StepRow, legacy bool,
) (func(context.Context, json.RawMessage) []string, error) {
	i := slices.IndexFunc(flow.Runs, func(run store.NodeRun) bool {
		return run.Path == row.Task && run.Kind == kindRelease && run.State == store.NodeRunning
	})
	if i < 0 {
		return nil, fmt.Errorf("epic %s has no running release run %s", row.Epic, row.Task)
	}
	if want := kinds.IntegratorStepID(flow.Runs[i], flow.Releases); row.ID != want {
		return nil, fmt.Errorf(
			"step %s is not the release integrator round %s of release run %s of epic %s at its "+
				"attempt and generation",
			row.ID,
			want,
			row.Task,
			row.Epic,
		)
	}
	result, err := kinds.ParseReleaseResult(flow.Runs[i].Result)
	if err != nil {
		return nil, fmt.Errorf("release run %s of epic %s: %w", row.Task, row.Epic, err)
	}
	if result.Origin == "" || result.Tip != row.Revision {
		return nil, fmt.Errorf("release run %s of epic %s records no merge of origin's commit into %s", row.Task,
			row.Epic, row.Revision)
	}
	host, err := hosts.Host(flow.Epic.Host)
	if err != nil {
		return nil, fmt.Errorf("host of epic %s: %w", row.Epic, err)
	}
	facts := integratorFacts{
		gates:   resolveGatesOn(ctx, host, nil, flow.Epic),
		earlier: earlierReviews(flow, flow.Runs[i], result),
	}
	return releaseMergeCheck(ctx, host, releaseMerge(flow.Epic.Repository, row.Workspace, result), facts, legacy)
}

package interpret

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/compose"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// takeMainRole is the role text of the resolver of a take main run: the writing step that finishes the merge of
// origin's default branch into an epic's stored base when git's own merge conflicts or the epic's new migrations
// collide with origin's, and commits it, or returns clash when the two sides cannot both hold.
//
//go:embed take_main.md
var takeMainRole string

// kindTakeMain is the kind of the node run that carries out a request that an epic take origin's default branch.
const kindTakeMain = store.TakeMainKind

// takeMainOriginLimit bounds the read and the fetch of origin's default branch a take main run's prepare makes. git
// still running at the limit is stopped, and the run ends failed saying so, with nothing moved.
const takeMainOriginLimit = time.Minute

// sideEpic names the side whose new migrations a take main run's migration plan renumbers, as its lines name it.
const sideEpic = "the epic"

// errOriginLimit is the cause the limit of a take main run's read of origin ends git's context with (originLimit).
var errOriginLimit = errors.New("git ran past its limit")

// originLimit returns ctx bounded by limit, which ends limit from now with errOriginLimit as its cause. It is the
// Runner's limitOrigin, which a test replaces to end the context when git has stalled, so no test waits out a limit.
func originLimit(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, limit, errOriginLimit)
}

// TakeMainSchema identifies the resolver assignment separately from task integration.
const TakeMainSchema = `{"title":"Take main return",` + mergeAnswerSchema

// takeMain decides the epic's requests to take origin's default branch (store.MainTake), in the order they were asked
// for, and reports whether a take main run is running. A request whose run has ended is settled. The first request that
// is not decides: its running run is decided by its kind (takingMain), and a request with no run starts one once the
// epic is at a quiet point (quiet), or at once when the epic's phase takes no merge, so the run ends failed saying so
// and the request does not wait on a quiet point that phase never reaches. A request that waits gives no action.
func (p pass) takeMain() ([]Action, bool) {
	for _, take := range p.rows.Takes {
		run, started := p.byPath[take.Path]
		switch {
		case started && run.State == store.NodeEnded:
			continue
		case started:
			return p.takingMain(run), true
		case store.TakeMainRefusal(p.rows.Epic.ID, p.rows.Epic.Phase) != "" || p.quiet():
			return []Action{{Kind: ActStart, Runs: []store.NodeRun{{
				Path: take.Path, ID: store.NodeRunID(p.rows.Epic.ID, take.Path, 0, "start"), Node: kindTakeMain,
				Kind: kindTakeMain,
			}}}}, false
		}
		return nil, false
	}
	return nil, false
}

// quiet reports whether the epic is at a quiet point, where a take main run may start: the epic is neither paused nor
// parked, no integrate run is running or parked, and no other node run that has prepared a revision is running. An
// integrate run composed its candidate on the stored base, and a check, review or evidence run reads the epic's base
// and branch as it prepared them, so the merge waits for each to end and moves neither under it.
func (p pass) quiet() bool {
	if p.rows.Epic.Paused || p.rows.Epic.Parked != "" {
		return false
	}
	return !slices.ContainsFunc(p.rows.Runs, func(run store.NodeRun) bool {
		if run.Kind == kindIntegrate {
			return run.State == store.NodeRunning || run.State == store.NodeParked
		}
		return run.State == store.NodeRunning && run.Revision != ""
	})
}

// takingMain dispatches the work of a running merge. Its end tells the steerer
// what happened. A failed end wakes the planner with why, and a passed one wakes it only when it
// leaves no work behind (leavesWork), as a passed batch does, so a merge taken while tasks build costs no planner turn.
func (p pass) takingMain(run store.NodeRun) []Action {
	def := workflow.Node{ID: kindTakeMain, Kind: kindTakeMain}
	act := kinds.TakeMain{}.Decide(kinds.Node{Def: def, Run: run}, p.rows)
	switch act.Kind {
	case kinds.ActEnd:
		end := Action{
			Kind: ActTakeMain, Path: run.Path, Attempt: run.Attempt, Outcome: act.Outcome, Output: act.Output, Run: run,
			Tell: takeMainOutcome(act.Outcome, act.Output),
		}
		if act.Outcome != outcomePassed || !p.leavesWork(run) {
			end.Trigger = takeMainTrigger(p.rows.Epic.ID, run, act.Outcome, act.Output)
		}
		return []Action{end}
	case kinds.ActPrepare, kinds.ActStart, kinds.ActRepro, kinds.ActRefs, kinds.ActTriage, kinds.ActResolve:
		return []Action{p.work(def, run, act)}
	case kinds.ActAdvance:
		work := p.work(def, run, act)
		if !p.leavesWork(run) {
			work.Trigger = takeMainTrigger(p.rows.Epic.ID, run, outcomePassed, act.Output)
		}
		return []Action{work}
	default:
		return nil
	}
}

// takeMainOutcome says how a take main run ended, for the tell and the trigger its end writes: its outcome and output,
// and for a failed run that nothing of the epic moved.
func takeMainOutcome(outcome, output string) string {
	text := fmt.Sprintf("take main %s: %s", outcome, output)
	if outcome != outcomePassed {
		text += "; the epic's branch, base and stored base did not move"
	}
	return text
}

// takeMainTrigger returns the trigger the take main run run of epic writes when it ends with outcome and output. Its id
// is derived from the run's path and attempt, so a restart records it once.
func takeMainTrigger(epic string, run store.NodeRun, outcome, output string) *store.NodeTrigger {
	id := store.NodeRunID(epic, run.Path, run.Round, fmt.Sprintf("took main attempt %d", run.Attempt))
	return &store.NodeTrigger{ID: triggerPrefix + id, Cause: takeMainOutcome(outcome, output)}
}

// endTakeMain ends the take main run of act, which ended without an advance, with its outcome and output, its tell and
// its trigger. Nothing of the epic moves.
func (r *Runner) endTakeMain(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if err := r.store.EndTakeMain(ctx, epic.ID, store.TakeMainEnd{
		Path: act.Path, Attempt: act.Attempt, Outcome: act.Outcome, Output: act.Output, Trigger: act.Trigger,
		Tell: act.Tell,
	}, at); err != nil {
		return fmt.Errorf("end take main %s: %w", act.Path, err)
	}
	return nil
}

// takeMainWork carries out the work of a take main run that is its own: its prepare, resolver, reproductions and advance.
// It reports false for any other work, which is carried out as a check node run's is.
func (r *Runner) takeMainWork(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) (bool, error) {
	switch act.Work {
	case kinds.ActPrepare:
		return true, r.prepareTakeMain(ctx, epic, act)
	case kinds.ActResolve:
		return true, r.resolveTakeMain(ctx, epic, act)
	case kinds.ActRepro:
		result, err := kinds.ParseTakeMainResult(act.Run.Result)
		if err != nil {
			return true, fmt.Errorf("take main %s: %w", act.Path, err)
		}
		// Compare the merge's tests with the incoming origin, which becomes
		// the Change's base only once all checks and composition proof pass.
		epic.Base = result.Origin
		return true, r.repro(ctx, epic, act)
	case kinds.ActAdvance:
		return true, r.advanceTakeMain(ctx, epic, act, at)
	default:
		return false, nil
	}
}

// prepareTakeMain carries out the prepare of a take main run: it merges origin's default branch into the epic's stored
// base (mergeMain) and records what it found as the run's result, with the merge commit as the run's revision when
// git's own merge finished it, in one write, once. What keeps the merge from being made at all, a branch that is not at
// the stored base, a repository with no origin, or origin not read within its limit, is the result's error, so the run
// ends failed with it and the planner reads why.
func (r *Runner) prepareTakeMain(ctx context.Context, epic store.ChangeRow, act Action) error {
	host, err := r.hostOf(epic)
	if err != nil {
		return err
	}
	result := kinds.TakeMainResult{PreviousOrigin: epic.Base, Base: epic.StoredBase}
	why, err := r.mergeMain(ctx, host, epic, &result)
	if err != nil {
		return fmt.Errorf("merge origin's default branch into the stored base of epic %s: %w", epic.ID, err)
	}
	result.Error = why
	return r.claimTakeMain(ctx, epic, act, result)
}

// claimTakeMain records result as the result of the take main run of act, with result's merge commit, "" when it has
// none yet, as the run's revision and the refs as they are now, in one write. A run that already has a revision is left
// as it is.
func (r *Runner) claimTakeMain(
	ctx context.Context, epic store.ChangeRow, act Action, result kinds.TakeMainResult,
) error {
	// Claim the merge and its governing turn together. A later planner turn
	// cannot change verification after checks have started, even on restart.
	if result.Merge != "" {
		scope := kinds.VerifyScopeOf(act.Run, kinds.Rows{Epic: epic}, 0)
		gates := func() []kinds.DoneGate { return doneGatesOf(r.resolveDoneGates(ctx, epic)) }
		choice, err := plannedVerification(ctx, r.store, epic, act.Run.Result, gates, scope)
		if err != nil {
			return err
		}
		result.Verification = &choice
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("encode the result of take main %s: %w", act.Path, err)
	}
	refs, err := r.refSnapshot(ctx, epic)
	if err != nil {
		return err
	}
	if err = r.store.ClaimBatch(
		ctx, epic.ID, act.Path, act.Run.Attempt, result.Merge, refs, string(encoded), nil,
	); err != nil {
		return fmt.Errorf("record the merge of take main %s: %w", act.Path, err)
	}
	return nil
}

// mergeMain fills result for a take main run of epic, whose Base is the epic's stored base, and returns why the merge
// cannot be made, "" when it can. The epic's branch must be at the stored base and its repository must have an origin.
// Origin's default branch is fetched within its limit (fetchMain). A commit the stored base already holds is noted as
// contained. Otherwise the two are joined without a checkout (compose.Join): origin's commit itself when it builds on
// the stored base, and else git's merge of it into the stored base, the stored base its first parent, pinned under the
// epic's take main refs. A merge git finishes whose new migrations do not collide with origin's is the result's merge.
// A merge that conflicts records its conflicted paths, and one whose migrations collide the collisions and the renumber
// that settles them (takeMainMigrations): either is the resolver step's to finish.
func (r *Runner) mergeMain(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, result *kinds.TakeMainResult,
) (string, error) {
	if why, err := takeMainBlock(ctx, host, epic); err != nil || why != "" {
		return why, err
	}
	branch, origin, err := r.fetchMain(ctx, host, epic)
	if err != nil {
		if ctx.Err() != nil {
			return "", err
		}
		return "origin's default branch was not read: " + err.Error(), nil
	}
	result.Branch, result.Origin = strings.TrimPrefix(branch, "refs/heads/"), origin
	merge, clean, err := compose.Join(ctx, host, epic.Repository, origin, epic.StoredBase, takeMainRef(epic, ""))
	if err != nil {
		return "", fmt.Errorf("%w", err)
	}
	if clean && merge == epic.StoredBase {
		result.Contained = true
		return "", nil
	}
	result.Migrations, result.Collisions, err = takeMainMigrations(ctx, host, epic.Repository, epic.StoredBase, origin)
	if err != nil {
		return "", err
	}
	if clean {
		if len(result.Collisions) == 0 {
			result.Merge = merge
		}
		return "", nil
	}
	out, _, err := mergeTree(ctx, host, epic.Repository, epic.StoredBase, origin)
	if err != nil {
		return "", err
	}
	if _, result.Conflicts = mergedTree(out); len(result.Conflicts) == 0 {
		return "", errors.New(conflictMessage(epic.StoredBase, origin, nil))
	}
	return "", nil
}

// takeMainBlock returns why epic takes no merge of origin's default branch as its repository stands on host, or "" when
// it takes one: it has no branch yet, its branch is not at its stored base, so a merge made on the stored base would
// drop what the branch holds, or its repository has no remote named origin.
func takeMainBlock(ctx context.Context, host hostexec.Host, epic store.ChangeRow) (string, error) {
	slug := build.Slug(epic.ID)
	tip, ok, err := build.BranchTip(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return "", fmt.Errorf("read branch of epic %s: %w", epic.ID, err)
	}
	switch {
	case !ok || epic.StoredBase == "":
		return fmt.Sprintf(
			"epic/%s does not exist yet: until the epic's first task starts, its base follows origin's default branch "+
				"before each planner turn, so there is nothing to merge", slug), nil
	case tip != epic.StoredBase:
		return fmt.Sprintf("epic/%s moved: at %s, not the stored base %s", slug, tip, epic.StoredBase), nil
	}
	remotes, err := gitOutput(ctx, host, epic.Repository, "remote")
	if err != nil {
		return "", err
	}
	if !slices.Contains(strings.Split(remotes, "\n"), releaseRemote) {
		return fmt.Sprintf("the repository of epic %s has no remote named %s", epic.ID, releaseRemote), nil
	}
	return "", nil
}

// fetchMain fetches origin's default branch into the epic's take main origin ref on host, for at most
// takeMainOriginLimit, as a release fetches it (fetchOrigin), and returns the branch and the commit the ref names. git
// still running at the limit is stopped, and the error says so.
func (r *Runner) fetchMain(ctx context.Context, host hostexec.Host, epic store.ChangeRow) (string, string, error) {
	fetching, cancel := r.limitOrigin(ctx, takeMainOriginLimit)
	defer cancel()
	branch, commit, err := r.fetchOrigin(fetching, host, epic, takeMainRef(epic, "origin"))
	if err != nil {
		if errors.Is(context.Cause(fetching), errOriginLimit) {
			return "", "", fmt.Errorf("git did not finish within %s: %w", takeMainOriginLimit, err)
		}
		return "", "", err
	}
	return branch, commit, nil
}

// takeMainMigrations returns the directory of goose migrations the project file at origin's commit declares, and the
// lines that name each new migration of base, the epic's stored base, whose version origin's commit uses for another
// file, with the renumber that settles them (migrations.Plan.Lines). A project that declares none gives "" and no line,
// and so does a stored base with no collision.
func takeMainMigrations(
	ctx context.Context, host hostexec.Host, repo, base, origin string,
) (string, []string, error) {
	dir, err := enginehost.ReadProjectMigrations(ctx, host, repo, origin)
	if err != nil {
		return "", nil, fmt.Errorf("read the migrations origin's commit %s declares: %w", origin, err)
	}
	if dir == "" {
		return "", nil, nil
	}
	plan, err := checkMigrations(ctx, host, repo, dir, base, origin, "")
	if err != nil {
		return "", nil, err
	}
	return dir, plan.Lines(sideEpic), nil
}

// takeMainRef returns the ref under epic's take main namespace named name: the ref origin's default branch is fetched
// into, or with the empty name the prefix its merges are pinned under, each by its own id.
func takeMainRef(epic store.ChangeRow, name string) string {
	return "refs/orrery/" + build.Slug(epic.ID) + "/take-main/" + name
}

// takeMainMessage is the message of the merge of origin's commit into the stored base base that a resolver commits.
func takeMainMessage(base, origin string) string {
	return fmt.Sprintf("Merge origin's commit %s into stored base %s", origin, base)
}

// resolverMerge returns the merge the resolver of a take main run whose prepare recorded result finishes in repo:
// origin's commit merged into the stored base, in the worktree under dir, with its conflicts and its migration check.
func resolverMerge(repo, dir string, result kinds.TakeMainResult) integratorMerge {
	return integratorMerge{
		repo: repo, worktree: filepath.Join(dir, taskWorktree), tip: result.Base, origin: result.Origin,
		conflicts:  result.Conflicts,
		migrations: migrationCheck{dir: result.Migrations, origin: result.Origin},
	}
}

// resolveTakeMain carries out one ActResolve action of a take main run, as the first of its items says: the start of
// its resolver step, or the record of what the step returned once it has ended.
func (r *Runner) resolveTakeMain(ctx context.Context, epic store.ChangeRow, act Action) error {
	result, err := kinds.ParseTakeMainResult(act.Run.Result)
	if err != nil {
		return fmt.Errorf("take main %s: %w", act.Path, err)
	}
	switch act.Items[0] {
	case kinds.ResolveStart:
		return r.startResolver(ctx, epic, act, result)
	case kinds.ResolveRecord:
		return r.recordResolver(ctx, epic, act, result)
	default:
		return fmt.Errorf("resolve work %s is not one the executor carries out", act.Items[0])
	}
}

// startResolver starts the resolver step of the take main run of act: a writing step under the role file's integrator
// agent, in a worktree that holds the merge of origin's commit into the stored base in progress. A step that cannot
// start, and a start refused for good, would fail the same way on a later try, so the run's result records why and the
// run ends failed with it.
func (r *Runner) startResolver(
	ctx context.Context, epic store.ChangeRow, act Action, result kinds.TakeMainResult,
) error {
	if r.steps == nil {
		return missingService("steps")
	}
	dir := r.taskRoundDir(act.IDs[0])
	start, err := r.resolverStart(ctx, epic, act, result, dir)
	if err == nil {
		if _, err = r.steps.Start(ctx, start); err == nil {
			return nil
		}
		if !refusedForGood(err) {
			return fmt.Errorf("start the resolver %s: %w", start.ID, err)
		}
	}
	return r.failResolver(ctx, epic, act, result, dir, "the resolver did not start: "+err.Error())
}

// resolverStart returns the start of the resolver step of the take main run of act. It starts the merge of origin's
// commit into the stored base in a worktree under dir, leaving the conflicts in place (startMerge). Its prompt is
// takeMainPrompt's, and its return check is resolverCheck's. It fails when dir is "", since the runner has no state
// directory to make the worktree under.
func (r *Runner) resolverStart(
	ctx context.Context, epic store.ChangeRow, act Action, result kinds.TakeMainResult, dir string,
) (enginehost.StepStart, error) {
	if dir == "" {
		return enginehost.StepStart{}, errors.New("the runner was not given a state directory")
	}
	role, err := roles.GetOr(r.getenv, roleIntegrator, roleRelease)
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("read the role of the resolver: %w", err)
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	merge := resolverMerge(epic.Repository, dir, result)
	if err = startMerge(ctx, host, merge, dir); err != nil {
		return enginehost.StepStart{}, fmt.Errorf("merge origin's commit %s into %s: %w", merge.origin, merge.tip, err)
	}
	runs, err := r.store.NodeRuns(ctx, epic.ID)
	if err != nil {
		return enginehost.StepStart{}, fmt.Errorf("read node runs of epic %s: %w", epic.ID, err)
	}
	prompt, err := takeMainPrompt(ctx, host, epic, runs, merge, result)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	check, err := resolverCheck(ctx, host, merge)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	return enginehost.StepStart{
		ID:          act.IDs[0],
		Agent:       role.Name,
		Prompt:      withDecisions(prompt, epic),
		Role:        "take-main",
		Unjudged:    true,
		Schema:      TakeMainSchema,
		Workspace:   merge.worktree,
		Revision:    merge.tip,
		Unowned:     true,
		DoneValue:   releaseDone,
		Epic:        epic.ID,
		Task:        act.Path,
		ReturnCheck: check,
		Purpose:     fmt.Sprintf("Merge origin's %s into %s.", result.Branch, build.Slug(epic.ID)),
	}, nil
}

// resolverCheck applies the shared merge and clash checks to the recorded main assignment.
func resolverCheck(
	ctx context.Context, host hostexec.Host, merge integratorMerge,
) (func(context.Context, json.RawMessage) []string, error) {
	return taskIntegratorCheck(ctx, host, merge)
}

// takeMainPrompt renders the prompt of the resolver that finishes merge for epic: the role text, then the sections
// Contract, Merge, Conflicted paths, Migration collisions, Tasks, Epic commits, Origin commits, Epic changes, Origin
// changes and Changed on both sides, each under a `## ` heading and None. when it has no lines (planner.WriteSection).
// runs are the epic's node runs, which name the commit each task's integration composed. Git runs on host, the host the
// epic lives on.
func takeMainPrompt(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, runs []store.NodeRun, merge integratorMerge,
	result kinds.TakeMainResult,
) (string, error) {
	out, err := gitOutput(ctx, host, merge.repo, "merge-base", merge.tip, merge.origin)
	if err != nil {
		return "", err
	}
	base := strings.TrimSpace(out)
	contract, err := integratorContract(epic)
	if err != nil {
		return "", err
	}
	sides, err := integratorSides(ctx, host, merge, base)
	if err != nil {
		return "", err
	}
	var prompt strings.Builder
	fmt.Fprintln(&prompt, strings.TrimRight(takeMainRole, "\n"))
	planner.WriteSection(&prompt, "Contract", contract)
	planner.WriteSection(&prompt, "Merge", []string{
		"Worktree: " + merge.worktree,
		fmt.Sprintf("Stored base: %s, the epic's side: HEAD when the merge began, ours, stage 2", merge.tip),
		fmt.Sprintf("Origin's commit: %s from origin's %s, origin's side: MERGE_HEAD, theirs, stage 3",
			merge.origin, result.Branch),
		"Merge base: " + base,
		"Commit message: " + takeMainMessage(merge.tip, merge.origin),
	})
	planner.WriteSection(&prompt, "Conflicted paths", epicSided(sides.conflicted))
	planner.WriteSection(&prompt, migrationsSection, result.Collisions)
	planner.WriteSection(&prompt, "Tasks", integratorTaskLines(epic.Tasks, runs))
	planner.WriteSection(&prompt, "Epic commits", sides.candidateLog)
	planner.WriteSection(&prompt, "Origin commits", sides.originLog)
	planner.WriteSection(&prompt, "Epic changes", sides.candidateChanges)
	planner.WriteSection(&prompt, "Origin changes", sides.originChanges)
	planner.WriteSection(&prompt, "Changed on both sides", sides.both)
	return prompt.String(), nil
}

// epicSided returns lines, the conflicted paths of a merge as conflictedLines renders them, with the side a release
// calls the candidate named the epic: a take main merge has no candidate, and its first side is the epic's stored base.
func epicSided(lines []string) []string {
	const candidate, epic = "  candidate: ", "  epic: "
	sided := make([]string, 0, len(lines))
	for _, line := range lines {
		if rest, found := strings.CutPrefix(line, candidate); found {
			line = epic + rest
		}
		sided = append(sided, line)
	}
	return sided
}

// recordResolver records what the resolver step of the take main run of act returned, once the step has ended, and
// removes the step's worktree. A merged return whose commit passes the engine's checks is pinned under the epic's take
// main refs and becomes the run's merge and revision, which the run's checks then run at. The return is checked again
// here before pinning, including after a restart. A step that did not end done, a
// return that does not decode, a commit the checks refuse and a clash record why as the result's error, so the run ends
// failed with it and the conflicted paths.
func (r *Runner) recordResolver(
	ctx context.Context, epic store.ChangeRow, act Action, result kinds.TakeMainResult,
) error {
	row, err := r.taskStep(ctx, epic.ID, act.Path, act.IDs[0])
	if err != nil {
		return err
	}
	dir := r.taskRoundDir(act.IDs[0])
	if row.End != releaseDone && !returnedClash(row, TakeMainSchema) {
		return r.failResolver(ctx, epic, act, result, dir, releaseEndReason("the resolver", row))
	}
	ret, reason := decodeTaskReturn(row, TakeMainSchema, oldTakeMainSchema)
	if reason != "" {
		return r.failResolver(ctx, epic, act, result, dir, "the resolver's return was not read: "+reason)
	}
	if !ret.legacy && (row.Revision != result.Base || row.Workspace != filepath.Join(dir, taskWorktree)) {
		return r.failResolver(ctx, epic, act, result, dir, "the resolver assignment changed")
	}
	if ret.Verdict != verdictMerged {
		return r.failResolver(ctx, epic, act, result, dir, "the resolver could not finish the merge: "+ret.Explanation)
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return err
	}
	merge := resolverMerge(epic.Repository, dir, result)
	merge.worktree = row.Workspace
	head, failures, err := integratorCommit(ctx, host, merge, mergedAsIntegrator(ret))
	if err != nil {
		return err
	}
	if len(failures) > 0 {
		return r.failResolver(ctx, epic, act, result, dir,
			"the resolver's commit was refused: "+strings.Join(failures, "; "))
	}
	if err = build.Pin(ctx, host, epic.Repository, takeMainRef(epic, head), head); err != nil {
		return fmt.Errorf("pin the merge of take main %s: %w", act.Path, err)
	}
	result.Merge, result.Account = head, cutText(ret.Explanation, store.TurnReasonMax)
	err = r.claimTakeMain(ctx, epic, act, result)
	if err != nil {
		return err
	}
	return r.removeResolver(ctx, epic, act, dir)
}

// failResolver records why as the error of result, the result of the take main run of act whose resolver gave no merge,
// and removes the worktree of its step under dir.
func (r *Runner) failResolver(
	ctx context.Context, epic store.ChangeRow, act Action, result kinds.TakeMainResult, dir, why string,
) error {
	result.Error = why
	if err := r.claimTakeMain(ctx, epic, act, result); err != nil {
		return err
	}
	return r.removeResolver(ctx, epic, act, dir)
}

// removeResolver removes the worktree of the resolver step of act under dir, which the recorded result no longer needs.
// A dir of "" has no worktree to remove.
func (r *Runner) removeResolver(ctx context.Context, epic store.ChangeRow, act Action, dir string) error {
	if dir == "" {
		return nil
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return fmt.Errorf("remove the worktree of the resolver of %s: %w", act.Path, err)
	}
	if err = build.RemoveWorktrees(ctx, host, epic.Repository, dir); err != nil {
		return fmt.Errorf("remove the worktree of the resolver of %s: %w", act.Path, err)
	}
	return nil
}

// advanceTakeMain moves the epic to the merge of a take main run whose checks passed. It reads the epic again first: an
// epic whose phase now takes no merge, or whose stored base is no longer the commit the merge was made on, ends the run
// failed with why, and so does a branch that may not move (advanceBlock). Otherwise the epic's branch moves from the
// stored base to the merge (compose.Advance), and the run ends passed with the stored base moved to the merge and the
// base to the origin commit merged, in one write (store.EndTakeMain). A branch already at the merge is one a restart
// left after it moved the branch, so the run ends passed without a move. An epic candidate, which a failed batch
// leaves, stays the candidate joined with the merge (compose.Join), and one that does not merge with it is cleared, so
// the next batch composes its tasks again (strandedTasks).
func (r *Runner) advanceTakeMain(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	result, err := kinds.ParseTakeMainResult(act.Run.Result)
	if err != nil {
		return fmt.Errorf("take main %s: %w", act.Path, err)
	}
	now, err := r.store.Epic(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("read epic %s: %w", epic.ID, err)
	}
	host, err := r.hostOf(now)
	if err != nil {
		return err
	}
	merge := act.Run.Revision
	report, err := r.checkTakeMainAdvance(ctx, now, act, result.Base, at)
	if err != nil || report.waiting && !report.failed {
		return err
	}
	act.Output += report.text
	var why string
	if report.failed {
		why = act.Output
	} else {
		why, err = takeMainHalt(ctx, host, now, result, merge)
	}
	if err != nil {
		return err
	}
	if why != "" {
		return r.endTakeMain(ctx, now, Action{
			Path: act.Path, Attempt: act.Run.Attempt, Outcome: outcomeFailed, Output: why,
			Tell:    takeMainOutcome(outcomeFailed, why),
			Trigger: takeMainTrigger(now.ID, act.Run, outcomeFailed, why),
		}, at)
	}
	end := store.TakeMainEnd{
		Path: act.Path, Attempt: act.Run.Attempt, Outcome: outcomePassed, Output: act.Output, From: result.Base,
		Merge: merge, Origin: result.Origin, Trigger: act.Trigger, Tell: takeMainOutcome(outcomePassed, act.Output),
		Held: now.Candidate,
	}
	if now.Candidate != "" {
		joined, joins, joinErr := compose.Join(ctx, host, now.Repository, merge, now.Candidate, joinPrefix(now))
		if joinErr != nil {
			return fmt.Errorf("join candidate %s of epic %s with %s: %w", now.Candidate, now.ID, merge, joinErr)
		}
		if joins && joined != merge {
			end.Candidate = joined
		}
	}
	if err = r.store.EndTakeMain(ctx, now.ID, end, at); err != nil {
		return fmt.Errorf("end take main %s: %w", act.Path, err)
	}
	return nil
}

// A refused proof needs a planner turn while the run stays open.
func (r *Runner) checkTakeMainAdvance(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	base string,
	at time.Time,
) (compositionReport, error) {
	report, err := r.takeMainProof(ctx, epic, act, base)
	if refusal, refused := errors.AsType[*takeMainRefusalError](err); refused {
		err = errors.Join(err, r.tellTakeMainRefusal(ctx, epic, act.Run, refusal, at))
	}
	return report, err
}

// A parallel task can finish evidence after this merge froze its inputs.
// The same attempt cannot register the changed identity. Return the failed
// merge to the planner only while both bases still show the original tip.
// A branch already advanced before a restart still needs reconciliation.
func (r *Runner) takeMainProof(
	ctx context.Context, epic store.ChangeRow, act Action, base string,
) (compositionReport, error) {
	target := compositionTarget{stage: kindTakeMain, commit: act.Run.Revision}
	report, err := r.compositionProof(ctx, epic, act, target)
	if (err == nil && !report.failed) || ctx.Err() != nil {
		return compositionOutcome(ctx, report, err)
	}
	if epic.StoredBase != base {
		return report, err
	}
	tip, readErr := r.branchHead(ctx, epic)
	if readErr == nil && tip == target.commit {
		return r.reconcileTakeMain(ctx, epic, report, err)
	}
	// Only a refusal for the matching activation carries authority to retire its membership.
	_, refused := errors.AsType[*enginehost.UnstartableMergeError](err)
	if report.retireMerge == nil && (refused || errors.Is(err, proof.ErrInvalid)) {
		return report, err
	}
	// Failed proof cannot end the run while the branch is unread: it may already be at the merge.
	if readErr != nil || (err != nil && tip != base) {
		return report, errors.Join(err, readErr)
	}
	if err == nil {
		return report, nil
	}
	return failUnmovedMerge(ctx, report, err, target.commit)
}

func failUnmovedMerge(
	ctx context.Context,
	report compositionReport,
	err error,
	commit string,
) (compositionReport, error) {
	// Keep the failed merge recoverable until every membership is retired.
	// An interrupted branch advance must never lose its proof.
	if report.retireMerge != nil {
		if retireErr := report.retireMerge(); retireErr != nil {
			return report, fmt.Errorf("retire refused merge proof: %w", retireErr)
		}
		return compositionReport{
			failed: true,
			text: fmt.Sprintf(
				"\nMerge %s failed proof: %s. Review the pinned selection and uncovered inputs with the Director before retrying.",
				commit,
				report.text,
			),
		}, nil
	}
	if !errors.Is(err, store.ErrStageRegistrationConflict) {
		return compositionOutcome(ctx, report, err)
	}
	return compositionReport{
		failed: true,
		text: fmt.Sprintf("Merge %s cannot register its current proof inputs against the frozen attempt. "+
			"Review concurrent changes and evidence before requesting a fresh take_main.", commit),
	}, nil
}

// takeMainProofs reads the proof registration a take main run's attempt already holds (store.TakeMainProof).
type takeMainProofs interface {
	TakeMainProof(ctx context.Context, spec proof.ActivationSpec) (proof.ActivationSpec, error)
}

var _ takeMainProofs = (*store.Store)(nil)

// takeMainRefusalError is why the recorded proof of a merge does not hold once its epic's branch is at the merge. The run
// cannot end: a failed end says nothing moved, and a passed one needs the proof.
type takeMainRefusalError struct{ cause error }

func (e *takeMainRefusalError) Error() string { return e.cause.Error() }

func (e *takeMainRefusalError) Unwrap() error { return e.cause }

// takeMainRefused returns err as a takeMainRefusalError when cause, the answer it reports, is the proof service's own
// refusal. A service that did not answer refused nothing, so any other err is returned as it is, for a later pass.
func takeMainRefused(cause, err error) error {
	_, unstartable := errors.AsType[*enginehost.UnstartableMergeError](cause)
	if unstartable || errors.Is(cause, proof.ErrStale) || errors.Is(cause, proof.ErrForbidden) ||
		errors.Is(cause, proof.ErrInvalid) || errors.Is(cause, proof.ErrIntegrity) {
		return &takeMainRefusalError{cause: err}
	}
	return err
}

// takeMainRefusalID is the id of the trigger that tells the planner the recovery of run was refused. It names the
// request and the attempt alone, so passes, restarts and a cause that changes add no second one.
func takeMainRefusalID(epic string, run store.NodeRun) string {
	return triggerPrefix + store.NodeRunID(epic, run.Path, run.Round,
		fmt.Sprintf("take main attempt %d recovery refused", run.Attempt))
}

// tellTakeMainRefusal wakes the planner of epic once for run with why its merge, which the branch already holds, cannot
// be recorded. Nothing else is written. An epic that moved since it was read may have been refused only for the read's
// age, so it is left to the pass that move wakes.
func (r *Runner) tellTakeMainRefusal(
	ctx context.Context, epic store.ChangeRow, run store.NodeRun, refusal *takeMainRefusalError, at time.Time,
) error {
	now, err := r.store.Epic(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("read epic %s: %w", epic.ID, err)
	}
	if now.Revision != epic.Revision {
		return nil
	}
	cause := fmt.Sprintf(
		"take main %s attempt %d cannot finish. The branch %s is already at its merge %s, but the merge's "+
			"proof was refused: %s\nThe stored base is still %s and the base %s. The run stays open with its proof kept, and "+
			"other integration waits for it. Each later pass of the Change inspects the proof again and finishes the run once "+
			"it holds. Do not move the branch or ask for another take_main, which would wait behind this run. If the proof "+
			"needs a decision, send this cause to the Director with request_plan_review.",
		run.Path,
		run.Attempt,
		build.BranchRef(epic.ID),
		run.Revision,
		refusal,
		epic.StoredBase,
		epic.Base,
	)
	trigger := &store.NodeTrigger{ID: takeMainRefusalID(epic.ID, run), Cause: cause}
	if err = r.store.StartNodes(ctx, epic.ID, nil, trigger, at); err != nil {
		return fmt.Errorf("wake the planner for the refused take main %s: %w", run.Path, err)
	}
	return nil
}

// refusedTakeMain reports whether act is the advance of a take main run whose planner was told its recovery was
// refused. Its drive is the first action of every pass while the run stays open, so the walk gives the planner its turn
// beside it.
func (r *Runner) refusedTakeMain(ctx context.Context, epic string, act Action) (bool, error) {
	if act.Kind != ActWork || act.NodeKind != kindTakeMain || act.Work != kinds.ActAdvance {
		return false, nil
	}
	told, err := r.store.TriggerIDs(ctx, epic, takeMainRefusalID(epic, act.Run))
	if err != nil {
		return false, fmt.Errorf("read the refusal of take main %s: %w", act.Path, err)
	}
	return len(told) > 0, nil
}

// reconcileTakeMain reports the proof registered before the Change branch reached the merge. checked and
// conflict are what the run's current inputs gave. A task that changes after an interrupted advance changes those
// inputs. Its attempt refuses them with conflict, and the branch cannot go back for a fresh request. The recorded proof
// is of this merge, so the stage service checks its authority and evidence again under its own key. One that does not
// hold ends nothing: the position of the branch alone is no proof. It is a takeMainRefusalError unless it is still awaited.
func (r *Runner) reconcileTakeMain(
	ctx context.Context,
	epic store.ChangeRow,
	checked compositionReport,
	conflict error,
) (compositionReport, error) {
	var report compositionReport
	if conflict == nil {
		return checked, &takeMainRefusalError{cause: fmt.Errorf("the recorded proof failed:%s", checked.text)}
	}
	reg := checked.registration
	if reg == nil {
		return report, takeMainRefused(conflict, conflict)
	}
	reader, ok := r.store.(takeMainProofs)
	if !ok {
		return report, conflict
	}
	recorded, err := reader.TakeMainProof(ctx, reg.spec)
	if err != nil {
		return report, takeMainRefused(err, errors.Join(conflict, fmt.Errorf("read the recorded proof: %w", err)))
	}
	// PrepareStage can launch work. The ref already moved so read the
	// registered dispositions once, through the live authority check.
	activation, err := proof.FreezeActivation(recorded)
	if err != nil {
		return report, fmt.Errorf("recorded activation: %w", err)
	}
	rows, err := r.proofStages.InspectDelivery(ctx, r.compositionAccess(recorded), activation)
	if err != nil {
		return report, takeMainRefused(err, errors.Join(conflict, fmt.Errorf("inspect recorded proof: %w", err)))
	}
	for _, binding := range reg.bindings {
		key := proof.StageKey{Activation: activation, Stage: binding.Stage, Gate: binding.Gate}
		report.addStage(key, binding, epic.ProofPin.Effective.Obligations, rows)
	}
	if report.failed || report.waiting || len(reg.bindings) == 0 {
		err = fmt.Errorf("the branch is at %s without passing proof:%s: %w", recorded.Candidate, report.text, conflict)
		if report.failed || len(reg.bindings) == 0 {
			err = &takeMainRefusalError{cause: err}
		}
		return report, err
	}
	return report, nil
}

// takeMainHalt moves the branch of epic, as the store holds it now, from its stored base to merge, the merge of a take
// main run whose prepare recorded result, and returns "", or returns why the epic does not move and moves nothing: its
// phase takes no merge (store.TakeMainRefusal), its stored base is no longer the commit the merge was made on, or its
// branch may not move there (advanceBlock). A branch already at merge is not moved again.
func takeMainHalt(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, result kinds.TakeMainResult, merge string,
) (string, error) {
	if refusal := store.TakeMainRefusal(epic.ID, epic.Phase); refusal != "" {
		return refusal, nil
	}
	if epic.StoredBase != result.Base {
		return fmt.Sprintf("the stored base moved from %s to %s while the merge %s was checked", result.Base,
			epic.StoredBase, merge), nil
	}
	tip, ok, err := build.BranchTip(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return "", fmt.Errorf("read branch of epic %s: %w", epic.ID, err)
	}
	if !ok {
		return "", fmt.Errorf("epic %s has no branch", epic.ID)
	}
	if tip == merge {
		return "", nil
	}
	reason, err := advanceBlock(ctx, host, epic, tip, merge)
	if err != nil || reason != "" {
		return reason, err
	}
	if err = compose.Advance(
		ctx, host, epic.Repository, build.BranchRef(epic.ID), merge, epic.StoredBase,
	); err != nil {
		return "", fmt.Errorf("advance epic %s to %s: %w", epic.ID, merge, err)
	}
	return "", nil
}

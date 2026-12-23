package interpret

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/compose"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// batchResult is the Result an integrate run claims its batch with, in the JSON the integrate kind reads: the base the
// batch composed on, the candidate it made, the tasks that became commits and the tasks left out, each with its reason,
// and how it checked its tasks' migrations, nil when its project declares none. Verification is the batch's
// verification choice once it is recorded, and RoundVerifications the choice of each task integrator round's merged
// commit that has one, which the integrate kind reads before it runs any Done gate (see verify). Joined is the revision of
// the failed batch the base merges with the stored base (joinedBatch), "" when the base is no such merge.
type batchResult struct {
	RoundProofs        []string                  `json:"roundProofs,omitempty"`
	Base               string                    `json:"base"`
	Joined             string                    `json:"joined,omitempty"`
	Candidate          string                    `json:"candidate"`
	Composed           []batchCommit             `json:"composed"`
	LeftOut            []batchLeftOut            `json:"leftOut"`
	Migrations         *batchMigrations          `json:"migrations,omitempty"`
	Verification       *kinds.Verification       `json:"verification,omitempty"`
	RoundVerifications []kinds.RoundVerification `json:"roundVerifications,omitempty"`
}

// batchMigrations is how a batch checked its tasks' migrations: the directory of goose migrations the project file at
// the batch base declares, origin's commit they were checked against, and why origin was not read when it was not, in
// which case nothing was checked.
type batchMigrations struct {
	Dir    string `json:"dir"`
	Origin string `json:"origin,omitempty"`
	Unread string `json:"unread,omitempty"`
}

// batchOriginLimit bounds the read of origin's main a batch's prepare makes for its migration check, so an origin that
// does not answer holds the interpreter's pass no longer than this.
const batchOriginLimit = time.Minute

// batchCommit is a task that became a commit of the candidate.
type batchCommit struct {
	Task   int64  `json:"task"`
	Commit string `json:"commit"`
}

// batchLeftOut is a task that did not compose, and why. Conflicts are the paths its merge conflicted at, or the
// migrations it adds whose versions origin's main uses for other files, which a task left out for a conflict or a
// collision is sent back for; a result claimed before they were stored has none.
type batchLeftOut struct {
	Task      int64    `json:"task"`
	Reason    string   `json:"reason"`
	Conflicts []string `json:"conflicts,omitempty"`
}

// prepareBatch composes the batch of an integrate run and pins the candidate under the run. The batch composes on the
// epic's batch base (batchBase), and holds, with the tasks act names, each task whose work a failed batch composed and
// the batch base does not hold (strandedTasks), so that work is composed again or left out with its reason, never
// lost. A stranded task that a peer of its integration group blocks (kinds.GroupBlockers) keeps its claim on the failed
// batch, and the batch that takes the peer composes it. The tasks compose in the order composeOrder gives: a producer
// before its consumer, and otherwise in seq order. A task that adds a migration whose version origin's main or the batch base uses for another file is left out for its
// task integrator to renumber (batchMigrationsOf, collidingTasks). It claims the batch with the candidate, the refs as
// they are now and the result compose made, and claims every task of the batch: the tasks act names, and each stranded
// task, whose claim on its failed batch the claim moves to this one, so a failed batch never holds a task that a later
// batch composed.
func (r *Runner) prepareBatch(ctx context.Context, epic store.ChangeRow, act Action) error {
	host, err := r.hostOf(epic)
	if err != nil {
		return err
	}
	base, err := batchBase(ctx, host, epic)
	if err != nil {
		return err
	}
	runs, err := r.store.NodeRuns(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("read node runs of epic %s: %w", epic.ID, err)
	}
	stranded, err := strandedTasks(ctx, host, epic, runs, act.Path, base)
	if err != nil {
		return err
	}
	stranded = slices.DeleteFunc(stranded, func(seq int64) bool {
		task, _ := taskBySeq(epic.Tasks, seq)
		return len(kinds.GroupBlockers(task, kinds.Rows{Epic: epic, Runs: runs}, act.Path)) > 0
	})
	seqs := slices.Concat(stranded, act.Tasks)
	slices.Sort(seqs)
	seqs = slices.Compact(seqs)
	order, err := composeOrder(epic.Tasks, seqs)
	if err != nil {
		return fmt.Errorf("order batch of node %s: %w", act.Path, err)
	}
	tasks, err := batchTasks(epic, order)
	if err != nil {
		return err
	}
	checked, err := r.batchMigrationsOf(ctx, host, epic, act.Run, base)
	if err != nil {
		return err
	}
	tasks, collided, err := collidingTasks(ctx, host, epic.Repository, checked, base, tasks)
	if err != nil {
		return fmt.Errorf("check the migrations of the batch of node %s: %w", act.Path, err)
	}
	result, err := compose.Compose(ctx, host, epic.Repository, base, tasks, candidateRef(epic, act.Run))
	if err != nil {
		return fmt.Errorf("compose batch of node %s: %w", act.Path, err)
	}
	result.LeftOut = append(result.LeftOut, collided...)
	joined, err := joinedBatch(ctx, host, epic, runs, base)
	if err != nil {
		return err
	}
	encoded, err := encodeBatch(result, checked, joined)
	if err != nil {
		return fmt.Errorf("encode batch of node %s: %w", act.Path, err)
	}
	refs, err := r.refSnapshot(ctx, epic)
	if err != nil {
		return err
	}
	if err = r.store.ClaimBatch(
		ctx, epic.ID, act.Path, act.Run.Attempt, result.Candidate, refs, encoded, seqs,
	); err != nil {
		return fmt.Errorf("claim batch of node %s: %w", act.Path, err)
	}
	return nil
}

// batchBase returns the commit the next batch of epic composes on, which always builds on the epic's stored base: the
// stored base when the epic has no candidate, and otherwise the candidate joined with the stored base (compose.Join),
// which is the candidate when it builds on the stored base and the merge of the stored base into it when it does not.
// A candidate that does not merge with the stored base gives the stored base, and the work of the candidate's tasks
// that the stored base lacks is then composed again (strandedTasks).
func batchBase(ctx context.Context, host hostexec.Host, epic store.ChangeRow) (string, error) {
	if epic.Candidate == "" {
		return epic.StoredBase, nil
	}
	joined, ok, err := compose.Join(ctx, host, epic.Repository, epic.StoredBase, epic.Candidate, joinPrefix(epic))
	if err != nil {
		return "", fmt.Errorf(
			"join candidate %s of epic %s with its stored base %s: %w", epic.Candidate, epic.ID, epic.StoredBase, err,
		)
	}
	if !ok {
		return epic.StoredBase, nil
	}
	return joined, nil
}

// joinedBatch returns the revision of the newest failed batch among runs whose work base holds and the stored base of
// epic does not, when base is a merge of the two (compose.Join) and so no batch's own revision. It returns "" for any
// other base. The batch composed on base records it, so the work below the merge is still found by run
// (kinds.IncompleteGroups).
func joinedBatch(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, runs []store.NodeRun, base string,
) (string, error) {
	if base == epic.StoredBase {
		return "", nil
	}
	failed := make(map[string]bool)
	for _, run := range runs {
		if run.Kind == kindIntegrate && run.State == store.NodeEnded && run.Outcome == outcomeFailed &&
			run.Revision != "" {
			failed[run.Revision] = true
		}
	}
	// A failed candidate used directly already names its ancestry.
	if len(failed) == 0 || failed[base] {
		return "", nil
	}
	out, err := gitOutput(ctx, host, epic.Repository, "rev-list", "--topo-order", base, "^"+epic.StoredBase)
	if err != nil {
		return "", fmt.Errorf("list the work of batch base %s above the stored base %s: %w", base, epic.StoredBase, err)
	}
	for commit := range strings.FieldsSeq(out) {
		if failed[commit] {
			return commit, nil
		}
	}
	return "", nil
}

// strandedTasks returns, in seq order, the done tasks of epic whose work a failed batch composed and base does not
// hold: the integrate run that claimed the task ended failed, no other integrate run that composed it is still running
// or parked, and no commit an integrate run composed it into since a send_back last reopened it is base or an ancestor
// of it. An open task is not stranded: a send_back reopened it, and its work is the next batch's to compose. A failed batch whose
// revision did not join the stored base, or whose candidate a passed batch cleared without holding it, leaves such
// tasks. The integrate run at path, the one being prepared, is not read.
func strandedTasks(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, runs []store.NodeRun, path, base string,
) ([]int64, error) {
	batches := readBatches(runs, path)
	var stranded []int64
	for _, task := range epic.Tasks {
		commits, ok := batches.failedWork(task)
		if !ok {
			continue
		}
		held, err := holdsAny(ctx, host, epic.Repository, base, commits)
		if err != nil {
			return nil, err
		}
		if !held {
			stranded = append(stranded, task.Seq)
		}
	}
	return stranded, nil
}

// startStranded returns, in seq order, the done tasks of epic whose work a failed batch composed and the base a fresh
// task starts on does not hold (strandedTasks). That base is the epic's candidate when it has one, and otherwise the
// branch tip, as decideFresh starts a task. No run is skipped. An epic with no branch returns none, since no task starts
// without one. The branch is read on host, the host the epic lives on.
func startStranded(
	ctx context.Context,
	host hostexec.Host,
	epic store.ChangeRow,
	runs []store.NodeRun,
) ([]int64, error) {
	tip, ok, err := build.BranchTip(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return nil, fmt.Errorf("read branch of epic %s: %w", epic.ID, err)
	}
	if !ok {
		return nil, nil
	}
	base := epic.Candidate
	if base == "" {
		base = tip
	}
	return strandedTasks(ctx, host, epic, runs, "", base)
}

// batches is what strandedTasks reads of an epic's integrate runs: each run by its path, the commits the runs composed
// each task into with the start of the run that composed it, and the tasks a run that has not ended composed.
type batches struct {
	runs     map[string]store.NodeRun
	commits  map[int64][]composedCommit
	inFlight map[int64]bool
}

// composedCommit is a commit an integrate run composed a task into, and when that run started.
type composedCommit struct {
	commit  string
	started time.Time
}

// readBatches returns the batches of the integrate runs among runs, all but the one at path. A run whose result is not
// a batch result composed nothing.
func readBatches(runs []store.NodeRun, path string) batches {
	read := batches{
		runs: make(map[string]store.NodeRun), commits: make(map[int64][]composedCommit), inFlight: make(map[int64]bool),
	}
	for _, run := range runs {
		if run.Kind != kindIntegrate || run.Path == path {
			continue
		}
		read.runs[run.Path] = run
		var result batchResult
		if json.Unmarshal([]byte(run.Result), &result) != nil {
			continue
		}
		for _, composed := range result.Composed {
			read.commits[composed.Task] = append(
				read.commits[composed.Task], composedCommit{commit: composed.Commit, started: run.Started},
			)
			read.inFlight[composed.Task] = read.inFlight[composed.Task] || run.State != store.NodeEnded
		}
	}
	return read
}

// commitsSince returns the commits the integrate runs composed task into since a send_back last reopened it. A run that
// started at or before that reopen composed the task's work from before it, which the task no longer holds, so a base
// that holds such a commit does not hold the task's correction.
func (b batches) commitsSince(task store.ChangeTask) []string {
	reopened := reopenedAt(task)
	var commits []string
	for _, composed := range b.commits[task.Seq] {
		if composed.started.After(reopened) {
			commits = append(commits, composed.commit)
		}
	}
	return commits
}

// reopenedAt returns when a send_back last reopened task, or the zero time when none did.
func reopenedAt(task store.ChangeTask) time.Time {
	var at time.Time
	for _, version := range task.Versions {
		if version.Source == store.SourceSendBack {
			at = version.Created
		}
	}
	return at
}

// failedWork returns the commits the integrate runs composed task into since it was last reopened, and true, when task is
// done, the run that claimed it ended failed, and no run that composed it is still running or parked.
func (b batches) failedWork(task store.ChangeTask) ([]string, bool) {
	claim, claimed := b.runs[task.Batch]
	failed := claimed && claim.State == store.NodeEnded && claim.Outcome == outcomeFailed
	commits := b.commitsSince(task)
	if task.Status != taskDone || !failed || b.inFlight[task.Seq] || len(commits) == 0 {
		return nil, false
	}
	return commits, true
}

// holdsAny reports whether one of commits is base or an ancestor of it, in repo on host.
func holdsAny(ctx context.Context, host hostexec.Host, repo, base string, commits []string) (bool, error) {
	for _, commit := range commits {
		held, err := isAncestor(ctx, host, repo, commit, base)
		if err != nil {
			return false, fmt.Errorf("check that %s holds %s: %w", base, commit, err)
		}
		if held {
			return true, nil
		}
	}
	return false, nil
}

// joinPrefix returns the namespace a merge of an epic's stored base into its candidate is pinned under, each merge by
// its own id (compose.Join).
func joinPrefix(epic store.ChangeRow) string {
	return fmt.Sprintf("refs/orrery/%s/join/", build.Slug(epic.ID))
}

// composeOrder returns the tasks seqs name, in the order a batch composes them: each task after every task of the batch
// that it depends on, directly or through another batch task, and otherwise the lowest seq first. An entry of depends_on
// that names a task outside the batch orders nothing. seqs is in seq order and holds no task twice. Tasks that depend on
// one another in a cycle have no order, so the batch is refused.
func composeOrder(tasks []store.ChangeTask, seqs []int64) ([]int64, error) {
	waiting, dependents := batchWaits(tasks, seqs)
	ready := slices.DeleteFunc(slices.Clone(seqs), func(seq int64) bool { return waiting[seq] > 0 })
	order := make([]int64, 0, len(seqs))
	for len(ready) > 0 {
		slices.Sort(ready)
		next := ready[0]
		ready = ready[1:]
		order = append(order, next)
		for _, dependent := range dependents[next] {
			waiting[dependent]--
			if waiting[dependent] == 0 {
				ready = append(ready, dependent)
			}
		}
	}
	if len(order) < len(seqs) {
		return nil, fmt.Errorf(
			"tasks %v have no order: their depends_on forms a cycle", blockedSeqs(seqs, waiting),
		)
	}
	return order, nil
}

// batchWaits returns, for each task of seqs, the number of batch tasks it depends on, and for each batch task, the
// tasks that depend on it directly. A depends_on entry that names a task outside seqs is not counted.
func batchWaits(tasks []store.ChangeTask, seqs []int64) (map[int64]int, map[int64][]int64) {
	inBatch := make(map[int64]bool, len(seqs))
	for _, seq := range seqs {
		inBatch[seq] = true
	}
	waiting := make(map[int64]int, len(seqs))
	dependents := make(map[int64][]int64, len(seqs))
	for _, task := range tasks {
		if !inBatch[task.Seq] {
			continue
		}
		for _, dep := range task.DependsOn {
			if inBatch[dep] {
				waiting[task.Seq]++
				dependents[dep] = append(dependents[dep], task.Seq)
			}
		}
	}
	return waiting, dependents
}

// blockedSeqs returns the tasks of seqs that still wait on another task, in seq order.
func blockedSeqs(seqs []int64, waiting map[int64]int) []int64 {
	var blocked []int64
	for _, seq := range seqs {
		if waiting[seq] > 0 {
			blocked = append(blocked, seq)
		}
	}
	return blocked
}

// batchTasks returns the tasks seqs name, in that order, as compose takes them: each with the base it was built on and
// the revision that holds its work.
func batchTasks(epic store.ChangeRow, seqs []int64) ([]compose.Task, error) {
	tasks := make([]compose.Task, 0, len(seqs))
	for _, seq := range seqs {
		i := slices.IndexFunc(epic.Tasks, func(task store.ChangeTask) bool { return task.Seq == seq })
		if i < 0 {
			return nil, fmt.Errorf("task %d of epic %s is not stored", seq, epic.ID)
		}
		task := epic.Tasks[i]
		tasks = append(tasks, compose.Task{Seq: seq, Base: task.Build.Base, Revision: task.Build.Revision})
	}
	return tasks, nil
}

// candidateRef returns the ref the candidate of a batch is pinned under. It is named by the run and its attempt, so a
// restarted attempt pins its own candidate.
func candidateRef(epic store.ChangeRow, run store.NodeRun) string {
	return fmt.Sprintf("refs/orrery/%s/candidate/%s-%d", build.Slug(epic.ID), run.ID, run.Attempt)
}

// encodeBatch returns result, with checked, how the batch checked its tasks' migrations, and joined, the failed batch its
// base merges (joinedBatch), as the JSON an integrate run claims its batch with. Its lists are never null, and a check
// with no directory is left out.
func encodeBatch(result compose.Result, checked batchMigrations, joined string) (string, error) {
	out := batchResult{
		Base: result.Base, Joined: joined, Candidate: result.Candidate,
		Composed: make([]batchCommit, 0, len(result.Composed)),
		LeftOut:  make([]batchLeftOut, 0, len(result.LeftOut)),
	}
	if checked.Dir != "" {
		out.Migrations = &checked
	}
	for _, composed := range result.Composed {
		out.Composed = append(out.Composed, batchCommit{Task: composed.Seq, Commit: composed.Commit})
	}
	for _, left := range result.LeftOut {
		out.LeftOut = append(out.LeftOut, batchLeftOut{Task: left.Seq, Reason: left.Reason, Conflicts: left.Conflicts})
	}
	data, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("encode batch result: %w", err)
	}
	return string(data), nil
}

// composedRound returns result, the result an integrate run claimed its batch with, with task moved from the tasks it left
// out to the tasks it composed, into commit. It is the result a round writes when its merged commit composes the task, so
// the task is no longer left out, and sendBacks never sends it back. The verification choices result records stay.
func composedRound(result string, seq int64, commit string, reports ...string) (string, error) {
	var batch batchResult
	if err := json.Unmarshal([]byte(result), &batch); err != nil {
		return "", fmt.Errorf("integrate result does not decode: %w", err)
	}
	out := batchResult{
		Base: batch.Base, Joined: batch.Joined, Candidate: batch.Candidate,
		RoundProofs: append(batch.RoundProofs, reports...),
		Composed:    slices.Concat(batch.Composed, []batchCommit{{Task: seq, Commit: commit}}),
		LeftOut:     make([]batchLeftOut, 0, len(batch.LeftOut)),
		Migrations:  batch.Migrations, Verification: batch.Verification, RoundVerifications: batch.RoundVerifications,
	}
	for _, left := range batch.LeftOut {
		if left.Task != seq {
			out.LeftOut = append(out.LeftOut, left)
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("encode batch result: %w", err)
	}
	return string(data), nil
}

// composedAny reports whether result, the result an integrate run claimed its batch with, names a task compose made
// into a commit. A result that is not a batch result names none.
func composedAny(result string) bool {
	var batch batchResult
	return json.Unmarshal([]byte(result), &batch) == nil && len(batch.Composed) > 0
}

// sendBacks returns every task result, the result an integrate run claimed its batch with, left out, each with the
// reason it was left out, so the batch's end sends each back to its implementer: a merge conflict, a migration
// collision, or a base the batch base does not build on alike. A result that is not a batch result sends none.
func sendBacks(result string) []store.BatchSendBack {
	var batch batchResult
	if json.Unmarshal([]byte(result), &batch) != nil {
		return nil
	}
	sends := make([]store.BatchSendBack, 0, len(batch.LeftOut))
	for _, left := range batch.LeftOut {
		sends = append(sends, store.BatchSendBack{Seq: left.Task, Reason: left.Reason})
	}
	return sends
}

// sendBackNoteMax and sendBackDiffMax bound the two parts a send_back reason adds to the reason compose gave a task whose
// task integrator rounds ended without composing it: how the rounds ended, and the candidate's change to its conflicted
// paths. With the compose line they fit store.TurnReasonMax, the most a task's failure keeps.
const (
	sendBackNoteMax = 384
	sendBackDiffMax = 448
)

// batchSendBacks returns the tasks act's run left out, as sendBacks gives them, each with the reason it is sent back
// for. A task whose task integrator rounds ended without composing it (kinds.TaskEnding) has that reason extended by
// sendBackReason, with the candidate's change to its conflicted paths since the merge base of the candidate and the
// task's revision. A task whose rounds did not end that way, such as one whose round's step never started, keeps the
// reason compose gave it. A task whose rounds ended on a round that repeated an earlier one also wakes the planner,
// with the rounds' history (kinds.RoundsStalled), since a rebuild that meets the same rounds would go round again. A
// task left out with no conflict, for its base, is rebuilt on the stored base when onStored, which is when the next
// batch composes on the stored base (store.BatchSendBack.OnStoredBase).
func (r *Runner) batchSendBacks(
	ctx context.Context, epic store.ChangeRow, act Action, onStored bool,
) ([]store.BatchSendBack, error) {
	sends := sendBacks(act.Run.Result)
	if len(sends) == 0 {
		return nil, nil
	}
	flow, err := r.store.EpicFlow(ctx, epic.ID)
	if err != nil {
		return nil, fmt.Errorf("read the integrate rounds of epic %s: %w", epic.ID, err)
	}
	steps, err := r.store.LabelledSteps(ctx, epic.ID, act.Path)
	if err != nil {
		return nil, fmt.Errorf("read the task integrator steps of node %s of epic %s: %w", act.Path, epic.ID, err)
	}
	rows := kinds.Rows{Rounds: flow.Rounds, Steps: steps}
	conflicts := conflictsOf(act.Run.Result)
	host, err := r.hostOf(epic)
	if err != nil {
		return nil, err
	}
	for i, send := range sends {
		sends[i].OnStoredBase = onStored && len(conflicts[send.Seq]) == 0
		if cause := kinds.RoundsStalled(rows, act.Run, send.Seq); cause != "" {
			sends[i].Trigger = &store.NodeTrigger{
				ID: roundsTriggerPrefix + store.NodeRunID(
					epic.ID,
					act.Path,
					act.Run.Attempt,
					fmt.Sprintf("T%d", send.Seq),
				),
				Cause: cause,
			}
		}
		ending := kinds.TaskEnding(rows, act.Run, send.Seq)
		if ending == "" {
			continue
		}
		task, found := taskBySeq(epic.Tasks, send.Seq)
		if !found {
			return nil, fmt.Errorf("task %d of epic %s is not stored", send.Seq, epic.ID)
		}
		base, change, diffErr := candidateChange(
			ctx, host, epic.Repository, act.Run.Revision, task.Build.Revision, conflicts[send.Seq],
		)
		if diffErr != nil {
			return nil, diffErr
		}
		sends[i].Reason = sendBackReason(send.Reason, ending, base, change)
	}
	return sends, nil
}

// roundsTriggerPrefix is the prefix of the id of the trigger that wakes the planner when a task's task integrator rounds
// ended on no progress (batchSendBacks).
const roundsTriggerPrefix = "rounds:"

// conflictsOf returns, by task, the paths each task result left out for a merge conflict conflicted at. A result that is not
// a batch result names none.
func conflictsOf(result string) map[int64][]string {
	conflicts := make(map[int64][]string)
	var batch batchResult
	if json.Unmarshal([]byte(result), &batch) != nil {
		return conflicts
	}
	for _, left := range batch.LeftOut {
		conflicts[left.Task] = left.Conflicts
	}
	return conflicts
}

// candidateChange returns the merge base of candidate and revision, the commit a merge of revision into candidate starts
// from, and the change candidate makes to paths since that base, as git diff prints it, both read in repo on host. It is
// the side a task's merge met.
func candidateChange(
	ctx context.Context, host hostexec.Host, repo, candidate, revision string, paths []string,
) (string, string, error) {
	out, err := gitOutput(ctx, host, repo, "merge-base", candidate, revision)
	if err != nil {
		return "", "", fmt.Errorf("find the merge base of %s and %s: %w", candidate, revision, err)
	}
	base := strings.TrimSpace(out)
	args := make([]string, 0, len(paths)+7)
	args = append(args, "--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", base, candidate, "--")
	args = append(args, paths...)
	change, err := gitOutput(ctx, host, repo, args...)
	if err != nil {
		return "", "", fmt.Errorf("diff candidate %s against its merge base %s: %w", candidate, base, err)
	}
	return base, change, nil
}

// sendBackReason returns the reason a task whose rounds ended without composing it is sent back for: conflict, the compose
// line that names its conflicted paths, then ending, how its rounds ended, then the candidate's change to those paths since
// base, cut to sendBackDiffMax bytes. A candidate that changes none of them since base says so. The reason is cut to
// store.TurnReasonMax.
func sendBackReason(conflict, ending, base, change string) string {
	changed := "the candidate changes none of the conflicted paths since the merge base " + base
	if diff := strings.TrimRight(change, "\n"); diff != "" {
		changed = fmt.Sprintf("the candidate's change to the conflicted paths since the merge base %s:\n%s",
			base, cutText(diff, sendBackDiffMax))
	}
	return cutText(conflict+"\n"+cutText(ending, sendBackNoteMax)+"\n"+changed, store.TurnReasonMax)
}

// settleBatch carries out the end of an integrate run as the pass decided it (endBatch), unless the run's candidate has
// landed: every check of it passed, and the branch is there already, as a restart between the branch's move and the
// batch's end leaves it. A peer sent back since then does not take the group off the branch, so the advance is finished
// under the same proof, and the peer's correction lands on it later.
func (r *Runner) settleBatch(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if act.Work != kinds.ActAdvance {
		return r.endBatch(ctx, epic, act, at)
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return err
	}
	tip, ok, err := build.BranchTip(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return fmt.Errorf("read branch of epic %s: %w", epic.ID, err)
	}
	if !ok || tip != act.Run.Revision {
		return r.endBatch(ctx, epic, act, at)
	}
	// The branch contains a contribution the Planner has since withdrawn.
	// Report the actual landing even though the correction is still open.
	p := pass{rows: kinds.Rows{Epic: epic}}
	act.Outcome = outcomePassed
	act.Output = "the branch reached the candidate before this end was recorded, and since then " + act.Output
	act.Trigger = p.batchTrigger(act.Run, act.Outcome, act.Output)
	return r.advance(ctx, epic, act, at)
}

// incompleteGroups returns why the candidate of run may not advance or be built on (kinds.IncompleteGroups), read from
// epic and its stored node runs. A fresh batch of independent tasks reads no run.
func (r *Runner) incompleteGroups(ctx context.Context, epic store.ChangeRow, run store.NodeRun) ([]string, error) {
	if !kinds.InheritsCandidate(run, epic) &&
		!slices.ContainsFunc(epic.Tasks, func(task store.ChangeTask) bool { return task.IntegrationGroup != 0 }) {
		return nil, nil
	}
	runs, err := r.store.NodeRuns(ctx, epic.ID)
	if err != nil {
		return nil, fmt.Errorf("read node runs of epic %s: %w", epic.ID, err)
	}
	return kinds.IncompleteGroups(run, kinds.Rows{Epic: epic, Runs: runs}), nil
}

// endBatch ends the integrate run of act, which ended without an advance, with its outcome, and keeps the epic's
// candidate on its stored base. A failed run that composed a task leaves as the candidate its revision joined with the
// stored base (compose.Join): the revision itself when it builds on the stored base, and otherwise the merge of the
// stored base into it, as a batch composed on a stored base that a newer batch has since moved needs. A revision that
// does not merge with the stored base leaves the candidate as it is, and the next batch composes the run's tasks again
// (strandedTasks). So does a revision that holds an integration group in part (kinds.IncompleteGroups), which no other
// work may build on. Any other run ends with the candidate as it is.
func (r *Runner) endBatch(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	end := store.BatchEnd{
		Path: act.Path, Attempt: act.Attempt, Outcome: act.Outcome, Output: act.Output, Over: epic.StoredBase,
		Held: epic.Candidate,
	}
	keeps := act.Outcome == outcomeFailed && composedAny(act.Run.Result)
	if keeps {
		lacks, err := r.incompleteGroups(ctx, epic, act.Run)
		if err != nil {
			return err
		}
		keeps = len(lacks) == 0
	}
	if keeps {
		host, err := r.hostOf(epic)
		if err != nil {
			return err
		}
		joined, ok, err := compose.Join(ctx, host, epic.Repository, epic.StoredBase, act.Run.Revision, joinPrefix(epic))
		if err != nil {
			return fmt.Errorf("join batch %s with the stored base %s: %w", act.Path, epic.StoredBase, err)
		}
		if ok {
			end.Candidate = joined
		}
	}
	onStored, err := r.nextBaseIsStored(ctx, epic, end.Candidate)
	if err != nil {
		return err
	}
	if end.SendBacks, err = r.batchSendBacks(ctx, epic, act, onStored); err != nil {
		return err
	}
	if err = r.store.EndBatch(ctx, epic.ID, end, act.Trigger, at); err != nil {
		return fmt.Errorf("end batch %s: %w", act.Path, err)
	}
	return nil
}

// nextBaseIsStored reports whether the batch after a failed one that ends with candidate, the candidate its end sets or
// "" when it sets none, composes on the stored base: the end sets no candidate, and the epic's candidate, which it
// keeps, is none or does not join with the stored base (batchBase). A candidate the end sets builds on the stored base,
// so the next batch composes on it. A passed batch's candidate builds on the stored base it moves to, or is cleared.
func (r *Runner) nextBaseIsStored(ctx context.Context, epic store.ChangeRow, candidate string) (bool, error) {
	if candidate != "" {
		return false, nil
	}
	if epic.Candidate == "" {
		return true, nil
	}
	host, err := r.hostOf(epic)
	if err != nil {
		return false, err
	}
	base, err := batchBase(ctx, host, epic)
	if err != nil {
		return false, err
	}
	return base == epic.StoredBase, nil
}

// capture starts the captures of the Requirements an integrate run's action names, at its candidate, in the green phase.
func (r *Runner) capture(ctx context.Context, epic store.ChangeRow, act Action) error {
	if r.evidence == nil {
		return missingService("evidence")
	}
	return r.runItems(ctx, epic, act, evidence.PhaseGreen)
}

// advance moves the epic's branch from the stored base to the candidate of a batch that is green. A branch already at the
// candidate is one a restart left after it moved the branch, so the batch ends passed without a move. A branch that is
// at another commit, or checked out in a worktree, is not moved: the batch parks, and the epic with it, told why. The
// batch's revision becomes the stored base. An epic candidate that the revision does not hold, which a failed batch
// leaves while this batch was composed on an older base, stays the candidate joined with the new stored base
// (compose.Join), so its work is kept on a candidate that builds on the stored base. One that does not merge with the
// revision is cleared, and the next batch composes its tasks again (strandedTasks).
func (r *Runner) advance(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	report, err := r.compositionProof(ctx, epic, act, compositionTarget{stage: kindIntegrate, commit: act.Run.Revision})
	report, err = compositionOutcome(ctx, report, err)
	if err != nil || report.waiting && !report.failed {
		return err
	}
	act.Output += report.text
	if report.failed {
		p := pass{rows: kinds.Rows{Epic: epic}}
		return r.endBatch(ctx, epic, p.batch(act.Run, kinds.Action{Outcome: outcomeFailed, Output: act.Output}), at)
	}
	return r.advanceVerifiedBatch(ctx, epic, act, at)
}

func (r *Runner) advanceVerifiedBatch(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	host, err := r.hostOf(epic)
	if err != nil {
		return fmt.Errorf("read branch of epic %s: %w", epic.ID, err)
	}
	tip, ok, err := build.BranchTip(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return fmt.Errorf("read branch of epic %s: %w", epic.ID, err)
	}
	if !ok {
		return fmt.Errorf("epic %s has no branch", epic.ID)
	}
	if tip != act.Run.Revision {
		reason, blockErr := advanceBlock(ctx, host, epic, tip, act.Run.Revision)
		if blockErr != nil {
			return blockErr
		}
		if reason != "" {
			return r.parkBatch(ctx, epic, act, reason, at)
		}
		// The batch owns its new claims until it ends. Only inherited
		// contributions can be reopened while its proof runs.
		if stopped, checkErr := r.checkInherited(ctx, epic, act, at); stopped || checkErr != nil {
			return checkErr
		}
		if err = compose.Advance(
			ctx, host, epic.Repository, build.BranchRef(epic.ID), act.Run.Revision, epic.StoredBase,
		); err != nil {
			return fmt.Errorf("advance epic %s to %s: %w", epic.ID, act.Run.Revision, err)
		}
	}
	sends, err := r.batchSendBacks(ctx, epic, act, false)
	if err != nil {
		return err
	}
	end := store.BatchEnd{
		Path: act.Path, Attempt: act.Run.Attempt, Outcome: outcomePassed, Output: act.Output, Over: act.Run.Revision,
		Held: epic.Candidate, SendBacks: sends,
	}
	if epic.Candidate != "" {
		joined, joins, joinErr := compose.Join(
			ctx, host, epic.Repository, act.Run.Revision, epic.Candidate, joinPrefix(epic),
		)
		if joinErr != nil {
			return fmt.Errorf("join candidate %s of epic %s with %s: %w", epic.Candidate, epic.ID,
				act.Run.Revision, joinErr)
		}
		if joins {
			end.Candidate = joined
		}
	}
	if err = r.store.EndBatch(ctx, epic.ID, end, act.Trigger, at); err != nil {
		return fmt.Errorf("end batch %s: %w", act.Path, err)
	}
	return nil
}

// advanceBlock returns why the epic's branch, at tip, may not move to candidate: it is not at the stored base, candidate
// does not build on it, so the move would drop what the branch holds, or it is checked out in a worktree on host. It
// returns "" when the branch may move.
func advanceBlock(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, tip, candidate string,
) (string, error) {
	slug := build.Slug(epic.ID)
	if tip != epic.StoredBase {
		return fmt.Sprintf("epic/%s moved: at %s, not the stored base %s", slug, tip, epic.StoredBase), nil
	}
	builds, err := isAncestor(ctx, host, epic.Repository, tip, candidate)
	if err != nil {
		return "", fmt.Errorf("compare candidate %s with epic/%s: %w", candidate, slug, err)
	}
	if !builds {
		return fmt.Sprintf("epic/%s is at %s, which the candidate %s does not build on, so it was not moved", slug, tip,
			candidate), nil
	}
	checked, err := build.BranchCheckedOut(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return "", fmt.Errorf("read worktrees of epic %s: %w", epic.ID, err)
	}
	if checked {
		return fmt.Sprintf("epic/%s is checked out in a worktree, so it was not moved", slug), nil
	}
	return "", nil
}

// parkBatch parks the batch at the run of act, and the epic with it as a branch park, for reason, which the planner
// answers.
func (r *Runner) parkBatch(ctx context.Context, epic store.ChangeRow, act Action, reason string, at time.Time) error {
	err := r.store.ParkNode(
		ctx, epic.ID, act.Path, act.Run.Attempt, outcomeFailed, reason, store.ParkClassBranch, reason, at,
	)
	if err != nil {
		return fmt.Errorf("park batch %s: %w", act.Path, err)
	}
	return nil
}

// Only inherited work can change under this batch's running proof.
// Reconcile it before the Git effect, keeping the old base on a withdrawal.
func (r *Runner) checkInherited(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) (bool, error) {
	if !kinds.InheritsCandidate(act.Run, epic) {
		return false, nil
	}
	now, err := r.store.Epic(ctx, epic.ID)
	if err != nil {
		return false, fmt.Errorf("read epic %s: %w", epic.ID, err)
	}
	lacks, err := r.incompleteGroups(ctx, now, act.Run)
	if err != nil || len(lacks) == 0 {
		return false, err
	}
	p := pass{rows: kinds.Rows{Epic: now}}
	return true, r.endBatch(ctx, now, p.batch(act.Run, kinds.Action{
		Outcome: outcomeFailed, Output: strings.Join(append(lacks, act.Output), "\n"),
	}), at)
}

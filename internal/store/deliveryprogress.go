package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lib/pq"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// DeliveryProgress supplements the caller's full ChangeRow. Contract, Version and Plan identify
// its last recorded membership, which need not be the current Plan or an owner acceptance.
// Starts counts recorded model steps once, including open steps, excluding start faults.
// A blank role is unrecorded. ImplementTimes covers ended writing steps only.
type DeliveryProgress struct {
	Change         string                  `json:"change"`
	WaitingFor     []string                `json:"waitingFor,omitempty"`
	Blocking       []string                `json:"blocking,omitempty"`
	Phase          string                  `json:"phase"`
	Contract       string                  `json:"contract,omitempty"`
	Version        int64                   `json:"version,omitempty"`
	Plan           int64                   `json:"plan,omitempty"`
	Created        time.Time               `json:"created,omitzero"`
	At             time.Time               `json:"at"`
	Starts         int64                   `json:"starts"`
	ByRole         map[string]int64        `json:"byRole"`
	Previous       *ProgressDelta          `json:"previous,omitempty"`
	Tasks          map[string]int          `json:"tasks"`
	Integrated     []int64                 `json:"integrated,omitempty"`
	Retained       []int64                 `json:"retained,omitempty"`
	Unconfirmed    []int64                 `json:"unconfirmed,omitempty"`
	Waits          []ProgressWait          `json:"waits,omitempty"`
	Captures       []int64                 `json:"captures,omitempty"`
	Judged         []int64                 `json:"judged,omitempty"`
	Paused         bool                    `json:"paused,omitempty"`
	Parked         bool                    `json:"parked,omitempty"`
	Questions      int64                   `json:"questions,omitempty"`
	Ledger         DeliveryLedger          `json:"-"`
	StandingWait   *Wait                   `json:"-"`
	ImplementTimes map[int64]time.Duration `json:"-"`
}

// ProgressDelta counts starts and still-current results strictly after the last successful turn.
// The store timestamps have second precision. Starts tied with the decision have no known order.
type ProgressDelta struct {
	Turn       int64     `json:"turn"`
	At         time.Time `json:"at"`
	Seconds    int64     `json:"seconds"`
	Starts     int64     `json:"starts"`
	SameSecond int64     `json:"sameSecond,omitempty"`
	Integrated int       `json:"integrated"`
	Captures   int       `json:"captures"`
	Judged     int       `json:"judged"`
}

// ProgressWait names only prerequisites that currently hold an open task. A composed
// commit from a failed batch needs a reachability check before reporting a depends_on wait.
type ProgressWait struct {
	Task       int64   `json:"task"`
	DependsOn  []int64 `json:"dependsOn,omitempty"`
	AfterTasks []int64 `json:"afterTasks,omitempty"`
	Unknown    []int64 `json:"unknown,omitempty"`
	Held       string  `json:"held,omitempty"`
	Question   int64   `json:"question,omitempty"`
}

// DeliveryProgress reads narrow aggregates and current pointers only. In particular,
// no step prompt, check output, proof history or delivery graph is loaded for this read.
func (s *Store) DeliveryProgress(ctx context.Context, change ChangeRow, at time.Time) (DeliveryProgress, error) {
	if change.ID == "" {
		return DeliveryProgress{}, ErrNoEpic
	}
	return s.deliveryProgress(ctx, change, at, false)
}

// LiveDeliveryProgress reads the operational snapshot without loading the
// Change specification, turn decisions, reviews or historical evidence.
func (s *Store) LiveDeliveryProgress(ctx context.Context, id string, at time.Time) (DeliveryProgress, error) {
	return s.deliveryProgress(ctx, ChangeRow{ID: id}, at, true)
}

func (s *Store) deliveryProgress(
	ctx context.Context, change ChangeRow, at time.Time, live bool,
) (DeliveryProgress, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return DeliveryProgress{}, fmt.Errorf("begin progress read: %w", err)
	}
	if live {
		if err = readProgressInputs(ctx, tx, &change); err != nil {
			return DeliveryProgress{}, errors.Join(err, tx.Rollback())
		}
	}
	p := DeliveryProgress{
		Change: change.ID, Phase: change.Phase, Created: change.Created, At: at,
		ByRole: map[string]int64{}, ImplementTimes: map[int64]time.Duration{}, Tasks: map[string]int{},
		Paused: change.Paused, Parked: change.Parked != "", Questions: change.OpenQuestions,
	}
	// Turns are in sequence order. A failed or freed turn made no plan.
	for _, turn := range slices.Backward(change.Turns) {
		if turn.State == turnSucceeded {
			if !turn.Ended.IsZero() && !turn.Ended.After(at) {
				p.Previous = &ProgressDelta{Turn: turn.Seq, At: turn.Ended, Seconds: at.Unix() - turn.Ended.Unix()}
			}
			break
		}
	}
	if err = p.read(ctx, tx, change, live); err != nil {
		return DeliveryProgress{}, errors.Join(fmt.Errorf("progress for %s: %w", change.ID, err), tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return DeliveryProgress{}, fmt.Errorf("end progress read: %w", err)
	}
	return p, nil
}

const progressAgreementSQL = `SELECT contract,version,revision FROM delivery_changes
 WHERE change_id=$1 ORDER BY revision DESC LIMIT 1`

func (p *DeliveryProgress) read(ctx context.Context, tx *sql.Tx, change ChangeRow, live bool) error {
	err := tx.QueryRowContext(ctx, progressAgreementSQL, p.Change).Scan(&p.Contract, &p.Version, &p.Plan)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read agreement link: %w", err)
	}
	if p.Contract != "" {
		if opErr := p.readChangeHolds(ctx, tx); opErr != nil {
			return opErr
		}
	}
	wait, found, err := standingWaitIn(ctx, sqlcgen.New(tx), p.Change)
	if err != nil {
		return err
	}
	if found {
		p.StandingWait = &wait
	}
	if opErr := p.readStarts(ctx, tx, change.Tasks); opErr != nil {
		return opErr
	}
	if opErr := p.readTasks(ctx, tx, change); opErr != nil {
		return opErr
	}
	receipts, err := p.readReceipts(ctx, tx, change.Tasks, live)
	if err != nil {
		return err
	}
	if !live {
		return nil
	}
	p.Ledger = DeliveryLedger{Candidate: change.Candidate, Tasks: make(map[int64]LedgerTask, len(change.Tasks))}
	assigned, err := readAssignedProofs(ctx, tx, change.ID)
	if err != nil {
		return err
	}
	for _, task := range change.Tasks {
		entry := ledgerTaskOf(task, receipts)
		if task.DirectAssignment() && len(entry.Proofs) != 0 {
			entry.Subjects = assigned[change.ID].subjects
		}
		p.Ledger.Tasks[task.Seq] = entry
	}
	return p.Ledger.readLinks(ctx, tx, change.ID)
}

// An edge in a Plan is not a live wait. The dependent must still be held
// under that Plan and the predecessor must still be unshipped.
const progressHoldsSQL = `SELECT h.epic,pre.id,pre.phase FROM delivery_changes m
 JOIN delivery_holds h ON h.epic=m.change_id AND h.revision=m.revision
 JOIN epics e ON e.id=h.epic AND e.phase='held'
 CROSS JOIN LATERAL json_array_elements_text(h.predecessors::json) AS need(id)
 JOIN epics pre ON pre.id=need.id
 WHERE m.contract=$1 AND m.revision=(SELECT max(revision) FROM delivery_plans WHERE contract=$1)
 AND (h.epic=$2 OR pre.id=$2) ORDER BY h.epic,pre.id`

func (p *DeliveryProgress) readChangeHolds(ctx context.Context, tx *sql.Tx) (err error) {
	rows, err := tx.QueryContext(ctx, progressHoldsSQL, p.Contract, p.Change)
	if err != nil {
		return fmt.Errorf("list delivery holds: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var held, prev, phase string
		if err = rows.Scan(&held, &prev, &phase); err != nil {
			return fmt.Errorf("read delivery hold: %w", err)
		}
		if ShippedPhase(phase) {
			continue
		}
		if held == p.Change {
			p.WaitingFor = append(p.WaitingFor, prev)
		} else {
			p.Blocking = append(p.Blocking, held)
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("read progress: %w", err)
	}
	return nil
}

// Group by task only where the existing done-task time display needs it. No joins
// to turns, tasks, claims or verdicts can multiply a start.
const progressStartsSQL = `SELECT role,CASE WHEN role='implementer' AND NOT read_only THEN task ELSE '' END,
 count(*), count(*) FILTER (WHERE started>$2), count(*) FILTER (WHERE started=$2),
 sum(CASE WHEN ended>started THEN ended-started ELSE 0 END)
 FROM steps WHERE epic=$1 AND fault<>$3 GROUP BY 1,2`

func (p *DeliveryProgress) readStarts(ctx context.Context, tx *sql.Tx, tasks []ChangeTask) (err error) {
	var since int64
	if p.Previous != nil {
		since = p.Previous.At.Unix()
	}
	labels := make(map[string]int64, len(tasks))
	for _, task := range tasks {
		labels[fmt.Sprintf("T%d", task.Seq)] = task.Seq
	}
	rows, err := tx.QueryContext(ctx, progressStartsSQL, p.Change, since, StepFaultStart)
	if err != nil {
		return fmt.Errorf("count model starts: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var role, label string
		var starts, delta, ties, seconds int64
		if err = rows.Scan(&role, &label, &starts, &delta, &ties, &seconds); err != nil {
			return fmt.Errorf("read model starts: %w", err)
		}
		p.Starts += starts
		p.ByRole[role] += starts
		if seq, ok := labels[label]; ok {
			p.ImplementTimes[seq] = time.Duration(seconds) * time.Second
		}
		if p.Previous != nil {
			p.Previous.Starts += delta
			p.Previous.SameSecond += ties
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("read progress: %w", err)
	}
	return nil
}

// Look up only the batches still named by done tasks. Decode a shared batch once.
const progressBatchesSQL = `SELECT path,outcome,ended,result FROM epic_node_runs
 WHERE epic=$1 AND path=ANY($2::text[]) AND kind='integrate' AND state='ended'`

type progressBatch struct {
	passed   bool
	ended    int64
	composed map[int64]bool
}

func progressBatches(
	ctx context.Context,
	tx *sql.Tx,
	change string,
	paths []string,
) (_ map[string]progressBatch, err error) {
	batches := make(map[string]progressBatch, len(paths))
	if len(paths) == 0 {
		return batches, nil
	}
	rows, err := tx.QueryContext(ctx, progressBatchesSQL, change, pq.Array(paths))
	if err != nil {
		return nil, fmt.Errorf("read current batches: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var path, outcome, raw string
		var ended int64
		if err = rows.Scan(&path, &outcome, &ended, &raw); err != nil {
			return nil, fmt.Errorf("read batch: %w", err)
		}
		var result batchComposition
		if json.Unmarshal([]byte(raw), &result) != nil {
			continue
		}
		b := progressBatch{passed: outcome == nodePassedOutcome, ended: ended, composed: map[int64]bool{}}
		for _, item := range result.Composed {
			b.composed[item.Task] = true
		}
		batches[path] = b
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read batches: %w", err)
	}
	return batches, nil
}

func (p *DeliveryProgress) readTasks(ctx context.Context, tx *sql.Tx, change ChangeRow) error {
	tasks := change.Tasks
	paths := make([]string, 0, len(tasks))
	splits := TaskSplits{}
	for _, task := range tasks {
		p.Tasks[task.Status]++
		if task.Status == taskDone && task.Batch != "" {
			paths = append(paths, task.Batch)
		}
		if task.Status == TaskSplit {
			splits[task.Seq] = nil
		}
	}
	batches, err := progressBatches(ctx, tx, p.Change, paths)
	if err != nil {
		return err
	}
	composed := map[int64]progressBatch{}
	for _, task := range tasks {
		if _, retired := splits[task.SplitFrom]; retired {
			splits[task.SplitFrom] = append(splits[task.SplitFrom], task.Seq)
		}
		b := batches[task.Batch]
		if task.Status == taskDone && b.composed[task.Seq] {
			composed[task.Seq] = b
		}
		p.recordWork(task, composed[task.Seq])
	}
	return p.readWaits(tasks, currentQuestions(change.Questions), splits, composed)
}

func (p *DeliveryProgress) readWaits(
	tasks []ChangeTask,
	questions map[int64]int64,
	splits TaskSplits,
	composed map[int64]progressBatch,
) error {
	for _, task := range tasks {
		if task.Status != taskOpen {
			continue
		}
		wait := p.currentHold(task, questions)
		if err := wait.dependencies(task, splits, composed); err != nil {
			return err
		}
		if wait.Held != "" || len(wait.DependsOn)+len(wait.AfterTasks)+len(wait.Unknown) > 0 {
			p.Waits = append(p.Waits, wait)
		}
	}
	return nil
}

func (p *DeliveryProgress) recordWork(task ChangeTask, b progressBatch) {
	switch {
	case b.passed:
		p.Integrated = append(p.Integrated, task.Seq)
		if p.Previous != nil && b.ended > p.Previous.At.Unix() {
			p.Previous.Integrated++
		}
	case b.composed != nil:
		p.Unconfirmed = append(p.Unconfirmed, task.Seq)
	case task.Build.Revision != "" && task.Build.Revision != task.Build.Base:
		p.Retained = append(p.Retained, task.Seq)
	}
}

// Questions and replacements are stored in sequence order. Resolve each
// chain once, omitting answered and overtaken questions.
func currentQuestions(questions []EpicQuestion) map[int64]int64 {
	open := make(map[int64]int64, len(questions))
	for _, q := range slices.Backward(questions) {
		switch q.State {
		case QuestionOpen:
			open[q.Seq] = q.Seq
		case QuestionReplaced:
			open[q.Seq] = open[q.ReplacedBy]
		}
	}
	return open
}

// A build can still have its old hold between the owner's answer or resume
// and the next build pass. Only report the hold while its condition stands.
func (p *DeliveryProgress) currentHold(task ChangeTask, questions map[int64]int64) ProgressWait {
	w := ProgressWait{Task: task.Seq}
	switch task.Build.Held {
	case "asked":
		if q := questions[task.Build.Question]; q != 0 {
			w.Held, w.Question = task.Build.Held, q
		}
	case heldParked:
		if p.Parked {
			w.Held = heldParked
		}
	case "stopped":
		if p.Paused || p.Parked {
			w.Held = task.Build.Held
		}
	}
	if task.Park.Parked() && w.Held == "" {
		w.Held = heldParked
	}
	return w
}

func (w *ProgressWait) dependencies(task ChangeTask, splits TaskSplits, composed map[int64]progressBatch) error {
	if AwaitsPrerequisites(task) {
		for _, seq := range task.DependsOn {
			if b, ok := composed[seq]; !ok {
				w.DependsOn = append(w.DependsOn, seq)
			} else if !b.passed {
				w.Unknown = append(w.Unknown, seq)
			}
		}
	}
	if task.Build.Held == dependencyWait {
		after, err := decodeSeqs(task.Build.After)
		if err != nil {
			return fmt.Errorf("task T%d after_tasks: %w", task.Seq, err)
		}
		for _, seq := range splits.Resolve(after) {
			if b, ok := composed[seq]; !ok {
				w.AfterTasks = append(w.AfterTasks, seq)
			} else if !b.passed && !slices.Contains(w.Unknown, seq) {
				w.Unknown = append(w.Unknown, seq)
			}
		}
	}
	return nil
}

// Match the receipt identity and newest-run ordering of OrdinaryBaseline and
// OrdinaryCandidate. Failures stay in the result, so a recent one hides an earlier pass.
const progressCapturesSQL = `SELECT DISTINCT ON (c.path) c.path,c.id,c.revision,c.exit,c.timed_out<>0,c.ended
 FROM epic_node_checks c
 JOIN jsonb_to_recordset($2::jsonb) AS wanted(path text,revision text,argv text,seconds bigint)
 ON c.path=wanted.path AND c.revision=wanted.revision AND c.argv=wanted.argv AND c.limit_seconds=wanted.seconds
 WHERE c.epic=$1 AND c.step='' AND c.gate='' AND c.sample='' AND c.stopped='' AND c.on_controller=0
 AND c.state='ended' AND c.not_run='' AND (c.exit<>$3 OR c.timed_out<>0)
 ORDER BY c.path,c.source_ordinal DESC`

type progressCapture struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
	Argv     string `json:"argv"`
	Seconds  int64  `json:"seconds"`
}

// readReceipts returns the latest red and green capture of each proof by receipt path.
func (p *DeliveryProgress) readReceipts(
	ctx context.Context, tx *sql.Tx, tasks []ChangeTask, live bool,
) (_ map[string]LedgerReceipt, err error) {
	wanted, err := p.captureInputs(tasks, live)
	if err != nil || len(wanted) == 0 {
		return nil, err
	}
	raw, err := json.Marshal(wanted)
	if err != nil {
		return nil, fmt.Errorf("encode progress captures: %w", err)
	}
	rows, err := tx.QueryContext(ctx, progressCapturesSQL, p.Change, string(raw), EnvironmentExit)
	if err != nil {
		return nil, fmt.Errorf("list task receipts: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	receipts := make(map[string]LedgerReceipt, len(wanted))
	for rows.Next() {
		var path string
		var receipt LedgerReceipt
		if err = rows.Scan(
			&path, &receipt.ID, &receipt.Revision, &receipt.Exit, &receipt.TimedOut, &receipt.ended,
		); err != nil {
			return nil, fmt.Errorf("read task receipt: %w", err)
		}
		receipts[path] = receipt
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read progress: %w", err)
	}
	p.recordCaptures(tasks, receipts)
	return receipts, nil
}

// recordCaptures counts each done task once even when several proof slots have successful receipts.
func (p *DeliveryProgress) recordCaptures(tasks []ChangeTask, receipts map[string]LedgerReceipt) {
	for _, task := range tasks {
		if task.Status != taskDone {
			continue
		}
		var passed bool
		var latest int64
		for pos := range 1 + len(task.AdditionalEvidence) {
			receipt, ok := receipts[OrdinaryReceiptPath(task.Seq, task.Generation, evidence.PhaseGreen, int64(pos))]
			if ok && receipt.Exit == 0 && !receipt.TimedOut {
				passed, latest = true, max(latest, receipt.ended)
			}
		}
		if !passed {
			continue
		}
		p.Captures = append(p.Captures, task.Seq)
		if p.Previous != nil && latest > p.Previous.At.Unix() {
			p.Previous.Captures++
		}
	}
}

func (p *DeliveryProgress) recordJudged(task ChangeTask) {
	var latest time.Time
	observe := func(item evidence.Item, run *EvidenceRun) {
		if !item.AfterRelease && matchesSolutionRun(p.Change, task, item, run) && run.Passed &&
			run.Ended.After(latest) {
			latest = run.Ended
		}
	}
	observe(task.Evidence, task.Green)
	for i, runs := range task.AdditionalRuns[:min(len(task.AdditionalRuns), len(task.AdditionalEvidence))] {
		observe(task.AdditionalEvidence[i], runs.Green)
	}
	if !latest.IsZero() {
		p.Judged = append(p.Judged, task.Seq)
		if p.Previous != nil && latest.After(p.Previous.At) {
			p.Previous.Judged++
		}
	}
}

func (p *DeliveryProgress) captureInputs(tasks []ChangeTask, live bool) ([]progressCapture, error) {
	wanted := make([]progressCapture, 0, 2*len(tasks))
	for _, task := range tasks {
		switch {
		case task.Status != taskDone && (!live || task.Status != taskOpen):
			continue
		case !task.OrdinaryCaptures():
			if task.Status == taskDone && task.Build.Revision != "" {
				p.recordJudged(task)
			}
			continue
		}
		for _, side := range []struct{ phase, revision string }{
			{evidence.PhaseRed, task.Build.Base}, {evidence.PhaseGreen, task.Build.Revision},
		} {
			if side.revision == "" || (!live && side.phase == evidence.PhaseRed) {
				continue
			}
			captures, err := task.phaseCaptures(side.phase, side.revision)
			if err != nil {
				return nil, err
			}
			wanted = append(wanted, captures...)
		}
	}
	return wanted, nil
}

func (task ChangeTask) phaseCaptures(phase, revision string) ([]progressCapture, error) {
	captures := make([]progressCapture, 0, 1+len(task.AdditionalEvidence))
	for pos := range 1 + len(task.AdditionalEvidence) {
		item := task.ordinaryItem(phase, int64(pos))
		if item.AfterRelease {
			continue
		}
		argv, err := encodeList(item.Capture)
		if err != nil {
			return nil, fmt.Errorf("encode T%d capture: %w", task.Seq, err)
		}
		captures = append(captures, progressCapture{
			Path:     OrdinaryReceiptPath(task.Seq, task.Generation, phase, int64(pos)),
			Revision: revision, Argv: argv, Seconds: item.Limit,
		})
	}
	return captures, nil
}

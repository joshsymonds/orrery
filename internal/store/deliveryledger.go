package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/evidence"
)

// DeliveryLedger indexes what was observed before the work and on the candidate, by Requirement.
// It holds receipts, never a judgment that a Requirement is satisfied or delivered.
type DeliveryLedger struct {
	Candidate    string
	Requirements []LedgerRequirement
	Tasks        map[int64]LedgerTask
}

// LedgerRequirement names the tasks that claim a Requirement or contribute to it, in task order.
type LedgerRequirement struct {
	ID, Claim string
	Tasks     []LedgerLink
}

// LedgerLink is one task's part in a Requirement.
type LedgerLink struct {
	Task        int64
	Contributes bool
}

// LedgerTask holds a task's observations in proof order. Note replaces them where the task has none to show.
// Subjects names the Requirement each proof of a direct assignment was accepted for, "" for support. It is nil when
// that is not known, and the task's proofs then stay together.
type LedgerTask struct {
	Status, Note string
	Proofs       []LedgerProof
	Subjects     []string
}

// LedgerProof is one proof before the work and at the task's candidate. Nil means no current receipt was found.
type LedgerProof struct {
	AfterRelease      bool
	Before, Candidate *LedgerReceipt
}

// LedgerReceipt points to one immutable observation. Run marks an evidence run, otherwise it is an engine capture.
// Stale marks a run of a revision other than the one the task names.
type LedgerReceipt struct {
	ID, Revision, Verdict, Unknown string
	Exit                           int
	TimedOut, Run, Stale           bool
	ended                          int64
}

const ledgerLinksSQL = `SELECT r.id,r.text,COALESCE(l.task,0),COALESCE(l.contributes,false)
 FROM epic_requirements r LEFT JOIN (
 SELECT task,requirement,false AS contributes FROM epic_task_requirements WHERE epic=$1
 UNION ALL SELECT task,requirement,true FROM epic_task_contributes WHERE epic=$1) l ON l.requirement=r.id
 WHERE r.epic=$1 ORDER BY r.position,l.task`

// readLinks fills the index directly from one ordered query. Task receipts
// are shared across claims and never copied into each Requirement.
func (l *DeliveryLedger) readLinks(ctx context.Context, tx *sql.Tx, change string) (err error) {
	rows, err := tx.QueryContext(ctx, ledgerLinksSQL, change)
	if err != nil {
		return fmt.Errorf("list requirement links: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var r LedgerRequirement
		var link LedgerLink
		if err = rows.Scan(&r.ID, &r.Claim, &link.Task, &link.Contributes); err != nil {
			return fmt.Errorf("read requirement link: %w", err)
		}
		if n := len(l.Requirements); n == 0 || l.Requirements[n-1].ID != r.ID {
			l.Requirements = append(l.Requirements, r)
		}
		if link.Task != 0 {
			last := &l.Requirements[len(l.Requirements)-1]
			last.Tasks = append(last.Tasks, link)
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("read requirement links: %w", err)
	}
	return nil
}

func ledgerTaskOf(task ChangeTask, receipts map[string]LedgerReceipt) LedgerTask {
	entry := LedgerTask{Status: task.Status}
	switch {
	case task.Status != taskOpen && task.Status != taskDone:
		entry.Note = "not delivered, no observation claimed"
		return entry
	case task.Evidence.Kind == evidence.KindClosure:
		entry.Note = "closure, it runs no before and no candidate check"
		return entry
	case !task.OrdinaryCaptures() && task.Status == taskOpen:
		// The live read loads judged runs for done tasks only.
		entry.Note = fmt.Sprintf("judged evidence in progress, read change_get task T%d", task.Seq)
		return entry
	}
	for pos := range 1 + len(task.AdditionalEvidence) {
		proof := LedgerProof{AfterRelease: task.ordinaryItem(evidence.PhaseGreen, int64(pos)).AfterRelease}
		switch {
		case proof.AfterRelease:
		case task.OrdinaryCaptures():
			proof.Before = capturedReceipt(receipts, task, evidence.PhaseRed, pos)
			proof.Candidate = capturedReceipt(receipts, task, evidence.PhaseGreen, pos)
		default:
			runs := TaskProofRuns{Red: task.Red, Green: task.Green}
			if pos > 0 {
				runs = TaskProofRuns{}
				if pos <= len(task.AdditionalRuns) {
					runs = task.AdditionalRuns[pos-1]
				}
			}
			proof.Before = judgedReceipt(runs.Red, task.Build.Base)
			proof.Candidate = judgedReceipt(runs.Green, task.Build.Revision)
		}
		entry.Proofs = append(entry.Proofs, proof)
	}
	return entry
}

func capturedReceipt(receipts map[string]LedgerReceipt, task ChangeTask, phase string, pos int) *LedgerReceipt {
	receipt, ok := receipts[OrdinaryReceiptPath(task.Seq, task.Generation, phase, int64(pos))]
	if !ok {
		return nil
	}
	return &receipt
}

func judgedReceipt(run *EvidenceRun, revision string) *LedgerReceipt {
	if run == nil {
		return nil
	}
	receipt := &LedgerReceipt{
		ID: run.ID, Revision: run.Revision, Verdict: run.Verdict, Unknown: run.NotCaptured,
		Exit: run.Exit, TimedOut: run.TimedOut, Run: true, Stale: run.Revision != revision,
	}
	switch {
	case receipt.Unknown != "":
	case run.State != runEnded:
		receipt.Unknown = "run is " + orNone(run.State)
	case run.Verdict == "":
		receipt.Verdict = "no verdict"
	}
	return receipt
}

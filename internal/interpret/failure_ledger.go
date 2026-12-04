package interpret

import (
	"context"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// The failure ledger records each failure an epic did not cause, best-effort: a ledger write or read that fails is
// logged and changes nothing else the pass does. Two kinds of failure are recorded. A check a triage judged environment
// or flake is recorded by its triage (recordTriageFailure), and a cost run's checks at base are recorded as the cost
// run ends (baseCostFailures), since a cost check is never triaged.

// baseCostFailures returns the occurrences the cost run at path records as it ends: one for each check of the run that
// ran and did not pass, under the epic's first Done gate. A check that did not run, and one lost at a restart, which
// carries the reason it did not run, record nothing.
func baseCostFailures(rows kinds.Rows, path string) []store.FailureRecord {
	if len(rows.Epic.DoneGates) == 0 {
		return nil
	}
	var recs []store.FailureRecord
	for _, check := range rows.Checks {
		if check.Path != path || check.State != store.NodeEnded || check.NotRun != "" || passedCheck(check) {
			continue
		}
		recs = append(recs, store.FailureRecord{
			Epic: rows.Epic.ID, Source: check.ID, Commit: check.Revision, Ruling: store.FailureRulingBase,
			KeyLines: strings.Join(check.KeyLines, "\n"), Identity: kinds.SignIdentity(check, rows.Epic.DoneGates[0]),
		})
	}
	return recs
}

// passedCheck reports whether check, a check that ran and ended, passed: it exited 0 and did not time out.
func passedCheck(check store.NodeCheck) bool {
	return check.Exit == 0 && !check.TimedOut
}

// recordTriageFailure records the failure of check, which triage judged environment or flake, as one occurrence: of the
// open ledger item the triage's return names, or else of the item keyed by the identity kinds.TriageIdentity gives
// against the repository's open items. The occurrence's ruling is the verdict. A verdict of change records nothing,
// since the failure is the change's, and nothing is written when the open items cannot be read. The gate is the
// triage's gate, or the check's argv for a command.
func (r *Runner) recordTriageFailure(
	ctx context.Context, epic store.EpicRow, act Action, check store.NodeCheck, row store.StepRow,
	triage store.GateTriage, at time.Time,
) {
	if triage.Verdict != kinds.TriageEnvironment && triage.Verdict != kinds.TriageFlake {
		return
	}
	repository, err := r.store.LedgerRepository(ctx, epic.ID)
	if err != nil {
		r.logger.ErrorContext(ctx, "read the failure ledger's repository for a triage", "epic", epic.ID, "err", err)
		return
	}
	open, err := r.store.OpenFailureItems(ctx, repository)
	if err != nil {
		r.logger.ErrorContext(ctx, "read the open failure items for a triage", "epic", epic.ID, "err", err)
		return
	}
	gate := act.Items[1]
	if gate == "" {
		gate = strings.Join(check.Argv, " ")
	}
	item, identity := kinds.TriageIdentity(check, row, open, gate)
	r.recordFailure(ctx, store.FailureRecord{
		Epic: epic.ID, Source: check.ID, Commit: check.Revision, Ruling: triage.Verdict,
		KeyLines: strings.Join(check.KeyLines, "\n"), Item: item, Identity: identity,
	}, at)
}

// recordFailures records each of recs in the ledger at at, as recordFailure does.
func (r *Runner) recordFailures(ctx context.Context, recs []store.FailureRecord, at time.Time) {
	for _, rec := range recs {
		r.recordFailure(ctx, rec, at)
	}
}

// recordFailure records one occurrence rec describes in the ledger at at, with the Go module path of its epic's
// repository as its Module (epicModule). A write that fails is logged, and the pass goes on as it would with no ledger.
func (r *Runner) recordFailure(ctx context.Context, rec store.FailureRecord, at time.Time) {
	rec.Module = r.epicModule(ctx, rec.Epic)
	if err := r.store.RecordFailure(ctx, rec, at); err != nil {
		r.logger.ErrorContext(ctx, "record a failure in the ledger", "epic", rec.Epic, "source", rec.Source, "err", err)
	}
}

// epicModule returns the Go module path of the repository of epic, read on the epic's host, which keys the packages of
// the failures the epic records. It is empty when epic is empty, when the epic or its host cannot be read (logged), or
// when the repository has no readable go.mod.
func (r *Runner) epicModule(ctx context.Context, epic string) string {
	if epic == "" {
		return ""
	}
	row, err := r.store.Epic(ctx, epic)
	if err != nil {
		r.logger.ErrorContext(ctx, "read an epic of a failure's module", "epic", epic, "err", err)
		return ""
	}
	host, err := r.hostOf(row)
	if err != nil {
		r.logger.ErrorContext(ctx, "read the host of a failure's module", "epic", epic, "err", err)
		return ""
	}
	return enginehost.RepositoryModule(ctx, host, row.Repository)
}

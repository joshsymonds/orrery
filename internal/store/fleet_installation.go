package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// FleetRelease identifies the deployment independently of the local ref.
type FleetRelease struct {
	Contract, Change, Repository, Tag, Commit string
	Command                                   string
	Position                                  int64
	Version, Plan                             int64
}

// VerifyFleetRelease checks membership, authorization and actual shipment
// in one read transaction. A candidate alone never proves installation.
func (s *Store) VerifyFleetRelease(ctx context.Context, pin FleetRelease) error {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin installation read: %w", err)
	}
	if err = verifyFleetRelease(ctx, tx, pin); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("finish installation read: %w", err)
	}
	return nil
}

func verifyFleetRelease(ctx context.Context, db sqlcgen.DBTX, pin FleetRelease) error {
	record, err := readDelivery(ctx, db, &v1.DeliveryGetRequest{Contract: pin.Contract})
	if err != nil {
		return fmt.Errorf("installation agreement: %w", err)
	}
	if membershipErr := pin.verifyMembership(record); membershipErr != nil {
		return membershipErr
	}
	var id string
	err = db.QueryRowContext(ctx, `SELECT COALESCE(MIN(id),'') FROM epics
 WHERE repository=? AND release_tag=? AND phase=? AND (release_tag<>'' OR id=?) HAVING count(*)=1`, pin.Repository, pin.Tag, phaseReleased, pin.Change).Scan(&id)
	if err != nil || id != pin.Change {
		return errors.New("missing or ambiguous deployment tag")
	}
	runs, err := readReleaseRuns(ctx, sqlcgen.New(db), id)
	if err != nil {
		return err
	}
	if pin.Tag == "" {
		return verifyLocalRelease(ctx, db, pin, runs)
	}
	return verifyFleetTag(pin, runs)
}

func verifyFleetTag(pin FleetRelease, runs []ReleaseRun) error {
	since := LastReplan(runs)
	found := false
	for _, run := range runs {
		if run.Attempt <= since || !run.Passed {
			continue
		}
		if run.Part == ReleasePartCandidate {
			found = false
			continue
		}
		if run.Part != ReleasePartStep {
			continue
		}
		for line := range strings.Lines(run.Evidence) {
			name, commit := releasestep.ReleasedTag(line)
			if name != pin.Tag {
				continue
			}
			if commit != pin.Commit {
				return errors.New("ambiguous installation release evidence")
			}
			found = true
		}
	}
	if !found {
		return errors.New("missing installation tag evidence")
	}
	return nil
}

func verifyLocalRelease(ctx context.Context, db sqlcgen.DBTX, pin FleetRelease, runs []ReleaseRun) error {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT params FROM epic_release_steps WHERE epic=? AND position=? AND kind=? AND step=?`, pin.Change, pin.Position, releasestep.KindCommand, pin.Command).
		Scan(&raw)
	var params releasestep.Params
	if err != nil || pin.Command == "" || json.Unmarshal([]byte(raw), &params) != nil || len(params.Check) == 0 {
		return errors.New("missing authorized installation command")
	}
	check := "check " + strings.ReplaceAll(strings.Join(params.Check, " "), releasestep.CandidateSlot, pin.Commit)
	return verifyCommandRuns(pin, runs, check)
}
func verifyCommandRuns(pin FleetRelease, runs []ReleaseRun, check string) error {
	since := LastReplan(runs)
	var candidate string
	found := false
	for _, run := range runs {
		if run.Attempt <= since || !run.Passed {
			continue
		}
		if run.Part == ReleasePartCandidate {
			candidate, found = run.Head, false
			continue
		}
		if run.Part != ReleasePartStep {
			continue
		}
		if tag, _ := releasestep.ReleasedTag(run.Evidence); tag != "" {
			return errors.New("unexpected tagged installation")
		}
		if run.Position != pin.Position {
			continue
		}
		if found || candidate != pin.Commit || !matchesCommand(run, pin, check) {
			return errors.New("conflicting installation command evidence")
		}
		found = true
	}
	if !found {
		return errors.New("missing successful installation command")
	}
	return nil
}

func matchesCommand(run ReleaseRun, pin FleetRelease, check string) bool {
	if run.Step != pin.Command || run.Start != pin.Commit || run.Head != pin.Commit || run.End != judgeEndDone {
		return false
	}
	lines := strings.Split(strings.TrimSpace(run.Evidence), "\n")
	last := lines[len(lines)-1]
	return last == check+" exited 0: the postcondition held, so run was not run" ||
		last == check+" exited 0 after run: the postcondition holds"
}

func (pin FleetRelease) verifyMembership(record *v1.DeliveryRecord) error {
	if record.OwnerVersion == 0 || record.AcceptedPlan == 0 || record.Version != pin.Version ||
		record.GetPlan().GetRevision() != pin.Plan || pin.Commit == "" {
		return errors.New("missing or changed installation agreement")
	}
	var matches int
	for _, change := range record.Plan.Changes {
		if change.Id == pin.Change && change.Phase == phaseReleased && change.ReleasedRevision == pin.Commit &&
			change.AuthorizedVersion == pin.Version && change.AuthorizedPlan == pin.Plan {
			matches++
		}
	}
	if matches != 1 {
		return errors.New("missing or ambiguous shipped change")
	}
	return nil
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/fleet"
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
	if record.Version != pin.Version || record.GetPlan().GetRevision() != pin.Plan {
		// A later plan may retain a shipment under its original authorization.
		// Require the same member in both records, including the released SHA.
		if membershipErr := pin.verifyMembership(record); membershipErr != nil {
			return membershipErr
		}
		record, err = readDelivery(ctx, db, &v1.DeliveryGetRequest{
			Contract: pin.Contract, Version: pin.Version, Plan: pin.Plan,
		})
		if err != nil {
			return fmt.Errorf("original installation agreement: %w", err)
		}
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
	if record.OwnerVersion == 0 || record.AcceptedPlan == 0 || pin.Version <= 0 || pin.Plan <= 0 || pin.Commit == "" {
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

// FleetAgreement contains only durable inputs for installation discovery.
// A candidate command is never a shipment. VerifyFleetRelease must still
// prove the exact operation when resolving an installed declaration.
type FleetAgreement struct {
	Host, Repository, Code string
	Commands               [][]string
	Evidence, Native       [][]string
	Change                 string
	Shipments              []FleetRelease
}

// FleetAgreements reads accepted vectors and the deployment history in one
// snapshot, before any request exists. Isolate inconsistent agreements.
func (s *Store) FleetAgreements(
	ctx context.Context,
) (result []FleetAgreement, unavailable map[string]error, err error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, fmt.Errorf("begin agreement snapshot: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	contracts, err := fleetContracts(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	unavailable = make(map[string]error)
	for _, id := range contracts {
		record, readErr := readDelivery(ctx, tx, &v1.DeliveryGetRequest{Contract: id})
		if readErr != nil || record.OwnerVersion == 0 || record.AcceptedPlan == 0 {
			unavailable["contract/"+id] = errors.New("missing accepted fleet agreement")
			continue
		}
		for _, change := range record.GetPlan().GetChanges() {
			if change.AuthorizedPlan <= 0 || change.AuthorizedVersion <= 0 || change.Phase == "" {
				continue
			}
			agreement, agreementErr := fleetAgreement(ctx, tx, id, change)
			if agreementErr != nil {
				unavailable["change/"+change.Id] = agreementErr
				continue
			}
			result = append(result, agreement)
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("finish agreement snapshot: %w", err)
	}
	return result, unavailable, nil
}

func fleetAgreement(
	ctx context.Context,
	tx *sql.Tx,
	contract string,
	change *v1.DeliveryChange,
) (agreement FleetAgreement, err error) {
	err = tx.QueryRowContext(ctx, `SELECT host,repository,coalesce(nullif(stored_base,''),base) FROM epics WHERE id=?`, change.Id).
		Scan(&agreement.Host, &agreement.Repository, &agreement.Code)
	if err != nil || agreement.Host == "" || agreement.Repository == "" {
		return agreement, errors.New("missing authenticated project location")
	}
	if agreement.Code == "" {
		agreement.Code = change.ReleasedRevision
	}
	if gateErr := readFleetGates(ctx, tx, change.Id, &agreement); gateErr != nil {
		return agreement, gateErr
	}
	agreement.Change = change.Id
	if producerErr := readFleetProducers(ctx, tx, &agreement); producerErr != nil {
		return agreement, producerErr
	}
	if change.Phase != phaseReleased || change.ReleasedRevision == "" {
		return agreement, nil
	}
	pin := FleetRelease{
		Contract:   contract,
		Change:     change.Id,
		Version:    change.AuthorizedVersion,
		Plan:       change.AuthorizedPlan,
		Commit:     change.ReleasedRevision,
		Repository: agreement.Repository,
	}
	if err = tx.QueryRowContext(ctx, "SELECT release_tag FROM epics WHERE id=?", change.Id).Scan(&pin.Tag); err != nil {
		return agreement, fmt.Errorf("read deployment tag: %w", err)
	}
	if pin.Tag != "" {
		agreement.Shipments = append(agreement.Shipments, pin)
		return agreement, nil
	}
	return fleetCommandShipments(ctx, tx, agreement, pin)
}

func fleetCommandShipments(
	ctx context.Context,
	tx *sql.Tx,
	input FleetAgreement,
	pin FleetRelease,
) (agreement FleetAgreement, err error) {
	agreement = input
	rows, err := tx.QueryContext(
		ctx,
		"SELECT step,position,params FROM epic_release_steps WHERE epic=? AND kind=? ORDER BY position",
		pin.Change,
		releasestep.KindCommand,
	)
	if err != nil {
		return agreement, fmt.Errorf("list installation commands: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var raw string
		var params releasestep.Params
		if err = rows.Scan(&pin.Command, &pin.Position, &raw); err != nil {
			return agreement, fmt.Errorf("read installation step: %w", err)
		}
		if err = json.Unmarshal([]byte(raw), &params); err != nil {
			return agreement, fmt.Errorf("read installation step: %w", err)
		}
		if slices.Contains(params.Check, fleet.InstalledRef) {
			agreement.Shipments = append(agreement.Shipments, pin)
		}
	}
	return agreement, errors.Join(rows.Err())
}

func fleetContracts(ctx context.Context, tx *sql.Tx) (contracts []string, err error) {
	rows, err := tx.QueryContext(
		ctx,
		`SELECT DISTINCT d.contract FROM delivery_changes d JOIN epics e ON e.id=d.change_id WHERE e.repository<>'' ORDER BY d.contract`,
	)
	if err != nil {
		return nil, fmt.Errorf("list fleet contracts: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan fleet contract: %w", err)
		}
		contracts = append(contracts, id)
	}
	return contracts, errors.Join(rows.Err())
}

func readFleetGates(ctx context.Context, tx *sql.Tx, id string, agreement *FleetAgreement) (err error) {
	rows, err := tx.QueryContext(
		ctx,
		`SELECT argv FROM epic_gates WHERE epic=? AND argv<>'' ORDER BY position`,
		id,
	)
	if err != nil {
		return fmt.Errorf("read approved gates: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return fmt.Errorf("scan gate: %w", err)
		}
		argv, decodeErr := decodeList[string](raw)
		if decodeErr != nil {
			return decodeErr
		}
		if len(argv) > 0 {
			agreement.Commands = append(agreement.Commands, argv)
		}
	}
	return errors.Join(rows.Err())
}

// Read current amended proof specifications, never a historic run or a broker request.
func readFleetProducers(ctx context.Context, tx *sql.Tx, agreement *FleetAgreement) (err error) {
	epic, err := readEpic(ctx, sqlcgen.New(tx), agreement.Change)
	if err != nil {
		return fmt.Errorf("read fleet evidence: %w", err)
	}
	add := func(argv []string) {
		if len(argv) > 0 {
			agreement.Evidence = append(agreement.Evidence, argv)
		}
	}
	for _, r := range epic.Requirements {
		add(r.Item.Capture)
	}
	for _, task := range epic.Tasks {
		add(task.Evidence.Capture)
		for _, item := range task.AdditionalEvidence {
			add(item.Capture)
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.argv FROM command_runs c JOIN steps s ON s.id=c.caller
 WHERE s.epic=? AND c.repository=? AND c.host=? AND coalesce(nullif(s.host,''),?)=c.host
 AND s.end_value='' AND c.state IN ('queued','running') ORDER BY c.id`, agreement.Change, agreement.Repository, agreement.Host, agreement.Host)
	if err != nil {
		return fmt.Errorf("read native fleet commands: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return fmt.Errorf("read native command: %w", err)
		}
		argv, e := decodeList[string](raw)
		if e != nil {
			return e
		}
		agreement.Native = append(agreement.Native, argv)
	}
	return errors.Join(rows.Err())
}

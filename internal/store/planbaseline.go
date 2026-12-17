package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// BaselineScopeChanged means an attached reader needs another measurement.
// No output from the old scope is visible in the reader.
const BaselineScopeChanged = "baseline scope changed"

// RemoteOnly applies both to Warden dispatch and to the scope of a cost sample.
func (row ChangeRow) RemoteOnly() bool {
	for line := range strings.Lines(row.Checks) {
		if strings.TrimSpace(line) == "placement: remote-only" {
			return true
		}
	}
	return slices.ContainsFunc(row.Decisions, func(d EpicDecision) bool {
		return d.Question == 0 && d.ID == "placement-remote-only"
	})
}

// SampleID identifies the physical execution, including for failure occurrence deduplication.
func (c NodeCheck) SampleID() string {
	if c.Sample != "" {
		return c.Sample
	}
	return c.ID
}

// SampleLabel keeps provenance beside the output in both kinds of review.
func (c NodeCheck) SampleLabel(label string) string {
	if c.SampleNote == "" {
		return label
	}
	if c.SampleKey == "" {
		return label + " (" + c.SampleNote + ")"
	}
	return fmt.Sprintf("%s (%s, sample %s, %s, exit %d)", label, c.SampleNote, c.SampleID(),
		c.Ended.UTC().Format(time.RFC3339), c.Exit)
}

// Bind the request to current Plan membership under the same write lock as
// the attachment. Recheck this part before copying output to another Change.
func baselineScope(ctx context.Context, db sqlcgen.DBTX, epic, revision string) (string, error) {
	var contract, design string
	var version, plan, authVersion, authPlan int64
	err := db.QueryRowContext(ctx, `SELECT d.contract,d.version,d.revision,d.authorized_version,d.authorized_plan,a.design
 FROM delivery_changes d JOIN delivery_agreements a ON a.contract=d.contract WHERE change_id=? AND d.revision=(
 SELECT max(p.revision) FROM delivery_plans p WHERE p.contract=d.contract)`, epic).
		Scan(&contract, &version, &plan, &authVersion, &authPlan, &design)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read baseline membership: %w", err)
	}
	queries := sqlcgen.New(db)
	working, err := readDesignConversation(ctx, queries, design)
	if err != nil {
		return "", err
	}
	head, err := queries.GetEpic(ctx, epic)
	if err != nil {
		return "", fmt.Errorf("read baseline owner: %w", err)
	}
	row := epicHeadOf(head)
	decisions, err := queries.ListEpicDecisions(ctx, epic)
	if err != nil {
		return "", fmt.Errorf("read placement: %w", err)
	}
	row.Decisions = mapInOrder(decisions, epicDecisionOf)
	err = loadProofPin(ctx, queries, &row)
	if err != nil {
		return "", err
	}
	if row.Steerer == "" || row.Steerer != working || row.Base != revision ||
		(row.ProofPin != nil && row.ProofPin.Overrides != nil) {
		return "", nil
	}
	var declaration, policy string
	if row.ProofPin != nil {
		declaration = row.ProofPin.SHA256
	}
	if row.ProofStages != nil {
		policy = row.ProofStages.SHA256
	}
	data, err := json.Marshal([]any{contract, version, plan, authVersion, authPlan, row.Steerer,
		row.Repository, row.Host, row.Base, row.RemoteOnly(), declaration, policy})
	if err != nil {
		return "", fmt.Errorf("encode baseline scope: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func attachBaseline(ctx context.Context, db sqlcgen.DBTX, c NodeCheck) error {
	if c.SampleNote == "" || c.NotRun != "" {
		return nil
	}
	var inserted int
	if err := db.QueryRowContext(ctx, "SELECT changes()").Scan(&inserted); err != nil {
		return fmt.Errorf("read inserted checks: %w", err)
	}
	if inserted == 0 {
		return nil
	}
	if c.SampleKey == "" {
		_, err := db.ExecContext(ctx, "UPDATE epic_node_checks SET sample_note=? WHERE id=?", c.SampleNote, c.ID)
		if err != nil {
			return fmt.Errorf("record private sample: %w", err)
		}
		return nil
	}
	scope, err := baselineScope(ctx, db, c.Epic, c.Revision)
	if err != nil {
		return err
	}
	var sample, key string
	note := c.SampleNote
	if scope != "" {
		key = scope + ":" + c.SampleKey
		sample, err = baselineSource(ctx, db, key, scope)
		if errors.Is(err, errStaleBaseline) {
			key, note = "", "private: sample authority changed"
		} else if err != nil {
			return err
		}
		if sample != "" {
			note = "shared plan baseline"
		}
	} else {
		note = "private: no current Plan authority"
	}
	_, err = db.ExecContext(ctx, `UPDATE epic_node_checks SET sample=?,sample_key=?,sample_note=? WHERE id=?`,
		sample, key, note, c.ID)
	if err != nil {
		return fmt.Errorf("attach cost sample: %w", err)
	}
	if sample != "" {
		return finishBaseline(ctx, db, sample)
	}
	return nil
}

var errStaleBaseline = errors.New("cost sample authority changed")

// Inspect only the newest physical attempt. An older green result must
// never hide a later failure, lost launch, stop or expired measurement.
func baselineSource(ctx context.Context, db sqlcgen.DBTX, key, scope string) (string, error) {
	var id, epic, revision string
	var usable bool
	err := db.QueryRowContext(ctx, `SELECT id,epic,revision,
 state='running' OR (not_run='' AND stopped='' AND timed_out=0 AND exit<>? AND EXISTS (
  SELECT 1 FROM process_runs p WHERE p.output='node check '||c.id AND p.kind='node check'
  AND p.epic=c.epic AND p.exit=c.exit AND p.ended IS NOT NULL AND coalesce(p.killed,0)=0))
 FROM epic_node_checks c WHERE sample_key=? AND sample_key<>'' AND sample=''
 ORDER BY state='running' DESC,created DESC,rowid DESC LIMIT 1`, EnvironmentExit, key).Scan(&id, &epic, &revision, &usable)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find cost sample: %w", err)
	}
	if !usable {
		return "", nil
	}
	current, err := baselineScope(ctx, db, epic, revision)
	if err != nil {
		return "", err
	}
	if current != scope {
		return "", errStaleBaseline
	}
	return id, nil
}

func finishBaseline(ctx context.Context, db sqlcgen.DBTX, id string) error {
	var key, epic, revision string
	err := db.QueryRowContext(ctx, `SELECT sample_key,epic,revision FROM epic_node_checks
 WHERE id=? AND state='ended' AND sample='' AND sample_key<>''`, id).Scan(&key, &epic, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read cost sample: %w", err)
	}
	scope, _, _ := strings.Cut(key, ":")
	current, scopeErr := baselineScope(ctx, db, epic, revision)
	_, err = db.ExecContext(ctx, `UPDATE epic_node_checks SET sample_note='plan baseline on '||coalesce((
 SELECT coalesce(nullif(machine,''),nullif(host,''))||CASE WHEN runner='' THEN '' ELSE '/'||runner END
 FROM process_runs WHERE output='node check '||? AND kind='node check' ORDER BY id DESC LIMIT 1),'unknown host')
 WHERE id=? AND sample_note='plan baseline'`, id, id)
	if err != nil {
		return fmt.Errorf("label cost sample: %w", err)
	}
	readers, err := baselineReaders(ctx, db, id)
	if err != nil {
		return err
	}
	for reader, owner := range readers {
		now, readErr := baselineScope(ctx, db, owner, revision)
		if scopeErr != nil || readErr != nil || current != scope || now != scope {
			_, err = db.ExecContext(ctx, `UPDATE epic_node_checks SET state='ended',not_run=?,
    sample='',sample_key='',sample_note='private: baseline scope changed',
    ended=(SELECT ended FROM epic_node_checks WHERE id=?) WHERE id=?`, BaselineScopeChanged, id, reader)
		} else {
			_, err = db.ExecContext(ctx, `UPDATE epic_node_checks SET
    (state,exit,timed_out,not_run,stdout,stderr,key_lines,module,build,stopped,ended,sample_note)=(
    SELECT state,exit,timed_out,not_run,stdout,stderr,key_lines,module,build,stopped,ended,'shared '||sample_note
    FROM epic_node_checks WHERE id=?) WHERE id=?`, id, reader)
		}
		if err != nil {
			return fmt.Errorf("finish baseline reader: %w", err)
		}
	}
	return nil
}

func baselineReaders(ctx context.Context, db sqlcgen.DBTX, id string) (result map[string]string, retErr error) {
	rows, err := db.QueryContext(ctx, `SELECT id,epic FROM epic_node_checks
 WHERE sample=? AND sample<>'' AND state='running'`, id)
	if err != nil {
		return nil, fmt.Errorf("read baseline readers: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	readers := map[string]string{}
	for rows.Next() {
		var reader, epic string
		if err = rows.Scan(&reader, &epic); err != nil {
			return nil, fmt.Errorf("read baseline reader: %w", err)
		}
		readers[reader] = epic
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list baseline readers: %w", err)
	}
	return readers, nil
}

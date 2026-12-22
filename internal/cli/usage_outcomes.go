package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// Ledger file names are paths, never caller-provided SQLite URI parameters. In particular a missing
// ledger must fail rather than open a new database beside a live store.
func usageFile(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", path, err)
	}
	return (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_query_only=1"}).String(), nil
}

func (q *outcomeQuery) read(ctx context.Context) (report outcomeReport, err error) {
	if q.store == "" {
		q.store, err = store.Path(os.Getenv)
		if err != nil {
			return report, fmt.Errorf("controller path: %w", err)
		}
	}
	if q.ledger == "" {
		q.ledger = ledger.Path(q.store)
	}
	requests, err := usageFile(q.ledger)
	if err != nil {
		return report, err
	}
	db, err := store.OpenReadPool(ctx, q.store)
	if err != nil {
		return report, fmt.Errorf("open controller: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, fmt.Errorf("read controller %q: %w", q.store, err)
	}
	defer func() { err = errors.Join(err, tx.Rollback()) }()
	ledgerDB, err := sql.Open("sqlite3", requests)
	if err != nil {
		return report, fmt.Errorf("open ledger: %w", err)
	}
	defer func() { err = errors.Join(err, ledgerDB.Close()) }()
	costs, err := ledgerDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, fmt.Errorf("read ledger %q: %w", q.ledger, err)
	}
	defer func() { err = errors.Join(err, costs.Rollback()) }()
	return q.collect(ctx, tx, costs)
}

const outcomeScope = "Lifetime, known costs of finalized step requests only. Ledger prices can be estimates. " +
	"Unpriced and unbilled counts mark missing list and billed prices. " +
	"Multi-profile and multi-requirement rows are shared: filters select the whole task. " +
	"Design steps without a Change are separate. Without an explicit link, a step counts only when its caller " +
	"was the working conversation of exactly one Design at step start. " +
	"Director conversations are excluded. The unfiltered unattributedSteps count covers steps without a Change " +
	"or an identifiable Design. Their costs are excluded. " +
	"Change-only work (no task) is separate and excluded by task, requirement and profile filters. " +
	"Version and plan identify the original authorization (0 if unrecorded). Parent totals exclude unlinked changes."

type outcomeKey struct{ epic, label string }

func (q *outcomeQuery) collect(ctx context.Context, tx, costs *sql.Tx) (outcomeReport, error) {
	report := q.emptyReport()
	selected := make(map[outcomeKey]*outcomeRow)
	linked := make(map[outcomeKey]bool)
	parents := make(map[string]bool)
	err := scanUsage(ctx, tx, outcomeSubjects, q.change, func(rows *sql.Rows) error {
		row, err := scanSubject(rows)
		if err != nil {
			return err
		}
		if !q.matchesParent(row) {
			return nil
		}
		parents[row.Change] = true
		if !q.matches(row) {
			return nil
		}
		report.Rows = append(report.Rows, row)
		selected[outcomeKey{row.Change, row.Task}] = row
		for _, id := range row.Requirements {
			linked[outcomeKey{row.Change, id}] = true
		}
		return nil
	})
	if err != nil {
		return report, fmt.Errorf("read tasks: %w", err)
	}
	if err = q.readOutcomeCosts(ctx, tx, costs, selected, &report); err != nil {
		return report, fmt.Errorf("read requests: %w", err)
	}
	for _, row := range report.Rows {
		report.Total.add(row.Total)
		report.ByDesign.add(row.Design, row.Total)
		report.ByContract.add(row.Contract, row.Total)
		report.ByChange.add(row.Change, row.Total)
	}
	err = scanUsage(ctx, tx, outcomeEvidence, q.change, func(rows *sql.Rows) error {
		var item requirementOutcome
		if scanErr := rows.Scan(&item.Change, &item.Requirement, &item.State); scanErr != nil {
			return fmt.Errorf("read requirement: %w", scanErr)
		}
		entireChange := parents[item.Change] && q.task == "" && q.profile == ""
		if (q.requirement == "" || item.Requirement == q.requirement) &&
			(entireChange || linked[outcomeKey{item.Change, item.Requirement}]) {
			report.Requirements = append(report.Requirements, item)
		}
		return nil
	})
	return report, err
}

func scanUsage(ctx context.Context, tx *sql.Tx, query, arg string, scan func(*sql.Rows) error) (err error) {
	rows, err := tx.QueryContext(ctx, query, arg)
	if err != nil {
		return fmt.Errorf("query usage: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		if scanErr := scan(rows); scanErr != nil {
			return scanErr
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("read usage: %w", err)
	}
	return nil
}

// A step's task field can also be a workflow path or evidence label. Resolve those through the
// stored integration round or evidence item; keep everything else at change scope. Each step occurs
// once even if the same integration step was recorded in multiple rounds.
const outcomeSteps = `WITH tasks AS (
    SELECT epic, seq, 'T'||seq AS label, status, turn, revises, writer, writer_reason
    FROM epic_tasks WHERE $1::text = '' OR epic = $1::text
), integrations AS (
    SELECT epic, step, 'T'||MIN(task) AS label FROM integrate_rounds
    WHERE step <> '' AND ($1::text = '' OR epic = $1::text) GROUP BY epic, step HAVING MIN(task) = MAX(task)
), work AS (
    SELECT s.id, s.epic, s.role, s.agent, s.started, s.ended, s.end_value, s.revision, s.prompt_bytes,
        COALESCE(t.label, '') AS task
    FROM steps s
    LEFT JOIN integrations i ON i.epic = s.epic AND i.step = s.id
    LEFT JOIN evidence_runs ev ON ev.id = substr(s.task, 10) AND s.task = 'evidence-'||ev.id AND ev.epic = s.epic
    LEFT JOIN tasks t ON t.epic = s.epic AND t.label = COALESCE(i.label, ev.item, s.task)
    WHERE s.epic <> '' AND ($1::text = '' OR s.epic = $1::text)
)`

// Aggregate the independent one-to-many relations before joining. Counting distinct prices, or
// joining a task's requests to its requirements, reviews or gates, would change the amount spent.
const outcomeSubjects = outcomeSteps + `, runs AS (
    SELECT p.epic, COALESCE(t.label, w.task, '') AS label, p.cpu_usec, p.run_usec,
        p.step <> '' AND ROW_NUMBER() OVER (
            PARTITION BY p.epic, p.step, p.kind, p.gate, COALESCE(NULLIF(p.command_key,''),p.argv)
            ORDER BY p.id) > 1 AS repeated
    FROM process_runs p
    LEFT JOIN work w ON w.id = p.step AND w.epic = p.epic
    LEFT JOIN tasks t ON t.epic = p.epic AND t.label = p.task
    WHERE p.kind IN ('step gate','node check') AND p.ended IS NOT NULL AND ($1::text = '' OR p.epic = $1::text)
), gates AS (
    SELECT epic, label, COUNT(*) AS runs, COUNT(*) FILTER (WHERE repeated) AS retries, SUM(cpu_usec) AS cpu,
        SUM(run_usec) AS duration, COUNT(*) - COUNT(cpu_usec) AS unknown FROM runs GROUP BY epic, label
), activity AS (
    SELECT epic, task, COUNT(*) FILTER (WHERE role = 'implementer') AS attempts,
        (json_agg(DISTINCT agent) FILTER (WHERE role = 'implementer'))::text AS profiles,
        COUNT(*) FILTER (WHERE role = 'orchestrator') AS recoveries,
        CASE WHEN MIN(started) > 0 AND bool_and(ended >= started) THEN MAX(ended) - MIN(started) END AS span
    FROM work GROUP BY epic, task
), corrections AS (
    SELECT r.epic, j.value::bigint AS seq, COUNT(DISTINCT r.round) AS rounds
    FROM epic_review_rounds r, json_array_elements_text(r.tasks::json) j WHERE $1::text = '' OR r.epic = $1::text GROUP BY r.epic, j.value
), subjects AS (
    SELECT e.id AS epic, 0 AS seq, '' AS label, '' AS status, '[]' AS requirements, '[]' AS selections,
        (SELECT COUNT(*) FROM epic_review_verdicts WHERE epic = e.id) AS reviews,
        (SELECT COUNT(*) FROM epic_review_verdicts WHERE epic = e.id AND verdict = 'fails') AS failed,
        (SELECT COUNT(*) FROM epic_ledger WHERE epic = e.id) AS findings,
        (SELECT COUNT(*) FROM epic_review_rounds WHERE epic = e.id) AS rounds
    FROM epics e WHERE $1::text = '' OR e.id = $1::text
    UNION ALL
    SELECT t.epic, t.seq, t.label, t.status,
        (SELECT COALESCE(json_agg(requirement)::text,'[]') FROM (
            SELECT requirement FROM epic_task_requirements WHERE epic = t.epic AND task = t.seq
            UNION SELECT requirement FROM epic_task_contributes WHERE epic = t.epic AND task = t.seq)),
        -- A reopened design inherits its writer and reason from the revised
        -- task. The reopening turn did not make the selection.
        (SELECT COALESCE(json_agg(choice ORDER BY choice.version)::text,'[]') FROM (
            SELECT 1 AS version, CASE WHEN t.revises <> 0 THEN 'inherited'
                WHEN t.turn = 0 THEN 'director' ELSE 'planner' END AS source,
                COALESCE(p.step,'') AS step,
                t.writer, t.writer_reason AS reason WHERE t.writer <> ''
            UNION ALL
            SELECT version, source, step, writer, writer_reason FROM epic_task_versions
            WHERE epic = t.epic AND task = t.seq AND state = 'applied' AND writer <> ''
        ) choice),
        (SELECT COUNT(*) FROM epic_task_reviews WHERE epic = t.epic AND task = t.seq),
        (SELECT COUNT(*) FROM epic_task_reviews WHERE epic = t.epic AND task = t.seq AND verdict = 'fails'),
        (SELECT COUNT(*) FROM epic_task_findings WHERE epic = t.epic AND task = t.seq), COALESCE(c.rounds,0)
    FROM tasks t
    LEFT JOIN epic_turns p ON t.revises = 0 AND p.epic = t.epic AND p.seq = t.turn
    LEFT JOIN corrections c ON c.epic = t.epic AND c.seq = t.seq
)
SELECT s.epic, COALESCE(a.design, d.design, old.id, ''), COALESCE(m.contract, old.id, ''),
    COALESCE(m.authorized_version,0), COALESCE(m.authorized_plan,0), e.phase, e.release_tag, s.label, s.status,
    s.requirements, s.selections, COALESCE(w.profiles,'[]'),
    COALESCE(w.attempts,0), s.reviews, s.failed, s.findings, s.rounds, COALESCE(g.runs,0),
    COALESCE(g.retries,0), COALESCE(g.cpu,0), COALESCE(g.unknown,0), COALESCE(g.duration,0),
    COALESCE(w.recoveries,0), w.span
FROM subjects s JOIN epics e ON e.id = s.epic
-- Join exactly one immutable authorization, even if the change is no longer in the latest plan.
LEFT JOIN delivery_changes m ON m.source_ordinal = (SELECT source_ordinal FROM delivery_changes WHERE change_id = s.epic
    ORDER BY revision DESC LIMIT 1)
LEFT JOIN delivery_agreements a ON a.contract = m.contract
-- Before Plans, the stored contract id was also the execution id. No plan or assent is inferred.
LEFT JOIN contracts old ON old.id = s.epic AND m.contract IS NULL
LEFT JOIN design_contracts d ON d.contract = old.id
LEFT JOIN activity w ON w.epic = s.epic AND w.task = s.label
LEFT JOIN gates g ON g.epic = s.epic AND g.label = s.label
ORDER BY s.epic, s.seq`

func scanSubject(rows *sql.Rows) (*outcomeRow, error) {
	row := &outcomeRow{Costs: []outcomeCost{}, Steps: []outcomeStep{}}
	var requirements, selections, profiles string
	if err := rows.Scan(
		&row.Change,
		&row.Design,
		&row.Contract,
		&row.AuthorizedVersion,
		&row.AuthorizedPlan,
		&row.Phase,
		&row.ReleaseTag,
		&row.Task,
		&row.Status,
		&requirements,
		&selections,
		&profiles,
		&row.Attempts,
		&row.Reviews,
		&row.FailedReviews,
		&row.Findings,
		&row.CorrectionRounds,
		&row.Gates,
		&row.GateRetries,
		&row.GateCPUUsec,
		&row.UnmeasuredGates,
		&row.GateRunUsec,
		&row.Recoveries,
		&row.StepSpanSeconds,
	); err != nil {
		return nil, fmt.Errorf("scan outcome: %w", err)
	}
	if err := json.Unmarshal([]byte(requirements), &row.Requirements); err != nil {
		return nil, fmt.Errorf("read requirements: %w", err)
	}
	if err := json.Unmarshal([]byte(selections), &row.WriterSelections); err != nil {
		return nil, fmt.Errorf("read writer selections: %w", err)
	}
	if err := json.Unmarshal([]byte(profiles), &row.Profiles); err != nil {
		return nil, fmt.Errorf("read profiles: %w", err)
	}
	slices.Sort(row.Requirements)
	slices.Sort(row.Profiles)
	return row, nil
}

// Resolve ownership across the entire controller, even when reporting a single change.
const outcomeOwners = outcomeSteps + `, owners AS (
    SELECT MIN(id) AS id, usage_key FROM session_usage_keys WHERE usage_key <> ''
    GROUP BY usage_key HAVING COUNT(*) = 1
), conversations AS (
    -- As in ListOwedDesignLines, a standalone Contract starts with its opening writer.
    SELECT id AS design, conversation AS session, created AS since, 0 AS seq FROM designs
    UNION ALL
    SELECT c.id, v.writer, c.created, 0 FROM contracts c
    JOIN contract_versions v ON v.contract = c.id AND v.version = 1
    WHERE NOT EXISTS (SELECT 1 FROM design_contracts m WHERE m.contract = c.id)
    UNION ALL
    SELECT design, session, at, seq FROM design_conversations
), working AS (
    SELECT design, session, since, LEAD(since) OVER (PARTITION BY design ORDER BY seq) AS replaced
    FROM conversations
), commissioned AS (
    -- steps.caller is the starting session id. A later continuation must not move this step's costs.
    SELECT s.id, MIN(w.design) AS design FROM steps s
    JOIN working w ON w.session = s.caller AND w.since <= s.started AND (w.replaced IS NULL OR s.started < w.replaced)
    WHERE $1::text = '' AND s.epic = '' AND s.caller <> ''
    GROUP BY s.id HAVING COUNT(*) = 1
)
SELECT w.epic, w.task, w.role, w.agent, w.id, w.started, w.ended, w.end_value,
    w.revision, w.prompt_bytes, COALESCE(o.usage_key,'')
FROM work w LEFT JOIN owners o ON o.id = w.id
UNION ALL
SELECT '', COALESCE(NULLIF(d.design,''), c.design, ''), COALESCE(d.kind, NULLIF(s.role,''), 'commissioned'),
    s.agent, s.id, s.started, s.ended, s.end_value, s.revision, s.prompt_bytes, COALESCE(o.usage_key,'')
FROM steps s LEFT JOIN design_steps d ON d.step = s.id
LEFT JOIN commissioned c ON c.id = s.id
LEFT JOIN owners o ON o.id = s.id
WHERE $1::text = '' AND s.epic = ''
ORDER BY epic,task,started,id`

// Send just the selected session keys to the separate SQLite ledger in one query.
// json_each preserves their positions. A missing or ambiguous owner has no key
// and must never match requests recorded without a session.
const outcomeRequests = `SELECT input.key, COALESCE(r.resolved_model,''), `

const outcomeSums = `, COUNT(r.id),
    COALESCE(SUM(r.list_cost_nano_usd),0), COALESCE(SUM(r.billed_cost_nano_usd),0),
    COUNT(r.id) - COUNT(r.list_cost_nano_usd), COUNT(r.id) - COUNT(r.billed_cost_nano_usd)`

// A finalized gateway response can have all zero counters even when the provider
// omitted usage. Count these separately without inferring any tokens from prices.
const outcomeUsageColumns = `, COALESCE(SUM(r.input_tokens),0), COALESCE(SUM(r.output_tokens),0),
    COALESCE(SUM(r.cache_read_tokens),0), COALESCE(SUM(r.cache_write_tokens),0),
    COUNT(r.id) FILTER (WHERE r.input_tokens = 0 AND r.output_tokens = 0
        AND r.cache_read_tokens = 0 AND r.cache_write_tokens = 0)`

// The unfinished count belongs to the step. It repeats across finalized
// model and effort groups, so keep it on the step and out of the sums.
const outcomeGroups = `,
    (SELECT COUNT(*) FROM requests pending
     WHERE pending.claude_session = NULLIF(input.value,'') AND pending.completed_at IS NULL)
FROM json_each(?) AS input
LEFT JOIN requests r ON r.claude_session = NULLIF(input.value,'') AND r.completed_at IS NOT NULL
GROUP BY input.key,2,3 ORDER BY input.key,2,3`

type outcomeOwner struct {
	row  *outcomeRow
	step outcomeStep
}

func (q *outcomeQuery) readOutcomeCosts(
	ctx context.Context, tx, requests *sql.Tx, selected map[outcomeKey]*outcomeRow, report *outcomeReport,
) error {
	var owners []outcomeOwner
	sessions := make([]string, 0)
	err := scanUsage(ctx, tx, outcomeOwners, q.change, func(rows *sql.Rows) error {
		var key outcomeKey
		var step outcomeStep
		var session string
		if scanErr := rows.Scan(&key.epic, &key.label, &step.Role, &step.Agent, &step.ID,
			&step.Started, &step.Ended, &step.End, &step.Revision, &step.PromptBytes, &session); scanErr != nil {
			return fmt.Errorf("scan session owner: %w", scanErr)
		}
		if key == (outcomeKey{}) {
			if report.UnattributedSteps != nil {
				(*report.UnattributedSteps)++
			}
			return nil
		}
		// With no Change the second key column is the Design itself. Never
		// allocate shared work to a later Contract, Requirement, task or profile.
		if key.epic == "" && selected[key] == nil {
			row := &outcomeRow{Design: key.label, Phase: "design"}
			if !q.matchesParent(row) || !q.matches(row) {
				return nil
			}
			selected[key] = row
			report.Rows = append(report.Rows, row)
		}
		if row := selected[key]; row != nil {
			owners = append(owners, outcomeOwner{row, step})
			sessions = append(sessions, session)
		}
		return nil
	})
	if err != nil {
		return err
	}
	keys, err := json.Marshal(sessions)
	if err != nil {
		return fmt.Errorf("encode usage sessions: %w", err)
	}
	return readLedgerCosts(ctx, requests, string(keys), owners)
}

func readLedgerCosts(ctx context.Context, requests *sql.Tx, keys string, owners []outcomeOwner) error {
	const columns = `SELECT COUNT(*) FILTER (WHERE name = 'reasoning_effort') = 1,
        COUNT(*) FILTER (WHERE name IN ('input_tokens','output_tokens','cache_read_tokens','cache_write_tokens')) = 4
        FROM pragma_table_info('requests')`
	var hasEffort, hasTokens bool
	if err := requests.QueryRowContext(ctx, columns).Scan(&hasEffort, &hasTokens); err != nil {
		return fmt.Errorf("read ledger columns: %w", err)
	}
	effort, usageColumns := `''`, `, 0, 0, 0, 0, COUNT(r.id)`
	if hasEffort {
		effort = `COALESCE(r.reasoning_effort,'')`
	}
	if hasTokens {
		usageColumns = outcomeUsageColumns
	}
	query := outcomeRequests + effort + outcomeSums + usageColumns + outcomeGroups
	return scanUsage(ctx, requests, query, keys, func(rows *sql.Rows) error {
		var index int
		var cost outcomeCost
		var unfinished int64
		if err := rows.Scan(&index, &cost.Model, &cost.Effort, &cost.Requests,
			&cost.ListNano, &cost.BilledNano, &cost.Unpriced, &cost.Unbilled,
			&cost.InputTokens, &cost.OutputTokens, &cost.CacheReadTokens, &cost.CacheWriteTokens,
			&cost.RequestsWithoutTokens, &unfinished); err != nil {
			return fmt.Errorf("scan cost: %w", err)
		}
		owner := owners[index]
		owner.step.UnfinishedRequests = unfinished
		cost.Role, cost.Agent = owner.step.Role, owner.step.Agent
		owner.row.addStepCost(owner.step, cost)
		return nil
	})
}

// The query emits one step at a time, with a group per observed model and effort. Keep the
// attempt detail and fold those same groups into the row's cross-attempt breakdown once.
func (row *outcomeRow) addStepCost(step outcomeStep, cost outcomeCost) {
	if len(row.Steps) == 0 || row.Steps[len(row.Steps)-1].ID != step.ID {
		step.Role, step.Agent, step.Costs = cost.Role, cost.Agent, []outcomeCost{}
		row.Steps = append(row.Steps, step)
	}
	if cost.Requests == 0 {
		row.MissingUsageSteps++
		return
	}
	current := &row.Steps[len(row.Steps)-1]
	current.Costs = append(current.Costs, cost)
	row.Total.add(cost.outcomeSpend)
	for i, group := range row.Costs {
		if group.Role == cost.Role && group.Agent == cost.Agent && group.Model == cost.Model &&
			group.Effort == cost.Effort {
			row.Costs[i].add(cost.outcomeSpend)
			return
		}
	}
	row.Costs = append(row.Costs, cost)
}

// Both spec and item are the canonical encoding written by store.encodeItem. A stale green
// before an evidence amendment must not mark the current requirement as met.
const outcomeEvidence = `SELECT r.epic, r.id,
    CASE WHEN BOOL_OR(ev.phase = 'green') THEN 'green' WHEN BOOL_OR(ev.phase = 'red') THEN 'red' ELSE 'pending' END
FROM epic_requirements r LEFT JOIN evidence_runs ev
    ON ev.epic = r.epic AND ev.item = r.id AND ev.spec = r.item AND ev.passed = 1
WHERE $1::text = '' OR r.epic = $1::text GROUP BY r.epic, r.id, r.position ORDER BY r.epic, r.position`

func (q *outcomeQuery) emptyReport() outcomeReport {
	report := outcomeReport{Scope: outcomeScope, Rows: []*outcomeRow{}, Requirements: []requirementOutcome{},
		ByDesign: spendByID{}, ByContract: spendByID{}, ByChange: spendByID{}}
	if q.unfiltered() {
		report.UnattributedSteps = new(int)
	}
	return report
}

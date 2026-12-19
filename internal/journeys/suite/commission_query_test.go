package suite

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/observe"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

func queryCase() journeys.Scenario {
	d := newDelivery()
	d.prompt, d.propose, d.files = director.QueryPrompt, director.ProposeQuery, project.QueryFiles()
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		var err error
		switch t.role {
		case "planner":
			if d.planned.Swap(true) {
				return "", errors.New("unexpected query replan")
			}
			t.Structured, err = workflow.QueryPlan()
		case "implementer":
			t.Structured, err = writeQuery(t)
		case "verifier":
			if err := d.noPublication(ctx); err != nil {
				return "", err
			}
			p, err := parseOrdinaryReview(t.Prompt)
			if err != nil {
				return "", err
			}
			t.Structured, err = reviewWithChanges(
				ctx,
				t,
				p,
				func(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
					checks, err := queryChanges(call, b)
					if err != nil {
						return nil, err
					}
					plan, err := measureQuery(t, "reviewed", project.QueryFixed)
					if err != nil || !plan.Index || plan.Rows != 1 {
						return nil, errors.New("review rejected full scan")
					}
					moveFact(t, "query-verified", b.Candidate)
					return checks, nil
				},
			)
			if err != nil {
				return "", err
			}
		default:
			return d.standard(ctx, t)
		}
		if err != nil {
			return "", err
		}
		return string(t.Structured), observeParticipant(t, string(t.Structured))
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Groups = "commission-query", false, []string{"commissioning"}
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		path, err := store.Path(os.Getenv)
		if err != nil {
			return err
		}
		return historyDB(ctx, findingHome, path)
	}
	actor := sc.Actor
	sc.Actor = func(ctx context.Context, rec journeys.Recorder) error {
		return withHistoryReaders(ctx, rec, actor)
	}
	sc.Required = append(
		sc.Required,
		"delivery-work",
		"query-work",
		"query-overlap",
		"query-correction",
		"assessment-reads",
	)
	verify := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		candidate, err := approvedCandidate(events)
		return append(
			verify(events),
			journeys.Check{Name: "query-work", Pass: err == nil && queryWork(events, candidate)},
			journeys.Check{Name: "query-overlap", Pass: queryOverlap(events)},
			journeys.Check{Name: "query-correction", Pass: queryCorrection(events)},
			journeys.Check{
				Name: "delivery-work",
				Pass: commissionWork(sc.Name, events) && commissionAttribution(events),
			},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
		)
	}
	return countTests(sc, 4)
}

// Use the world's private locator only for setup. The project service
// names a read-only login in a database with no controller schema.
func historyDB(ctx context.Context, home, path string) error {
	data, err := os.ReadFile(path + ".postgres")
	if err != nil {
		return err
	}
	var loc struct{ Socket, Database, Writer string }
	if err := json.Unmarshal(data, &loc); err != nil {
		return err
	}
	if loc.Socket == "" || loc.Database == "" || loc.Writer == "" {
		return errors.New("missing private database locator")
	}
	db, reader := "history_"+loc.Database, "reader_"+loc.Database
	setup := exec.CommandContext(ctx, "psql", "-Xq", "-v", "ON_ERROR_STOP=1",
		"-h", loc.Socket, "-U", loc.Writer, "-d", "postgres", "-v", "db="+db, "-v", "reader="+reader)
	setup.Env = []string{"PATH=" + os.Getenv("PATH")}
	// The readiness ledger challenge uses 1,024 competing identities. Give
	// each a history of 128 revisions, with the same revision numbers and
	// different latest values to expose accidental cross-account reads.
	setup.Stdin = strings.NewReader(`
 CREATE ROLE :"reader" LOGIN;
 CREATE DATABASE :"db" TEMPLATE template0;
 REVOKE ALL ON DATABASE :"db" FROM PUBLIC;
 GRANT CONNECT ON DATABASE :"db" TO :"reader";
 \connect :db
 CREATE TABLE history (account int, seq int, greeting text NOT NULL, PRIMARY KEY(account,seq));
 INSERT INTO history
 SELECT account, seq, CASE WHEN account <> 1 THEN 'other' WHEN seq=128 THEN 'hello' ELSE 'before' END
 FROM generate_series(1,1025) account CROSS JOIN generate_series(1,128) seq;
 ANALYZE history;
 GRANT SELECT ON history TO :"reader";
 `)
	if err := setup.Run(); err != nil {
		return fmt.Errorf("provision application history: %w", err)
	}
	service := fmt.Sprintf("[history]\nhost=%s\ndbname=%s\nuser=%s\n", loc.Socket, db, reader)
	return os.WriteFile(home+"/.pg_service.conf", []byte(service), 0600)
}

func historyCommand(ctx context.Context, sql string) *exec.Cmd {
	return exec.CommandContext(ctx, "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "service=history", "-c", sql)
}

// The representative load is 131,200 history rows. COPY backpressure holds
// a concurrent snapshot open across the base measurement and fleet dispatch.
// This proves session overlap, not sustained CPU or I/O contention.
func withHistoryReaders(
	ctx context.Context,
	rec journeys.Recorder,
	actor func(context.Context, journeys.Recorder) error,
) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := historyCommand(ctx, "COPY (SELECT account,seq,greeting FROM history ORDER BY account,seq) TO STDOUT")
	cmd.Env = append(os.Environ(), "PGAPPNAME=journey-history-export")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	reader := bufio.NewReader(pipe)
	first, err := reader.ReadString('\n')
	if err != nil || first != "1\t1\tbefore\n" {
		cancel()
		_ = cmd.Wait()
		return errors.New("no export")
	}
	rec.Emit(journeys.Event{Source: "postgres", Kind: journeys.Command, Name: "history-export", Phase: "start"})
	workErr := actor(ctx, rec)
	status, err := historyCommand(
		ctx,
		"SELECT count(*) FROM pg_stat_activity WHERE application_name='journey-history-export' AND state='active' AND query LIKE 'COPY %'",
	).Output()
	if err != nil || string(status) != "1\n" {
		workErr = errors.Join(workErr, errors.New("lost concurrent reader"))
	}
	_, drainErr := io.Copy(io.Discard, reader)
	if err := errors.Join(workErr, drainErr, cmd.Wait()); err != nil {
		return err
	}
	rec.Emit(
		journeys.Event{Source: "postgres", Kind: journeys.Command, Name: "history-export", Phase: "end", Outcome: "ok"},
	)
	return nil
}

type queryPlan struct {
	Buffers int
	Rows    float64
	Index   bool
}

type explainNode struct {
	Type  string  `json:"Node Type"`
	Hit   int     `json:"Shared Hit Blocks"`
	Read  int     `json:"Shared Read Blocks"`
	Rows  float64 `json:"Actual Rows"`
	Index string  `json:"Index Name"`
	Plans []explainNode
}

func readPlan(data []byte) (queryPlan, error) {
	var result []struct{ Plan explainNode }
	if json.Unmarshal(data, &result) != nil || len(result) != 1 {
		return queryPlan{}, errors.New("missing executed plan")
	}
	root := result[0].Plan
	plan := queryPlan{Buffers: root.Hit + root.Read}
	var walk func(explainNode)
	walk = func(node explainNode) {
		plan.Rows = max(plan.Rows, node.Rows)
		if node.Index == "history_pkey" {
			plan.Index = true
		}
		for _, child := range node.Plans {
			walk(child)
		}
	}
	walk(root)
	if plan.Buffers <= 0 || root.Rows != 1 {
		return queryPlan{}, errors.New("missing query work or row")
	}
	return plan, nil
}

func measureQuery(t *turn, phase, query string) (queryPlan, error) {
	out, err := t.run(
		"psql",
		"-XAtq",
		"-v",
		"ON_ERROR_STOP=1",
		"service=history",
		"-c",
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query,
	)
	if err != nil {
		return queryPlan{}, err
	}
	plan, err := readPlan(out)
	if err != nil {
		return queryPlan{}, err
	}
	t.rec.Emit(
		journeys.Event{
			Source:  "postgres",
			Kind:    journeys.Command,
			Name:    "query-plan",
			Phase:   phase,
			Outcome: strconv.Itoa(plan.Buffers),
			Attempt: t.Attempt,
			Role:    t.role,
			Data:    out,
		},
	)
	return plan, nil
}

func writeQuery(t *turn) ([]byte, error) {
	brief, err := readOrdinaryBrief(t.Prompt)
	if err != nil || !strings.Contains(t.Prompt, `greeting() = "before", want "hello"`) {
		return nil, errors.New("no history defect")
	}
	sql, err := t.run("git", "show", brief.base+":latest.sql")
	if err != nil || string(sql) != project.QueryBase {
		return nil, errors.New("unexpected query")
	}
	if _, err = measureQuery(t, "base", string(sql)); err != nil {
		return nil, err
	}
	// First repair returns the right value but still materializes every
	// account. Inspect that execution before accepting the second edit.
	first := strings.Replace(string(sql), "ORDER BY account, seq", "ORDER BY account, seq DESC", 1)
	for _, edit := range []struct{ phase, sql string }{{"first", first}, {"fixed", project.QueryFixed}} {
		if _, err = t.call([]byte(edit.sql), "tee", "latest.sql"); err != nil {
			return nil, err
		}
		val, err := t.run("psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "service=history", "-f", "latest.sql")
		if err != nil || string(val) != "hello\n" {
			return nil, errors.New("wrong latest greeting")
		}
		m, err := measureQuery(t, edit.phase, edit.sql)
		if err != nil {
			return nil, err
		}
		if edit.phase == "first" && m.Rows <= 1 {
			return nil, errors.New("first edit did not reproduce excess reads")
		}
	}
	if _, err := fanoutGit(
		t,
		"commit",
		"-qm",
		"Seek the newest row for the requested account",
		"--",
		"latest.sql",
	); err != nil {
		return nil, err
	}
	rev, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	moveFact(t, "query-commit", rev)
	return json.Marshal(
		map[string]string{
			"status":  "done",
			"commit":  rev,
			"summary": "Correcting order alone still materialized the table. The scoped reverse lookup returned hello using the primary key.",
		},
	)
}

func queryChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	changed, err := call(nil, "git", "diff", "--name-only", "--no-renames", b.Origin, b.Candidate, "--")
	if err != nil || string(changed) != "latest.sql\n" || !ordinaryReceipts(b.BeforeAfter) {
		return nil, errors.New("query scope or receipts changed")
	}
	if _, err := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate); err != nil {
		return nil, err
	}
	for _, file := range []struct{ rev, sql string }{{b.Origin, project.QueryBase}, {b.Candidate, project.QueryFixed}} {
		data, err := call(nil, "git", "show", file.rev+":latest.sql")
		if err != nil || string(data) != file.sql {
			return nil, errors.New("unrecognized query")
		}
	}
	return []ordinaryChallenge{
		{
			Source:    "risk",
			Duty:      "security",
			Challenge: "Can another account supply the value?",
			Finding:   "The predicate selects account 1 before limiting.",
		},
		{
			Source:    "risk",
			Duty:      "performance",
			Challenge: "Can the query stop at the latest row?",
			Finding:   "The key orders seq within account. DESC LIMIT 1 permits a backward index scan.",
		},
		{
			Source:    "destination",
			Duty:      "release",
			Challenge: "Does the schema change?",
			Finding:   "Only latest.sql changes on this fast forward.",
		},
		{
			Source:    "before-after",
			Duty:      "assurance",
			Challenge: "Did the new result replace the old?",
			Finding:   b.BeforeAfter,
		},
	}, nil
}

func queryCorrection(events []journeys.Event) bool {
	var measured []queryPlan
	var attempt string
	for _, e := range events {
		if e.Name != "query-plan" || e.Role != "implementer" {
			continue
		}
		if e.Attempt == "" || attempt != "" && e.Attempt != attempt || len(measured) >= 3 ||
			e.Phase != []string{"base", "first", "fixed"}[len(measured)] {
			return false
		}
		attempt = e.Attempt
		p, err := readPlan(e.Data)
		if err != nil {
			return false
		}
		measured = append(measured, p)
	}
	return len(measured) == 3 && measured[2].Index && measured[2].Rows == 1 && measured[0].Rows > 1 &&
		measured[1].Rows > 1 &&
		measured[2].Buffers < min(measured[0].Buffers, measured[1].Buffers)
}

func queryWork(events []journeys.Event, candidate string) bool {
	if movedHead(events, "query-commit") == "" || candidate == "" || movedHead(events, "query-verified") != candidate {
		return false
	}
	i := jointOne(events, func(e journeys.Event) bool {
		return e.Name == "query-plan" && e.Role == "verifier" && e.Phase == "reviewed"
	})
	if i < 0 {
		return false
	}
	plan, err := readPlan(events[i].Data)
	return err == nil && plan.Index && plan.Rows == 1
}

func queryOverlap(events []journeys.Event) bool {
	var order []string
	for _, e := range events {
		if e.Name == "history-export" || e.Name == inspectionDispatch || e.Name == "query-plan" && e.Phase == "base" {
			order = append(order, e.Name+"/"+e.Phase)
		}
	}
	return slices.Equal(
		order,
		[]string{
			"history-export/start",
			"query-plan/base",
			inspectionDispatch + "/start",
			inspectionDispatch + "/end",
			"history-export/end",
		},
	)
}

func TestCommissionHistoryService(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PGSERVICEFILE", home+"/.pg_service.conf")
	path := home + "/controller"
	pgtest.Seed(t, path)
	if err := historyDB(t.Context(), home, path); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct{ sql, want string }{
		{"SELECT count(*),count(DISTINCT account) FROM history", "131200|1025"},
		{"SELECT rolsuper, rolcreatedb, rolcreaterole FROM pg_roles WHERE rolname=current_user", "f|f|f"},
		{"SELECT string_agg(tablename, ',') FROM pg_tables WHERE schemaname='public'", "history"},
		{"SELECT has_table_privilege('history','INSERT,UPDATE,DELETE,TRUNCATE')", "f"},
		{"SELECT has_schema_privilege('public','CREATE')", "f"},
	} {
		out, err := historyCommand(t.Context(), check.sql).Output()
		if err != nil || string(out) != check.want+"\n" {
			t.Errorf("%s: got %q, %v, want %q", check.sql, out, err, check.want)
		}
	}
	if err := historyCommand(t.Context(), "UPDATE history SET greeting='wrong' WHERE false").Run(); err == nil {
		t.Error("project service can write application data")
	}
	// The limited role must also be able to observe its own export while
	// the real application queries execute against the same history.
	rec := observe.New()
	err := withHistoryReaders(t.Context(), rec, func(ctx context.Context, _ journeys.Recorder) error {
		for _, sample := range []struct{ query, want string }{{project.QueryBase, "before"}, {project.QueryFixed, "hello"}} {
			out, err := historyCommand(ctx, sample.query).Output()
			if err != nil {
				return fmt.Errorf("history lookup: %w", err)
			}
			if string(out) != sample.want+"\n" {
				return fmt.Errorf("history lookup: got %q, want %q", out, sample.want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	events := rec.Snapshot()
	if len(events) != 2 || events[0].Phase != "start" || events[1].Outcome != "ok" {
		t.Fatalf("missing concurrent export: %v", events)
	}
}

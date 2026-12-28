package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
)

// queryPlanSource matches the sqlc output, one generated file for each query file.
const queryPlanSource = "sqlcgen/*.sql.go"

// TestReaderQueryPlans fails when a Reader query scans the events table without a partial index. It takes each
// query's text from sqlc output, runs EXPLAIN on it over an empty store, and rejects any plan row
// that scans events, under its name or any alias, by a full scan or by an index that is not partial. A search of
// events is not a scan and passes.
// An exported *Reader method with no entry in the list below fails too, so a new reader query cannot skip the check.
func TestReaderQueryPlans(t *testing.T) {
	t.Parallel()
	// readerQueries names the sqlcgen queries that each exported *Reader method issues.
	readerQueries := map[string][]string{
		"Events":              {"EventPageAfter", "OldestEventSeq", "NewestEventSeq", "ListUnfinishedEngineText"},
		"Snapshot":            {"ListSessions", "NewestEventSeq"},
		"EngineHistory":       {"GetPlacedSession", "SessionEventsAfter", "ListEngineText"},
		"EngineEventsBefore":  {"GetPlacedSession", "SessionEventsBefore"},
		"ServiceEventsAfter":  {"ServiceEventsAfter"},
		"ServiceEventsBefore": {"ServiceEventsBefore"},
		"OtherShipperHistory": {"OtherShipperHistory"},
		"SessionKind":         {"GetPlacedSession"},
		"EngineTurnEnds":      {"GetPlacedSession", "SessionTurnEnds"},
		"HeadlessSessions":    {"ListHeadlessSessions"},
		"LastTurnEnds":        {"LastTurnEnds"},
		"Dirs":                {"ListKnownDirs"},
		"Device":              {"GetDevice"},
		"HostPanes":           {"ListHostSessions"},
		"SessionClaude":       {"GetSessionClaude"},
		"SessionUses":         {"ListSessionUsesOfClaudeSessions"},
		"BilledSeats":         {"ListBilledAccountSeats"},
		"PromptStates":        {"ListPromptStates"},
		"ArchivedRows":        {"ListArchivedRows"},
		"ClosureVerdicts":     {"ListClosureVerdicts"},
		"PutOffQuestions":     {"ListPutOffQuestions"},
		"PaneSends":           {"ListPaneSends"},
		"PendingCallerEvents": {"ListPendingCallerSteps"},
		"Accounts":            {"ListLLMAccounts"},
		"Default":             {"GetAccountDefault"},
		"Routes":              {"GetRouteRegistry", "ListRouteSeats", "ListRouteContexts", "ListRouteBindings"},
		"LimitAnswers":        {"ListAccountLimitAnswers"},
		"RoutesSnapshot": {
			"GetRouteRegistry", "ListRouteSeats", "ListRouteContexts", "ListRouteBindings", "GetAccountDefault",
			"ListLLMAccountTokens", "ListLLMAccounts", "ListAccountPins", "ListClaudeSessionDirectories",
			"ListStepWorkspaces", "ListAccountLimitAnswers", "GetClaudeSessionDirectory",
		},
		"HostReports":       {"ListHostReports"},
		"NewestHostHealths": {"ListNewestHostHealth"},
		"InboxStats":        {"InboxStats"},
		"PinsSnapshot": {
			"ListAccountPins", "GetAccountDefault", "ListConversationDirs", "ListHostStepWorkspaces",
		},
		"ClientMessagePrompts": {"GetClientMessage"},
		"Close":                {},
	}
	checkReaderMethodsListed(t, readerQueries)

	texts := sqlcQueryTexts(t)
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	partial := partialIndexesOf(t, s.db.DB, "events")
	for method, names := range readerQueries {
		for _, name := range names {
			text, ok := texts[name]
			if !ok {
				t.Fatalf("Reader.%s issues query %s, which the sqlc sources do not define", method, name)
			}
			for _, detail := range unpartitionedEventsScans(t, s.db.DB, partial, name, text) {
				t.Errorf("Reader.%s query %s: plan row %q scans events without a partial index",
					method, name, detail)
			}
		}
	}
}

// TestDueResumeQueryPlans fails when a query of the due pass or of a limit's write scans due_resumes without a
// partial index. The table keeps every row it closes, so a full scan grows with each reset the store has seen. A
// search of due_resumes is not a scan and passes.
func TestDueResumeQueryPlans(t *testing.T) {
	t.Parallel()
	texts := sqlcQueryTexts(t)
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	partial := partialIndexesOf(t, s.db.DB, "due_resumes")
	names := map[string]bool{"due_resumes": true}
	for _, name := range []string{"InsertDueResume", "GetDueResume", "ListDueResumes", "CloseDueResume", "CloseDueResumesOf"} {
		text, ok := texts[name]
		if !ok {
			t.Fatalf("query %s is not defined in %s", name, queryPlanSource)
		}
		for _, detail := range planDetails(t, s.db.DB, name, text) {
			if index, scans := eventsScan(detail, names); scans && !partial[index] {
				t.Errorf("query %s: plan row %q scans due_resumes without a partial index", name, detail)
			}
		}
	}
}

// TestHolderPromptQueryPlans fails when a query that writes a turn end's answered uuids, lists or counts the holder
// prompts no later turn end answers, or lists the owed prompts, scans events without a partial index. Re-adoption counts
// the owed prompts of each holder it attaches, and events holds every session's log, so a full scan of it grows with the
// whole store. A search of events is not a scan and passes.
func TestHolderPromptQueryPlans(t *testing.T) {
	t.Parallel()
	texts := sqlcQueryTexts(t)
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	partial := partialIndexesOf(t, s.db.DB, "events")
	for _, name := range []string{
		"InsertEngineTurnEndedEvent", "ListHolderPrompts", "CountHolderPromptsUnanswered", "ListOwedPrompts",
	} {
		text, ok := texts[name]
		if !ok {
			t.Fatalf("query %s is not defined in %s", name, queryPlanSource)
		}
		for _, detail := range unpartitionedEventsScans(t, s.db.DB, partial, name, text) {
			t.Errorf("query %s: plan row %q scans events without a partial index", name, detail)
		}
	}
}

// TestSessionHeadlineQueryPlans fails when a headline query scans events without a partial index. The headline pass
// lists the due sessions on every pass and reads each due session's recent turns, so each of these must search events
// by session rather than read the whole table. A search of events is not a scan and passes.
func TestSessionHeadlineQueryPlans(t *testing.T) {
	t.Parallel()
	texts := sqlcQueryTexts(t)
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	partial := partialIndexesOf(t, s.db.DB, "events")
	for _, name := range []string{"ListHeadlineDueSessions", "GetHeadlineDueSession", "ListRecentTurns", "SetSessionHeadline"} {
		text, ok := texts[name]
		if !ok {
			t.Fatalf("query %s is not defined in %s", name, queryPlanSource)
		}
		for _, detail := range unpartitionedEventsScans(t, s.db.DB, partial, name, text) {
			t.Errorf("query %s: plan row %q scans events without a partial index", name, detail)
		}
	}
}

// TestReaderQueryPlansAliases checks that the guard sees a scan of events under an alias, with or without AS, and
// passes a search of events under an alias. EXPLAIN names an aliased table by its alias, so each plan row
// of a query that reads events through an alias must be matched against the names that the query gives events.
func TestReaderQueryPlansAliases(t *testing.T) {
	t.Parallel()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	partial := partialIndexesOf(t, s.db.DB, "events")
	for _, tc := range []struct {
		name    string
		text    string
		flagged bool
	}{
		{"aliased scan", `SELECT p.payload FROM events AS p WHERE p.kind = 'x'`, true},
		{"aliased scan without AS", `SELECT p.payload FROM events p WHERE p.kind = 'x'`, true},
		{
			"aliased scan through a non-partial index",
			`SELECT p.session_id, MAX(p.at) FROM events AS p WHERE p.kind = 'session_changed' GROUP BY p.session_id`,
			true,
		},
		{"index endpoint", `SELECT MAX(seq) FROM events`, false},
		{"filtered endpoint", `SELECT MAX(seq) FROM events WHERE kind = 'x'`, true},
		{"aliased search", `SELECT p.payload FROM events AS p WHERE p.seq = $1`, false},
	} {
		rows := unpartitionedEventsScans(t, s.db.DB, partial, tc.name, tc.text)
		if got := len(rows) > 0; got != tc.flagged {
			t.Errorf("%s: flagged = %v (plan rows flagged %q), want %v", tc.name, got, rows, tc.flagged)
		}
	}
}

// TestReaderQueryPlansHeadlessColumns fails when ListHeadlessSessions reads event payloads again, or when its plan
// touches events other than by an index SEARCH. The listing reads the four columns each session row stores, so its
// text holds no payload, and events is searched only for the cutoff EXISTS. A plan row that scans events, or
// searches it without an index, would read the table's history on every listing. It logs the payload check and
// each plan row.
func TestReaderQueryPlansHeadlessColumns(t *testing.T) {
	t.Parallel()
	text, ok := sqlcQueryTexts(t)["ListHeadlessSessions"]
	if !ok {
		t.Fatalf("query ListHeadlessSessions is not defined in %s", queryPlanSource)
	}
	hasJSON := strings.Contains(text, "payload")
	t.Logf("ListHeadlessSessions payload check: text holds payload = %v", hasJSON)
	if hasJSON {
		t.Errorf("query ListHeadlessSessions holds payload, want the four session columns read directly")
	}

	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	names := eventsNames(text)
	searches := 0
	for _, detail := range planDetails(t, s.db.DB, "ListHeadlessSessions", text) {
		t.Logf("ListHeadlessSessions plan row: %q", detail)
		fields := strings.Fields(detail)
		if len(fields) < 2 || !names[fields[1]] {
			continue
		}
		if fields[0] != "SEARCH" || !strings.Contains(text, "EXISTS") || !strings.Contains(detail, "INDEX") {
			t.Errorf("query ListHeadlessSessions: plan row %q touches events other than by an index SEARCH "+
				"for the cutoff EXISTS", detail)
			continue
		}
		searches++
	}
	if searches == 0 {
		t.Errorf("query ListHeadlessSessions: no plan row is an index SEARCH for the cutoff EXISTS")
	}
}

// unpartitionedEventsScans returns the plan rows of the query name, whose text is text, that scan events without a
// partial index.
func unpartitionedEventsScans(t *testing.T, db *sql.DB, partial map[string]bool, name, text string) []string {
	t.Helper()
	names := eventsNames(text)
	var rows []string
	for _, detail := range planDetails(t, db, name, text) {
		index, scans := eventsScan(detail, names)
		if scans && !partial[index] {
			rows = append(rows, detail)
		}
	}
	return rows
}

// checkReaderMethodsListed fails for each exported *Reader method that has no entry in listed.
func checkReaderMethodsListed(t *testing.T, listed map[string][]string) {
	t.Helper()
	for method := range reflect.TypeFor[*Reader]().Methods() {
		if _, ok := listed[method.Name]; !ok {
			t.Errorf(
				"exported Reader method %s has no entry in TestReaderQueryPlans; list the sqlcgen queries it issues",
				method.Name,
			)
		}
	}
}

// sqlcQueryTexts returns the SQL text of each query in the files queryPlanSource matches, keyed by the query name in
// its "-- name:" header line.
func sqlcQueryTexts(t *testing.T) map[string]string {
	t.Helper()
	texts := make(map[string]string)
	sources, err := filepath.Glob(queryPlanSource)
	if err != nil || len(sources) == 0 {
		t.Fatalf("sqlc output %s = %v, %v; want at least one file", queryPlanSource, sources, err)
	}
	for _, source := range sources {
		addQueryTexts(t, texts, source)
	}
	return texts
}

func addQueryTexts(t *testing.T, texts map[string]string, source string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), source, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", source, err)
	}
	for _, text := range stringConsts(t, file, source) {
		if name, ok := queryName(text); ok {
			texts[name] = text
		}
	}
}

// stringConsts returns the value of each single-valued string declaration in file, in source order.
func stringConsts(t *testing.T, file *ast.File, source string) []string {
	t.Helper()
	var values []string
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Values) != 1 {
			return true
		}
		lit, ok := spec.Values[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		value, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatalf("unquote %s in %s: %v", spec.Names[0].Name, source, err)
		}
		values = append(values, value)
		return true
	})
	return values
}

// queryName returns the name in the "-- name: NAME :many" header line that opens a sqlc query, and false when text
// has no such line.
func queryName(text string) (string, bool) {
	header, _, _ := strings.Cut(text, "\n")
	rest, ok := strings.CutPrefix(header, "-- name: ")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, " ")
	return name, true
}

// partialIndexesOf maps each index on table to whether it is a partial index.
func partialIndexesOf(t *testing.T, db *sql.DB, table string) map[string]bool {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT idx.relname, (i.indpred IS NOT NULL)::int
 FROM pg_index i JOIN pg_class idx ON idx.oid=i.indexrelid
 WHERE i.indrelid=$1::text::regclass`, table)
	if err != nil {
		t.Fatalf("index list of %s: %v", table, err)
	}
	defer rows.Close()
	partial := make(map[string]bool)
	for rows.Next() {
		var name string
		var isPartial int
		if err := rows.Scan(&name, &isPartial); err != nil {
			t.Fatalf("scan index list of %s: %v", table, err)
		}
		partial[name] = isPartial == 1
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read index list of %s: %v", table, err)
	}
	return partial
}

// PostgreSQL identifies the underlying relation even when SQL aliases it.
// Use a generic plan so parameters retain their types and NULL folding cannot
// hide scans. On tiny fixtures, check whether the access path is available.
// The populated query plan tests in postgres/schema_test.py check cost selection.
type queryAccess struct {
	Type     string        `json:"Node Type"`
	Relation string        `json:"Relation Name"`
	Index    string        `json:"Index Name"`
	Cond     string        `json:"Index Cond"`
	Recheck  string        `json:"Recheck Cond"`
	Rows     int64         `json:"Plan Rows"`
	Filter   string        `json:"Filter"`
	Children []queryAccess `json:"Plans"`
}

func (node queryAccess) describe(details *[]string, single bool) {
	if node.Relation != "" && strings.HasSuffix(node.Type, "Scan") {
		condition := node.Cond
		if condition == "" {
			condition = node.Recheck
		}
		kind := "SCAN"
		// MIN/MAX use a one-row limit directly over an ordered index.
		// A filter could still walk the entire index to find one match.
		if condition != "" || (single && node.Index != "" && node.Filter == "" &&
			(node.Type == "Index Only Scan" || node.Type == "Index Scan")) {
			kind = "SEARCH"
		}
		index := node.Index
		if node.Type == "Bitmap Heap Scan" && len(node.Children) == 1 {
			index = node.Children[0].Index
		}
		access := kind + " " + node.Relation
		if index != "" {
			access += " USING INDEX " + index
		}
		*details = append(*details, access+" "+node.Type+" "+condition)
	}
	for _, child := range node.Children {
		child.describe(details, node.Type == "Limit" && node.Rows == 1)
	}
}

func planDetails(t *testing.T, db *sql.DB, name, text string) []string {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx, err := conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(t.Context(), "SET LOCAL enable_seqscan=off"); err != nil {
		t.Fatal(err)
	}
	// Send EXPLAIN with the simple protocol. The extended protocol would
	// require binding the inner statement's parameters before planning it.
	var raw []byte
	err = conn.Raw(func(driver any) error {
		var pg *stdlib.Conn
		switch c := driver.(type) {
		case *stdlib.Conn:
			pg = c
		case *observedReader:
			pg = c.Conn
		default:
			return fmt.Errorf("unexpected connection %T", driver)
		}
		rows, e := pg.Conn().PgConn().Exec(t.Context(), "EXPLAIN (GENERIC_PLAN, FORMAT JSON) "+text).ReadAll()
		if e != nil {
			return e
		}
		if len(rows) != 1 || len(rows[0].Rows) != 1 || len(rows[0].Rows[0]) != 1 {
			return fmt.Errorf("unexpected EXPLAIN result for %s", name)
		}
		raw = rows[0].Rows[0][0]
		return nil
	})
	if err != nil {
		t.Fatalf("EXPLAIN of %s: %v", name, err)
	}
	var plans []struct{ Plan queryAccess }
	if err = json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode plan of %s: %v", name, err)
	}
	var details []string
	plans[0].Plan.describe(&details, false)
	return details
}

// eventsNames returns the names that text refers to the events table by: "events" itself, and each alias that text
// gives it, with or without AS. A keyword that follows events, such as WHERE, matches too; no plan row is named after a
// keyword, so that name matches nothing.
func eventsNames(text string) map[string]bool {
	names := map[string]bool{"events": true}
	for _, match := range regexp.MustCompile(`(?i)\bevents(?:\s+AS)?\s+(\w+)`).FindAllStringSubmatch(text, -1) {
		names[match[1]] = true
	}
	return names
}

// eventsScan reports whether a plan row is a full scan of the events table, and the index that scan reads through,
// which is "" when the row names none. The row names events by one of names, the names its query gives it (see
// eventsNames). A SEARCH row is not a scan and reports false.
func eventsScan(detail string, names map[string]bool) (string, bool) {
	fields := strings.Fields(detail)
	if len(fields) < 2 || fields[0] != "SCAN" || !names[fields[1]] {
		return "", false
	}
	for i := 2; i+1 < len(fields); i++ {
		if fields[i] == "INDEX" {
			return fields[i+1], true
		}
	}
	return "", true
}

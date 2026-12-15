package ledger

import (
	"database/sql"
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

func TestUsageSourcesSchema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.db")
	reader := NewReader(path)
	l, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := reader.UsageInventory(ctx)
	if err != nil || initial.Generation <= 0 {
		t.Fatalf("initial generation: %d, %v", initial.Generation, err)
	}
	key := session.CodexQuotaKey("example-1", "example-2")
	other := session.CodexQuotaKey("example-1", "example-3")
	if key == "" || key == other || key == session.CodexQuotaKey("example-4", "example-2") ||
		session.CodexQuotaKey("", "example-2") != "" || session.CodexQuotaKey("example-1", "") != "" {
		t.Fatal("scope must require and distinguish both verified inputs")
	}
	event := session.Usage{QuotaKey: key, ThreadID: "thread", InputTokens: 10}
	start := NativeStart("A", Start{Context: "ctx", StartedAt: 10}, event)
	if start.Account != "codex-native:A" || start.Seat != start.Account || start.Context != "ctx" ||
		start.Source != (Attribution{Kind: SourceNative, Provider: ProviderCodex, Host: "A", QuotaKey: key}) {
		t.Fatalf("native start: %+v", start)
	}
	replay := event
	replay.QuotaKey = other
	switched := NativeStart("A", Start{StartedAt: 20}, replay)
	gateway := Attribution{Kind: SourceGateway, Seat: "S", StoredKind: StoredBilled, StoredAccountID: "local"}

	limit := session.RateLimit{
		QuotaKey: key, Kind: "codex-primary-300m", Slot: "primary", DurationSeconds: new(int64(18000)),
		Utilization: new(0.0), Status: "allowed", Limited: new(false), ResetsAt: time.Unix(400, 0),
	}
	claim := NativeClaim("B", limit)
	if claim.Name != limit.Kind || claim.Slot != "primary" || claim.Provider != ProviderCodex ||
		claim.DurationSeconds != limit.DurationSeconds || claim.Status != limit.Status || claim.Reset == nil ||
		*claim.Reset != 400 || claim.Limited != limit.Limited || claim.Utilization != limit.Utilization {
		t.Fatalf("native quota conversion: %+v", claim)
	}
	first := start.Source.Membership(ProviderCodex, 10)
	second := switched.Source.Membership(ProviderCodex, 20)
	remote := claim.Source.Membership(claim.Provider, 30)
	unknown := NativeClaim("A", session.RateLimit{Slot: "primary"})
	unresolved := unknown.Source.Membership(ProviderCodex, 40)
	shared := gateway.Membership(ProviderClaude, 21)
	if first.Key == second.Key || first.Key != string(key) || remote.UsageScope != first.UsageScope ||
		remote.SourceKey == first.SourceKey || unresolved.Key != unresolved.SourceKey || unresolved.Key == first.Key ||
		unknown.Reset != nil || unknown.DurationSeconds != nil || shared.Key != shared.SourceKey ||
		start.Source.Membership(ProviderClaude, 10).Key == first.Key {
		t.Fatal("conflated host, verified account, stored relation or provider")
	}
	changes := UsageChanges{
		Sources: []UsageSource{first, second, remote, unresolved, shared},
		Windows: []UsageWindow{
			{UsageScope: remote.UsageScope, SourceKey: remote.SourceKey, Claim: claim.Slot,
				PeriodKey: "p2", DurationSeconds: claim.DurationSeconds, UpdatedAt: 30, ObservedAt: new(int64(29)),
				Utilization: claim.Utilization, UtilizationObservedAt: new(int64(25)), ResetAt: claim.Reset,
				StaleAt: new(int64(90)), Status: &claim.Status, Limited: claim.Limited},
			{UsageScope: unresolved.UsageScope, SourceKey: unresolved.SourceKey, Claim: unknown.Slot, UpdatedAt: 40},
		},
		Withdrawals: []UsageWithdrawal{
			{UsageScope: first.UsageScope, Claim: "primary", PeriodKey: "p1", UpdatedAt: 24},
		},
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeUsageIn(ctx, tx, changes); err != nil {
		t.Fatal(errors.Join(err, tx.Rollback()))
	}
	if before, err := reader.UsageInventory(ctx); err != nil || !reflect.DeepEqual(before, initial) {
		t.Fatalf("uncommitted inventory visible: %+v, %v", before, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	closeSourcesLedger(t, l)
	got, err := reader.UsageInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(changes.Sources, func(a, b UsageSource) int {
		return strings.Compare(string(a.Provider)+a.Key+a.SourceKey, string(b.Provider)+b.Key+b.SourceKey)
	})
	if got.Generation <= initial.Generation || !reflect.DeepEqual(got.UsageChanges, changes) {
		t.Fatalf("inventory after commit: %+v, want %+v and a newer generation", got, changes)
	}

	l, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSourcesLedger(t, l)
	if err := l.RecordCodex(ctx, start, event); err != nil {
		t.Fatal(err)
	}
	// Same cumulative reading after a switch must not create another request or transfer the first one.
	if err := l.RecordCodex(ctx, switched, replay); err != nil {
		t.Fatal(err)
	}
	if count := countRows(t, l.db, `SELECT count(*) FROM requests`); count != 1 {
		t.Fatalf("replayed requests: %d", count)
	}
	checkRequestSource(t, l, 1, start.Source)
	if _, err := l.db.ExecContext(ctx, `INSERT INTO request_sources SELECT * FROM request_sources`); err == nil {
		t.Fatal("accepted two attributions of one request")
	}
	id, err := l.Start(ctx, Start{Source: gateway, Account: "spend", StartedAt: 21})
	if err != nil {
		t.Fatal(err)
	}
	checkRequestSource(t, l, id, gateway)
	bad := gateway
	bad.Provider, bad.QuotaKey = ProviderCodex, "not-an-opaque-key"
	_, err = l.Start(ctx, Start{Source: bad})
	if err == nil || countRows(t, l.db, `SELECT count(*) FROM requests`) != 2 {
		t.Fatal("unverified key accepted or request not rolled back")
	}
}

func checkRequestSource(t *testing.T, l *Ledger, id int64, want Attribution) {
	t.Helper()
	tx, err := l.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := requestSourceIn(t.Context(), tx, id)
	if err = errors.Join(err, tx.Rollback()); err != nil || got != want {
		t.Fatalf("request %d: got %+v, %v; want %+v", id, got, err, want)
	}
}

func closeSourcesLedger(t *testing.T, l *Ledger) {
	t.Helper()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

func sourcesMigrations(t *testing.T) (fstest.MapFS, string, string) {
	t.Helper()
	files, err := fs.Glob(MigrationFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	all := fstest.MapFS{}
	var six, seven string
	for _, name := range files {
		switch {
		case strings.HasPrefix(name, "migrations/00006_"):
			six = name
		case strings.HasPrefix(name, "migrations/00007_"):
			seven = name
		case name > "migrations/00007_":
			continue
		}
		data, err := MigrationFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		all[name] = &fstest.MapFile{Data: data}
	}
	if seven == "" {
		t.Fatal("missing embedded 00007")
	}
	if six == "" {
		// The independent R2 migration at 0b408e1e6, only until it is embedded here.
		six = "migrations/00006_test_only_reading_order.sql"
		all[six] = &fstest.MapFile{Data: []byte(`-- +goose Up
ALTER TABLE limit_readings ADD COLUMN updated_at INTEGER;
-- +goose Down
ALTER TABLE limit_readings DROP COLUMN updated_at;
`)}
	}
	t.Logf("using %s and %s", six, seven)
	return all, six, seven
}

func openSourcesVersion(t *testing.T, path string, migrations fs.FS, versions string) *Ledger {
	t.Helper()
	l, err := openWithMigrations(t.Context(), path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	err = l.db.QueryRowContext(t.Context(), `SELECT group_concat(version_id, ',') FROM
		(SELECT version_id FROM goose_db_version WHERE is_applied ORDER BY id)`).Scan(&got)
	if err != nil || got != versions {
		t.Fatalf("applied migrations: %s, %v; want %s", got, err, versions)
	}
	t.Logf("applied migrations in order: %s", got)
	return l
}

func seedSourcesV5(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `
		INSERT INTO requests(id,started_at,completed_at,account,seat,context,requested_model,claude_session,agent_id,agent_type)
		VALUES (1,10,12,'gateway','S','ctx','M','session','',''),(2,20,20,'codex-native:A','codex-native:A','','N','T','','');
		INSERT INTO request_claims VALUES (1,'5h',0.25,300,'allowed');
		INSERT INTO limit_claim_models VALUES ('gateway','5h','M');
		INSERT INTO limit_readings VALUES ('gateway','5h',0.25,300,'allowed',12,1,1),
			('codex-native:A','codex-secondary',0,NULL,'',15,0,0);
		INSERT INTO codex_usage VALUES (2,'T','turn',36,4,12,1);`)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string][]string{}
	for _, query := range []string{
		`SELECT * FROM requests WHERE id IN (1,2) ORDER BY id`, `SELECT * FROM codex_usage`,
		`SELECT * FROM request_claims`, `SELECT * FROM limit_claim_models`,
		`SELECT account,claim,utilization,reset_at,status,observed_at,request_id,dropped FROM limit_readings ORDER BY account`,
	} {
		rows[query] = snapshotRows(t, db, query)
	}
	return rows
}

func TestUsageSourcesMigrationOrders(t *testing.T) {
	all, six, seven := sourcesMigrations(t)
	five := maps.Clone(all)
	delete(five, six)
	delete(five, seven)
	const base = "0,1,2,3,4,5"
	for _, tc := range []struct{ name, missing, first, last string }{
		{"SixThenSeven", seven, ",6", ",7"},
		{"SevenThenSix", six, ",7", ",6"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "ledger.db")
			l := openSourcesVersion(t, path, five, base)
			original := seedSourcesV5(t, l.db)
			closeSourcesLedger(t, l)
			intermediate := maps.Clone(all)
			delete(intermediate, tc.missing)
			l = openSourcesVersion(t, path, intermediate, base+tc.first)
			start := Start{StartedAt: 30, Source: Attribution{Kind: SourceGateway, Seat: "served",
				StoredKind: StoredSubscription, StoredAccountID: "local", Provider: ProviderCodex,
				QuotaKey: session.CodexQuotaKey("example", "workspace")}}
			var id int64
			var err error
			if tc.missing == six {
				id, err = l.Start(ctx, start)
			} else {
				_, err = l.db.ExecContext(ctx, `UPDATE limit_readings SET updated_at = 25 WHERE request_id = 1`)
			}
			if err != nil {
				t.Fatal(err)
			}
			closeSourcesLedger(t, l)
			// A binary that knows only through 6 must not fill the gap under 7.
			older := maps.Clone(all)
			delete(older, seven)
			if tc.missing == seven {
				older = five
			}
			before := stateOf(t, path)
			if _, err := openWithMigrations(ctx, path, older); !errors.Is(err, ErrTooNew) {
				t.Fatalf("downgrade: got %v, want ErrTooNew", err)
			}
			requireOrreryUnchanged(t, path, before, "refused downgrade")
			versions := base + tc.first + tc.last
			l = openSourcesVersion(t, path, all, versions)
			if tc.missing == seven {
				id, err = l.Start(ctx, start)
			} else {
				_, err = l.db.ExecContext(ctx, `UPDATE limit_readings SET updated_at = 25 WHERE request_id = 1`)
			}
			if err != nil {
				t.Fatal(err)
			}
			closeSourcesLedger(t, l)
			l = openSourcesVersion(t, path, all, versions)
			checkRequestSource(t, l, id, start.Source)
			checkRequestSource(t, l, 1, Attribution{})
			checkRequestSource(t, l, 2, Attribution{})
			original[`SELECT updated_at FROM limit_readings ORDER BY request_id`] = []string{"[<nil>]", "[25]"}
			for query, want := range original {
				if got := snapshotRows(t, l.db, query); !slices.Equal(got, want) {
					t.Fatalf("%s: got %v; want %v", query, got, want)
				}
			}
			closeSourcesLedger(t, l)
		})
	}
}

package store

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// TestStoreReadHandleReadsWhileAWriteHoldsTheWriter holds the writer inside writeDB until the deferred
// release closes. Meanwhile each read of a session, a step and the stored notices returns without error, since reads
// run on the read pool and never wait for the writer.
func TestStoreReadHandleReadsWhileAWriteHoldsTheWriter(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineAdd{ID: "e1", Dir: "/work/engine", State: "idle"}, stepAddOf("s1"),
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	if err := s.PutNotice(ctx, NoticeRow{ID: 1, Session: "e1", State: "waiting"}); err != nil {
		t.Fatalf("PutNotice: %v", err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	var writeErr error
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		writeErr = s.writeDB(ctx, func(sqlcgen.DBTX) error {
			close(entered)
			<-release
			return nil
		})
	}()
	defer func() {
		close(release)
		<-writeDone
		if writeErr != nil {
			t.Errorf("writeDB holding the writer: %v", writeErr)
		}
	}()
	select {
	case <-entered:
	case <-writeDone:
		t.Fatalf("writeDB returned before it held the writer: %v", writeErr)
	}

	if session, err := s.EngineSession(ctx, "e1"); err != nil || session.ID != "e1" {
		t.Fatalf("EngineSession while writeDB holds the writer = %+v, %v; want e1", session, err)
	}
	if step, err := s.Step(ctx, "s1"); err != nil || step.ID != "s1" {
		t.Fatalf("Step while writeDB holds the writer = %+v, %v; want s1", step, err)
	}
	if notices, err := s.Notices(ctx); err != nil || len(notices) != 1 {
		t.Fatalf("Notices while writeDB holds the writer = %+v, %v; want the one stored", notices, err)
	}
}

// TestStoreReadHandleRefusesAWrite runs an INSERT on the read pool. The pool's connections are read-only, so
// PostgreSQL fails the INSERT with its read-only error.
func TestStoreReadHandleRefusesAWrite(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	_, err := s.read.ExecContext(t.Context(),
		`INSERT INTO sessions (id, server, pane) VALUES ('read-handle', 'server', '%1')`)
	if !hasStoreSQLState(err, "25006") {
		t.Fatalf("INSERT on the read pool: %v, want PostgreSQL read-only error", err)
	}
	t.Logf("INSERT on the read pool failed as read-only: %v", err)
}

// TestStoreReadHandleLogsASlowRead keeps a read's rows open while the test call clock moves past slowCallThreshold. The
// read's call runs that long on the read pool, so the store logs it as a slow store call and counts it.
func TestStoreReadHandleLogsASlowRead(t *testing.T) {
	t.Parallel()
	f := newSlowCallFixture(t)
	func() {
		rows, err := f.store.read.QueryContext(t.Context(), `SELECT count(*) FROM sessions`)
		if err != nil {
			t.Fatalf("query on the read pool: %v", err)
		}
		defer func() {
			if closeErr := rows.Close(); closeErr != nil {
				t.Errorf("close the read's rows: %v", closeErr)
			}
		}()
		if err := rows.Err(); err != nil {
			t.Fatalf("rows of the read pool: %v", err)
		}
		f.clock.advance(150 * time.Millisecond)
	}()
	t.Logf("the read logged: %s", strings.TrimSpace(f.logs.String()))
	f.wantSlowCall(t, `queries="SELECT count(*) FROM sessions"`, "wait=0s", "run=150ms")
}

// TestStoreReadHandleWriterReferencedOnlyByWriteFunctions scans the package's non-test files for the writer's field,
// db, and requires the functions that reference it to be Open, writeScoped and Close alone: every read runs on
// the read pool.
func TestStoreReadHandleWriterReferencedOnlyByWriteFunctions(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the package directory: %v", err)
	}
	fset := token.NewFileSet()
	referencing := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "db" {
					referencing[fn.Name.Name] = true
				}
				return true
			})
		}
	}
	got := make([]string, 0, len(referencing))
	for name := range referencing {
		got = append(got, name)
	}
	slices.Sort(got)
	t.Logf("non-test functions referencing the writer handle: %s", strings.Join(got, ", "))
	if want := []string{"Close", "Open", "writeScoped"}; !slices.Equal(got, want) {
		t.Fatalf("functions referencing the writer handle = %v, want %v", got, want)
	}
}

func hasStoreSQLState(err error, code string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == code
}

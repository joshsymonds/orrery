// Package pgtest provisions isolated controller databases for tests.
package pgtest

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/postgres"
)

//go:embed scratch.sh
var scratch string

// One private cluster per test process. The helper owns the temporary
// directory and stops the server on EOF even if the test binary panics.
const supervisor = `
set -eu
parent=${ORRERY_TEST_PG_TMPDIR:-/tmp}
reap_pg_scratch "$parent"
root=$(mktemp -d "$parent/orrery-test.XXXXXXXX")
# Publish only after acquiring the directory lock. pg_ctl passes this
# descriptor on to postgres, including across a supervisor SIGKILL.
exec 8<"$root"
flock 8
(umask 077; printf 'orrery-pgtest-v1 %s\n' "${root##*/}" >"$root/.pgtest")
export PGDATA="$root/data"
cleanup() {
    pg_ctl -D "$PGDATA" -w -m immediate stop >/dev/null 2>&1 || :
    exec 8<&-
    reap_pg_cluster "$root" || :
}
trap cleanup EXIT
initdb -U fixture --auth-local=trust --auth-host=reject --no-locale -E UTF8 >/dev/null
# Repeated template clones generate WAL even after their databases are
# dropped. Target a quarter of the gate's GiB per cluster for checkpoints.
printf "max_wal_size='256MB'\n" >> "$PGDATA/postgresql.conf"
printf "listen_addresses=''\nunix_socket_directories='%s'\nmax_connections=%s\nshared_buffers='32MB'\n" \
    "$root" "$pgtest_max_connections" >> "$PGDATA/postgresql.conf"
pg_ctl -w -l "$root/log" start >/dev/null
printf '%s\n' "$root"
cat 8<&- >/dev/null
`

type server struct {
	socket    string
	lifetime  *os.File
	next      atomic.Uint64
	templates sync.Map
}

const fixtureRole = "fixture"

var start = sync.OnceValues(launch) //nolint:gochecknoglobals // One database supervisor per test binary.

func supervisorCommand(ctx context.Context) *exec.Cmd {
	// #nosec G204 -- only the embedded scratch.sh and constant supervisor form the script. Paths stay in the environment.
	cmd := exec.CommandContext(ctx, "bash", "-c", scratch+supervisor)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "PG") })
	return cmd
}

func launch() (*server, error) {
	rd, wr, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create supervisor pipe: %w", err)
	}
	defer rd.Close()
	cmd := supervisorCommand(context.Background())
	cmd.Stdin = rd
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = wr.Close()
		return nil, fmt.Errorf("open supervisor stdout: %w", err)
	}
	if err = cmd.Start(); err != nil {
		_ = wr.Close()
		return nil, fmt.Errorf("start supervisor: %w", err)
	}
	root, err := bufio.NewReader(out).ReadString('\n')
	_ = out.Close()
	if err != nil {
		_ = wr.Close()
		return nil, errors.Join(err, cmd.Wait())
	}
	srv := &server{socket: strings.TrimSpace(root), lifetime: wr}
	if err = srv.template(); err != nil {
		_ = wr.Close()
		return nil, err
	}
	return srv, nil
}

func (srv *server) config(database string) postgres.Config {
	return postgres.Config{Socket: srv.socket, Database: database, Role: fixtureRole, Connections: 1}
}

func (srv *server) admin(query string) error {
	return srv.adminContext(context.Background(), query)
}

func (srv *server) adminContext(ctx context.Context, query string) error {
	db, err := srv.config("postgres").OpenPool(ctx)
	if err != nil {
		return fmt.Errorf("open admin pool: %w", err)
	}
	_, err = db.ExecContext(ctx, query)
	return errors.Join(err, db.Close())
}

func (srv *server) template() error {
	if err := srv.admin("CREATE DATABASE controller_template"); err != nil {
		return fmt.Errorf("open template: %w", err)
	}
	ctx := context.Background()
	db, err := srv.config("controller_template").OpenPool(ctx)
	if err != nil {
		return fmt.Errorf("open template pool: %w", err)
	}
	return errors.Join(postgres.Initialize(ctx, db), db.Close())
}

// Prepare builds the template before starting timed work.
func Prepare() error { _, err := start(); return err }

// Seed clones the initialized schema once per path. Opening a path again
// reuses the same database, including across reader and daemon restarts.
func Seed(tb testing.TB, path string) bool {
	tb.Helper()
	return SeedFilled(tb, path, "", nil)
}

// SeedFilled materializes the baseline once per key, then clones it for
// each test. Keys never appear in a SQL identifier.
func SeedFilled(tb testing.TB, path, key string, fill func(string) error) bool {
	tb.Helper()
	file := path + ".postgres"
	if _, err := os.Stat(file); err == nil {
		return false
	} else if !errors.Is(err, os.ErrNotExist) {
		tb.Fatal(err)
	}
	srv, err := start()
	if err != nil {
		tb.Fatal(err)
	}
	template := "controller_template"
	if fill != nil {
		build, _ := srv.templates.LoadOrStore(key, sync.OnceValues(func() (string, error) {
			name := fmt.Sprintf("filled_%d", srv.next.Add(1))
			if createErr := srv.admin("CREATE DATABASE " + name + " TEMPLATE controller_template"); createErr != nil {
				return "", createErr
			}
			templatePath := filepath.Join(srv.socket, name)
			if locErr := srv.locator(templatePath+".postgres", name); locErr != nil {
				return "", locErr
			}
			return name, fill(templatePath)
		}))
		makeTemplate, ok := build.(func() (string, error))
		if !ok {
			tb.Fatal("unexpected fixture builder")
		}
		template, err = makeTemplate()
		if err != nil {
			tb.Fatalf("create snapshot %s: %v", key, err)
		}
	}
	srv.clone(tb, file, template)
	return true
}

func (srv *server) clone(tb testing.TB, file, template string) {
	tb.Helper()
	name := fmt.Sprintf("fixture_%d", srv.next.Add(1))
	if err := srv.admin("CREATE DATABASE " + name + " TEMPLATE " + template); err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		// Keep background workers and reconnecting clients out during teardown.
		if err := srv.admin("ALTER DATABASE " + name + " ALLOW_CONNECTIONS false"); err != nil {
			tb.Error(err)
		}
		if err := srv.admin("DROP DATABASE " + name + " WITH (FORCE)"); err != nil {
			tb.Error(err)
		}
	})
	if err := srv.locator(file, name); err != nil {
		tb.Fatal(err)
	}
}

func (srv *server) locator(file, name string) error {
	data, err := json.Marshal(
		map[string]string{"Socket": srv.socket, "Reader": fixtureRole, "Writer": fixtureRole, "Database": name},
	)
	if err != nil {
		return fmt.Errorf("encode locator: %w", err)
	}
	if mkdirErr := os.MkdirAll(filepath.Dir(file), 0o700); mkdirErr != nil {
		return fmt.Errorf("create locator directory: %w", mkdirErr)
	}
	if writeErr := os.WriteFile(file, data, 0o600); writeErr != nil {
		return fmt.Errorf("write locator: %w", writeErr)
	}
	return nil
}

// Admin opens a privileged connection to a fixture created by this test
// process. The caller must close the returned pool.
func Admin(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// Open returns an error for a missing or unavailable private test controller.
func Open(t *testing.T, path string) (*sql.DB, error) {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(path + ".postgres"))
	if err != nil {
		return nil, fmt.Errorf("read locator: %w", err)
	}
	var loc struct {
		Socket   string `json:"socket"`
		Database string `json:"database"`
	}
	if decodeErr := json.Unmarshal(data, &loc); decodeErr != nil {
		return nil, fmt.Errorf("decode fixture locator: %w", decodeErr)
	}
	srv, err := start()
	if err != nil {
		return nil, err
	}
	if srv.socket != loc.Socket {
		return nil, errors.New("not a private test database")
	}
	db, err := srv.config(loc.Database).OpenController(t.Context(), false)
	if err != nil {
		return nil, fmt.Errorf("open fixture pool: %w", err)
	}
	return db, nil
}

// Populate executes fixture setup against a database created by this test
// process, inside the same guarded transaction as ordinary controller writes.
func Populate(t *testing.T, path, statements string, args ...any) {
	t.Helper()
	db := Admin(t, path)
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	Exec(t, db, statements, args...)
}

// Exec runs fixture DML through the normal guarded write transaction.
func Exec(t *testing.T, db *sql.DB, statements string, args ...any) {
	t.Helper()
	if _, err := ExecContext(t.Context(), db, statements, args...); err != nil {
		t.Fatal(err)
	}
}

// ExecContext applies fixture changes through the store's transaction guard.
func ExecContext(ctx context.Context, db *sql.DB, query string, args ...any) (sql.Result, error) {
	var result sql.Result
	_, err := (postgres.Writer{Pool: db}).Write(ctx, nil, func(tx *sql.Tx) error {
		var execErr error
		result, execErr = tx.ExecContext(ctx, query, args...)
		if execErr != nil {
			return fmt.Errorf("execute fixture SQL: %w", execErr)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("write fixture: %w", err)
	}
	return result, nil
}

// Temporary creates a disposable private controller for a standalone fixture.
// The supervisor owns the cluster until the fixture process exits.
func Temporary() (string, error) {
	return TemporaryContext(context.Background())
}

// TemporaryContext bounds cloning the fixture database by the case's lifetime.
// The shared template and supervisor still belong to the test process.
func TemporaryContext(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("clone temporary controller: %w", err)
	}
	srv, err := start()
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("temporary_%d", srv.next.Add(1))
	if createErr := srv.adminContext(ctx, "CREATE DATABASE "+name+" TEMPLATE controller_template"); createErr != nil {
		return "", createErr
	}
	path := filepath.Join(srv.socket, name)
	return path, srv.locator(path+".postgres", name)
}

// Snapshot captures a committed fixture while its store remains open. Restore
// the dump once into a private template, then only clone it for each subtest.
func Snapshot(t *testing.T, path string) func(*testing.T, string) {
	t.Helper()
	srv, err := start()
	if err != nil {
		t.Fatal(err)
	}
	db := Admin(t, path)
	var name string
	err = db.QueryRowContext(t.Context(), "SELECT current_database()").Scan(&name)
	if err = errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	// #nosec G204 -- socket and database name come from this private test cluster.
	dump := exec.CommandContext(t.Context(), "pg_dump", "-h", srv.socket, "-U", fixtureRole, "-Fc", name)
	dump.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "PG") })
	image, err := dump.Output()
	if err != nil {
		t.Fatalf("dump world: %v", err)
	}
	template := fmt.Sprintf("image_%d", srv.next.Add(1))
	if err = srv.admin("CREATE DATABASE " + template + " TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	// #nosec G204 -- target is a generated private fixture name.
	restore := exec.CommandContext(
		t.Context(),
		"pg_restore",
		"-h",
		srv.socket,
		"-U",
		fixtureRole,
		"--exit-on-error",
		"-d",
		template,
	)
	restore.Env = dump.Env
	restore.Stdin = bytes.NewReader(image)
	if output, restoreErr := restore.CombinedOutput(); restoreErr != nil {
		t.Fatalf("restore world: %v: %s", restoreErr, output)
	}
	return func(t *testing.T, path string) {
		t.Helper()
		srv.clone(t, path+".postgres", template)
	}
}

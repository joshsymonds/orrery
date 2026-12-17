// Package pgtest provisions isolated controller databases for tests.
package pgtest

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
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

// One private cluster per test process. The helper owns the temporary
// directory and stops the server on EOF even if the test binary panics.
const supervisor = `
set -eu
root=$(mktemp -d /tmp/orrery-test.XXXXXXXX)
export PGDATA="$root/data"
trap 'pg_ctl -D "$PGDATA" -w -m immediate stop >/dev/null 2>&1 || true; rm -rf "$root"' EXIT
initdb -U fixture --auth-local=trust --auth-host=reject --no-locale -E UTF8 >/dev/null
printf "listen_addresses=''\nunix_socket_directories='%s'\nmax_connections=400\nshared_buffers='32MB'\n" "$root" >> "$PGDATA/postgresql.conf"
pg_ctl -w -l "$root/log" start >/dev/null
printf '%s\n' "$root"
cat >/dev/null
`

type server struct {
	socket    string
	lifetime  *os.File
	next      atomic.Uint64
	templates sync.Map
}

var start = sync.OnceValues(launch)

func launch() (*server, error) {
	rd, wr, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer rd.Close()
	cmd := exec.Command("sh", "-c", supervisor)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "PG") })
	cmd.Stdin = rd
	out, err := cmd.StdoutPipe()
	if err != nil {
		wr.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		wr.Close()
		return nil, err
	}
	root, err := bufio.NewReader(out).ReadString('\n')
	out.Close()
	if err != nil {
		wr.Close()
		return nil, errors.Join(err, cmd.Wait())
	}
	srv := &server{socket: strings.TrimSpace(root), lifetime: wr}
	if err = srv.template(); err != nil {
		wr.Close()
		return nil, err
	}
	return srv, nil
}

func (s *server) config(database string) postgres.Config {
	return postgres.Config{Socket: s.socket, Database: database, Role: "fixture", Connections: 1}
}
func (s *server) admin(query string) error {
	ctx := context.Background()
	db, err := s.config("postgres").OpenPool(ctx)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, query)
	return errors.Join(err, db.Close())
}
func (s *server) template() error {
	if err := s.admin("CREATE DATABASE controller_template"); err != nil {
		return err
	}
	ctx := context.Background()
	db, err := s.config("controller_template").OpenPool(ctx)
	if err != nil {
		return err
	}
	return errors.Join(postgres.Initialize(ctx, db), db.Close())
}

// Prepare builds the template before starting timed work.
func Prepare() error { _, err := start(); return err }

// Seed clones the initialized schema once per path. Opening a path again
// reuses the same database, including across reader and daemon restarts.
func Seed(t testing.TB, path string) bool {
	t.Helper()
	return SeedFilled(t, path, "", nil)
}

// SeedFilled materializes the baseline once per key, then clones it for
// each test. Keys never appear in a SQL identifier.
func SeedFilled(t testing.TB, path, key string, fill func(string) error) bool {
	t.Helper()
	file := path + ".postgres"
	if _, err := os.Stat(file); err == nil {
		return false
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	srv, err := start()
	if err != nil {
		t.Fatal(err)
	}
	template := "controller_template"
	if fill != nil {
		build, _ := srv.templates.LoadOrStore(key, sync.OnceValues(func() (string, error) {
			name := fmt.Sprintf("filled_%d", srv.next.Add(1))
			if err := srv.admin("CREATE DATABASE " + name + " TEMPLATE controller_template"); err != nil {
				return "", err
			}
			path := filepath.Join(srv.socket, name)
			if err := srv.locator(path+".postgres", name); err != nil {
				return "", err
			}
			return name, fill(path)
		}))
		template, err = build.(func() (string, error))()
		if err != nil {
			t.Fatalf("create snapshot %s: %v", key, err)
		}
	}
	srv.clone(t, file, template)
	return true
}
func (srv *server) clone(t testing.TB, file, template string) {
	t.Helper()
	name := fmt.Sprintf("fixture_%d", srv.next.Add(1))
	if err := srv.admin("CREATE DATABASE " + name + " TEMPLATE " + template); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Keep background workers and reconnecting clients out during teardown.
		if err := srv.admin("ALTER DATABASE " + name + " ALLOW_CONNECTIONS false"); err != nil {
			t.Error(err)
		}
		if err := srv.admin("DROP DATABASE " + name + " WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	if err := srv.locator(file, name); err != nil {
		t.Fatal(err)
	}
}
func (srv *server) locator(file, name string) error {
	data, err := json.Marshal(
		map[string]string{"Socket": srv.socket, "Reader": "fixture", "Writer": "fixture", "Database": name},
	)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	return os.WriteFile(file, data, 0600)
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
	data, err := os.ReadFile(path + ".postgres")
	if err != nil {
		return nil, err
	}
	var loc struct{ Socket, Database string }
	if err = json.Unmarshal(data, &loc); err != nil {
		return nil, err
	}
	srv, err := start()
	if err != nil || srv.socket != loc.Socket {
		return nil, fmt.Errorf("not a private test database: %v", err)
	}
	db, err := srv.config(loc.Database).OpenController(t.Context(), false)
	if err != nil {
		return nil, err
	}
	return db, nil
}

// Populate executes fixture setup against a database created by this test
// process, inside the same guarded transaction as ordinary controller writes.
func Populate(t *testing.T, path, statements string, args ...any) {
	t.Helper()
	db := Admin(t, path)
	defer db.Close()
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
		return execErr
	})
	return result, err
}

// Temporary creates a disposable private controller for a standalone fixture.
// The supervisor owns the cluster until the fixture process exits.
func Temporary() (string, error) {
	srv, err := start()
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("temporary_%d", srv.next.Add(1))
	if err = srv.admin("CREATE DATABASE " + name + " TEMPLATE controller_template"); err != nil {
		return "", err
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
	dump := exec.CommandContext(t.Context(), "pg_dump", "-h", srv.socket, "-U", "fixture", "-Fc", name)
	dump.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "PG") })
	image, err := dump.Output()
	if err != nil {
		t.Fatalf("dump world: %v", err)
	}
	template := fmt.Sprintf("image_%d", srv.next.Add(1))
	if err = srv.admin("CREATE DATABASE " + template + " TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	restore := exec.CommandContext(
		t.Context(),
		"pg_restore",
		"-h",
		srv.socket,
		"-U",
		"fixture",
		"--exit-on-error",
		"-d",
		template,
	)
	restore.Env = dump.Env
	restore.Stdin = bytes.NewReader(image)
	if output, err := restore.CombinedOutput(); err != nil {
		t.Fatalf("restore world: %v: %s", err, output)
	}
	return func(t *testing.T, path string) {
		t.Helper()
		srv.clone(t, path+".postgres", template)
	}
}

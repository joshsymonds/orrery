package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// oneNameOtherHost is a host of the hosts file's other rows, which a controller's one name never renames.
const oneNameOtherHost = "synthetic-other"

// rowInsert is one statement that writes a row of a seeded store, with its arguments.
type rowInsert struct {
	stmt string
	args []any
}

// insertRowsAt seeds the store at path, if no store is there, and writes each insert into it. The store must be closed.
func insertRowsAt(t *testing.T, path string, inserts ...rowInsert) {
	t.Helper()
	storetest.Seed(t, path)
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open store to seed rows: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close seeded store: %v", err)
		}
	}()
	for _, in := range inserts {
		if _, err := db.Exec(in.stmt, in.args...); err != nil {
			t.Fatalf("seed row: %v", err)
		}
	}
}

// hostOfRow returns the host column of the one row query selects, which takes args. The store must be closed.
func hostOfRow(t *testing.T, path, query string, args ...any) string {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open store to read a host: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store read: %v", err)
		}
	}()
	var host string
	if err := db.QueryRow(query, args...).Scan(&host); err != nil {
		t.Fatalf("read a host with %s: %v", query, err)
	}
	return host
}

// deskHelloHost dials the desk stream beside socket and returns the host its hello line names.
func deskHelloHost(t *testing.T, socket string) string {
	t.Helper()
	conn, err := net.Dial("unix", deskstream.SocketPath(socket))
	if err != nil {
		t.Fatalf("dial the desk stream: %v", err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close the desk stream: %v", err)
		}
	}()
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read the desk hello: %v", err)
	}
	var hello deskstream.Line
	if err := json.Unmarshal(line, &hello); err != nil {
		t.Fatalf("decode the desk hello %q: %v", line, err)
	}
	if hello.Kind != deskstream.KindHello {
		t.Fatalf("first desk line kind = %q, want %q", hello.Kind, deskstream.KindHello)
	}
	return hello.Host
}

// TestControllerOneNameEverywhere runs orreryd with a hosts file whose top-level name differs from the machine's host
// name, and checks that each place orreryd names the controller's host names the one name: controllerHost, the
// Placement, the desk stream's hello, the step row and the engine row the start names, and the grants broker's host.
func TestControllerOneNameEverywhere(t *testing.T) {
	getenv, root := hostMigrationEnv(t, "name = \""+hostMigrationFileName+"\"\n")
	name, err := controllerHost(options{host: hostMigrationName}, getenv)
	if err != nil {
		t.Fatalf("controllerHost: %v", err)
	}
	if name != hostMigrationFileName {
		t.Fatalf("controllerHost = %q, want the hosts file's name %q", name, hostMigrationFileName)
	}
	placement, err := hostPlacement(name, getenv, nil)
	if err != nil {
		t.Fatalf("hostPlacement: %v", err)
	}
	if got, err := placement.Place(name); err != nil || got != name {
		t.Errorf("Place of the controller's one name = %q, %v; want %q", got, err, name)
	}
	if _, err := placement.Place(hostMigrationName); !errors.Is(err, enginehost.ErrUnknownHost) {
		t.Errorf("Place of the machine's host name = %v, want ErrUnknownHost", err)
	}

	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	insertRowsAt(t, path, rowInsert{
		stmt: `INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, done_value, read_only,
			owned, gate, gate_limit, started, checks, result, status, end_value, reason, ended)
			VALUES ('step-unhosted', '', '', '', '', '', '', '', 0, '', '', 0, 0, '', '', '', '', '', 0)`,
	})
	socket := filepath.Join(root, "orreryd.sock")
	opts, err := parseFlags(hostMigrationSessionArgs(t, socket), getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	stop := startHostMigrationServe(t, getenv, opts)
	if got := deskHelloHost(t, socket); got != name {
		t.Errorf("desk hello host = %q, want %q", got, name)
	}
	id := startHostMigrationSession(t, socket)
	if err := stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if got := hostOfRow(t, path, `SELECT host FROM steps WHERE id = ?`, "step-unhosted"); got != name {
		t.Errorf("host of the step row = %q, want %q", got, name)
	}
	if got := hostOfRow(t, path, `SELECT host FROM sessions WHERE id = ?`, id); got != name {
		t.Errorf("host of the engine row = %q, want %q", got, name)
	}

	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	sessions := evidenceWiringOptions(t)
	sessions.orrery = name
	host, err := startSessions(t.Context(), sessions, name, st, &recordingRouter{}, nil,
		slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	t.Cleanup(func() {
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	// A hold on no host is held on the broker's own host, which is the controller's one name.
	if err := host.broker.Hold(t.Context(), "", "gate-one"); err != nil {
		t.Fatalf("Hold on the broker's own host: %v", err)
	}
	holds, err := st.Holds(t.Context())
	if err != nil {
		t.Fatalf("Holds: %v", err)
	}
	if len(holds) != 1 || holds[0].Host != name {
		t.Errorf("holds after the broker's hold = %+v, want one held on %q", holds, name)
	}
}

// TestControllerOneNameDefault shows that with no name in the hosts file, or no hosts file, the controller's one name is
// the machine's host name, and the Placement places the controller by it.
func TestControllerOneNameDefault(t *testing.T) {
	t.Run("no hosts file", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t, "")
		assertOneNameIsHost(t, options{host: hostMigrationName}, getenv)
	})
	t.Run("a hosts file with no name", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t,
			"default = \""+fleetSecretAgentName+"\"\n"+fleetSecretHostsFile("synthetic-agent.example:7443"))
		opts := options{host: hostMigrationName, fleetSecret: fleetSecretFileWith(t, fleetSecretText)}
		assertOneNameIsHost(t, opts, getenv)
	})
}

// assertOneNameIsHost checks that controllerHost gives the machine's host name for opts, and that the Placement of that
// name places it as the controller.
func assertOneNameIsHost(t *testing.T, opts options, getenv func(string) string) {
	t.Helper()
	name, err := controllerHost(opts, getenv)
	if err != nil {
		t.Fatalf("controllerHost: %v", err)
	}
	if name != hostMigrationName {
		t.Fatalf("controllerHost = %q, want the machine's host name %q", name, hostMigrationName)
	}
	placement, err := hostPlacement(name, getenv, nil)
	if err != nil {
		t.Fatalf("hostPlacement: %v", err)
	}
	if got, err := placement.Place(name); err != nil || got != name {
		t.Errorf("Place of the controller's one name = %q, %v; want %q", got, err, name)
	}
}

// TestControllerOneNameOldRows runs orreryd with a hosts file whose name differs from the machine's host name, over rows
// stored before the controller had one name: a row that names the machine's host name is renamed to the one name at
// start and read as the controller's, a row that reads no host is named the one name, and a row of another host stays.
func TestControllerOneNameOldRows(t *testing.T) {
	getenv, root := hostMigrationEnv(t, "name = \""+hostMigrationFileName+"\"\n")
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	seedHostMigrationRows(t, path)
	insertRowsAt(t, path,
		rowInsert{`INSERT INTO sessions (id, server, pane, host) VALUES ('machine-row', '', '%7', ?)`,
			[]any{hostMigrationName}},
		rowInsert{`INSERT INTO sessions (id, server, pane, host) VALUES ('other-row', '', '%8', ?)`,
			[]any{oneNameOtherHost}},
	)
	opts, err := parseFlags([]string{"--host", hostMigrationName, "--socket", filepath.Join(root, "orreryd.sock")},
		getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	stop := startHostMigrationServe(t, getenv, opts)
	if err := stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}

	want := map[string]string{
		"pane-row": hostMigrationFileName, "engine-row": hostMigrationFileName,
		"machine-row": hostMigrationFileName, "other-row": oneNameOtherHost,
	}
	if got := sessionHostsAt(t, path); !reflect.DeepEqual(got, want) {
		t.Fatalf("hosts of the rows = %v, want %v", got, want)
	}
}

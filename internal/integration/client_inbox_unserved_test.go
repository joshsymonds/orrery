package integration_test

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// unservedSendText is the text the send through serve types into the pane.
const unservedSendText = "example send"

// openStoreReadOnly returns a read-only handle on the store file at path. The handle's busy timeout is the largest
// SQLite takes, so a read waits out any lock orreryd holds. The caller closes the handle at once, so orreryd keeps the
// file.
func openStoreReadOnly(t *testing.T, path string) *sql.DB {
	t.Helper()
	query := url.Values{}
	query.Set("mode", "ro")
	query.Set("_busy_timeout", strconv.Itoa(math.MaxInt32))
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}).String()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("open store read-only: %v", err)
	}
	return db
}

// rowCount returns the number of rows table holds in the store at path, read through a read-only handle that is closed
// at once.
func rowCount(t *testing.T, path, table string) int64 {
	t.Helper()
	db := openStoreReadOnly(t, path)
	var n int64
	err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n)
	if closeErr := db.Close(); closeErr != nil {
		t.Fatalf("close store read-only: %v", closeErr)
	}
	if err != nil {
		t.Fatalf("count rows of %s: %v", table, err)
	}
	return n
}

// scanRows runs query on db and calls scan on each row. It returns how many rows it scanned, and the first error the
// query, a scan or the row iteration returns.
func scanRows(ctx context.Context, db *sql.DB, query string, scan func(rows *sql.Rows) error) (int, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		if err := scan(rows); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

// scanStoredRows runs query on the store at path through a read-only handle that is closed at once, and calls scan on
// each row. It returns how many rows it scanned, and fails when the query or a scan fails.
func scanStoredRows(t *testing.T, path, query string, scan func(rows *sql.Rows) error) int {
	t.Helper()
	db := openStoreReadOnly(t, path)
	n, err := scanRows(t.Context(), db, query, scan)
	if closeErr := db.Close(); closeErr != nil {
		t.Fatalf("close store read-only: %v", closeErr)
	}
	if err != nil {
		t.Fatalf("read %q: %v", query, err)
	}
	return n
}

// TestClientInboxUnservedTablesEmpty proves that serve and orreryd, registering a device and taking a send, a notice and
// a heartbeat, write only the users and devices rows of that registration among the client inbox's tables, and the one
// device_inbox row of the alert that the notice raised for the registered device, and write the columns the client inbox
// adds to the existing tables at their defaults.
func TestClientInboxUnservedTablesEmpty(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := t.TempDir()
	// serve names its controller by the hosts file's name, which is the name the controller's orreryd and node carry.
	configHome := t.TempDir()
	hostsDir := filepath.Join(configHome, "orrery")
	if err := os.Mkdir(hostsDir, 0o700); err != nil {
		t.Fatalf("make hosts directory: %v", err)
	}
	writeFile(t, filepath.Join(hostsDir, "hosts.toml"), "name = \""+testHost+"\"\n", 0o600)
	daemon, socket := startControllerDaemon(t, name, dir, stateHome)
	serve, addr := startServe(t, stateHome, configHome, socket, name, exampleLogin, otherLogin)
	base := "http://" + addr
	dbPath := filepath.Join(stateHome, "orrery", "orrery.db")
	registerServeDevices(t, base, exampleLogin)
	waitForServePane(t, base, pane)

	// A send: Panes.SendText records the send in pane_sends before it types the text into the pane.
	panes := orreryv1connect.NewPanesClient(&http.Client{}, base)
	sent := withHeaders(&orreryv1.SendTextRequest{Pane: pane, Text: unservedSendText, Host: testHost},
		guardHeaders(exampleLogin))
	if _, err := panes.SendText(t.Context(), sent); err != nil {
		t.Fatalf("Panes.SendText: %v", err)
	}
	t.Logf("serve took a send of %q to pane %s through Panes.SendText", unservedSendText, pane)

	// A notice: the pane goes waiting for permission, which the controller routes and stores in notice_history.
	project := filepath.Join(dir, exampleProjectName)
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatalf("make project: %v", err)
	}
	session := startClaudeSession(t, client, dir, pane, project)
	session.submitPrompt(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWorking))
	session.requestPermission(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWaiting))
	waitUntil(t, func() bool { return rowCount(t, dbPath, "notice_history") > 0 })
	t.Logf("orreryd took a notice: pane %s went waiting and its notice was stored", pane)

	// A heartbeat: Presence.Report with foreground set reports the page's input to orreryd.
	presence := orreryv1connect.NewPresenceClient(&http.Client{}, base)
	heartbeat := withHeaders(&orreryv1.PresenceReportRequest{Foreground: true}, guardHeaders(exampleLogin))
	if _, err := presence.Report(t.Context(), heartbeat); err != nil {
		t.Fatalf("Presence.Report: %v", err)
	}
	t.Logf("serve took a heartbeat: Presence.Report with foreground set")

	wantExit(t, serve.stop(t), 0)
	wantExit(t, daemon.stop(t), 0)

	// The client inbox's tables that neither the registration nor the notice writes, so each holds no row.
	tables := []string{"client_messages", "alert_acks", "alert_pushes", "conversation_acks"}
	for _, table := range tables {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			if n := rowCount(t, dbPath, table); n != 0 {
				t.Fatalf("%s holds %d rows, want 0", table, n)
			}
		})
	}

	// The notice raised an alert, which the inbox queues to each device the store holds: the one the registration names.
	// The queued item is unsettled, and it is the alert the notice's history row holds.
	t.Run("device_inbox", func(t *testing.T) {
		t.Parallel()
		var noticeAlerts []string
		scanStoredRows(t, dbPath, "SELECT alert_id FROM notice_history", func(rows *sql.Rows) error {
			var alertID string
			if err := rows.Scan(&alertID); err != nil {
				return err
			}
			noticeAlerts = append(noticeAlerts, alertID)
			return nil
		})
		n := scanStoredRows(t, dbPath, "SELECT device, kind, item, settled FROM device_inbox",
			func(rows *sql.Rows) error {
				var device, kind, item string
				var settled sql.NullInt64
				if err := rows.Scan(&device, &kind, &item, &settled); err != nil {
					return err
				}
				if device != exampleDevice || kind != "alert" || settled.Valid || !slices.Contains(noticeAlerts, item) {
					t.Errorf("device_inbox row holds device %q kind %q item %q settled %v, want an unsettled alert "+
						"of %q for one of the notice's alerts %v", device, kind, item, settled, exampleDevice, noticeAlerts)
				}
				return nil
			})
		if n != 1 {
			t.Fatalf("device_inbox holds %d rows, want the one alert of the notice", n)
		}
	})

	// The registration writes the one user and the one device it names, and no other row.
	t.Run("users and devices", func(t *testing.T) {
		t.Parallel()
		n := scanStoredRows(t, dbPath, "SELECT login FROM users", func(rows *sql.Rows) error {
			var login string
			if err := rows.Scan(&login); err != nil {
				return err
			}
			if login != exampleLogin {
				t.Errorf("user row holds login %q, want %q", login, exampleLogin)
			}
			return nil
		})
		if n != 1 {
			t.Fatalf("users holds %d rows, want the one login", n)
		}
		n = scanStoredRows(t, dbPath, "SELECT id, user FROM devices", func(rows *sql.Rows) error {
			var id, user string
			if err := rows.Scan(&id, &user); err != nil {
				return err
			}
			if id != exampleDevice || user != exampleLogin {
				t.Errorf("device row holds id %q user %q, want %q and %q", id, user, exampleDevice, exampleLogin)
			}
			return nil
		})
		if n != 1 {
			t.Fatalf("devices holds %d rows, want the one device", n)
		}
	})

	t.Run("notice_history", func(t *testing.T) {
		t.Parallel()
		n := scanStoredRows(t, dbPath,
			"SELECT alert_id, user, quiet, cleared, cleared_reason FROM notice_history",
			func(rows *sql.Rows) error {
				var alertID, user, clearedReason string
				var quiet bool
				var cleared int64
				if err := rows.Scan(&alertID, &user, &quiet, &cleared, &clearedReason); err != nil {
					return err
				}
				// The waiting notice is an alert of the inbox, so its row holds the alert's id; it is open, not quiet,
				// and for no user, as the inbox raises it.
				if alertID == "" || user != "" || quiet || cleared != 0 || clearedReason != "" {
					t.Errorf("notice row holds alert_id %q user %q quiet %t cleared %d cleared_reason %q, "+
						"want an open alert's id and the defaults", alertID, user, quiet, cleared, clearedReason)
				}
				return nil
			})
		if n == 0 {
			t.Fatal("notice_history holds no row, want the waiting notice's row")
		}
	})

	t.Run("pane_sends", func(t *testing.T) {
		t.Parallel()
		n := scanStoredRows(t, dbPath, "SELECT message FROM pane_sends", func(rows *sql.Rows) error {
			var message string
			if err := rows.Scan(&message); err != nil {
				return err
			}
			if message != "" {
				t.Errorf("pane send holds message %q, want the default ''", message)
			}
			return nil
		})
		if n == 0 {
			t.Fatal("pane_sends holds no row, want the send's row")
		}
	})

	t.Run("pending_notices", func(t *testing.T) {
		t.Parallel()
		scanStoredRows(t, dbPath, "SELECT alert_id FROM pending_notices", func(rows *sql.Rows) error {
			var alertID string
			if err := rows.Scan(&alertID); err != nil {
				return err
			}
			if alertID != "" {
				t.Errorf("pending notice holds alert_id %q, want the default ''", alertID)
			}
			return nil
		})
	})
}

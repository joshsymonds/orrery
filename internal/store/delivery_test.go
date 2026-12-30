package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/store/pgtest"
)

func saveDelivery(t *testing.T, s *Store, record DeliveryRecord) {
	t.Helper()
	if err := s.SaveDeliveryVersion(t.Context(), record, nil, nil); err != nil {
		t.Fatalf("SaveDelivery(%s version %d) = %v", record.ID, record.Version, err)
	}
}

func checkDelivery(t *testing.T, s *Store, want DeliveryRecord) {
	t.Helper()
	got, ok, err := s.Delivery(t.Context(), want.ID)
	if err != nil || !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("Delivery(%s) = %+v, %t, %v; want %+v", want.ID, got, ok, err, want)
	}
}

func checkOpenDeliveries(t *testing.T, s *Store, want ...DeliveryRecord) {
	t.Helper()
	wantIDs := make([]string, 0, len(want))
	for _, record := range want {
		checkDelivery(t, s, record)
		wantIDs = append(wantIDs, record.ID)
	}
	ids, err := s.OpenDeliveryIDs(t.Context())
	if err != nil || !slices.Equal(ids, wantIDs) {
		t.Errorf("OpenDeliveryIDs = %q, %v; want %q", ids, err, wantIDs)
	}
}

func TestDeliverySurvivesRestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "vada.db")
	s := openWriterAt(t, path)
	if _, ok, err := s.Delivery(t.Context(), "design"); err != nil || ok {
		t.Errorf("Delivery of an unknown id = %t, %v; want none", ok, err)
	}
	checkOpenDeliveries(t, s)
	saveDelivery(t, s, DeliveryRecord{ID: "design", Version: 1, Data: []byte("agreed")})
	// Serialized protobuf holds zero bytes and invalid UTF-8.
	want := DeliveryRecord{ID: "design", Version: 2, Data: []byte{0x0a, 0x00, 0xff, 0xc0}}
	saveDelivery(t, s, want)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openWriterAt(t, path)
	checkDelivery(t, s, want)
	checkOpenDeliveries(t, s, want)
}

func TestSaveDeliveryRefusesOtherVersions(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	want := DeliveryRecord{ID: "design", Version: 2, Data: []byte("second")}
	saveDelivery(t, s, DeliveryRecord{ID: "design", Version: 1, Data: []byte("first")})
	saveDelivery(t, s, want)
	for _, tc := range []struct {
		name    string
		id      string
		version int64
	}{
		{"insert over an existing record", "design", 1},
		{"version already stored", "design", 2},
		{"version skipped", "design", 4},
		{"replacement of a missing record", "absent", 2},
	} {
		err := s.SaveDeliveryVersion(
			t.Context(),
			DeliveryRecord{ID: tc.id, Version: tc.version, Data: []byte("late")},
			nil,
			nil,
		)
		if !errors.Is(err, ErrDeliveryConflict) {
			t.Errorf("%s: SaveDelivery = %v, want ErrDeliveryConflict", tc.name, err)
		}
	}
	checkDelivery(t, s, want)
	if _, ok, err := s.Delivery(t.Context(), "absent"); ok || err != nil {
		t.Errorf("a refused replacement stored a record: %t, %v", ok, err)
	}
}

func TestSaveDeliveryRefusesInvalidRecords(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	if err := s.SaveDeliveryVersion(t.Context(), DeliveryRecord{Version: 1}, nil, nil); !errors.Is(err, ErrEmptyRowID) {
		t.Errorf("SaveDelivery without an id = %v, want ErrEmptyRowID", err)
	}
	// A version below one can never follow a stored version. Rereading the record would not help the caller.
	for _, version := range []int64{0, -1} {
		err := s.SaveDeliveryVersion(t.Context(), DeliveryRecord{ID: "design", Version: version}, nil, nil)
		if err == nil || errors.Is(err, ErrDeliveryConflict) {
			t.Errorf("SaveDelivery version %d = %v, want a refusal other than a conflict", version, err)
		}
	}
	checkOpenDeliveries(t, s)
	// An empty message serializes to no bytes.
	saveDelivery(t, s, DeliveryRecord{ID: "design", Version: 1})
	checkDelivery(t, s, DeliveryRecord{ID: "design", Version: 1, Data: []byte{}})
}

func TestClosedDeliveryStaysClosed(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	other := DeliveryRecord{ID: "a-other", Version: 1, Data: []byte("other")}
	last := DeliveryRecord{ID: "z-last", Version: 1, Data: []byte("last")}
	saveDelivery(t, s, last)
	saveDelivery(t, s, DeliveryRecord{ID: "design", Version: 1, Data: []byte("agreed")})
	saveDelivery(t, s, other)
	saveDelivery(t, s, DeliveryRecord{ID: "design", Version: 2, Data: []byte("delivered"), Closed: true})
	checkOpenDeliveries(t, s, other, last)
	err := s.SaveDeliveryVersion(
		t.Context(),
		DeliveryRecord{ID: "design", Version: 3, Data: []byte("reopened")},
		nil,
		nil,
	)
	if !errors.Is(err, ErrDeliveryConflict) {
		t.Errorf("reopening a closed record = %v, want ErrDeliveryConflict", err)
	}
	checkDelivery(t, s, DeliveryRecord{ID: "design", Version: 2, Data: []byte("delivered"), Closed: true})
	// A late fact can still join the history of a closed Design.
	late := DeliveryRecord{ID: "design", Version: 3, Data: []byte("delivered, late fact"), Closed: true}
	saveDelivery(t, s, late)
	checkDelivery(t, s, late)
	checkOpenDeliveries(t, s, other, last)
}

// Separate stores hold separate pools, so only the database can order these writes.
func TestSaveDeliveryAdmitsOneOfConcurrentWriters(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "vada.db")
	stores := []*Store{openWriterAt(t, path), openWriterAt(t, path), openWriterAt(t, path)}
	for version := int64(1); version <= 3; version++ {
		start := make(chan struct{})
		type outcome struct {
			record DeliveryRecord
			err    error
		}
		done := make(chan outcome, len(stores))
		for i, s := range stores {
			record := DeliveryRecord{ID: "design", Version: version, Data: fmt.Appendf(nil, "%d from %d", version, i)}
			go func() {
				<-start
				done <- outcome{record, s.SaveDeliveryVersion(context.WithoutCancel(t.Context()), record, nil, nil)}
			}()
		}
		close(start)
		var won []DeliveryRecord
		for range stores {
			got := <-done
			if got.err == nil {
				won = append(won, got.record)
			} else if !errors.Is(got.err, ErrDeliveryConflict) {
				t.Errorf("losing writer of version %d = %v, want ErrDeliveryConflict", version, got.err)
			}
		}
		if len(won) != 1 {
			t.Fatalf("version %d was saved by %d writers: %+v", version, len(won), won)
		}
		checkDelivery(t, stores[0], won[0])
	}
}

func TestSaveDeliveryLeavesNothingWhenCanceled(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	want := DeliveryRecord{ID: "design", Version: 1, Data: []byte("agreed")}
	saveDelivery(t, s, want)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.SaveDeliveryVersion(
		ctx,
		DeliveryRecord{ID: "design", Version: 2},
		nil,
		nil,
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Errorf("SaveDelivery on a canceled context = %v, want context.Canceled", err)
	}
	checkDelivery(t, s, want)
}

// The database refuses what SaveDelivery refuses, so another statement cannot rewrite a Design's history.
func TestDeliveryTableGuards(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "vada.db")
	s := openWriterAt(t, path)
	open := DeliveryRecord{ID: "open", Version: 1, Data: []byte("open")}
	closed := DeliveryRecord{ID: "closed", Version: 1, Data: []byte("closed"), Closed: true}
	saveDelivery(t, s, open)
	saveDelivery(t, s, closed)
	for _, tc := range []struct{ name, statement, want string }{
		{"skipped version", "UPDATE deliveries SET version = 3 WHERE id = 'open'", "delivery version"},
		{"same version", "UPDATE deliveries SET data = 'x' WHERE id = 'open'", "delivery version"},
		{"renamed", "UPDATE deliveries SET id = 'x', version = 2 WHERE id = 'open'", "delivery version"},
		{"reopened", "UPDATE deliveries SET version = 2, closed = FALSE WHERE id = 'closed'", "closed delivery"},
		{"deleted", "DELETE FROM deliveries WHERE id = 'closed'", "delivery record"},
		{"late first version", "INSERT INTO deliveries (id, version, data) VALUES ('new', 2, '')", "delivery version"},
		{"without an id", "INSERT INTO deliveries (id, version, data) VALUES ('', 1, '')", "check constraint"},
	} {
		if _, err := s.fixtureExec(t.Context(), tc.statement); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want a refusal naming %q", tc.name, err, tc.want)
		}
	}
	db := pgtest.Admin(t, path)
	defer db.Close()
	_, err := db.ExecContext(t.Context(), "UPDATE deliveries SET version = 2 WHERE id = 'open'")
	if err == nil || !strings.Contains(err.Error(), "outside a store write") {
		t.Errorf("unguarded update = %v, want a refusal outside a store write", err)
	}
	checkDelivery(t, s, open)
	checkDelivery(t, s, closed)
}

// Closed records accumulate and hold whole histories, so listing the open ones must not read them.
func TestOpenDeliveriesQueryPlan(t *testing.T) {
	t.Parallel()
	const name = "ListOpenDeliveryIDs"
	text, ok := sqlcQueryTexts(t)[name]
	if !ok {
		t.Fatalf("query %s is not defined in %s", name, queryPlanSource)
	}
	details := planDetails(t, openSyncStore(t).read.DB, name, text)
	t.Logf("EXPLAIN of %s:\n%s", name, strings.Join(details, "\n"))
	if len(details) != 1 || !strings.Contains(details[0], "USING INDEX deliveries_open") {
		t.Errorf("plan of %s %q does not read only index deliveries_open", name, details)
	}
}

func TestOpenDeliveryIDsReportsAFailedRead(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	saveDelivery(t, s, DeliveryRecord{ID: "design", Version: 1, Data: []byte("agreed")})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// No ids and no error would read as no open Design, and recovery would skip every one.
	if ids, err := s.OpenDeliveryIDs(ctx); ids != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("OpenDeliveryIDs on a canceled context = %q, %v; want context.Canceled", ids, err)
	}
}

// readTrace keeps the statements of each call on the read pool.
type readTrace struct {
	calls [][]string
}

func (r *readTrace) Read(call Call) { r.calls = append(r.calls, call.Queries) }

func (*readTrace) Statement(context.Context, string) error { return nil }

func (*readTrace) Commit(context.Context, Call) error { return nil }

// The recovery scan lists the open Designs on every step update, so its cost must not grow with their histories or
// with the closed Designs. This explains the statement OpenDeliveryIDs really runs, over a store that holds both, and
// leaves the planner its own choice of access path.
func TestOpenDeliveryIDsReadsOnlyTheIndex(t *testing.T) {
	t.Parallel()
	const (
		open      = 40
		dataBytes = 64 << 10
		// idWidth is an eleven-byte id with its one-byte length, as PostgreSQL counts a short text.
		idWidth = 12
	)
	path := filepath.Join(t.TempDir(), "vada.db")
	seedMigrated(t, path)
	trace := new(readTrace)
	s, err := Open(t.Context(), path, noSync(), WithCallObserver(trace))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	pgtest.Populate(t, path, `INSERT INTO deliveries (id, version, data, closed)
SELECT 'closed-' || to_char(i, 'FM0000'), 1, convert_to(repeat('x', 1500), 'UTF8'), TRUE
FROM generate_series(1, 2000) AS i`)
	pgtest.Populate(t, path, `INSERT INTO deliveries (id, version, data)
SELECT 'design-' || to_char(i, 'FM0000'), 1, convert_to(repeat('x', $1::int), 'UTF8')
FROM generate_series($2::int, 1, -1) AS i`, dataBytes, open)
	db := pgtest.Admin(t, path)
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "VACUUM (ANALYZE) deliveries"); err != nil {
		t.Fatal(err)
	}

	want := make([]string, 0, open)
	for i := range open {
		want = append(want, fmt.Sprintf("design-%04d", i+1))
	}
	trace.calls = nil
	ids, err := s.OpenDeliveryIDs(t.Context())
	if err != nil || !slices.Equal(ids, want) {
		t.Errorf("OpenDeliveryIDs = %q, %v; want %q", ids, err, want)
	}
	if len(trace.calls) != 1 || len(trace.calls[0]) != 1 {
		t.Fatalf("OpenDeliveryIDs ran %q, want one statement in one read", trace.calls)
	}
	name := trace.calls[0][0]
	text, ok := sqlcQueryTexts(t)[name]
	if !ok {
		t.Fatalf("query %s is not defined in %s", name, queryPlanSource)
	}

	// SERIALIZE converts the rows for the client, which reads every selected value in full. The planner's width is the
	// stored size, after compression and without what is stored out of line.
	var raw []byte
	if err := db.QueryRowContext(t.Context(),
		"EXPLAIN (ANALYZE, SERIALIZE BINARY, VERBOSE, TIMING OFF, FORMAT JSON) "+text).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN of %s: %v", name, err)
	}
	t.Logf("EXPLAIN of %s:\n%s", name, raw)
	var plans []struct {
		Plan struct {
			Type   string   `json:"Node Type"`
			Index  string   `json:"Index Name"`
			Output []string `json:"Output"`
			Width  int      `json:"Plan Width"`
			Rows   float64  `json:"Actual Rows"`
		} `json:"Plan"`
		Serialization struct {
			Kilobytes int `json:"Output Volume"`
		} `json:"Serialization"`
	}
	if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode plan of %s: %v", name, err)
	}
	plan := plans[0].Plan
	if plan.Type != "Index Only Scan" || plan.Index != "deliveries_open" || plan.Rows != open {
		t.Errorf("%s reads %v rows by %s on %q, want %d by an Index Only Scan on deliveries_open",
			name, plan.Rows, plan.Type, plan.Index, open)
	}
	if !slices.Equal(plan.Output, []string{"id"}) || plan.Width != idWidth {
		t.Errorf("%s returns %q, %d bytes wide; want only id, %d bytes wide", name, plan.Output, plan.Width, idWidth)
	}
	// Each row is its id and a few bytes of framing.
	if got := plans[0].Serialization.Kilobytes; got < 1 || got > 4 {
		t.Errorf("%s sends %d kB for %d ids, want no more than 4 kB", name, got, open)
	}
}

func TestDeliveryOutputConflictRollsBackDecision(t *testing.T) {
	t.Parallel()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "vada.db"))
	initial := DeliveryRecord{ID: "design", Version: 1, Data: []byte("original")}
	if err := s.SaveDeliveryVersion(
		t.Context(),
		initial,
		[]byte("first"),
		map[string][]byte{"example": []byte("result")},
	); err != nil {
		t.Fatal(err)
	}
	next := DeliveryRecord{ID: "design", Version: 2, Data: []byte("overwrite")}
	if err := s.SaveDeliveryVersion(
		t.Context(),
		next,
		[]byte("second"),
		map[string][]byte{"example": []byte("different")},
	); err == nil {
		t.Fatal("overwrote an observation")
	}
	checkDelivery(t, s, initial)
	history, err := s.DeliveryHistory(t.Context(), "design", next.Version)
	if err != nil || len(history) != 1 || string(history[0]) != "first" {
		t.Fatalf("history %q, %v", history, err)
	}
	body, err := s.DeliveryOutput(t.Context(), "design", "example")
	if err != nil || string(body) != "result" {
		t.Fatalf("body %q, %v", body, err)
	}
}

func TestDesignInstructionRequiresOwner(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	const id = "owner-conversation"
	write := func(want string, ops ...EngineOp) {
		t.Helper()
		if err := s.ApplyEngine(t.Context(), ops, engineNowAt()); err != nil {
			t.Fatal(err)
		}
		seq, text, err := s.DesignInstruction(t.Context(), id)
		if err != nil || text != want || (seq == 0) != (want == "") {
			t.Fatalf("instruction %d %q, expected %q, error %v", seq, text, want, err)
		}
	}
	write("", EngineAdd{ID: id, Dir: "/work", State: "working"})
	write("draft", EnginePrompt{ID: id, Text: "draft", OwnerVerified: true, WriteID: "first"})
	write("draft", EnginePrompt{ID: id, Text: "start", Sender: PromptSenderEvent, WriteID: "event"})
	write("", EnginePrompt{ID: id, Text: "start", Sender: PromptSenderOwner, WriteID: "unverified"})
	write("agree", EnginePrompt{ID: id, Text: "agree", Sender: PromptSenderOwner, WriteID: "next", OwnerVerified: true})
	write("", EngineInterrupt{ID: id, Turning: true})
	write(
		"",
		EnginePrompt{ID: id, Text: "start", Sender: PromptSenderOwner, WriteID: "last", OwnerVerified: true},
		EnginePromptState{ID: id, WriteID: "last", State: PromptCancelled},
	)
}

func TestSaveDeliveryDecisionSnapshots(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	const session = "conversation"
	const defaults = "repository/project"
	write := func(ops ...EngineOp) {
		t.Helper()
		if err := s.ApplyEngine(t.Context(), ops, engineNowAt()); err != nil {
			t.Fatal(err)
		}
	}
	save := func(name string, input DeliveryInstruction, accept bool) {
		t.Helper()
		record := DeliveryRecord{ID: name, Version: 1, Data: []byte("decision")}
		err := s.SaveDeliveryDecision(t.Context(), record, nil, nil, &input)
		if accept {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			checkDelivery(t, s, record)
			return
		}
		if !errors.Is(err, ErrDeliveryConflict) {
			t.Errorf("%s: got %v, want conflict", name, err)
		}
		if _, ok, readErr := s.Delivery(t.Context(), name); ok || readErr != nil {
			t.Errorf("%s: stored %t after conflict, error %v", name, ok, readErr)
		}
	}
	write(EngineAdd{ID: session, Dir: "/work", State: "working"})
	input := DeliveryInstruction{Session: session, Repository: defaults}
	save("ordinary start without prompt", input, false)
	input.AllowAbsent = true
	save("private message before first prompt", input, true)
	write(EnginePrompt{ID: session, WriteID: "first", Text: "start", OwnerVerified: true})
	save("late first prompt", input, false)
	seq, _, err := s.DesignInstruction(t.Context(), session)
	if err != nil || seq == 0 {
		t.Fatal(seq, err)
	}
	input.Seq, input.AllowAbsent = seq, false
	save("no defaults", input, true)
	input.RepositoryVersion = 1
	save("missing defaults", input, false)
	saveDelivery(t, s, DeliveryRecord{ID: defaults, Version: 1})
	save("unchanged defaults", input, true)
	input.RepositoryVersion = 0
	save("new defaults", input, false)
	saveDelivery(t, s, DeliveryRecord{ID: defaults, Version: 2})
	input.RepositoryVersion = 1
	save("changed defaults", input, false)
	input.RepositoryVersion = 2
	input.AllowAbsent = true
	write(EnginePromptState{ID: session, WriteID: "first", State: PromptCancelled})
	save("withdrawn prompt", input, false)
	input.Seq = 0
	save("withdrawal is not absence", input, false)
	write(EngineInterrupt{ID: session, Turning: true})
	save("interrupt is not absence", input, false)
	write(EnginePrompt{ID: session, WriteID: "other", Text: "start", Sender: PromptSenderOwner})
	save("unverified is not absence", input, false)
}

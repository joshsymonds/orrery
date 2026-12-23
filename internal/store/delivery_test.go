package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

func saveDelivery(t *testing.T, s *Store, record DeliveryRecord) {
	t.Helper()
	if err := s.SaveDelivery(t.Context(), record); err != nil {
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
	got, err := s.OpenDeliveries(t.Context())
	if err != nil || len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
		t.Errorf("OpenDeliveries = %+v, %v; want %+v", got, err, want)
	}
}

func TestDeliverySurvivesRestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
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
		err := s.SaveDelivery(t.Context(), DeliveryRecord{ID: tc.id, Version: tc.version, Data: []byte("late")})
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
	if err := s.SaveDelivery(t.Context(), DeliveryRecord{Version: 1}); !errors.Is(err, ErrEmptyRowID) {
		t.Errorf("SaveDelivery without an id = %v, want ErrEmptyRowID", err)
	}
	// A version below one can never follow a stored version. Rereading the record would not help the caller.
	for _, version := range []int64{0, -1} {
		err := s.SaveDelivery(t.Context(), DeliveryRecord{ID: "design", Version: version})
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
	err := s.SaveDelivery(t.Context(), DeliveryRecord{ID: "design", Version: 3, Data: []byte("reopened")})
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
	path := filepath.Join(t.TempDir(), "orrery.db")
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
				done <- outcome{record, s.SaveDelivery(context.WithoutCancel(t.Context()), record)}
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
	if err := s.SaveDelivery(ctx, DeliveryRecord{ID: "design", Version: 2}); !errors.Is(err, context.Canceled) {
		t.Errorf("SaveDelivery on a canceled context = %v, want context.Canceled", err)
	}
	checkDelivery(t, s, want)
}

// The database refuses what SaveDelivery refuses, so another statement cannot rewrite a Design's history.
func TestDeliveryTableGuards(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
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
	const name = "ListOpenDeliveries"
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

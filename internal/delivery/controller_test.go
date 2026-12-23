package delivery

import (
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// TestIntentSurvivesLostReceipt isolates the transaction gap inside J11.
// The first save is the intent. The next write loses the result. No accepted
// Candidate or Review is needed to exercise the operation ledger.
func TestIntentSurvivesLostReceipt(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "private")
	storetest.Seed(t, file)
	option, counter := storetest.Counting()
	db, err := store.Open(t.Context(), file, option)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	c := New(db, nil, dir, "local", slog.Default())
	lost := errors.New("receipt rolled back")
	effect := false
	counter.Fail(func(store.Call) bool { return effect }, lost)
	request := &v1.ActRequest{
		OperationId: "effect",
		DesignId:    "example",
		Action:      &v1.ActRequest_Publish{Publish: "first"},
	}
	err = c.write(t.Context(), "actor", request, new(v1.ActResponse), func(s *state) error {
		s.Agreements = []*v1.AgreeRequest{{DesignId: s.id}}
		if failure := c.save(t.Context(), s); failure != nil {
			return failure
		}
		effect = true
		return nil
	})
	if !errors.Is(err, lost) || !effect {
		t.Fatalf("expected lost receipt, got %v", err)
	}
	restart := New(db, nil, dir, "local", slog.Default())
	changed := &v1.ActRequest{
		OperationId: "effect",
		DesignId:    "example",
		Action:      &v1.ActRequest_Publish{Publish: "second"},
	}
	err = restart.write(t.Context(), "actor", changed, new(v1.ActResponse), func(*state) error {
		t.Fatal("changed effect reached execution under a reserved identity")
		return nil
	})
	if connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatal(err)
	}
	var inspections int
	for range 2 {
		reply := new(v1.ActResponse)
		err = restart.write(t.Context(), "actor", request, reply, func(*state) error {
			inspections++
			reply.Id = "observed"
			return nil
		})
		if err != nil || reply.Id != "observed" || inspections != 1 {
			t.Fatalf("reconciliation %v %v inspections %d", reply, err, inspections)
		}
	}
}

func TestRecordedArgumentsRespectSeparateFlags(t *testing.T) {
	c := Controller{now: time.Now}
	s := state{Design: &v1.Design{}}
	o := c.observation(
		&s,
		"actor",
		"example",
		"revision",
		nil,
		[]string{"tool", "--token", "private-example", "--format", "json"},
		capture.Result{},
	)
	if !o.Redacted || strings.Contains(strings.Join(o.Argv, " "), "private-example") || o.Argv[4] != "json" {
		t.Fatal("separate flag value was not selectively redacted")
	}
}

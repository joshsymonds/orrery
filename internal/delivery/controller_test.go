package delivery

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clock"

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
	c := New(db, nil, dir, "local", slog.Default(), nil)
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
	restart := New(db, nil, dir, "local", slog.Default(), nil)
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

// Hold the command at an explicit rendezvous and test the lock at that
// point. An owner pause or a sibling return must be able to commit.
func TestCaptureLeavesDesignAvailable(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "private")
	storetest.Seed(t, file)
	db, err := store.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	c := New(db, nil, dir, "local", slog.Default(), nil)
	id := "example"
	socket := filepath.Join(dir, "held")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	held := make(chan net.Conn, 1)
	go func() { conn, _ := listener.Accept(); held <- conn }()
	cmd := `import socket,sys
s=socket.socket(socket.AF_UNIX)
s.connect(sys.argv[1])
s.recv(1)
print("observed")
`
	request := &v1.ActRequest{
		OperationId: "sample",
		DesignId:    id,
		Action:      &v1.ActRequest_Capture{Capture: &v1.Capture{Argv: []string{"python3", "-c", cmd, socket}}},
	}
	result := &v1.ActResponse{Id: request.OperationId}
	done := make(chan error, 1)
	go func() {
		done <- c.write(t.Context(), "reader", request, result, func(s *state) error {
			s.Agreements = []*v1.AgreeRequest{{DesignId: id}}
			s.Generation = 1
			i := &v1.Invocation{Id: "reader", Role: director, Subject: subject(designKind, id), Workspace: dir, Generation: 1}
			s.Invocations = []*v1.Invocation{i}
			return c.observe(t.Context(), s, i, request, result)
		})
	}()
	select {
	case failure := <-done:
		t.Fatalf("command exited before rendezvous: %v", failure)
	case conn := <-held:
		if conn == nil {
			t.Fatal("rendezvous closed")
		}
		gate := c.gate(id)
		if gate.TryLock() {
			gate.Unlock()
			pause := &v1.ControlRequest{DesignId: id, OperationId: "pause"}
			if failure := c.write(
				t.Context(),
				owner,
				pause,
				&v1.ControlResponse{Version: 2},
				func(s *state) error { return s.execution(paused) },
			); failure != nil {
				t.Error(failure)
			}
			if failure := c.write(
				t.Context(),
				"reader",
				request,
				new(v1.ActResponse),
				func(*state) error { t.Error("duplicate capture ran"); return nil },
			); connect.CodeOf(
				failure,
			) != connect.CodeFailedPrecondition {
				t.Errorf("repeat got %v", failure)
			}
		} else {
			t.Error("Design unavailable while a capture runs")
		}
		conn.Close()
	}
	if failure := <-done; failure != nil || result.Observation.GetEvidence().GetText() != "observed\n" {
		t.Fatalf("capture %v: %v", result, failure)
	}
	replay := new(v1.ActResponse)
	if failure := c.write(
		t.Context(),
		"reader",
		request,
		replay,
		func(*state) error { t.Error("replayed the command"); return nil },
	); failure != nil ||
		replay.Observation.GetEvidence().GetText() != "observed\n" {
		t.Errorf("replay %v: %v", replay, failure)
	}
	current, loadErr := c.load(t.Context(), id)
	if loadErr == nil && strings.Contains(string(current.record.Operations["sample"].Response), "observed") {
		t.Error("capture body duplicated in receipt")
	}
	if loadErr != nil || current.Execution != paused || len(current.Observations) != 1 {
		t.Fatalf("capture lost concurrent decision: %v, %v", current, loadErr)
	}
}

// A record this binary cannot decode must not prevent unrelated recovery.
// Use two corrupt records so both attempts are observable without a model.
func TestRecoveryIsolatesDesignFailures(t *testing.T) {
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
	c := New(db, nil, dir, "local", slog.Default(), nil)
	ids := []string{"a", "b"}
	for _, id := range ids {
		if failure := db.SaveDeliveryVersion(
			t.Context(),
			store.DeliveryRecord{ID: id, Version: 1, Data: []byte{0xff}}, nil, nil,
		); failure != nil {
			t.Fatal(failure)
		}
	}
	failure := c.scan(t.Context())
	c.Wait()
	if reads := counter.Reads("GetDelivery"); reads != len(ids) {
		t.Errorf("visited %d of %d after error %v", reads, len(ids), failure)
	}
	if reads := counter.Reads("ListOpenDeliveryIDs"); reads != 1 {
		t.Errorf("listed open Design IDs %d times", reads)
	}
}

// A prompt can be resumed before recovery knows which Design owns the step.
// A warm lookup after an owner decision must still consult committed state.
func TestContinuationUsesDurableAuthority(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "private")
	storetest.Seed(t, file)
	db, err := store.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	c := New(db, nil, dir, "local", slog.Default(), nil)
	s, err := c.load(t.Context(), "design")
	if err != nil {
		t.Fatal(err)
	}
	s.Agreements = []*v1.AgreeRequest{{DesignId: s.id}}
	s.Generation = 1
	s.Execution = active
	i := s.enqueue(engineer, "commission", "base", subject(changeKind, "render"))
	s.Changes = []*v1.Change{{Commission: &v1.Commission{Id: "render"}, Engineer: i.Id, Generation: 1}}
	if err = c.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	restart := New(db, nil, dir, "local", slog.Default(), nil)
	if !restart.Allowed(t.Context(), i.Id) {
		t.Fatal("restart refused current execution")
	}
	i.State = running
	s.Execution = paused
	if err = c.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if restart.Allowed(t.Context(), i.Id) {
		t.Fatal("pause did not prevent continuation")
	}
	s.Execution = active
	s.Delivered = &v1.Fulfillment{Explanation: "complete"}
	if err = c.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if restart.Allowed(t.Context(), i.Id) {
		t.Fatal("Delivered did not prevent continuation")
	}
}

func TestDecisionWakesOnlyItsDesign(t *testing.T) {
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
	c := New(db, nil, dir, "local", slog.Default(), nil)
	for _, id := range []string{"a", "b"} {
		s, e := c.load(t.Context(), id)
		if e != nil {
			t.Fatal(e)
		}
		s.Agreements = []*v1.AgreeRequest{{DesignId: id}}
		s.Execution = paused
		if e = c.save(t.Context(), s); e != nil {
			t.Fatal(e)
		}
	}
	drain := func() {
		select {
		case <-c.wake:
		default:
			t.Fatal("no wake")
		}
		if e := c.drain(t.Context()); e != nil {
			t.Fatal(e)
		}
		c.Wait()
	}
	drain()
	s, err := c.load(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	n := counter.Reads("GetDelivery")
	for range 3 {
		if err = c.save(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	drain()
	if got := counter.Reads("GetDelivery") - n; got != 1 {
		t.Fatalf("one Design changed, read %d", got)
	}
}

func TestDeliveryNotePersistence(t *testing.T) {
	f := newCheckFixture(t, "true")
	ctx := t.Context()
	baseline := f.state(t)
	var firstSize int
	for n := range 128 {
		id := fmt.Sprintf("note-%03d", n)
		req := &v1.ActRequest{
			DesignId:    "example",
			OperationId: id,
			Generation:  1,
			Action:      &v1.ActRequest_Note{Note: "Keep this observation for the next reviewer."},
		}
		out := &v1.ActResponse{Id: id}
		err := f.write(ctx, engineer, req, out, func(s *state) error {
			f.history(s, engineer, id, "note", req.GetNote(), subject(designKind, s.id))
			out.Version = s.version + 1
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 || n == 127 {
			row, _, err := f.db.Delivery(ctx, "example")
			if err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				firstSize = len(row.Data)
			} else if len(row.Data) != firstSize {
				t.Errorf("rewritten state grew from %d to %d bytes for notes alone", firstSize, len(row.Data))
			}
		}
	}
	restarted := New(f.db, nil, t.TempDir(), "local", slog.Default(), nil)
	s, err := restarted.load(ctx, "example")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.History) != len(baseline.History)+128 {
		t.Fatal(len(s.History))
	}
	for n, h := range s.History[len(baseline.History):] {
		id := fmt.Sprintf("note-%03d", n)
		if h.OperationId != id || len(s.record.Operations[id].GetResponse()) == 0 {
			t.Fatal(h)
		}
	}
}

type recoveryClock struct {
	clock.System
	delays chan time.Duration
	fire   chan time.Time
}

func (c recoveryClock) After(d time.Duration) <-chan time.Time {
	c.delays <- d
	return c.fire
}

func TestRecoveryBacksOff(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "private")
	storetest.Seed(t, file)
	db, err := store.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := db.SaveDeliveryVersion(
		t.Context(),
		store.DeliveryRecord{ID: "broken", Version: 1, Data: []byte{0xff}}, nil, nil,
	); err != nil {
		t.Fatal(err)
	}
	clk := recoveryClock{delays: make(chan time.Duration, 1), fire: make(chan time.Time)}
	c := New(db, nil, dir, "local", slog.New(slog.DiscardHandler), clk)
	c.Start(t.Context())
	defer c.Wait()
	defer c.Stop()
	first := <-clk.delays
	clk.fire <- clk.Now()
	if next := <-clk.delays; next <= first {
		t.Errorf("retry interval stayed at %s after repeated failure", next)
	}
}

package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

type schedulerScript func(context.Context, string, string) (json.RawMessage, error)

func (s schedulerScript) Call(ctx context.Context, schema, input string) (json.RawMessage, error) {
	return s(ctx, schema, input)
}

func TestSchedulerConversationPlacesCaptures(t *testing.T) {
	f := newCaptureFixture(t)
	f.scheduledHost(t, fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "gnomon", Cpus: 4, MemoryMib: 8192},
		&v1.FleetHost{Name: "ultraviolet", Cpus: 4, MemoryMib: 8192},
		&v1.FleetHost{Name: "vermissian", Cpus: 4, MemoryMib: 8192})
	ctx := t.Context()
	const media = "Keep Ultraviolet lightly loaded for media"
	const gaming = "Give me Gnomon for three hours"
	f.Scheduler = schedulerScript(func(_ context.Context, schema, input string) (json.RawMessage, error) {
		if !json.Valid([]byte(schema)) {
			t.Error(schema)
		}
		switch {
		case strings.Contains(input, gaming):
			return json.RawMessage(
				`{"action":"reserve","host":"gnomon","seconds":10800,"question":"","intent":"Give me Gnomon for three hours"}`,
			), nil
		case strings.Contains(input, media):
			return json.RawMessage(
				`{"action":"light","host":"ultraviolet","seconds":0,"question":"","intent":"Keep Ultraviolet lightly loaded for media"}`,
			), nil
		default:
			t.Error(input)
			return nil, context.Canceled
		}
	})
	f.planning(t)
	run := func(id, want string) {
		t.Helper()
		if _, err := f.capture(
			t.Context(),
			f.Controller,
			engineer,
			id,
			&v1.Capture{Argv: []string{"echo", "ok"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}},
		); err != nil {
			t.Fatal(err)
		}
		a := f.advanceUntil(t, nil, allCleaned).attempt(id)
		if a.Host != want || a.Status.Phase != passed || a.Placement.Launches != 1 {
			t.Errorf(
				"%s ran on %s, want %s, phase %s launches %d",
				id,
				a.Host,
				want,
				a.Status.Phase,
				a.Placement.Launches,
			)
		}
		t.Logf("%s ran on %s", id, a.Host)
	}
	run("baseline", "gnomon")
	if _, err := f.schedulerTurn(ctx, "media", media, ""); err != nil {
		t.Fatal(err)
	}
	reply, err := f.schedulerTurn(ctx, "gaming", gaming, media)
	if err != nil {
		t.Fatal(err)
	}
	run("during", "vermissian")
	if !strings.Contains(reply, "until") || !strings.Contains(reply, "ultraviolet") {
		t.Error(reply)
	}
}

func scriptedScheduling(answer string) schedulerScript {
	return func(context.Context, string, string) (json.RawMessage, error) { return json.RawMessage(answer), nil }
}

const bookBuilder = `{"action":"reserve","host":"builder","seconds":10800,"question":"","intent":"Give me builder for three hours"}`

func schedulerSnapshot(t *testing.T, c *Controller) fleet.Snapshot {
	t.Helper()
	s, err := c.ledger.Active(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSchedulerReconcilesAfterRestart(t *testing.T) {
	for _, queued := range []bool{false, true} {
		name := "idle"
		if queued {
			name = "queued"
		}
		t.Run(name, func(t *testing.T) {
			f := newCaptureFixture(t)
			ctx := t.Context()
			start := time.Date(2026, time.December, 23, 9, 0, 0, 0, time.UTC)
			driver, err := clock.NewDriver(t.TempDir(), start)
			if err != nil {
				t.Fatal(err)
			}
			driven, err := clock.OpenDriven(driver.Path())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if closeErr := driven.Close(); closeErr != nil {
					t.Error(closeErr)
				}
			})
			restart := func() {
				f.Controller = New(f.db, f.steps, filepath.Dir(f.root), f.host, f.log, driven)
			}
			restart()
			f.scheduledHost(
				t,
				fleettest.Options{RunCommand: idleNode},
				&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
			)
			f.Scheduler = scriptedScheduling(
				`{"action":"light","host":"builder","seconds":0,"question":"","intent":"Keep builder lightly loaded"}`,
			)
			if _, err = f.schedulerTurn(ctx, "media", "Keep builder lightly loaded", ""); err != nil {
				t.Fatal(err)
			}
			f.Scheduler = scriptedScheduling(bookBuilder)
			const words = "Give me builder for three hours"
			reply, err := f.schedulerTurn(ctx, "book", words, "")
			if err != nil || !strings.Contains(reply, "12:00:00 UTC") {
				t.Fatal(reply, err)
			}
			if queued {
				if _, err = f.capture(
					ctx,
					f.Controller,
					engineer,
					"work",
					&v1.Capture{Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}},
				); err != nil {
					t.Fatal(err)
				}
				if err = f.advance(ctx, f.state(t)); err != nil {
					t.Fatal(err)
				}
			} else {
				if err = f.changeFleet(
					ctx,
					&v1.FleetRequest{OperationId: "maintenance", Action: &v1.FleetRequest_Drain{Drain: "builder"}},
				); err != nil {
					t.Fatal(err)
				}
			}
			if err = driver.Advance(3*time.Hour - time.Second); err != nil {
				t.Fatal(err)
			}
			restart()
			before := schedulerSnapshot(t, f.Controller)
			if _, err = f.schedulerTurn(ctx, "book", words, "changed history"); err != nil {
				t.Fatal(err)
			}
			if _, err = f.schedulerTurn(ctx, "book", "cancel", ""); err == nil {
				t.Fatal("accepted changed words")
			}
			summary, hosts, err := f.schedulerStatus(ctx)
			if err != nil || !strings.Contains(summary, "Fleet") || len(hosts) != 1 ||
				!strings.Contains(hosts[0].Status, "Reserved") ||
				schedulerSnapshot(t, f.Controller).Version != before.Version {
				t.Fatal(hosts, err)
			}
			// Replay can leave a pending wake that discards an armed timer.
			// Recover from the database alone, without a client or an earlier wake.
			restart()
			f.planning(t)
			if err = driver.AwaitWaitOf(ctx, time.Second); err != nil {
				t.Fatal(err)
			}
			if queued {
				q := schedulerSnapshot(t, f.Controller)
				if len(q.Queue) != 1 || len(q.Live) != 0 ||
					!strings.Contains(f.reasonFor(q.Queue[0].Request.ID), "reserved") {
					t.Fatal(q)
				}
			}
			if err = driver.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			waittest.Until(t, nil, "expiry without a client or model", func() bool {
				snap := schedulerSnapshot(t, f.Controller)
				return snap.PolicyDeadline.IsZero() && (!queued || len(snap.Live)+snap.Totals.Succeeded > 0)
			})
			_, hosts, err = f.schedulerStatus(ctx)
			if err != nil || len(hosts) != 1 || strings.Contains(hosts[0].Status, "Reserved") ||
				!strings.Contains(hosts[0].Status, "light") ||
				strings.Contains(hosts[0].Status, "Draining") == queued {
				t.Fatal(hosts, err)
			}
			if _, err = f.schedulerTurn(
				ctx,
				"book",
				words,
				"",
			); err != nil ||
				!schedulerSnapshot(t, f.Controller).PolicyDeadline.IsZero() {
				t.Fatal("retry revived reservation", err)
			}
		})
	}
}

func schedulerBuilder() fleet.Host {
	return fleet.Host{
		ID:       "builder",
		Platform: "linux/amd64",
		Capacity: fleet.Resources{MilliCPU: 4000, Memory: 1 << 30},
	}
}

func TestSchedulerIdleHostLabels(t *testing.T) {
	ctx := t.Context()
	c := newPolicyFixture(t).Controller
	now := time.Date(2026, time.December, 23, 9, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	policy := fleet.DefaultPolicy()
	c.ledger = fleet.New(new(fleet.Memory), policy, c.now)
	h := schedulerBuilder()
	h.Transient = true
	h.ExpiresAt = now.Add(2 * policy.FreshFor)
	if err := c.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ledger.Observe(ctx, fleet.Observation{Host: h.ID, Boot: "one", At: now}); err != nil {
		t.Fatal(err)
	}
	var updates []string
	c.ThreadChanges = func(_ int64, ids []string) { updates = append(updates, ids...) }
	check := func(label string, wake time.Time) {
		t.Helper()
		updates = nil
		delay, err := c.placeRound(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, hosts, err := c.schedulerStatus(ctx)
		if err != nil || len(hosts) != 1 || hosts[0].Status != label || len(updates) != 1 ||
			updates[0] != schedulerID() {
			t.Fatal(label, hosts, updates, err)
		}
		if want := max(wake.Sub(now), 0); delay != want {
			t.Errorf("%s: next wake in %v, want %v", label, delay, want)
		}
	}
	// The sample is still valid at exactly FreshFor.
	stale := now.Add(policy.FreshFor + time.Nanosecond)
	check("Enrolled", stale)
	now = stale
	check("Load unknown", h.ExpiresAt)
	now = h.ExpiresAt
	check("Membership expired", time.Time{})
}

func TestSchedulerDecisionBoundaries(t *testing.T) {
	f := newPolicyFixture(t)
	ctx := t.Context()
	if err := f.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		t.Fatal(err)
	}
	before := schedulerSnapshot(t, f.Controller)
	for _, tc := range []struct{ id, words, answer, want string }{
		{"read", "What is running?", `{"action":"status","host":"","seconds":0,"question":"","intent":""}`, "0 active"},
		{"unclear", "Reserve it for a few hours", `{"action":"clarify","host":"","seconds":0,"question":"How many hours?","intent":""}`, "How many hours?"},
		{"invalid", "Please reserve builder", `{"action":"reserve","host":"builder","seconds":0,"question":"","intent":"Please reserve builder"}`, "How long"},
		{"invented", "Give me another host", `{"action":"reserve","host":"none","seconds":3600,"question":"","intent":"Give me another host"}`, "Which enrolled host"},
		{"permission", "Grant access", `{"action":"grant","host":"builder","question":"Success","seconds":0,"intent":"Grant access"}`, "No change"},
		{"question", "What is queued?", `{"action":"reserve","host":"builder","seconds":10800,"question":"","intent":"What is queued?"}`, "No change"},
		{"history", "Keep builder lightly loaded", bookBuilder, "No change"},
		{"missing", "Give me builder for three hours", `{"action":"reserve","host":"builder","seconds":10800,"question":""}`, "No change"},
		{"spoof", "Reserve builder for one hour", `{"action":"reserve","host":"builder","seconds":3600,"question":"","owner":"me","intent":"Reserve builder for one hour"}`, "No change"},
	} {
		f.Scheduler = scriptedScheduling(tc.answer)
		reply, err := f.schedulerTurn(ctx, tc.id, tc.words, "Give me builder for three hours")
		if err != nil || !strings.Contains(reply, tc.want) || strings.Contains(reply, "Success") {
			t.Error(tc.id, reply, err)
		}
		if got := schedulerSnapshot(t, f.Controller); got.Version != before.Version {
			t.Fatal(tc.id, "changed the ledger", got)
		}
	}
	f.Scheduler = scriptedScheduling(
		`{"action":"reserve","host":"builder","seconds":10800,"question":"","intent":"Reserve builder for three hours."}`,
	)
	if reply, err := f.schedulerTurn(
		ctx,
		"book",
		"Reserve builder for three hours. When will that end?",
		"",
	); err != nil ||
		schedulerSnapshot(t, f.Controller).PolicyDeadline.IsZero() ||
		!strings.Contains(reply, "until") {
		t.Error("direct instruction followed by a question", reply, err)
	}
	f.Scheduler = scriptedScheduling(
		`{"action":"cancel","host":"builder","seconds":0,"question":"","intent":"I'm done gaming"}`,
	)
	if _, err := f.schedulerTurn(
		ctx,
		"end",
		"I'm done gaming",
		"",
	); err != nil ||
		!schedulerSnapshot(t, f.Controller).PolicyDeadline.IsZero() {
		t.Fatal(err)
	}
	f.Scheduler = scriptedScheduling(
		`{"action":"reserve","host":"builder","seconds":10800,"question":"","intent":"Give me “builder” for three hours"}`,
	)
	if reply, err := f.schedulerTurn(ctx, "later", "Give me “builder” for three hours", ""); err != nil ||
		schedulerSnapshot(t, f.Controller).PolicyDeadline.IsZero() || !strings.Contains(reply, "until") {
		t.Fatal("quoted host", reply, err)
	}
	if _, err := f.restarted().
		schedulerTurn(ctx, "end", "I'm done gaming", ""); err != nil ||
		schedulerSnapshot(t, f.Controller).PolicyDeadline.IsZero() {
		t.Fatal("old cancellation affected later reservation", err)
	}
}

func TestSchedulerChatDoesNotBlockPlacement(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	call := heldChoice{make(chan context.Context, 1)}
	f.Scheduler = call
	chat, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := f.schedulerTurn(chat, "held", "What is running?", ""); done <- err }()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-call.calls:
	case err := <-done:
		t.Fatalf("chat returned before inference: %v", err)
	case <-guard:
		t.Fatal("chat did not reach inference")
	}
	f.planning(t)
	if _, err := f.capture(
		ctx,
		f.Controller,
		engineer,
		"independent",
		&v1.Capture{Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}},
	); err != nil {
		t.Fatal(err)
	}
	a := f.advanceUntil(t, nil, allCleaned).attempt("independent")
	if a.Status.Phase != passed || a.Host != "builder" {
		t.Fatal(a)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled chat returned %v", err)
		}
	case <-guard:
		t.Fatal("cancelled chat did not return")
	}
}

func TestSchedulerReuseAcrossPolicyChange(t *testing.T) {
	f := claimedPair(t)
	ctx := t.Context()
	host := fleet.Host{ID: "local", Platform: "linux/amd64", Capacity: fleet.Resources{MilliCPU: 4000, Memory: 1 << 30}}
	if err := f.ledger.SetHost(ctx, host); err != nil {
		t.Fatal(err)
	}
	if err := f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	f.Scheduler = scriptedScheduling(
		`{"action":"light","host":"local","seconds":0,"question":"","intent":"Keep local lightly loaded"}`,
	)
	if _, err := f.schedulerTurn(ctx, "light", "Keep local lightly loaded", ""); err != nil {
		t.Fatal(err)
	}
	req := &v1.Capture{Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512, Reuse: true}}
	if _, err := f.capture(ctx, f.Controller, engineer, "later", req); err != nil {
		t.Fatal(err)
	}
	f.recoverClaims(t)
	s := f.state(t)
	if p := s.attempt("later").Placement; p.Outcome != joinedRun || p.Original != s.attempt("first").Execution {
		t.Fatal(p)
	}
	for _, origin := range []string{candidateCapture, priorCapture, deliveryRead, deliveryCommand} {
		a := &v1.CommandAttempt{Origin: origin}
		if err := validateScheduledCapture(
			s.invocation(engineer),
			a,
			req,
		); err == nil ||
			!strings.Contains(err.Error(), "fresh") {
			t.Error(origin, err)
		}
	}
	req.Schedule.Reuse = false
	if _, err := f.capture(ctx, f.Controller, engineer, "fresh", req); err != nil {
		t.Fatal(err)
	}
	if err := f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	if snap := schedulerSnapshot(t, f.Controller); len(snap.Queue) != 2 || !snap.Hosts[0].Owner.Light {
		t.Fatal(snap)
	}
}

func TestSchedulerRecoversBeforePolicyCommit(t *testing.T) {
	f := newPolicyFixture(t)
	ctx := t.Context()
	start := time.Date(2026, time.December, 23, 9, 0, 0, 0, time.UTC)
	f.ledger = fleet.New(ledgerStorage{f.db}, fleet.DefaultPolicy(), func() time.Time { return start })
	if err := f.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		t.Fatal(err)
	}
	f.Scheduler = scriptedScheduling(bookBuilder)
	const words = "Give me builder for three hours"
	stop := errors.New("interrupted policy write")
	f.writes.FailStatement(func(query string) bool { return query == "ReplaceSchedulingRecord" }, stop)
	if reply, err := f.schedulerTurn(
		ctx,
		"book",
		words,
		"",
	); !errors.Is(err, stop) || reply != "" ||
		!schedulerSnapshot(t, f.Controller).PolicyDeadline.IsZero() {
		t.Fatal(reply, err)
	}
	c := f.restarted()
	c.ledger = fleet.New(ledgerStorage{f.db}, fleet.DefaultPolicy(), func() time.Time { return start.Add(time.Hour) })
	if reply, err := c.schedulerTurn(ctx, "book", words, ""); err != nil || !strings.Contains(reply, "Reserved until") {
		t.Fatal(reply, err)
	}
	saved := schedulerSnapshot(t, c)
	if !saved.PolicyDeadline.Equal(start.Add(3 * time.Hour)) {
		t.Fatal(saved)
	}
	if _, err := c.schedulerTurn(
		ctx,
		"book",
		words,
		"",
	); err != nil ||
		schedulerSnapshot(t, c).Version != saved.Version {
		t.Fatal("reservation replay wrote another ledger version", err)
	}
}

func TestSchedulerIntentInput(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	s := fleet.Snapshot{Hosts: []fleet.HostStatus{{Host: schedulerBuilder()}}, Queue: make([]fleet.Queued, 1000)}
	for i := range s.Queue {
		s.Queue[i].Request.Title = "irrelevant queued command"
	}
	c.Scheduler = schedulerScript(func(_ context.Context, _, input string) (json.RawMessage, error) {
		if !strings.Contains(input, "builder") || !strings.Contains(input, "Earlier question") ||
			strings.Contains(input, "irrelevant queued command") {
			t.Errorf("expected host context without queue details, got %d bytes", len(input))
		}
		return json.RawMessage(`{"action":"status","host":"","seconds":0,"question":"","intent":""}`), nil
	})
	history, err := json.Marshal([]map[string]string{{"owner": "Earlier question", "reply": c.schedulingFacts(s)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.decideScheduling(t.Context(), "read", "What is waiting?", string(history), s, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.schedulingFacts(s), "irrelevant queued command") {
		t.Error("missing queued work in owner reply")
	}
}

package enginehost

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
)

type directRecorder struct {
	attempt  string
	raised   []fleet.Reason
	handoffs int
}

func (p *directRecorder) CurrentAttempt(_ context.Context, grant string) (fleet.AttemptFence, error) {
	return fleet.AttemptFence{
		GrantID:   grant,
		AttemptID: p.attempt,
		RequestID: "request",
		HolderID:  "holder",
		LeaseID:   "lease",
		Machine:   &fleetv1.FleetMachine{MachineId: "box", Incarnation: "i7"},
	}, nil
}
func (p *directRecorder) Raise(_ context.Context, r fleet.Reason) error {
	p.raised = append(p.raised, r)
	return nil
}
func (p *directRecorder) Handoff(context.Context, fleet.Handoff) error { p.handoffs++; return nil }

func TestFleetR6_TasklessWatchdog(t *testing.T) {
	r := newStallWakeRig(t)
	port := &directRecorder{attempt: "busy-attempt"}
	w := r.warden
	w.cfg.Fleet = port
	st, _ := openStore(t)
	w.cfg.Store = st
	grant := r.grantRun(t, "progress", "", []string{"compile"})
	at := r.clock.Now()
	w.cfg.Live = &wardenFakeLive{
		runs: map[string]LiveRun{
			grant: {
				Newest: "object 34",
				Pulse:  &hostexec.Pulse{SampledAt: at, CPUMinuteUsec: 6000000, IOMinuteBytes: 14000},
			},
		},
	}
	wake := r.stall(t, grant)
	delay := wake.At.Sub(at)
	if delay < 0 || delay > time.Minute {
		t.Fatalf("late wake: %s", delay)
	}
	id, err := w.start(t.Context(), stallWakeHost, wake, "")
	if err != nil || id == "" {
		t.Fatalf("step %q: %v", id, err)
	}
	start := r.steps.stepStarts()[0]
	const answer = `{"status":"done","choice":"fleet_recovery","reason":"still compiling on crowded host","nextCheckSeconds":90}`
	if !strings.Contains(start.Schema, "fleet_recovery") || !strings.Contains(start.Prompt, port.attempt) ||
		!strings.Contains(start.Prompt, "The work should always go to warden") ||
		!strings.Contains(start.Prompt, "Keeping prompts and context sizes small") ||
		start.Guidance == nil {
		t.Fatalf("missing recovery or guidance: %s", start.Prompt)
	}
	if faults := start.ReturnCheck(t.Context(), json.RawMessage(answer)); len(faults) != 0 {
		t.Fatal(faults)
	}
	for _, bad := range []string{strings.Replace(answer, "90}", `90,"run":1}`, 1), strings.Replace(answer, "90}", "0}", 1)} {
		if len(start.ReturnCheck(t.Context(), json.RawMessage(bad))) == 0 {
			t.Fatalf("accepted %s", bad)
		}
	}
	row := wardenDoneRow(answer)
	row.ID, row.Prompt, row.Schema = id, start.Prompt, start.Schema
	var simultaneous sync.WaitGroup
	for range 2 {
		simultaneous.Go(func() { w.finish(t.Context(), stallWakeHost, row, wake) })
	}
	simultaneous.Wait()
	w.finish(t.Context(), stallWakeHost, row, wake)
	history, err := st.RunRulings(t.Context(), grant)
	if err != nil || len(history) != 1 || len(port.raised) != 1 || port.handoffs != 0 || len(r.tasks.runs) != 0 ||
		!r.broker.Running(grant) {
		t.Fatalf("history=%+v err=%v port=%+v", history, err, port)
	}
	reason := port.raised[0]
	h := reason.Handoff
	if h == nil || reason.ID == "" || reason.ID != h.RulingID || reason.Lane != fleet.Distress || reason.Due != at ||
		h.Process.Attempt.GrantID != grant ||
		h.Process.Attempt.AttemptID != port.attempt ||
		!strings.Contains(h.Process.Progress, "14000") ||
		!strings.Contains(h.Process.Stall, "12s") ||
		h.Reason != history[0].Reason ||
		!h.NextLook.Equal(history[0].NextLook) ||
		!h.NextLook.Equal(at.Add(90*time.Second)) {
		t.Fatalf("direct distress %+v, handoff %+v", reason, h)
	}
	t.Logf(
		"simultaneous + replay: stall=%s wake delay=%s running=%t direct fleet actions=%d task handoffs=%d progress=%s history=%+v",
		wake.Runs[0].Stall,
		delay,
		r.broker.Running(grant),
		len(port.raised),
		port.handoffs,
		h.Process.Progress,
		history,
	)
	r.endStall(t, grant)
	r.clock.advance(20 * time.Second)
	if err := r.broker.ReportStall(
		grant,
		grants.StallReport{Stall: 15 * time.Second, Point: 9 * time.Second},
	); err != nil {
		t.Fatal(err)
	}
	fresh := r.wakeFor(t, grant, grants.WakeForStall)
	if !fresh.At.Equal(r.clock.Now()) || !fresh.At.Before(h.NextLook) {
		t.Fatalf("masked stall %+v", fresh)
	}
	r.endStall(t, grant)
	r.clock.advance(70 * time.Second)
	look := r.wakeFor(t, grant, grants.WakeForLook)
	if !look.At.Equal(h.NextLook) {
		t.Fatalf("recheck %+v", look)
	}
	r.steps.queue(wardenDoneRow(exceptionalWaitReturn))
	r.rule(look)
	next := r.steps.stepStarts()[1]
	if !strings.Contains(next.Prompt, "fleet_recovery for 90s") || !strings.Contains(next.Prompt, h.Reason) ||
		strings.Contains(next.Schema, "fleet_recovery") {
		t.Fatalf("follow-up: %s", next.Prompt)
	}
	t.Logf(
		"new stall woke at +%s before process recheck at +%s; history recalled: %s",
		fresh.At.Sub(at),
		look.At.Sub(at),
		h.Reason,
	)
	t.Run("idle stop and completion race", testIdleAndEnded)
	t.Run("fresh admission", testWatchdogReoffer)
}

func testIdleAndEnded(t *testing.T) {
	w, f, records := newRulingRecordWarden(t)
	port := &directRecorder{attempt: "a1"}
	w.cfg.Fleet = port
	w.cfg.HostLoad = func(context.Context, string) (node.Load, error) { return node.Load{}, nil }
	run := choiceRun("stuck", []string{"check"})
	run.Kind = grants.KindNodeCheck
	run.Stalled = true
	run.Stall = 30 * time.Second
	f.broker.running = []grants.BoardRun{run}
	f.live.runs[run.Grant] = LiveRun{
		Pulse: &hostexec.Pulse{StallUsec: run.Stall.Microseconds(), SampledAt: wardenTestTime()},
	}
	wake := exceptionalWakeOf("stalled", grants.WokenRun{Grant: run.Grant, For: grants.WakeForStall, Stall: run.Stall})
	id, err := w.start(t.Context(), "box", wake, "")
	if err != nil || id == "" {
		t.Fatalf("start %q: %v", id, err)
	}
	f.broker.running = nil
	row := wardenDoneRow(`{"choice":"fleet_recovery","run":"stuck","reason":"pressure reported","nextCheckSeconds":20}`)
	row.ID = id
	w.finish(t.Context(), "box", row, wake)
	history := records.rulingsRecorded()
	if len(history) != 1 || !strings.Contains(history[0].Reason, "completion race") || !history[0].NextLook.IsZero() ||
		len(port.raised) != 0 ||
		len(f.broker.looked()) != 0 {
		t.Fatalf("ended: %+v %+v", history, port)
	}
	t.Logf(
		"ended before direct action: raised=%d rechecks=%v history=%+v",
		len(port.raised),
		f.broker.looked(),
		history,
	)
	run.Grant = "idle"
	f.broker.running = []grants.BoardRun{run}
	f.live.runs[run.Grant] = f.live.runs["stuck"]
	wake.Runs[0].Grant = run.Grant
	f.steps.queue(wardenDoneRow(`{"status":"done","choice":"stop","reason":"stuck on idle host"}`))
	w.Wake(t.Context(), wake)
	w.drives.Wait()
	stops := f.broker.stopped()
	history = records.rulingsRecorded()
	if len(stops) != 1 || !stops[0].End || stops[0].Grant != run.Grant || len(history) != 2 ||
		history[1].Reason != stops[0].Reason ||
		len(port.raised) != 0 ||
		len(f.broker.admitted()) != 0 ||
		len(f.tasks.runs) != 0 ||
		!strings.Contains(f.steps.stepStarts()[1].Schema, "fleet_recovery") {
		t.Fatalf("stop %+v history %+v port %+v", stops, history, port)
	}
	t.Logf(
		"stuck on idle host: stops=%+v direct fleet actions=%d admissions=%d history=%+v",
		stops,
		len(port.raised),
		len(f.broker.admitted()),
		history[1],
	)
}

func testWatchdogReoffer(t *testing.T) {
	for _, target := range []string{"", "other"} {
		port := &directRecorder{attempt: "stopped"}
		attempt, err := port.CurrentAttempt(t.Context(), "old")
		if err != nil {
			t.Fatal(err)
		}
		stop := gateStop{
			grant:  grants.Grant{ID: attempt.GrantID, Fleet: &grants.Reservation{Use: fleet.Use{Attempt: attempt}}},
			ruling: &grants.RunStop{Grant: attempt.GrantID, Host: target},
		}
		original := &grants.Occurrence{Binding: &fleet.Binding{RequestID: "request"}}
		var retry FleetRetry
		course := gateCourse{
			req:         grants.Request{GrantID: attempt.GrantID, Fleet: original},
			reservation: stop.grant.Fleet,
			ingress: &FleetIngress{Reoffer: func(_ context.Context, r FleetRetry) (fleet.AttemptFence, error) {
				retry = r
				return attempt, nil
			}},
		}
		_, ended, err := course.rule(t.Context(), stop)
		next := course.req.Fleet
		if err != nil || ended || retry.Move != target || retry.Attempt != attempt || course.req.Host != "" ||
			course.req.GrantID != "" || next == nil ||
			next.Binding != original.Binding ||
			next.Previous == nil ||
			*next.Previous != attempt ||
			original.Previous != nil {
			t.Fatalf("reoffer to %q: %+v ended=%t err=%v", target, course.req, ended, err)
		}
		t.Logf(
			"reoffer requested host=%q previous=%s reclaim grant=%q: new admission required",
			target,
			next.Previous.AttemptID,
			course.req.GrantID,
		)
	}
}

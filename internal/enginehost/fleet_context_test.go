package enginehost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

const judgeCanary = "ghp_ABCDEFGHIJKLMNOPQRSTUVWX"

type judgeBroker struct {
	*wardenFakeBroker
	guidanceFleetBroker
	cut grants.SignalSnapshot
}

func (broker judgeBroker) SignalSnapshot(context.Context) (grants.SignalSnapshot, error) {
	if broker.cut.ID == "" {
		return grants.SignalSnapshot{}, fleet.ErrSignalsUnavailable
	}
	return broker.cut, nil
}

func judgeFixture(count int) judgeBroker {
	at := wardenTestTime()
	// Every command exceeds both the 160-byte argv preview and 240-byte notice.
	// Keep the same long prefix in all 40/400 entries to catch unbounded output.
	script := "--password=hidden-value " + judgeCanary + strings.Repeat(" ; make build", 128)
	sample := &fleetv1.FleetSample{
		Source:            "fixture-ssh",
		Observed:          timestamppb.New(at),
		Capacity:          &fleetv1.FleetDimensions{CpuCores: proto.Float64(16)},
		AvailableRamBytes: proto.Int64(8192),
		Memory:            &fleetv1.FleetPressure{SomeAvg10: proto.Float64(2.5)},
	}
	prior := &fleetv1.FleetFeedback{
		RequestId: "r-prev", AttemptId: "a-prev",
		Actual:      &fleetv1.FleetDimensions{CpuCores: proto.Float64(4)},
		SignedError: &fleetv1.FleetDimensions{CpuCores: proto.Float64(-1)},
		Readings: &fleetv1.FleetReadings{
			DestinationMax: sample,
			Dumps:          []*fleetv1.FleetEvidence{{ArtifactId: "d-prev"}},
		},
	}
	run := grants.BoardRun{
		Grant:   "g-live",
		Task:    "T2",
		Epic:    "e",
		Mark:    grants.MarkFailure,
		Kind:    grants.KindStepGate,
		Machine: "box",
		Since:   at.Add(-time.Minute),
		Command: []string{"build", "--token", "hidden-value with spaces", script},
	}
	cut := grants.SignalSnapshot{
		ID:       "cut-17",
		At:       at,
		Running:  []grants.BoardRun{run},
		Machines: []grants.FleetBoardMachine{{Name: "box", CPUs: 16}},
		Samples:  map[string]*fleetv1.FleetSample{"box": sample},
		Attempts: map[string]fleet.AttemptKey{"g-live": {RequestID: "r-live"}},
		Requests: map[string]*fleetv1.FleetRequest{"r-live": {Prior: []*fleetv1.FleetFeedback{prior}}},
		Providers: []fleet.Provider{
			{
				Instances: []fleet.Instance{
					{ID: "box", Machine: &fleetv1.FleetMachine{MachineId: "box"}, HourlyUSD: proto.Float64(0.25)},
				},
			},
		},
		Status: grants.Status{Holds: []grants.HoldStatus{{Host: "box", Member: "gpu-A", Since: at.Add(-time.Hour)}}},
		Pending: []*fleetv1.FleetRecord{
			{
				RequestId: "r-live",
				RecordId:  "pending-7",
				Body: &fleetv1.FleetRecord_Result{
					Result: &fleetv1.FleetResult{Explanation: "awaiting receipt " + script},
				},
			},
		},
	}
	for i := range count {
		repo := fmt.Sprintf("/invented/p%03d", i)
		cut.Waiting = append(
			cut.Waiting,
			grants.BoardWait{
				Request:        fmt.Sprintf("rq-%03d", i),
				RepositoryHost: "box",
				Repository:     repo,
				Project:        repo,
				Kind:           grants.KindCapture,
				Reason:         grants.WaitMemory,
				Since:          at.Add(-90 * time.Second),
				Command:        []string{"sh", "-c", script},
			},
		)
	}
	board := grants.FleetBoard{
		At:       at,
		First:    cut.Waiting[:5],
		Waiting:  waitingOf(grants.KindCapture, count),
		Machines: cut.Machines,
	}
	return judgeBroker{
		wardenFakeBroker:    &wardenFakeBroker{waiting: cut.Waiting, running: cut.Running},
		guidanceFleetBroker: guidanceFleetBroker{board: board},
		cut:                 cut,
	}
}

func judgeStarts(t *testing.T, broker judgeBroker, fixture *guidanceFixture) []StepStart {
	t.Helper()
	w, fakes := newWardenTest(t)
	w.cfg.Broker = broker
	memory := &rulingMemoryStore{
		wardenFakeStore: fakes.wardenStore,
		rulings:         []store.RunRuling{{Choice: "let_run", Reason: "progress"}, {Choice: "wait"}},
	}
	w.cfg.Store = memory
	if _, err := w.start(
		t.Context(),
		"box",
		wardenTestWake(grants.WakeGuidance, "priorities changed"),
		strings.Repeat("last ", 3000),
	); err != nil {
		t.Fatal(err)
	}
	if memory.rulingsGrant != "g-live" {
		t.Fatalf("queried grant %q", memory.rulingsGrant)
	}
	w.handExceptional(
		t.Context(),
		"box",
		w.read(t.Context(), "box"),
		exceptionalWakeOf("point", grants.WokenRun{Grant: "g-live", For: grants.WakeForFailure}),
	)
	handed := fakes.tasks.handed()
	if len(handed) != 1 || handed[0].Preview == nil || len(handed[0].Rulings) != 2 ||
		handed[0].Preview.Next.Grant != "g-live" {
		t.Fatalf("missing scoped handoff: %+v", handed)
	}
	for i, ruling := range memory.rulings {
		ruling.Grant = "g-live"
		ruling.At = broker.cut.At.Add(-time.Duration(i) * time.Minute)
		ruling.Who = "task ruling"
		if _, err := fixture.store.AddRunRuling(t.Context(), ruling); err != nil {
			t.Fatal(err)
		}
	}
	fw := NewFleetWarden(
		FleetWardenConfig{
			Broker:     broker,
			Steps:      fakes.steps,
			Store:      fixture.store,
			Owner:      fakes.owner,
			Home:       w.cfg.Home,
			Controller: wardenTestController,
			Getenv:     wardenTestGetenv(t),
			Now:        wardenTestTime,
			After:      unansweredNever,
		},
	)
	t.Cleanup(fw.Close)
	if _, err := fw.start(
		t.Context(),
		grants.FleetWake{At: wardenTestTime(), Why: "priorities changed " + strings.Repeat("reason ", 3000)},
		FleetOutcome{},
	); err != nil {
		t.Fatal(err)
	}
	starts := fakes.steps.stepStarts()
	if len(starts) != 2 {
		t.Fatalf("got %d starts", len(starts))
	}
	return starts
}

// judgeScriptBytes is the length of every queued script: the 24-byte flag prefix,
// the canary and 128 repetitions of the 13-byte suffix.
const judgeScriptBytes = 1716

// judgeLongBody returns the 72-line guidance body that JudgeBudgets gives every reader.
func judgeLongBody() string {
	return strings.Repeat("read the measured progress\n", 72)
}

// checkJudgeWorkload measures the queued fixture inputs and checks that each one
// stays oversized after the reduction, then logs the measured workload.
func checkJudgeWorkload(t *testing.T, broker judgeBroker, body string) {
	t.Helper()
	for i, wait := range broker.cut.Waiting {
		if len(wait.Command) != 3 {
			t.Fatalf("queued command %d has %d parts", i, len(wait.Command))
		}
		script := wait.Command[2]
		if len(script) != judgeScriptBytes || len(script) <= 240 || !strings.Contains(script, judgeCanary) {
			t.Fatalf("queued script %d is %d bytes, want oversized %d", i, len(script), judgeScriptBytes)
		}
	}
	t.Logf(
		"fleet fixture workload rows=%d script-bytes=%d guidance-body-bytes=%d",
		len(broker.cut.Waiting),
		len(broker.cut.Waiting[0].Command[2]),
		len(body),
	)
}

func judgeReads(steps *Steps, changed, body string) {
	steps.readSources = func(_ context.Context, _ hostexec.Host, dir string, _ time.Duration) (guidanceRead, error) {
		text := "Keep room for " + dir + ". " + judgeCanary + "\n" + body
		if dir == changed {
			text = "Revised priority\n" + text
		}
		return guidanceRead{
			GitDir: dir + "/.git",
			Text:   text,
			Blob:   "blob-" + strings.TrimPrefix(dir, "/invented/"),
		}, nil
	}
}

func checkJudgeBytes(t *testing.T, text string, maxBytes int, parts ...string) {
	t.Helper()
	if len(text) > maxBytes || strings.Contains(text, judgeCanary) || strings.Contains(text, "hidden-value") ||
		strings.Contains(text, "with spaces") ||
		strings.Contains(text, strings.Repeat(" ; make build", 20)) {
		t.Fatalf("unsafe or oversized output (%d bytes, limit %d)", len(text), maxBytes)
	}
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q from %d bytes", part, len(text))
		}
	}
}

func TestFleetR5_JudgeBudgets(t *testing.T) {
	for _, count := range []int{40, 400} {
		fixture := newGuidanceFixture(t)
		body := judgeLongBody()
		judgeReads(fixture.steps, "", body)
		broker := judgeFixture(count)
		checkJudgeWorkload(t, broker, body)
		for _, start := range judgeStarts(t, broker, fixture) {
			prompt := fixture.steps.withGuidance(t.Context(), "box", hostexec.NewLocal(), start).Prompt
			next := `warden_board {"request":"rq-005"}`
			checkJudgeBytes(
				t,
				prompt,
				33<<10,
				body,
				"2026-12-12",
				"The work should always go to warden: warden should rule whether something is in or out.",
				"2026-12-11",
				"Keeping prompts and context sizes small, with querying tools if the model wants to dig in further.",
				"estimate errors",
				"contention",
				"uncertainty",
				"fixed run maximum or threshold",
				"Snapshot cut-17",
				fmt.Sprintf("%d rows, %d omitted", count+1, count-5),
				next,
				fmt.Sprintf("Waiting (%d)", count),
				fmt.Sprintf("%d more waiting", count-5),
				"waited 1m30s; reason memory",
				"priorities changed",
				"Active task handoffs: 1; warden_board {\"grant\":\"g-live\"}",
				"active task handoff T2",
				"source=fixture-ssh",
				"total cores=16",
				"available RAM=8192",
				"memory=2.5",
				"gpu-A age 1h0m0s",
				"hourly=0.25",
				"unknown",
				"pending-7",
				"awaiting receipt",
				"actual peaks cores=4",
				"signed error cores=-1",
				"destination peak pressure",
				"d-prev",
				`warden_board {"request":"r-prev"} then part=dump with returned key`,
				`warden_board {"request":"r-live"} then part=argv with returned key`,
				"[redacted]",
				"From /invented/p000 on box:",
				"Keep room for /invented/p000",
				fmt.Sprintf("Guidance: %d sources, %d omitted", count, count-2),
				`warden_board {"request":"rq-002"} then part=guidance with returned key`,
				"blob-p002",
			)
			checkJudgeBytes(t, prompt, 33<<10, "let_run", `command_metrics {"grant":"g-live"}`, "(1 omitted)")
			if start.Role == wardenStepRole {
				checkJudgeBytes(t, prompt, 33<<10, "- admit:")
			}
			t.Logf(
				"%s: %d long scripts/projects, final prompt=%d bytes; waiting=%d omitted=%d, guidance omitted=%d; next %s; redacted argv r-live/dump r-prev, guidance rq-002 blob-p002; 2026-12-12 Warden + 2026-12-11 small context, measured peaks/error, holds, pressure, cost, pending; active T2 handoff g-live delivered with two rulings",
				start.Role,
				count,
				len(prompt),
				count,
				count-5,
				count-2,
				next,
			)
		}
		if broker.cut.Waiting[0].Command[2] == "" || !strings.Contains(broker.cut.Waiting[0].Command[2], judgeCanary) {
			t.Fatal("execution argv changed")
		}
	}
}

func TestFleetR5_GuidanceAndNotices(t *testing.T) {
	for _, count := range []int{40, 400} {
		broker := judgeFixture(count)
		checkJudgeWorkload(t, broker, "")
		wakes := &guidanceWakes{}
		fixture := newGuidanceWakeFixture(t, wakes)

		start := judgeStarts(t, broker, fixture)[1]
		changed := broker.cut.Waiting[count-1].Repository
		for _, revision := range []string{"", changed, changed} {
			// JudgeBudgets exercises long guidance. Here we need the omitted source
			// and its revision on every read, including the unchanged reread.
			judgeReads(fixture.steps, revision, "")
			prompt := fixture.steps.withGuidance(t.Context(), "box", hostexec.NewLocal(), start).Prompt
			if strings.Contains(prompt, changed) {
				t.Fatal("expected last project outside preview")
			}
		}
		start.Guidance.Wake = "owner guidance changed in " + changed + "/.git"
		changedPrompt := fixture.steps.withGuidance(t.Context(), "box", hostexec.NewLocal(), start).Prompt
		if strings.Contains(changedPrompt, "read the measured progress") {
			t.Fatal("guidance filler reached a reader that should carry no body")
		}
		checkJudgeBytes(t, changedPrompt, 33<<10, "From "+changed+" on box:", "Revised priority")
		got := wakes.got()
		if len(got) != 1 || got[0].repository != changed+"/.git" || got[0].host != "box" {
			t.Fatalf("guidance wakes %+v", got)
		}
		t.Logf(
			"%d: omitted %s changed: one matching box guidance wake, revised source promoted, identical reread silent",
			count,
			changed,
		)
		judgeNotices(t, broker, count)
	}
	checkFleetGuidanceWake(t)
}

func judgeNotices(t *testing.T, broker judgeBroker, count int) {
	t.Helper()
	w, fakes := newWardenTest(t)
	w.cfg.Broker = broker
	words := broker.cut.Waiting[0].Command[2]
	cause := strings.Repeat("pending ", 50) + judgeCanary
	shown := noticeCause(cause)
	if len(shown) > 128 || strings.Contains(shown, judgeCanary) || shown == noticeCause(cause+"other") {
		t.Fatal("cause leaked or collapsed")
	}
	fakes.steps.queue(wardenTellRow(cause, "first "+words))
	fakes.steps.queue(wardenTellRow(shown, "updated "+words))
	fakes.steps.queue(wardenReportRow(standingFault, "report "+words))
	fakes.steps.queue(wardenHomeRow(`{"status":"done","choice":"wait","reason":"resolved","cleared":true}`))
	for range 4 {
		wakeAndFinish(t, w)
	}
	told := fakes.owner.told()
	faults := fakes.wardenStore.recorded()
	if len(told) != 3 || !told[0].alerted || told[1].alerted || !told[2].cleared || !told[2].alerted ||
		len(faults) != 1 {
		t.Fatal("standing update, silent fault or clear failed")
	}
	checkJudgeBytes(t, told[1].text, 6144, "updated", "[redacted]")
	fleetBoard := fleetBoardText(broker.board)
	rec := wardenFault("fleet", store.StepRow{}, standingFault, words, fleetBoard)
	for role, pair := range map[string][2]string{"host": {told[0].text, faults[0].Identity.Description + faults[0].KeyLines}, "fleet": {wardenNoticeText(words, fleetBoard), rec.Identity.Description + rec.KeyLines}} {
		for _, text := range pair {
			checkJudgeBytes(
				t,
				text,
				6144,
				"[redacted]",
				fmt.Sprintf("Waiting (%d)", count),
				fmt.Sprintf("%d more waiting", count-5),
			)
		}
		t.Logf(
			"%s %d long scripts: notice=%d fault=%d bytes waiting=%d omitted=%d; redacted; standing first alert, update no alert, report silent, clear alerted once",
			role,
			count,
			len(pair[0]),
			len(pair[1]),
			count,
			count-5,
		)
	}
}

func checkFleetGuidanceWake(t *testing.T) {
	t.Helper()
	fleetWakes := make(chan grants.FleetWake, 4)
	// Close drains every broker callback before checking for spurious or duplicate deliveries.
	t.Cleanup(func() {
		if len(fleetWakes) != 0 {
			t.Errorf("%d unexpected fleet wakes", len(fleetWakes))
		}
	})
	rig := newStallWakeRig(t)
	for i := range 3 {
		rig.grantRun(t, fmt.Sprintf("holder-%d", i), "", []string{"test"})
	}
	req := grants.Request{
		Host:       stallWakeHost,
		Project:    "other",
		Repository: "/invented/p399",
		Kind:       grants.KindStepGate,
		Ref:        "queued",
		ClientPID:  os.Getpid(),
		Command:    []string{"test"},
		Pools:      []pools.Pool{stallWakePool()},
		Needs:      []grants.Need{{Pool: "gate", Count: 1}},
	}
	queued := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- rig.broker.Acquire(rig.ctx, req, func(ev grants.Event) error {
			if ev.Position > 0 {
				queued <- struct{}{}
			}
			return nil
		})
	}()
	t.Cleanup(func() {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("queued acquire: %v", err)
		}
	})
	<-queued
	rig.broker.OnFleetWake(func(wake grants.FleetWake) { fleetWakes <- wake })
	for _, dir := range []string{"/unrelated", req.Repository} {
		rig.broker.WakeOwnerGuidance(func(host, repo string) bool { return host == "box" && repo == dir }, dir)
	}
	wake := <-fleetWakes
	if wake.Why != req.Repository || len(wake.Reasons) != 1 ||
		wake.Reasons[0] != grants.FleetWakeReason(grants.WakeGuidance) {
		t.Fatalf("fleet wake %+v", wake)
	}
	for {
		host := <-rig.wakes
		if wakeHas(host, grants.WakeGuidance) {
			if host.Host != "box" || host.Why[0] != req.Repository {
				t.Fatalf("host wake %+v", host)
			}
			break
		}
	}
	t.Log("matching pending project reached fleet and host guidance wake paths, unrelated work silent")
}

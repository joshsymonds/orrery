package enginehost

import (
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// cmArgv returns the argv of the command the CommandMetrics tests read, a fresh slice each call. cmProject is the project
// it runs in and cmWorkspace the directory its runs ran in.
func cmArgv() []string {
	return []string{"go", "test", "./..."}
}

const (
	cmProject   = "orrery"
	cmWorkspace = "/work/orrery"
	// cmHost is the broker's own host, which the live grant's pool is defined on.
	cmHost = "ultraviolet"
)

// cmRig is the store and the broker the CommandMetrics tests read through, and the MachineReads over them.
type cmRig struct {
	store  *store.Store
	broker *grants.Broker
	reads  *MachineReads
}

// newCMRig returns a rig with an empty store and a broker over it. The broker closes when the test ends.
func newCMRig(t *testing.T) *cmRig {
	t.Helper()
	st := epicTestStore(t)
	broker := grants.NewBroker(grants.Config{Host: cmHost, Store: st, Logger: slog.New(slog.DiscardHandler)})
	t.Cleanup(broker.Close)
	return &cmRig{store: st, broker: broker, reads: &MachineReads{Broker: broker, Store: st}}
}

// record records run, which the test built with cmRun, as a process run.
func (r *cmRig) record(t *testing.T, run store.ProcessRun) {
	t.Helper()
	if _, err := r.store.RecordProcessRun(t.Context(), run); err != nil {
		t.Fatalf("RecordProcessRun: %v", err)
	}
}

// grant grants a run of cmArgv() in cmProject under cmWorkspace on the broker, and returns the grant's id. The grant is held
// until the test ends.
func (r *cmRig) grant(t *testing.T) string {
	t.Helper()
	ctx := t.Context()
	granted := make(chan string, 1)
	done := make(chan error, 1)
	def := pools.Pool{
		Name: "gate", Host: cmHost, Cap: 1, Members: []string{"m1"}, Status: []string{"true"}, StatusLimit: time.Minute,
		Wake: []string{"true"}, WakeLimit: time.Minute, Admit: []string{"true"}, AdmitLimit: time.Minute,
	}
	req := grants.Request{
		Project:   cmProject,
		Kind:      grants.KindStepGate,
		Command:   cmArgv(),
		Workspace: cmWorkspace,
		ClientPID: os.Getpid(),
		Pools:     []pools.Pool{def},
		Needs:     []grants.Need{{Pool: def.Name, Count: 1}},
	}
	go func() {
		done <- r.broker.Acquire(ctx, req, func(e grants.Event) error {
			if e.Grant != nil {
				granted <- e.Grant.ID
			}
			return nil
		})
	}()
	select {
	case id := <-granted:
		return id
	case err := <-done:
		t.Fatalf("Acquire returned %v before the grant was granted", err)
	}
	return ""
}

// cmRun returns run as a run of cmArgv() in cmProject under cmWorkspace. A test sets the rest of the run.
func cmRun(run store.ProcessRun) store.ProcessRun {
	run.Kind = store.ProcessRunStepGate
	run.Repository, run.Argv, run.Workspace = cmProject, cmArgv(), cmWorkspace
	return run
}

// cmMs returns the unix-millisecond time ms as a time.
func cmMs(ms int64) time.Time {
	return time.UnixMilli(ms)
}

// cmPtr returns a pointer to v.
func cmPtr[T any](v T) *T {
	return &v
}

// cmRunsEqual fails the test unless got holds want's runs, in order, each equal as a whole message.
func cmRunsEqual(t *testing.T, got []*v1.CommandRun, want []*v1.CommandRun) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("runs = %d, want %d: got %v", len(got), len(want), got)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Errorf("run %d = %v, want %v", i, got[i], want[i])
		}
	}
}

// TestCommandMetricsRunsNewestFirstWithEveryField checks that the runs of one command are answered newest first, each with
// every field it has, by the grant of a live run of the command and by its argv with its project. Runs of other commands and
// of another project stay out of the answer.
func TestCommandMetricsRunsNewestFirstWithEveryField(t *testing.T) {
	t.Parallel()
	r := newCMRig(t)
	// Recorded out of order, so that neither the recording nor the id gives the order.
	r.record(t, cmRun(store.ProcessRun{
		Host: "ultraviolet", Machine: "vermissian", MachineInstance: "i-0abc", Grant: "grant-new",
		Started: cmMs(1700000025000), Ended: cmMs(1700000030000), RunUsec: 4_000_000,
		Exit: cmPtr(0), Killed: cmPtr(false), Cost: &store.GateCost{CPUUsec: 2_000_000, PeakBytes: 4096},
		HeldUsec: cmPtr(int64(1_000_000)), GPU: cmPtr(0.5), PeakVRAMBytes: cmPtr(int64(2048)),
		LongestStallUsec: cmPtr(int64(300_000)), MachineLoadStart: cmPtr(30.5), MachineLoadEnd: cmPtr(40.25),
	}))
	r.record(t, cmRun(store.ProcessRun{
		Host: "ultraviolet", Grant: "grant-old", Started: cmMs(1700000005000), Ended: cmMs(1700000010000),
		RunUsec: 5_000_000, Exit: cmPtr(1), Killed: cmPtr(false),
	}))
	r.record(t, cmRun(store.ProcessRun{
		Host:    "ultraviolet",
		Grant:   "grant-mid",
		Started: cmMs(1700000015000),
		Ended:   cmMs(1700000020000),
		RunUsec: 2_000_000,
		Exit:    cmPtr(137),
		Killed:  cmPtr(true),
		Cost:    &store.GateCost{CPUUsec: 1_000_000, PeakBytes: 1024},
	}))
	other := cmRun(store.ProcessRun{Host: "ultraviolet", Started: cmMs(1700000035000), Ended: cmMs(1700000040000),
		RunUsec: 1, Exit: cmPtr(0)})
	other.Argv = []string{"go", "vet"}
	r.record(t, other)
	elsewhere := cmRun(store.ProcessRun{Host: "ultraviolet", Started: cmMs(1700000045000), Ended: cmMs(1700000050000),
		RunUsec: 1, Exit: cmPtr(0)})
	elsewhere.Repository = "elsewhere"
	r.record(t, elsewhere)

	want := []*v1.CommandRun{
		{
			StartedMs: 1700000025000, Kind: store.ProcessRunStepGate, Host: "ultraviolet", Machine: "vermissian",
			MachineInstance: "i-0abc", Grant: "grant-new", HowEnded: "passed", Exit: proto.Int32(0),
			Killed: proto.Bool(false), RunUsec: 4_000_000, CpuUsec: proto.Int64(2_000_000), Cores: proto.Float64(0.5),
			HeldUsec: proto.Int64(1_000_000), PeakBytes: proto.Int64(4096), Gpu: proto.Float64(0.5),
			PeakVramBytes: proto.Int64(2048), LongestStallUsec: proto.Int64(300_000),
			MachineLoadStart: proto.Float64(30.5), MachineLoadEnd: proto.Float64(40.25),
		},
		{
			StartedMs: 1700000015000, Kind: store.ProcessRunStepGate, Host: "ultraviolet", Grant: "grant-mid",
			HowEnded: "killed", Exit: proto.Int32(137), Killed: proto.Bool(true), RunUsec: 2_000_000,
			CpuUsec: proto.Int64(1_000_000), Cores: proto.Float64(0.5), PeakBytes: proto.Int64(1024),
		},
		{
			StartedMs: 1700000005000, Kind: store.ProcessRunStepGate, Host: "ultraviolet", Grant: "grant-old",
			HowEnded: "failed", Exit: proto.Int32(1), Killed: proto.Bool(false), RunUsec: 5_000_000,
		},
	}

	grant := r.grant(t)
	byGrant, err := r.reads.CommandMetrics(t.Context(), &v1.CommandMetricsRequest{Grant: grant})
	if err != nil {
		t.Fatalf("CommandMetrics by grant %s: %v", grant, err)
	}
	if byGrant.GetProject() != cmProject || !slices.Equal(byGrant.GetArgv(), cmArgv()) {
		t.Fatalf(
			"CommandMetrics by grant names %s %v, want %s %v",
			byGrant.GetProject(),
			byGrant.GetArgv(),
			cmProject,
			cmArgv(),
		)
	}
	cmRunsEqual(t, byGrant.GetRuns(), want)
	if len(byGrant.GetRulings()) != 0 {
		t.Errorf("rulings by a grant none made = %v, want none", byGrant.GetRulings())
	}

	byArgv, err := r.reads.CommandMetrics(t.Context(), &v1.CommandMetricsRequest{Argv: cmArgv(), Project: cmProject})
	if err != nil {
		t.Fatalf("CommandMetrics by argv: %v", err)
	}
	cmRunsEqual(t, byArgv.GetRuns(), want)
	if len(byArgv.GetRulings()) != 0 {
		t.Errorf("rulings by argv = %v, want none: an argv answers no rulings", byArgv.GetRulings())
	}
}

// TestCommandMetricsRunAStopCarriesTheRuling checks that a run a ruling stopped carries that ruling as its last ruling, that
// a run no ruling reached carries none, and that asked by the stopped run's grant, once it has ended, the answer carries the
// ruling.
func TestCommandMetricsRunAStopCarriesTheRuling(t *testing.T) {
	t.Parallel()
	r := newCMRig(t)
	r.record(t, cmRun(store.ProcessRun{
		Host: "ultraviolet", Grant: "grant-free", Started: cmMs(1700000020000), Ended: cmMs(1700000030000),
		RunUsec: 10_000_000, Exit: cmPtr(0), Killed: cmPtr(false),
	}))
	r.record(t, cmRun(store.ProcessRun{
		Host: "ultraviolet", Grant: "grant-stopped", Started: cmMs(1700000000000), Ended: cmMs(1700000010000),
		RunUsec: 10_000_000, Exit: cmPtr(137), Killed: cmPtr(true),
	}))
	ruling := store.RunRuling{
		Grant: "grant-stopped", Epic: "epic-a", Task: "T1", At: cmMs(1700000005000), Who: "warden", Woke: "stall",
		Choice: "stop", Reason: "stalled for ten minutes",
	}
	if _, err := r.store.AddRunRuling(t.Context(), ruling); err != nil {
		t.Fatalf("AddRunRuling: %v", err)
	}
	wantRuling := &v1.RunRulingRecord{
		AtMs: 1700000005000, Epic: "epic-a", Task: "T1", Who: "warden", Woke: "stall", Choice: "stop",
		Reason: "stalled for ten minutes",
	}
	want := []*v1.CommandRun{
		{
			StartedMs: 1700000020000, Kind: store.ProcessRunStepGate, Host: "ultraviolet", Grant: "grant-free",
			HowEnded: "passed", Exit: proto.Int32(0), Killed: proto.Bool(false), RunUsec: 10_000_000,
		},
		{
			StartedMs: 1700000000000, Kind: store.ProcessRunStepGate, Host: "ultraviolet", Grant: "grant-stopped",
			HowEnded: "killed", Exit: proto.Int32(137), Killed: proto.Bool(true), RunUsec: 10_000_000,
			LastRuling: wantRuling,
		},
	}

	byArgv, err := r.reads.CommandMetrics(t.Context(), &v1.CommandMetricsRequest{Argv: cmArgv(), Project: cmProject})
	if err != nil {
		t.Fatalf("CommandMetrics by argv: %v", err)
	}
	cmRunsEqual(t, byArgv.GetRuns(), want)

	byGrant, err := r.reads.CommandMetrics(t.Context(), &v1.CommandMetricsRequest{Grant: "grant-stopped"})
	if err != nil {
		t.Fatalf("CommandMetrics by the stopped grant: %v", err)
	}
	cmRunsEqual(t, byGrant.GetRuns(), want)
	if len(byGrant.GetRulings()) != 1 || !proto.Equal(byGrant.GetRulings()[0], wantRuling) {
		t.Errorf("rulings by the stopped grant = %v, want the one stop %v", byGrant.GetRulings(), wantRuling)
	}
}

// TestCommandMetricsSevenRulingsAllAnswered checks that a grant ruled seven times is answered with all seven rulings, newest
// first, where a ruling's prompt shows five.
func TestCommandMetricsSevenRulingsAllAnswered(t *testing.T) {
	t.Parallel()
	r := newCMRig(t)
	r.record(t, cmRun(store.ProcessRun{
		Host: "ultraviolet", Grant: "grant-seven", Started: cmMs(1700000000000), Ended: cmMs(1700000001000),
		RunUsec: 1_000_000, Exit: cmPtr(0), Killed: cmPtr(false),
	}))
	var want []*v1.RunRulingRecord
	for i := range 7 {
		at := cmMs(1700000100000 + int64(i)*1000)
		choice := fmt.Sprintf("choice-%d", i+1)
		if _, err := r.store.AddRunRuling(t.Context(), store.RunRuling{
			Grant: "grant-seven", Epic: "epic-a", At: at, Who: "warden", Choice: choice,
		}); err != nil {
			t.Fatalf("AddRunRuling %d: %v", i+1, err)
		}
	}
	for i := 6; i >= 0; i-- {
		want = append(want, &v1.RunRulingRecord{
			AtMs: 1700000100000 + int64(i)*1000, Epic: "epic-a", Who: "warden", Choice: fmt.Sprintf("choice-%d", i+1),
		})
	}

	got, err := r.reads.CommandMetrics(t.Context(), &v1.CommandMetricsRequest{Grant: "grant-seven"})
	if err != nil {
		t.Fatalf("CommandMetrics by grant: %v", err)
	}
	if len(got.GetRulings()) != len(want) {
		t.Fatalf("rulings = %d, want all %d: %v", len(got.GetRulings()), len(want), got.GetRulings())
	}
	for i := range want {
		if !proto.Equal(got.GetRulings()[i], want[i]) {
			t.Errorf("ruling %d = %v, want %v", i, got.GetRulings()[i], want[i])
		}
	}
	read := r.reads.SignalAccess(r.store).Metrics
	query := &v1.CommandMetricsRequest{Grant: "grant-seven", Part: "ruling", Page: &v1.SignalPage{Limit: 4}}
	var paged []*v1.RunRulingRecord
	for {
		page, readErr := read(t.Context(), SignalScope{Session: "reader", Project: cmProject}, query)
		if readErr != nil || page.GetPage().GetTotal() != 7 || len(page.GetRulings()) > 4 {
			t.Fatalf("ruling page: %v", readErr)
		}
		paged = append(paged, page.Rulings...)
		if page.Page.NextCursor == "" {
			break
		}
		query.Page.Snapshot = page.Page.Snapshot
		query.Page.Cursor = page.Page.NextCursor
	}
	if !slices.EqualFunc(paged, want, func(a, b *v1.RunRulingRecord) bool { return proto.Equal(a, b) }) {
		t.Fatal("ruling continuation lost history")
	}

}

// TestCommandMetricsCountBoundedAt100 checks that a count above 100 lists 100 runs, newest first, and that a request with no
// count lists the 20 newest.
func TestCommandMetricsCountBoundedAt100(t *testing.T) {
	t.Parallel()
	r := newCMRig(t)
	const runs = 105
	for i := range runs {
		start := 1700000000000 + int64(i)*1000
		r.record(t, cmRun(store.ProcessRun{
			Host: "ultraviolet", Started: cmMs(start), Ended: cmMs(start + 500), RunUsec: 500_000,
			Exit: cmPtr(0), Killed: cmPtr(false),
		}))
	}
	newest := int64(1700000000000 + (runs-1)*1000)

	bounded, err := r.reads.CommandMetrics(
		t.Context(),
		&v1.CommandMetricsRequest{Argv: cmArgv(), Project: cmProject, Count: 150},
	)
	if err != nil {
		t.Fatalf("CommandMetrics with count 150: %v", err)
	}
	if len(bounded.GetRuns()) != 100 {
		t.Fatalf("runs with count 150 = %d, want 100", len(bounded.GetRuns()))
	}
	if got := bounded.GetRuns()[0].GetStartedMs(); got != newest {
		t.Errorf("first run started %d, want the newest %d", got, newest)
	}

	defaulted, err := r.reads.CommandMetrics(t.Context(), &v1.CommandMetricsRequest{Argv: cmArgv(), Project: cmProject})
	if err != nil {
		t.Fatalf("CommandMetrics with no count: %v", err)
	}
	if len(defaulted.GetRuns()) != 20 {
		t.Fatalf("runs with no count = %d, want 20", len(defaulted.GetRuns()))
	}
	read := r.reads.SignalAccess(r.store).Metrics
	scope := SignalScope{Session: "reader", Project: cmProject}
	query := &v1.CommandMetricsRequest{Argv: cmArgv(), Project: cmProject, Count: 150}
	first, err := read(t.Context(), scope, query)
	if err != nil || len(first.GetRuns()) != 100 || first.GetPage().GetTotal() != 105 || first.Page.NextCursor == "" {
		t.Fatalf("first command page: %v", err)
	}
	query.Page = &v1.SignalPage{Snapshot: first.Page.Snapshot, Cursor: first.Page.NextCursor}
	last, err := read(t.Context(), scope, query)
	if err != nil || len(last.GetRuns()) != 5 || last.Runs[4].StartedMs != 1700000000000 || last.Page.NextCursor != "" {
		t.Fatalf("last command page: %v", err)
	}

}

// TestCommandMetricsUnknownGrantRefused checks that a grant neither the broker nor the store knows is refused as not found,
// and that the refusal says the tool also takes an argv and a project.
func TestCommandMetricsUnknownGrantRefused(t *testing.T) {
	t.Parallel()
	r := newCMRig(t)
	_, err := r.reads.CommandMetrics(t.Context(), &v1.CommandMetricsRequest{Grant: "grant-nobody"})
	if got := connect.CodeOf(err); got != connect.CodeNotFound {
		t.Fatalf("CommandMetrics of an unknown grant: code %v (%v), want %v", got, err, connect.CodeNotFound)
	}
	for _, word := range []string{"argv", "project"} {
		if !strings.Contains(err.Error(), word) {
			t.Errorf("refusal %q does not name %s, which the tool also takes", err, word)
		}
	}
}

// TestCommandMetricsNeedsGrantOrArgvWithProject checks that a request naming neither a grant nor an argv with its project is
// refused as an invalid argument.
func TestCommandMetricsNeedsGrantOrArgvWithProject(t *testing.T) {
	t.Parallel()
	r := newCMRig(t)
	for name, req := range map[string]*v1.CommandMetricsRequest{
		"neither":              {},
		"argv without project": {Argv: cmArgv()},
		"project without argv": {Project: cmProject},
	} {
		_, err := r.reads.CommandMetrics(t.Context(), req)
		if got := connect.CodeOf(err); got != connect.CodeInvalidArgument {
			t.Errorf("%s: code %v (%v), want %v", name, got, err, connect.CodeInvalidArgument)
		}
	}
}

// TestCommandMetricsHowEndedOf checks how a run's ending is named: running until it has ended, then killed, passed or
// failed by its exit, and empty when it recorded none of those.
func TestCommandMetricsHowEndedOf(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		run  store.ProcessRun
		want string
	}{
		"running":        {store.ProcessRun{Started: cmMs(1700000000000)}, "running"},
		"killed":         {store.ProcessRun{Ended: cmMs(1700000001000), Killed: cmPtr(true), Exit: cmPtr(137)}, "killed"},
		"passed":         {store.ProcessRun{Ended: cmMs(1700000001000), Killed: cmPtr(false), Exit: cmPtr(0)}, "passed"},
		"failed":         {store.ProcessRun{Ended: cmMs(1700000001000), Killed: cmPtr(false), Exit: cmPtr(2)}, "failed"},
		"ended unexited": {store.ProcessRun{Ended: cmMs(1700000001000)}, ""},
	} {
		if got := howEndedOf(c.run); got != c.want {
			t.Errorf("%s: howEndedOf = %q, want %q", name, got, c.want)
		}
	}
}

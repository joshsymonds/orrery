package enginehost

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// historyNow is the time the history tests read at. It is a fixed instant, so no test reads a real clock.
func historyNow() time.Time {
	return time.Unix(1_700_000_000, 0)
}

// historyHost is the heard host the history tests read, and historyInstance an instance of the class historyClass.
const (
	historyHost     = "synthetic-host-hist"
	historyInstance = "synthetic-instance-hist"
	historyClass    = "synthetic-class"
)

// historyBroker is a MachineReadBroker whose board holds the machines it is given.
type historyBroker struct {
	machines []grants.FleetBoardMachine
}

// FleetBoard returns the board of the machines the broker was given.
func (b historyBroker) FleetBoard() grants.FleetBoard {
	return grants.FleetBoard{Machines: b.machines}
}

// GrantedRuns returns no runs: machine_history does not read them.
func (historyBroker) GrantedRuns() []grants.GrantedRun { return nil }

// GrantedRun finds no grant: machine_history does not read it.
func (historyBroker) GrantedRun(string) (grants.BoardRun, bool) { return grants.BoardRun{}, false }

// historyReads returns the MachineReads the history tests read through: a board of the heard host and the instance, the
// store st, and historyNow as the time.
func historyReads(st *store.Store) *MachineReads {
	return &MachineReads{
		Broker: historyBroker{machines: []grants.FleetBoardMachine{
			{Name: historyHost},
			{Name: historyInstance, Class: historyClass},
		}},
		Store: st,
		Now:   historyNow,
	}
}

// saveHistoryReadings saves one health message of host, sent and received at at, whose readings are readings.
func saveHistoryReadings(t *testing.T, st *store.Store, host string, at time.Time, readings *fleetv1.HostReadings) {
	t.Helper()
	health, err := proto.Marshal(&fleetv1.Health{Readings: readings})
	if err != nil {
		t.Fatalf("marshal health: %v", err)
	}
	if err := st.SaveHostHealth(t.Context(), host, at, at, health); err != nil {
		t.Fatalf("SaveHostHealth of %s at %s: %v", host, at, err)
	}
}

// TestMachineHistoryFoldsAnHour checks that a history over an invented hour of a heard host answers one row for each
// minute of it, with the low, mean and high of its busy CPUs and memory in use, and the gate slice's CPU in cores. Each
// minute holds three readings: busy CPUs of 1, 2 and 3, memory in use of 1000, 2000 and 3000 bytes, and a gate slice
// that uses two cores throughout.
func TestMachineHistoryFoldsAnHour(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	const memTotal = 10_000
	start := historyNow().Add(-time.Hour)
	for minute := range 60 {
		for k := 1; k <= 3; k++ {
			at := start.Add(time.Duration(minute)*time.Minute + time.Duration(k)*10*time.Second)
			elapsed := int64(at.Sub(start) / time.Second)
			saveHistoryReadings(t, st, historyHost, at, &fleetv1.HostReadings{
				BusyCpus: float64(k), MemTotal: memTotal, MemAvailable: memTotal - uint64(k)*1000,
				GateSliceCpuUsec: uint64(elapsed) * 2_000_000,
			})
		}
	}

	res, err := historyReads(st).MachineHistory(t.Context(), &v1.MachineHistoryRequest{Machine: historyHost})
	if err != nil {
		t.Fatalf("MachineHistory of an hour: %v", err)
	}
	if got := len(res.GetRows()); got != 60 {
		t.Fatalf("rows = %d, want 60, one per minute", got)
	}
	if got := res.GetBucketSeconds(); got != 60 {
		t.Errorf("bucket seconds = %d, want 60", got)
	}
	for i, row := range res.GetRows() {
		minuteStart := start.Add(time.Duration(i) * time.Minute)
		if row.GetFromMs() != minuteStart.UnixMilli() || row.GetToMs() != minuteStart.Add(time.Minute).UnixMilli() {
			t.Fatalf("row %d spans %d to %d, want minute %s", i, row.GetFromMs(), row.GetToMs(), minuteStart)
		}
		if row.GetSamples() != 3 {
			t.Errorf("row %d samples = %d, want 3", i, row.GetSamples())
		}
		assertSpread(t, i, "busy CPUs", row.GetBusyCpus(), 1, 2, 3)
		assertSpread(t, i, "memory in use", row.GetMemUsedBytes(), 1000, 2000, 3000)
		assertSpread(t, i, "gate slice CPU", row.GetGateCpuCores(), 2, 2, 2)
	}
	if res.GetNote() != "" {
		t.Errorf("note = %q, want none for a window with readings throughout", res.GetNote())
	}
}

// assertSpread checks that s has the low, mean and high given for row i's named value.
func assertSpread(t *testing.T, i int, name string, s *v1.Spread, low, mean, high float64) {
	t.Helper()
	if s.GetLow() != low || s.GetMean() != mean || s.GetHigh() != high {
		t.Errorf("row %d %s = low %v mean %v high %v, want low %v mean %v high %v",
			i, name, s.GetLow(), s.GetMean(), s.GetHigh(), low, mean, high)
	}
}

// TestMachineHistoryWideWindowAtMost60Rows checks that a history over the store's kept fourteen days answers no more
// than 60 rows, however many readings the window holds. It holds a reading every two hours, which fills every one of
// its 60 buckets.
func TestMachineHistoryWideWindowAtMost60Rows(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	const keptMinutes = 14 * 24 * 60
	start := historyNow().Add(-keptMinutes * time.Minute)
	for n := range 168 {
		at := start.Add(time.Duration(n) * 2 * time.Hour)
		elapsed := int64(at.Sub(start) / time.Second)
		saveHistoryReadings(t, st, historyHost, at, &fleetv1.HostReadings{
			BusyCpus: 1, MemTotal: 10_000, MemAvailable: 5_000, GateSliceCpuUsec: uint64(elapsed) * 1_000_000,
		})
	}

	res, err := historyReads(st).MachineHistory(t.Context(), &v1.MachineHistoryRequest{
		Machine: historyHost, Minutes: keptMinutes,
	})
	if err != nil {
		t.Fatalf("MachineHistory of fourteen days: %v", err)
	}
	if got := len(res.GetRows()); got != 60 {
		t.Errorf("rows = %d, want 60: the window folds into at most 60 buckets", got)
	}
}

// TestMachineHistoryInstanceAnswersItsRuns checks that a history of a class's instance answers no rows, and the runs
// that loaded it in the window with the machine's load at each one's start and end, and a note that those are all there
// is.
func TestMachineHistoryInstanceAnswersItsRuns(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	started := historyNow().Add(-30 * time.Minute)
	start, end := 40.0, 55.0
	if _, err := st.RecordProcessRun(t.Context(), store.ProcessRun{
		Kind: store.ProcessRunStepGate, Repository: "synthetic-repo", Host: "synthetic-host",
		MachineInstance: historyInstance, Grant: "grant-hist", Argv: []string{"go", "test", "./..."},
		Started: started, Ended: started.Add(time.Minute), MachineLoadStart: &start, MachineLoadEnd: &end,
	}); err != nil {
		t.Fatalf("RecordProcessRun: %v", err)
	}

	res, err := historyReads(st).MachineHistory(t.Context(), &v1.MachineHistoryRequest{
		Machine: historyInstance, Minutes: 60,
	})
	if err != nil {
		t.Fatalf("MachineHistory of an instance: %v", err)
	}
	if got := len(res.GetRows()); got != 0 {
		t.Errorf("rows of an instance = %d, want none", got)
	}
	if got := len(res.GetRunLoads()); got != 1 {
		t.Fatalf("run loads = %d, want 1", got)
	}
	load := res.GetRunLoads()[0]
	if load.GetGrant() != "grant-hist" || !slices.Equal(load.GetArgv(), []string{"go", "test", "./..."}) ||
		load.GetStartedMs() != started.UnixMilli() || load.GetEndedMs() != started.Add(time.Minute).UnixMilli() {
		t.Errorf("run load = %+v, want grant-hist, its argv, and the run's start and end", load)
	}
	if load.LoadStart == nil || *load.LoadStart != start || load.LoadEnd == nil || *load.LoadEnd != end {
		t.Errorf("run load loads = %v and %v, want %v and %v", load.LoadStart, load.LoadEnd, start, end)
	}
	if !strings.Contains(res.GetNote(), "no node runs on it") {
		t.Errorf(
			"note = %q, want it to say no node runs on the instance, so its run loads are all there is",
			res.GetNote(),
		)
	}
	reads := historyReads(st)
	obs, sample := sshObservation(historyInstance, historyNow())
	reads.Observations = func(context.Context, string) (fleet.Observation, *fleetv1.FleetSample, error) {
		return obs, sample, nil
	}
	res, err = reads.MachineHistory(
		t.Context(),
		&v1.MachineHistoryRequest{Machine: historyInstance, Signals: []string{"io.full_avg10"}},
	)
	if err != nil || len(res.GetRows()) != 1 || len(res.RunLoads) != 1 || res.Note != "" {
		t.Fatalf("authenticated history: %v", err)
	}
	selected := res.Rows[0].SamplesDetail[0]
	if selected.GetIo().GetFullAvg10() != 13 || selected.BusyCores != nil || sample.BusyCores == nil {
		t.Fatal("wrong history projection or changed sample")
	}

}

// TestMachineHistoryRefusesKeptDays checks that a window that starts before the days the store keeps is refused, and
// the refusal names the 14 days of host health the store keeps.
func TestMachineHistoryRefusesKeptDays(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	beforeKept := historyNow().Add(-15 * 24 * time.Hour)
	for _, tc := range []struct {
		name string
		req  *v1.MachineHistoryRequest
	}{
		{name: "minutes past the kept days", req: &v1.MachineHistoryRequest{Machine: historyHost, Minutes: 15 * 24 * 60}},
		{name: "from before the kept days", req: &v1.MachineHistoryRequest{
			Machine: historyHost, FromMs: beforeKept.UnixMilli(),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := historyReads(st).MachineHistory(t.Context(), tc.req)
			if err == nil {
				t.Fatal("MachineHistory succeeded for a window before the kept days, want a refusal")
			}
			if got := connect.CodeOf(err); got != connect.CodeInvalidArgument {
				t.Errorf("code = %v (%v), want %v", got, err, connect.CodeInvalidArgument)
			}
			if !strings.Contains(err.Error(), "14 days") {
				t.Errorf("refusal %q does not name the 14 days of host health the store keeps", err)
			}
		})
	}
}

// TestMachineHistoryRefusesBadWindows checks that a request giving minutes with from or to, and a window that ends
// before it starts, are refused as an invalid argument.
func TestMachineHistoryRefusesBadWindows(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	for _, tc := range []struct {
		name string
		req  *v1.MachineHistoryRequest
	}{
		{name: "minutes with from", req: &v1.MachineHistoryRequest{
			Machine: historyHost, Minutes: 10, FromMs: historyNow().Add(-time.Hour).UnixMilli(),
		}},
		{name: "minutes with to", req: &v1.MachineHistoryRequest{
			Machine: historyHost, Minutes: 10, ToMs: historyNow().UnixMilli(),
		}},
		{name: "to before from", req: &v1.MachineHistoryRequest{
			Machine: historyHost, FromMs: historyNow().UnixMilli(), ToMs: historyNow().Add(-time.Minute).UnixMilli(),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := historyReads(st).MachineHistory(t.Context(), tc.req)
			if got := connect.CodeOf(err); got != connect.CodeInvalidArgument {
				t.Errorf("code = %v (%v), want %v", got, err, connect.CodeInvalidArgument)
			}
		})
	}
}

// TestMachineHistoryRefusesUnknownMachine checks that a machine the fleet's board does not hold is refused, and the
// refusal names the machines it holds.
func TestMachineHistoryRefusesUnknownMachine(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	_, err := historyReads(st).MachineHistory(t.Context(), &v1.MachineHistoryRequest{Machine: "synthetic-machine-none"})
	if err == nil {
		t.Fatal("MachineHistory succeeded for an unknown machine, want a refusal")
	}
	if got := connect.CodeOf(err); got != connect.CodeInvalidArgument {
		t.Errorf("code = %v (%v), want %v", got, err, connect.CodeInvalidArgument)
	}
	for _, name := range []string{historyHost, historyInstance} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("refusal %q does not name the machine %s", err, name)
		}
	}
}

// Compile-time check that the history tests' broker is a MachineReadBroker and its reads are a MachineReader.
var (
	_ MachineReadBroker = historyBroker{}
	_ MachineReader     = (*MachineReads)(nil)
)

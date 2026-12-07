package runcost

import (
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// passed is a passing test of a run.
func passed(pkg, name string, duration time.Duration) store.ProcessRunTest {
	return store.ProcessRunTest{Package: pkg, Name: name, Duration: duration, Outcome: store.TestPassed}
}

// runOf is a run with the id, the duration it took and the tests it ran, on engine-1 with argv just check.
func runOf(id int64, duration time.Duration, tests ...store.ProcessRunTest) store.RecordedRun {
	return store.RecordedRun{
		Run: store.ProcessRun{
			ID: id, Epic: "epic", Revision: "rev", Host: "engine-1", Argv: []string{"just", "check"},
			RunUsec: duration.Microseconds(),
		},
		Tests: tests,
	}
}

// historyOf returns one history run per duration, newest first, each a one-second gate run that passed the test in
// that duration and reported a host load of 30.
func historyOf(pkg, name string, durations ...time.Duration) []store.RecordedRun {
	runs := make([]store.RecordedRun, 0, len(durations))
	for i, duration := range durations {
		run := runOf(int64(100-i), time.Second, passed(pkg, name, duration))
		run.Run.HostLoadStart = floatPtr(30)
		runs = append(runs, run)
	}
	return runs
}

// floatPtr is a pointer to a load.
func floatPtr(load float64) *float64 {
	return &load
}

func TestRunCostSlowdownsListsOverDeviationAndFloor(t *testing.T) {
	const pkg = "github.com/joshsymonds/orrery/internal/compile"
	candidate := runOf(1, time.Second, passed(pkg, "TestCompile", 16*time.Second))
	candidate.Run.MachineLoadStart = floatPtr(55)
	candidate.Run.HostLoadStart = floatPtr(20)
	base := runOf(9, time.Second, passed(pkg, "TestCompile", 9*time.Second))
	history := historyOf(pkg, "TestCompile",
		8*time.Second, 8*time.Second, 10*time.Second, 12*time.Second, 12*time.Second)
	gate := Gate{Name: "lint", Run: candidate, History: history, Base: &base}
	tasks := []Task{
		{Seq: 4, Files: []string{"internal/compile/compile.go"}},
		{Seq: 5, Files: []string{"internal/other/x.go"}},
	}

	got := List([]Gate{gate}, tasks, DefaultFloors)
	if len(got) != 1 {
		t.Fatalf("List listed %d entries, want only the test: %+v", len(got), got)
	}
	want := Slowdown{
		Gate:      "lint",
		Argv:      []string{"just", "check"},
		Package:   pkg,
		Test:      "TestCompile",
		Machine:   "engine-1",
		Candidate: Sample{Run: 1, Epic: "epic", Revision: "rev", Duration: 16 * time.Second, Load: floatPtr(55)},
		History: []Sample{
			{Run: 100, Epic: "epic", Revision: "rev", Duration: 8 * time.Second, Load: floatPtr(30)},
			{Run: 99, Epic: "epic", Revision: "rev", Duration: 8 * time.Second, Load: floatPtr(30)},
			{Run: 98, Epic: "epic", Revision: "rev", Duration: 10 * time.Second, Load: floatPtr(30)},
			{Run: 97, Epic: "epic", Revision: "rev", Duration: 12 * time.Second, Load: floatPtr(30)},
			{Run: 96, Epic: "epic", Revision: "rev", Duration: 12 * time.Second, Load: floatPtr(30)},
		},
		Mean:      10 * time.Second,
		Deviation: 2 * time.Second,
		Added:     6 * time.Second,
		GateAdded: 0,
		Base:      &Sample{Run: 9, Epic: "epic", Revision: "rev", Duration: 9 * time.Second},
		Tasks:     []int64{4},
	}
	if !reflect.DeepEqual(got[0], want) {
		t.Errorf("entry = %+v\nwant %+v", got[0], want)
	}
}

func TestRunCostSlowdownsLeavesOutUnderTheFloor(t *testing.T) {
	const pkg = "github.com/joshsymonds/orrery/internal/compile"
	history := historyOf(pkg, "TestCompile",
		8*time.Second, 8*time.Second, 10*time.Second, 12*time.Second, 12*time.Second)
	gate := Gate{
		Name:    "lint",
		Run:     runOf(1, time.Second, passed(pkg, "TestCompile", 14*time.Second)),
		History: history,
	}

	// Added is 4 seconds: over the 2-second deviation, but not over the 5-second test floor.
	if got := List([]Gate{gate}, nil, DefaultFloors); len(got) != 0 {
		t.Errorf("List listed %+v, want nothing under the floor", got)
	}
}

func TestRunCostSlowdownsLeavesOutInsideTheDeviation(t *testing.T) {
	const pkg = "github.com/joshsymonds/orrery/internal/compile"
	history := historyOf(pkg, "TestCompile",
		2*time.Second, 2*time.Second, 10*time.Second, 18*time.Second, 18*time.Second)
	gate := Gate{
		Name:    "lint",
		Run:     runOf(1, time.Second, passed(pkg, "TestCompile", 17*time.Second)),
		History: history,
	}

	// Added is 7 seconds: over the 5-second floor, but inside the 8-second deviation.
	if got := List([]Gate{gate}, nil, DefaultFloors); len(got) != 0 {
		t.Errorf("List listed %+v, want nothing inside the deviation", got)
	}
}

func TestRunCostSlowdownsListsANewTestOverTheFloorAsNew(t *testing.T) {
	const pkg = "github.com/joshsymonds/orrery/internal/compile"
	// Three of the five history runs hold TestNew, so it has fewer than MinHistory samples.
	history := append(historyOf(pkg, "TestNew", 3*time.Second, 4*time.Second, 4*time.Second),
		runOf(90, time.Second), runOf(91, time.Second))
	gate := Gate{
		Name:    "lint",
		Run:     runOf(1, time.Second, passed(pkg, "TestNew", 20*time.Second)),
		History: history,
	}

	got := List([]Gate{gate}, nil, DefaultFloors)
	if len(got) != 1 {
		t.Fatalf("List listed %d entries, want the new test: %+v", len(got), got)
	}
	if !got[0].New || got[0].Test != "TestNew" || got[0].Added != 20*time.Second {
		t.Errorf(
			"entry = New %t, test %q, added %v; want a new TestNew adding 20s",
			got[0].New,
			got[0].Test,
			got[0].Added,
		)
	}
	if len(got[0].History) != 3 {
		t.Errorf("history has %d samples, want the 3 runs that hold the test", len(got[0].History))
	}
}

func TestRunCostSlowdownsLeavesOutANewTestUnderTheFloor(t *testing.T) {
	const pkg = "github.com/joshsymonds/orrery/internal/compile"
	gate := Gate{
		Name:    "lint",
		Run:     runOf(1, time.Second, passed(pkg, "TestNew", 4*time.Second)),
		History: historyOf(pkg, "TestNew", 3*time.Second, 4*time.Second, 4*time.Second),
	}

	// The new test's 4 seconds is under the 5-second test floor.
	if got := List([]Gate{gate}, nil, DefaultFloors); len(got) != 0 {
		t.Errorf("List listed %+v, want nothing for a new test under the floor", got)
	}
}

func TestRunCostSlowdownsOrdersBySecondsAdded(t *testing.T) {
	type key struct {
		gate, pkg, test string
		added           time.Duration
	}
	const (
		pkgA = "example.com/m/a"
		pkgB = "example.com/m/b"
		pkgC = "example.com/m/c"
		pkgD = "example.com/m/d"
	)
	gates := []Gate{
		// TestBig takes 60 seconds against a mean of 50: 10 seconds added, though its duration is the largest.
		{
			Name: "build",
			Run:  runOf(1, time.Second, passed(pkgD, "TestBig", 60*time.Second)),
			History: historyOf(
				pkgD,
				"TestBig",
				50*time.Second,
				50*time.Second,
				50*time.Second,
				50*time.Second,
				50*time.Second,
			),
		},
		{
			Name: "lint",
			Run: runOf(2, 200*time.Second,
				passed(pkgA, "TestZ", 30*time.Second), passed(pkgA, "TestY", 30*time.Second),
				passed(pkgB, "TestA", 30*time.Second)),
		},
		{Name: "check", Run: runOf(3, 200*time.Second, passed(pkgC, "TestM", 45*time.Second))},
	}

	got := List(gates, nil, DefaultFloors)
	keys := make([]key, 0, len(got))
	for _, entry := range got {
		keys = append(keys, key{entry.Gate, entry.Package, entry.Test, entry.Added})
	}
	// Largest Added first. Ties go by gate, then package, then test name: check before lint; within lint the 30-second
	// tests by package, then by name.
	want := []key{
		{"check", "", "", 200 * time.Second},
		{"lint", "", "", 200 * time.Second},
		{"check", pkgC, "TestM", 45 * time.Second},
		{"lint", pkgA, "TestY", 30 * time.Second},
		{"lint", pkgA, "TestZ", 30 * time.Second},
		{"lint", pkgB, "TestA", 30 * time.Second},
		{"build", pkgD, "TestBig", 10 * time.Second},
	}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("order = %+v\nwant %+v", keys, want)
	}
}

func TestRunCostSlowdownsGateEntryCarriesTotalAndTasks(t *testing.T) {
	const pkg = "github.com/joshsymonds/orrery/internal/store"
	gate := Gate{
		Name: "lint",
		Run:  runOf(1, 200*time.Second, passed(pkg, "TestStoreRead", 10*time.Second)),
		History: []store.RecordedRun{
			runOf(10, 100*time.Second), runOf(11, 100*time.Second), runOf(12, 100*time.Second),
			runOf(13, 100*time.Second), runOf(14, 100*time.Second),
		},
	}
	tasks := []Task{
		{Seq: 7, Files: []string{"internal/store/a.go"}},
		{Seq: 8, Files: []string{"internal/enginehost/b.go"}},
		{Seq: 9, Files: []string{"docs/x.md", "internal/store/c.go"}},
	}

	got := List([]Gate{gate}, tasks, DefaultFloors)
	if len(got) != 2 {
		t.Fatalf("List listed %d entries, want the gate and its test: %+v", len(got), got)
	}
	// The gate's own entry lists every task and the test's entry only those with files in its package.
	if got[0].Test != "" || got[0].Package != "" {
		t.Fatalf("first entry is %q %q, want the gate's own entry", got[0].Package, got[0].Test)
	}
	if !reflect.DeepEqual(got[0].Tasks, []int64{7, 8, 9}) {
		t.Errorf("gate tasks = %v, want every task 7, 8, 9", got[0].Tasks)
	}
	if got[0].GateAdded != 100*time.Second {
		t.Errorf("gate GateAdded = %v, want 100s: 200s less the 100s history mean", got[0].GateAdded)
	}
	if !reflect.DeepEqual(got[1].Tasks, []int64{7, 9}) {
		t.Errorf("test tasks = %v, want the tasks with files in %s: 7 and 9", got[1].Tasks, pkg)
	}
	if got[1].GateAdded != 100*time.Second {
		t.Errorf("test GateAdded = %v, want the gate's 100s", got[1].GateAdded)
	}
}

func TestRunCostSlowdownsEncodeDecodeRoundTrip(t *testing.T) {
	const pkg = "github.com/joshsymonds/orrery/internal/compile"
	list := []Slowdown{
		{
			Gate:      "lint",
			Argv:      []string{"just", "check"},
			Package:   pkg,
			Test:      "TestCompile",
			Machine:   "engine-1",
			Candidate: Sample{Run: 1, Epic: "epic", Revision: "rev", Duration: 16 * time.Second, Load: floatPtr(55)},
			History:   []Sample{{Run: 2, Duration: 8 * time.Second}},
			Mean:      10 * time.Second,
			Deviation: 2 * time.Second,
			Added:     6 * time.Second,
			GateAdded: 0,
			Base:      &Sample{Run: 9, Duration: 9 * time.Second},
			Tasks:     []int64{4},
		},
		{
			Gate:      "check",
			Argv:      []string{"go", "test"},
			Machine:   "vermissian",
			Candidate: Sample{Run: 3, Duration: 200 * time.Second, Load: floatPtr(12.5)},
			Added:     200 * time.Second,
			New:       true,
			GateAdded: 200 * time.Second,
			Tasks:     []int64{1, 2},
		},
	}

	encoded, err := Encode(list)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	decoded, err := Decode(encoded)
	if err != nil {
		t.Fatalf("Decode(%q): %v", encoded, err)
	}
	if !reflect.DeepEqual(decoded, list) {
		t.Errorf("Decode(Encode(list)) = %+v, want %+v", decoded, list)
	}
	none, err := Decode("")
	if err != nil || none != nil {
		t.Errorf("Decode(\"\") = %+v, %v; want none", none, err)
	}
}

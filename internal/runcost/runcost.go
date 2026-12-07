// Package runcost lists the gates and tests whose candidate durations exceed their history.
package runcost

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// ReviewerName is the name of the engine's cost reviewer, which runs only when the review lists a slowdown.
const ReviewerName = "run_cost"

// HistoryLimit is the most history samples a gate or test is compared with, newest first.
const HistoryLimit = 30

// MinHistory is the fewest history samples an entry needs to be compared on its mean and deviation.
const MinHistory = 5

// Floors are the durations an entry must be over to be listed: Test for a test and Gate for a gate.
type Floors struct {
	Test, Gate time.Duration
}

// The floors a project file that sets none keeps, for a test and for a gate.
const (
	defaultTestFloor = 5 * time.Second
	defaultGateFloor = 60 * time.Second
)

// DefaultFloors are the floors a project file that sets none keeps.
//
//nolint:gochecknoglobals // the spec names this a var: one read-only value every project's floors start from
var DefaultFloors = Floors{Test: defaultTestFloor, Gate: defaultGateFloor}

// Sample is one duration of a gate or a test in a run, with the epic and revision it ran at and the load it ran under,
// nil when not measured.
type Sample struct {
	Run      int64         `json:"run"`
	Epic     string        `json:"epic,omitempty"`
	Revision string        `json:"revision,omitempty"`
	Duration time.Duration `json:"duration"`
	Load     *float64      `json:"load,omitempty"`
}

// Slowdown is one gate or test whose candidate duration is listed. Package and Test are both empty for a gate's own
// entry, and History is newest first.
type Slowdown struct {
	Gate      string        `json:"gate"`
	Argv      []string      `json:"argv"`
	Package   string        `json:"package"`
	Test      string        `json:"test"`
	Machine   string        `json:"machine"`
	Candidate Sample        `json:"candidate"`
	History   []Sample      `json:"history"`
	Mean      time.Duration `json:"mean"`
	Deviation time.Duration `json:"deviation"`
	Added     time.Duration `json:"added"`
	New       bool          `json:"new"`
	GateAdded time.Duration `json:"gateAdded"`
	Base      *Sample       `json:"base"`
	Tasks     []int64       `json:"tasks"`
}

// Gate is one gate of the candidate: its run, the history it is compared with and its run at the base, nil when none.
type Gate struct {
	Name    string
	Run     store.RecordedRun
	History []store.RecordedRun
	Base    *store.RecordedRun
}

// Task is one task the review covers, by its seq and the files it touches.
type Task struct {
	Seq   int64
	Files []string
}

// List returns the slowdowns of gates and of their top-level tests. An entry with at least MinHistory history samples is
// listed when Added, the candidate minus the mean, is at least the sample standard deviation and over the floor. An
// entry with fewer samples is New and is listed when its duration is over the floor. Only top-level tests are compared.
// The list is ordered by Added, largest first.
func List(gates []Gate, tasks []Task, floors Floors) []Slowdown {
	listed := make([]Slowdown, 0, len(gates))
	for _, gate := range gates {
		if entry, ok := gateEntry(gate, tasks, floors.Gate); ok {
			listed = append(listed, entry)
		}
		listed = append(listed, testEntries(gate, tasks, floors.Test)...)
	}
	slices.SortFunc(listed, compareSlowdowns)
	return listed
}

// verdict is how a candidate duration compares with its history.
type verdict struct {
	mean, deviation, added time.Duration
	isNew                  bool
}

// judge compares a candidate sample with its history samples, newest first, and reports whether it is listed.
func judge(candidate Sample, history []Sample, floor time.Duration) (verdict, bool) {
	if len(history) < MinHistory {
		return verdict{added: candidate.Duration, isNew: true}, candidate.Duration > floor
	}
	durations := durationsOf(history)
	mean := meanOf(durations)
	deviation := deviationOf(durations, mean)
	added := candidate.Duration - mean
	return verdict{mean: mean, deviation: deviation, added: added}, added >= deviation && added > floor
}

// gateEntry returns the gate's own entry and whether it is listed.
func gateEntry(gate Gate, tasks []Task, floor time.Duration) (Slowdown, bool) {
	run := gate.Run.Run
	candidate := sampleOf(run, usecDuration(run.RunUsec))
	history := make([]Sample, 0, len(gate.History))
	for _, past := range gate.History {
		history = append(history, sampleOf(past.Run, usecDuration(past.Run.RunUsec)))
	}
	judged, ok := judge(candidate, history, floor)
	if !ok {
		return Slowdown{}, false
	}
	return Slowdown{
		Gate:      gate.Name,
		Argv:      run.Argv,
		Machine:   MachineOf(run),
		Candidate: candidate,
		History:   history,
		Mean:      judged.mean,
		Deviation: judged.deviation,
		Added:     judged.added,
		New:       judged.isNew,
		GateAdded: gateAdded(gate),
		Base:      gateBase(gate.Base),
		Tasks:     allSeqs(tasks),
	}, true
}

// testEntries returns the listed entries of the candidate run's top-level tests that passed.
func testEntries(gate Gate, tasks []Task, floor time.Duration) []Slowdown {
	run := gate.Run.Run
	var listed []Slowdown
	for _, test := range gate.Run.Tests {
		if test.Outcome != store.TestPassed || strings.Contains(test.Name, "/") {
			continue
		}
		candidate := sampleOf(run, test.Duration)
		history := testHistory(gate.History, test.Package, test.Name)
		judged, ok := judge(candidate, history, floor)
		if !ok {
			continue
		}
		listed = append(listed, Slowdown{
			Gate:      gate.Name,
			Argv:      run.Argv,
			Package:   test.Package,
			Test:      test.Name,
			Machine:   MachineOf(run),
			Candidate: candidate,
			History:   history,
			Mean:      judged.mean,
			Deviation: judged.deviation,
			Added:     judged.added,
			New:       judged.isNew,
			GateAdded: gateAdded(gate),
			Base:      testBase(gate.Base, test.Package, test.Name),
			Tasks:     packageSeqs(tasks, test.Package),
		})
	}
	return listed
}

// testHistory returns the pass samples of a test in the history runs that hold it, newest first.
func testHistory(history []store.RecordedRun, pkg, name string) []Sample {
	samples := make([]Sample, 0, len(history))
	for _, past := range history {
		if test, ok := passedTest(past, pkg, name); ok {
			samples = append(samples, sampleOf(past.Run, test.Duration))
		}
	}
	return samples
}

// passedTest returns the passing test of a run with the package and name, and whether the run has one.
func passedTest(run store.RecordedRun, pkg, name string) (store.ProcessRunTest, bool) {
	for _, test := range run.Tests {
		if test.Package == pkg && test.Name == name && test.Outcome == store.TestPassed {
			return test, true
		}
	}
	return store.ProcessRunTest{}, false
}

// gateAdded is the gate's run duration minus its history mean, or its run duration when it has fewer than MinHistory
// history runs.
func gateAdded(gate Gate) time.Duration {
	duration := usecDuration(gate.Run.Run.RunUsec)
	if len(gate.History) < MinHistory {
		return duration
	}
	durations := make([]time.Duration, 0, len(gate.History))
	for _, past := range gate.History {
		durations = append(durations, usecDuration(past.Run.RunUsec))
	}
	return duration - meanOf(durations)
}

// gateBase is the base run's sample for the gate, nil when the gate has no base run.
func gateBase(base *store.RecordedRun) *Sample {
	if base == nil {
		return nil
	}
	sample := sampleOf(base.Run, usecDuration(base.Run.RunUsec))
	return &sample
}

// testBase is the base run's pass sample for the test, nil when the base run has no such pass.
func testBase(base *store.RecordedRun, pkg, name string) *Sample {
	if base == nil {
		return nil
	}
	test, ok := passedTest(*base, pkg, name)
	if !ok {
		return nil
	}
	sample := sampleOf(base.Run, test.Duration)
	return &sample
}

// allSeqs returns the seq of every task.
func allSeqs(tasks []Task) []int64 {
	seqs := make([]int64, 0, len(tasks))
	for _, task := range tasks {
		seqs = append(seqs, task.Seq)
	}
	return seqs
}

// packageSeqs returns the seq of each task with a file whose directory covers the package.
func packageSeqs(tasks []Task, pkg string) []int64 {
	seqs := make([]int64, 0, len(tasks))
	for _, task := range tasks {
		if slices.ContainsFunc(task.Files, func(file string) bool { return covers(pkg, path.Dir(file)) }) {
			seqs = append(seqs, task.Seq)
		}
	}
	return seqs
}

// covers reports whether a file's directory covers a package: the directory is the package's import path, or ends it
// after a '/'. internal/store covers github.com/joshsymonds/orrery/internal/store.
func covers(pkg, dir string) bool {
	return dir == pkg || strings.HasSuffix(pkg, "/"+dir)
}

// sampleOf is the sample of a duration in a run.
func sampleOf(run store.ProcessRun, duration time.Duration) Sample {
	return Sample{Run: run.ID, Epic: run.Epic, Revision: run.Revision, Duration: duration, Load: loadOf(run)}
}

// loadOf is the load a run is listed under: its machine's load at the start when reported, else its host's.
func loadOf(run store.ProcessRun) *float64 {
	load := run.MachineLoadStart
	if load == nil {
		load = run.HostLoadStart
	}
	if load == nil {
		return nil
	}
	value := *load
	return &value
}

// usecDuration is a run's RunUsec as a duration.
func usecDuration(usec int64) time.Duration {
	return time.Duration(usec) * time.Microsecond
}

// durationsOf returns the duration of each sample.
func durationsOf(samples []Sample) []time.Duration {
	durations := make([]time.Duration, 0, len(samples))
	for _, sample := range samples {
		durations = append(durations, sample.Duration)
	}
	return durations
}

// meanOf is the mean of the durations, which must not be empty.
func meanOf(durations []time.Duration) time.Duration {
	var sum float64
	for _, duration := range durations {
		sum += float64(duration)
	}
	return time.Duration(math.Round(sum / float64(len(durations))))
}

// deviationOf is the sample standard deviation (n-1) of the durations about their mean, which must have two or more.
func deviationOf(durations []time.Duration, mean time.Duration) time.Duration {
	var squares float64
	for _, duration := range durations {
		diff := float64(duration) - float64(mean)
		squares += diff * diff
	}
	return time.Duration(math.Round(math.Sqrt(squares / float64(len(durations)-1))))
}

// compareSlowdowns orders entries by Added, largest first, then by gate, package and test name.
func compareSlowdowns(a, b Slowdown) int {
	return cmp.Or(
		cmp.Compare(b.Added, a.Added),
		strings.Compare(a.Gate, b.Gate),
		strings.Compare(a.Package, b.Package),
		strings.Compare(a.Test, b.Test),
	)
}

// Encode returns the list as the review stores it, JSON that Decode reads back.
func Encode(slowdowns []Slowdown) (string, error) {
	data, err := json.Marshal(slowdowns)
	if err != nil {
		return "", fmt.Errorf("encode run cost slowdowns: %w", err)
	}
	return string(data), nil
}

// Decode reads a list Encode wrote.
func Decode(encoded string) ([]Slowdown, error) {
	if encoded == "" {
		return nil, nil
	}
	var slowdowns []Slowdown
	if err := json.Unmarshal([]byte(encoded), &slowdowns); err != nil {
		return nil, fmt.Errorf("decode run cost slowdowns: %w", err)
	}
	return slowdowns, nil
}

// MachineOf returns the machine a run ran on: its Machine, else its Host.
func MachineOf(run store.ProcessRun) string {
	if run.Machine != "" {
		return run.Machine
	}
	return run.Host
}

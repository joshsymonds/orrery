// Package runcost lists the gates and tests whose candidate durations exceed their history.
package runcost

import (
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
	//nolint:tagliatelle // the spec names the json tag snake_case: gate_added is the stored wire name
	GateAdded time.Duration `json:"gate_added"`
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
func List(_ []Gate, _ []Task, _ Floors) []Slowdown {
	return nil
}

// Encode returns the list as the review stores it, JSON that Decode reads back.
func Encode(_ []Slowdown) (string, error) {
	return "", nil
}

// Decode reads a list Encode wrote.
func Decode(_ string) ([]Slowdown, error) {
	return nil, nil
}

// MachineOf returns the machine a run ran on: its Machine, else its Host.
func MachineOf(run store.ProcessRun) string {
	return run.Machine
}

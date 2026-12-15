//go:build proofreplay

package integration_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type replayOracle struct {
	frozen   string
	journals map[string][]replayAttempt
	receipts map[string]string
}

var _ CutoverOracle = (*replayOracle)(nil)

func freezeReplay(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func newReplayOracle(c CutoverCase) *replayOracle {
	return &replayOracle{freezeReplay(c), make(map[string][]replayAttempt), make(map[string]string)}
}

func (q *replayOracle) Observe(mode string, journal []replayAttempt) {
	q.journals[mode] = slices.Clone(journal)
	delete(q.receipts, mode)
}

func (q *replayOracle) Reduce(c CutoverCase, o CutoverObservation) (CutoverReduction, error) {
	r := CutoverReduction{RunLinks: map[string][]string{}, CaseID: c.ID, Mode: o.Mode, Candidate: c.Candidate}
	delete(q.receipts, o.Mode)
	if freezeReplay(c) != q.frozen || c.Candidate == "" || o.CaseID != c.ID || o.Candidate != c.Candidate ||
		!reflect.DeepEqual(c.Delivery, o.Delivery) ||
		(o.ReleasedRef != "" && o.ReleasedRef != c.Candidate) {
		return r, fmt.Errorf("candidate or delivery mismatch")
	}
	observed := map[string]ProcessMeasurement{}
	counts := map[string]int{}
	attemptedTest := false
	for _, a := range q.journals[o.Mode] {
		if a.ProcessID == "" || a.RunID == "" || a.ParentID == "" || a.WorkID == "" || a.Command == "" ||
			a.Generation <= 0 ||
			a.Candidate != c.Candidate ||
			a.ExitCode < 0 {
			return r, fmt.Errorf("invalid process identity")
		}
		if _, ok := observed[a.ProcessID]; ok {
			return r, fmt.Errorf("duplicate process attribution")
		}
		observed[a.ProcessID] = a.ProcessMeasurement
		if err := accountReplay(&r, a); err != nil {
			return r, err
		}
		results := replayVerdicts(a)
		if a.Role == "runner" {
			if err := checkReplayCommand(c, a); err != nil {
				return r, err
			}
			attemptedTest = attemptedTest || a.WorkID == "test"
		}
		if a.ExitCode != 0 && !slices.ContainsFunc(results, func(v string) bool { return strings.HasPrefix(v, "!") }) {
			return r, fmt.Errorf("unexplained failure %s", a.RunID)
		}
		for _, v := range results {
			if strings.HasPrefix(v, "!") && a.ExitCode == 0 {
				return r, fmt.Errorf("contradictory verdict")
			}
			r.RunLinks[v] = append(r.RunLinks[v], a.RunID)
			counts[v]++
			if counts[v] > 1 {
				r.DuplicateStarts++
			}
		}
	}
	if len(observed) == 0 {
		return r, fmt.Errorf("no external journal")
	}
	linked := map[string]bool{}
	for _, p := range o.Processes {
		actual, ok := observed[p.ProcessID]
		if !ok || actual != p {
			return r, fmt.Errorf("unverified process or cost %s", p.ProcessID)
		}
		linked[p.ProcessID] = true
	}
	if len(linked) != len(observed) {
		return r, fmt.Errorf("lost process")
	}
	claims := slices.Clone(o.Witnesses)
	for _, v := range o.Findings {
		claims = append(claims, "!"+v)
	}
	for _, v := range o.Uncovered {
		claims = append(claims, "?"+v)
	}
	slices.Sort(claims)
	r.Members = slices.Sorted(slices.Values(c.ExpectedWitnesses))
	if !slices.Equal(claims, r.Members) {
		return r, fmt.Errorf("lost member or false credit %v want %v", claims, r.Members)
	}
	for _, v := range r.Members {
		if strings.HasPrefix(v, "?") {
			if !attemptedTest {
				return r, fmt.Errorf("missing witness control was never run")
			}
			continue
		}
		pair := c.Input.Pair && o.Mode == "baseline"
		if counts[v] == 0 ||
			(pair && (counts[v] != 2 || !slices.Contains(r.RunLinks[v], c.ID+"/full") || !slices.Contains(r.RunLinks[v], c.ID+"/changed"))) {
			r.Missing = append(r.Missing, v)
		}
		if strings.HasPrefix(v, "!") {
			r.Regressions = append(r.Regressions, v)
		}
		delete(counts, v)
	}
	if len(counts) > 0 || len(r.Missing) > 0 {
		return r, fmt.Errorf("unverified members missing=%v unexpected=%v", r.Missing, counts)
	}
	if len(r.Regressions)+len(o.Uncovered) > 0 && o.ReleasedRef != "" {
		return r, fmt.Errorf("released with gaps")
	}
	q.receipts[o.Mode] = freezeReplay(r)
	return r, nil
}

// A successful lint of an unrelated package cannot discharge the scope.
func checkReplayCommand(c CutoverCase, a replayAttempt) error {
	switch a.WorkID {
	case "test":
		if strings.HasPrefix(a.Command, "go test ") &&
			(c.Input.Variant != "fleet" || strings.Contains(a.Command, "^TestFleetR6_ControllerRecovery$")) {
			return nil
		}
	case "compile":
		if a.Command == "go build ./subject" {
			return nil
		}
	case "lint":
		if strings.HasPrefix(a.Command, "golangci-lint run ") {
			targets := strings.Fields(a.Command)[2:]
			if slices.Contains(targets, "./...") {
				return nil
			}
			scope := c.Input.Scope
			if c.Input.Variant == "merge-lint" {
				scope = []string{"subject"}
			}
			for _, pkg := range scope {
				if !slices.Contains(targets, "./"+pkg) {
					return fmt.Errorf("missing lint for %s", pkg)
				}
			}
			return nil
		}
	}
	return fmt.Errorf("unverified %s command %q", a.WorkID, a.Command)
}

func accountReplay(r *CutoverReduction, a replayAttempt) error {
	r.Launches++
	if a.ExitCode != 0 {
		switch a.WorkID {
		case "lint":
			if !strings.Contains(a.Output, "gocyclo") || !strings.Contains(a.Output, "fleetCommand") {
				return fmt.Errorf("wrong lint failure")
			}
		case "compile":
			if !strings.Contains(a.Output, "not enough arguments in call to m.clearHolder") {
				return fmt.Errorf("wrong compile failure")
			}
		}
	}
	if a.ExitCode != 0 {
		r.Failures++
	}
	if a.Role == "overhead" {
		r.Overhead++
	} else if a.Role != "runner" {
		return fmt.Errorf("unknown role")
	}
	if a.PeakRSSBytes <= 0 || a.WallNanos < 0 || a.UserNanos < 0 || a.SystemNanos < 0 {
		r.MissingMetrics = append(r.MissingMetrics, a.ProcessID)
		return nil
	}
	if a.Role == "runner" {
		r.RunnerNanos += a.WallNanos
	} else {
		r.OverheadNanos += a.WallNanos
	}
	if a.ExitCode != 0 {
		r.FailureNanos += a.WallNanos
	}
	r.CPUTimeNanos += a.UserNanos + a.SystemNanos
	r.WallTimeNanos += a.WallNanos
	r.PeakRSSBytes = max(r.PeakRSSBytes, a.PeakRSSBytes)
	return nil
}

func (q *replayOracle) Compare(c CutoverCase, old, newSide CutoverReduction) error {
	if freezeReplay(c) != q.frozen || old.Mode != "baseline" || newSide.Mode == "baseline" ||
		q.receipts[old.Mode] != freezeReplay(old) ||
		q.receipts[newSide.Mode] != freezeReplay(newSide) {
		return fmt.Errorf("unverified comparison")
	}
	if len(old.MissingMetrics)+len(newSide.MissingMetrics) > 0 {
		return fmt.Errorf("missing metrics cannot support savings")
	}
	if c.Input.Pair && newSide.DuplicateStarts >= old.DuplicateStarts {
		return fmt.Errorf("no reduction in duplicate starts")
	}
	return nil
}

func TestProofReplayOracle(t *testing.T) {
	c := prepareReplay(t, replayManifest(t)[0])
	q := newReplayOracle(c)
	// Synthetic telemetry with fixed costs. Two independent launches in
	// each gate, then one shared set with repeated consumer links.
	sample := func(mode string, n int) CutoverObservation {
		o := CutoverObservation{
			CaseID:    c.ID,
			Candidate: c.Candidate,
			Mode:      mode,
			Delivery:  slices.Clone(c.Delivery),
			Witnesses: []string{"lint", "TestCore", "TestHostSeam"},
		}
		var journal []replayAttempt
		for i := range n {
			for _, work := range []string{"lint", "test"} {
				m := ProcessMeasurement{
					ProcessID:    fmt.Sprint(mode, len(journal)),
					ParentID:     "parent",
					Candidate:    c.Candidate,
					WorkID:       work,
					Command:      work,
					Role:         "runner",
					Generation:   1,
					RunID:        fmt.Sprint(mode, i),
					UserNanos:    3,
					SystemNanos:  2,
					WallNanos:    7,
					PeakRSSBytes: 11,
				}
				if work == "lint" {
					m.Command = "golangci-lint run ./..."
				} else {
					m.Command = "go test ./..."
				}
				if mode == "baseline" {
					m.RunID = c.ID + []string{"/full", "/changed"}[i]
				}
				journal = append(journal, replayAttempt{m, "--- PASS: TestCore\n--- PASS: TestHostSeam\n"})
				o.Processes = append(o.Processes, m)
			}
		}
		q.Observe(mode, journal)
		return o
	}
	old, err := q.Reduce(c, sample("baseline", 2))
	traceCheck(t, err)
	good := sample("candidate", 1)
	good.Processes = append(good.Processes, good.Processes[0])
	reduced, err := q.Reduce(c, good)
	traceCheck(t, err)
	if reduced.Launches != 2 || reduced.CPUTimeNanos != 10 || reduced.PeakRSSBytes != 11 ||
		reduced.WallTimeNanos != 14 ||
		old.DuplicateStarts != 3 {
		t.Fatal("duplicate consumer charged", reduced)
	}
	traceCheck(t, q.Compare(c, old, reduced))
	reduced.Launches--
	if q.Compare(c, old, reduced) == nil {
		t.Fatal("accepted fabricated savings")
	}
	for label, mutate := range map[string]func(*CutoverObservation){
		"lost member":           func(o *CutoverObservation) { o.Witnesses = o.Witnesses[:2] },
		"fabricated costs":      func(o *CutoverObservation) { o.Processes[1].UserNanos-- },
		"wrong candidate":       func(o *CutoverObservation) { o.Candidate = c.Base },
		"wrong run link":        func(o *CutoverObservation) { o.Processes[1].RunID = "foreign" },
		"false verdict":         func(o *CutoverObservation) { o.Findings = []string{"lint"} },
		"duplicate attribution": func(o *CutoverObservation) { o.Processes[2].WorkID = "test" },
		"lost launch":           func(o *CutoverObservation) { o.Processes = o.Processes[:1] },
	} {
		o := good
		o.Processes = slices.Clone(good.Processes)
		mutate(&o)
		if _, err := q.Reduce(c, o); err == nil {
			t.Fatal("accepted", label)
		}
		t.Log("rejected false credits:", label)
	}
	journal := slices.Clone(q.journals[good.Mode])
	lint := journal[0]
	journal[0].Command = "golangci-lint run ./unrelated"
	q.Observe(good.Mode, journal)
	wrong := good
	wrong.Processes = slices.Clone(good.Processes)
	wrong.Processes[0] = journal[0].ProcessMeasurement
	wrong.Processes[2] = wrong.Processes[0]
	if _, err := q.Reduce(c, wrong); err == nil {
		t.Fatal("credited unrelated lint")
	}
	journal[0] = lint
	original := journal[1]
	journal[1].Output = "--- PASS: TestCore\n"
	q.Observe(good.Mode, journal)
	if _, err := q.Reduce(c, good); err == nil {
		t.Fatal("lost external member credited")
	}
	journal[1] = original
	q.Observe(good.Mode, append(journal, original))
	if _, err := q.Reduce(c, good); err == nil {
		t.Fatal("duplicate external attribution credited")
	}
	t.Log("rejected false credits from missing external witness and duplicate physical process")
	journal[0].WallNanos = -1
	q.Observe(good.Mode, journal)
	good.Processes[0] = journal[0].ProcessMeasurement
	good.Processes[2] = good.Processes[0]
	missing, err := q.Reduce(c, good)
	traceCheck(t, err)
	if len(missing.MissingMetrics) != 1 || q.Compare(c, old, missing) == nil {
		t.Fatal("missing data credited")
	}
}

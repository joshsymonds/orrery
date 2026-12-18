// Package reuse lets CI's journeys step rely on the smoke cases the full check already ran on the reviewed source, so
// each case runs once. just check appends its go test -json stream to ORRERY_GATE_REPORT, which CI points at
// ORRERY_JOURNEY_SMOKE_REPORT (.github/workflows/ci.yml, scripts/go-test-report.sh).
package reuse

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

const (
	// suitePkg and parent are where the smoke cases run: one subtest of parent per case
	// (internal/journeys/suite/suite_test.go).
	suitePkg = "github.com/joshsymonds/orrery/internal/journeys/suite"
	parent   = "TestJourneys"
)

var (
	commit = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	// selection matches the line parent logs before its cases start: "revision REV, selected A,B". REV ends in -dirty
	// when the tested tree had uncommitted changes (suite/parent_test.go), which Verify then refuses by name.
	selection = regexp.MustCompile(
		`^ {4}\S+\.go:\d+: revision ((?:[0-9a-f]{40}|[0-9a-f]{64})(?:-dirty)?), selected (\S*)\n$`,
	)
)

// event is the part of a go test -json line that Verify reads. Field names match case-insensitively.
type event struct {
	Action  string `json:"action"`
	Package string `json:"package"`
	Test    string `json:"test"`
	Output  string `json:"output"`
}

// outcome is what the report says of one test: how often it started and the action that last ended it.
type outcome struct {
	runs int
	end  string
}

// smokeRun gathers the report's events for parent in suitePkg.
type smokeRun struct {
	suite    outcome
	pkgEnds  int
	pkgEnd   string
	logs     int
	tested   string
	selected []string
	cases    map[string]*outcome
	order    []string
}

// Verify reads r, a report of go test -json lines, and accepts it only when it proves that the journeys suite ran once
// at revision, a full commit id, and that each case in expected, and no other, ran exactly once there and passed. The
// suite and its package must pass too. Every line must be a go test -json event. Errors name cases and revisions but
// never repeat report output; a read error is returned wrapped.
func Verify(r io.Reader, revision string, expected []string) error {
	if !commit.MatchString(revision) {
		return errors.New("reuse: the reviewed revision is not a full commit id")
	}
	if len(expected) == 0 {
		return errors.New("reuse: no smoke cases are expected")
	}
	want := make(map[string]bool, len(expected))
	for _, name := range expected {
		if name == "" || strings.Contains(name, "/") || want[name] {
			return fmt.Errorf("reuse: invalid or repeated expected smoke case %q", name)
		}
		want[name] = true
	}
	run, err := read(r)
	if err != nil {
		return err
	}
	if checkErr := run.checkSuite(revision); checkErr != nil {
		return checkErr
	}
	if checkErr := run.checkCases(expected, want); checkErr != nil {
		return checkErr
	}
	return run.checkEnds()
}

// read gathers the suite's events from r, refusing any line that is not a go test -json event. Lines are read whole,
// whatever their length.
func read(r io.Reader) (*smokeRun, error) {
	run := &smokeRun{cases: map[string]*outcome{}}
	br := bufio.NewReader(r)
	for n := 1; ; n++ {
		line, err := br.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("reuse: read smoke report: %w", err)
		}
		if len(line) > 0 {
			var ev event
			if json.Unmarshal(line, &ev) != nil || ev.Action == "" {
				return nil, fmt.Errorf("reuse: smoke report line %d is not a go test -json event", n)
			}
			run.add(ev)
		}
		if errors.Is(err, io.EOF) {
			return run, nil
		}
	}
}

const passedAction = "pass"

func ends(action string) bool { return action == passedAction || action == "fail" || action == "skip" }

func (s *smokeRun) add(ev event) {
	if ev.Package != suitePkg {
		return
	}
	switch {
	case ev.Test == "":
		if ends(ev.Action) {
			s.pkgEnds++
			s.pkgEnd = ev.Action
		}
	case ev.Test == parent:
		s.addSuite(ev)
	case strings.HasPrefix(ev.Test, parent+"/"):
		s.addCase(ev, strings.TrimPrefix(ev.Test, parent+"/"))
	}
}

func (s *smokeRun) addSuite(ev event) {
	switch {
	case ev.Action == "run":
		s.suite.runs++
	case ends(ev.Action):
		s.suite.end = ev.Action
	case ev.Action == "output":
		if m := selection.FindStringSubmatch(ev.Output); m != nil {
			s.logs++
			s.tested, s.selected = m[1], strings.Split(m[2], ",")
		}
	}
}

func (s *smokeRun) addCase(ev event, name string) {
	if strings.Contains(name, "/") {
		// A case's own subtests decide its end; the case's events are what count.
		return
	}
	c := s.cases[name]
	if c == nil {
		c = &outcome{}
		s.cases[name] = c
		s.order = append(s.order, name)
	}
	switch {
	case ev.Action == "run":
		c.runs++
	case ends(ev.Action):
		c.end = ev.Action
	}
}

// checkSuite requires one run of parent that logged revision.
func (s *smokeRun) checkSuite(revision string) error {
	switch {
	case s.suite.runs == 0:
		return fmt.Errorf("reuse: the smoke report has no run of %s in %s", parent, suitePkg)
	case s.suite.runs > 1:
		return fmt.Errorf("reuse: %s ran %d times in the smoke report, want once", parent, s.suite.runs)
	case s.logs != 1:
		return fmt.Errorf("reuse: %s logged its tested revision %d times, want once", parent, s.logs)
	case strings.HasSuffix(s.tested, "-dirty"):
		return fmt.Errorf(
			"reuse: the smoke cases tested %s, a tree with uncommitted changes, not the reviewed commit %s",
			s.tested,
			revision,
		)
	case s.tested != revision:
		return fmt.Errorf("reuse: the smoke cases tested revision %s, not the reviewed %s", s.tested, revision)
	}
	return nil
}

// checkEnds requires parent to have passed, and its package to have passed once, so nothing failed around the cases.
func (s *smokeRun) checkEnds() error {
	if s.suite.end != passedAction {
		return fmt.Errorf("reuse: %s ended %q, want pass", parent, s.suite.end)
	}
	if s.pkgEnds != 1 || s.pkgEnd != passedAction {
		return fmt.Errorf("reuse: %s ended %d times, last %q, want one pass", suitePkg, s.pkgEnds, s.pkgEnd)
	}
	return nil
}

// checkCases requires each expected case, and no other, to have run once under parent and passed, as parent's
// selection log says.
func (s *smokeRun) checkCases(expected []string, want map[string]bool) error {
	for _, name := range expected {
		c := s.cases[name]
		switch {
		case c == nil:
			return fmt.Errorf("reuse: smoke case %q never ran", name)
		case c.runs != 1:
			return fmt.Errorf("reuse: smoke case %q ran %d times, want once", name, c.runs)
		case c.end == "":
			return fmt.Errorf("reuse: smoke case %q never ended", name)
		case c.end != passedAction:
			return fmt.Errorf("reuse: smoke case %q ended %s, want pass", name, c.end)
		}
	}
	for _, name := range s.order {
		if !want[name] {
			return fmt.Errorf("reuse: unexpected case %q ran in %s", name, parent)
		}
	}
	selected := slices.Sorted(slices.Values(s.selected))
	if !slices.Equal(selected, slices.Sorted(slices.Values(expected))) {
		return fmt.Errorf(
			"reuse: %s selected %s, want %s",
			parent,
			strings.Join(selected, ","),
			strings.Join(expected, ","),
		)
	}
	return nil
}

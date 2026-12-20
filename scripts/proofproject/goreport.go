package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const goModule = "github.com/joshsymonds/orrery"

type goEvent struct {
	Action  string `json:"action"`
	Package string `json:"package"`
	Test    string `json:"test"`
	Output  string `json:"output"`
}
type goKey struct{ pkg, test string }
type goReport struct {
	events   map[goKey]*v1.ProofRecord_Member
	details  []*v1.ProofRecord_Member
	noTests  map[string]bool
	hasTests map[string]bool
	covered  map[string]bool
	err      error
}

func readGoReport(files *os.Root, name string) *goReport {
	report := &goReport{
		events:   make(map[goKey]*v1.ProofRecord_Member),
		noTests:  make(map[string]bool),
		hasTests: make(map[string]bool),
		covered:  make(map[string]bool),
	}
	file, err := files.Open(name)
	if err != nil {
		report.err = err
		return report
	}
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		var event goEvent
		if err = json.Unmarshal(lines.Bytes(), &event); err == nil {
			err = report.consume(event)
		}
		if err != nil && report.err == nil {
			report.err = err
		}
	}
	report.err = errors.Join(report.err, lines.Err(), file.Close(), report.incomplete())
	return report
}

const (
	// The diagnosis names a few packages and members. Every member keeps its own
	// result in report.details, and the raw stream is retained for inspection.
	incompletePackages = 8
	incompleteNames    = 5
)

// incomplete summarizes unfinished members as exact counts, affected packages
// and representative names. Its size does not grow with the number of members.
func (report *goReport) incomplete() error {
	var names, pkgs []string
	seen := make(map[string]bool)
	var missingTests, results int
	for key, member := range report.events {
		if member.State == goMissing || !report.finished(key.pkg) {
			names = append(names, member.Name)
			if !seen[key.pkg] {
				seen[key.pkg] = true
				pkgs = append(pkgs, key.pkg)
			}
			if key.test != "" && member.State == goMissing {
				missingTests++
			}
			if member.State != goMissing {
				results++
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	var missingPackages int
	for _, pkg := range pkgs {
		if !report.finished(pkg) {
			missingPackages++
		}
	}
	slices.Sort(names)
	slices.Sort(pkgs)
	shown, more := pkgs, ""
	if len(pkgs) > incompletePackages {
		shown = pkgs[:incompletePackages]
		more = fmt.Sprintf(" and %d more", len(pkgs)-incompletePackages)
	}
	return fmt.Errorf(
		"incomplete Go report: %d test terminals missing, %d package terminals missing, %d results under unfinished packages; %d packages: %s%s; representative names: %s",
		missingTests,
		missingPackages,
		results,
		len(pkgs),
		strings.Join(shown, ", "),
		more,
		strings.Join(names[:min(len(names), incompleteNames)], ", "),
	)
}

func (report *goReport) consume(event goEvent) error {
	if event.Action == "build-output" {
		return nil
	}
	if event.Package == "" {
		return fmt.Errorf("invalid Go event %q", event.Action)
	}
	key := goKey{event.Package, event.Test}
	member := report.events[key]
	if member == nil {
		name := "package:" + key.pkg
		if key.test != "" {
			report.hasTests[key.pkg] = true
			name = "test:" + key.pkg + "/" + key.test
		}
		member = &v1.ProofRecord_Member{
			Name:    name,
			Witness: key.test,
			State:   goMissing,
			Reason:  "missing terminal event",
		}
		report.events[key] = member
		report.details = append(report.details, member)
	}
	if member.State != goMissing || (key.test != "" && report.finished(key.pkg)) {
		member.State = goConflict
		member.Reason = "event after terminal result"
		return nil
	}
	return report.action(event, member)
}

func (report *goReport) action(event goEvent, member *v1.ProofRecord_Member) error {
	switch event.Action {
	case "start", "run", "pause", "cont", "bench", "artifacts":
		// A test can announce an artifact directory before its terminal event.
		// Preserve the raw event, never follow its path or infer an outcome.
	case "output":
		if event.Test == "" &&
			strings.Join(strings.Fields(event.Output), " ") == "? "+event.Package+" [no test files]" {
			report.noTests[event.Package] = true
		} else if strings.HasPrefix(
			strings.TrimSpace(event.Output),
			event.Package+"\t\tcoverage:",
		) {
			report.covered[event.Package] = true
		}
	case "pass":
		member.State = goOK
	case "fail":
		member.State = goFailed
	case "skip":
		member.State = goSkipped
	default:
		return fmt.Errorf("unknown Go action %q", event.Action)
	}
	if member.State != goMissing {
		member.Reason = event.Action
		if event.Test == "" && (report.noTests[event.Package] || report.covered[event.Package]) {
			member.Reason = "no test files"
		}
	}
	return nil
}

func (report *goReport) finished(pkg string) bool {
	member := report.events[goKey{pkg, ""}]
	return member != nil && member.State != goMissing
}

func importPath(pkg string) string { return goModule + strings.TrimPrefix(pkg, ".") }

func (report *goReport) result(expected Expected, pattern string, runErr error) (v1.ProofRecord_Outcome, string) {
	if report.err != nil {
		return goMissing, report.err.Error()
	}
	if len(report.events) == 0 {
		return goMissing, "empty Go report"
	}
	for _, pkg := range expected.Packages {
		if pkg != allGo && !report.finished(importPath(pkg)) {
			return goMissing, "missing package " + pkg
		}
	}
	for _, name := range expected.Tests {
		if name == "" {
			return goMissing, "empty required test"
		}
		if name == pattern {
			continue
		}
		state, reason := report.match("^"+regexp.QuoteMeta(name)+"$", expected.Packages)
		if state != goOK {
			return state, reason
		}
	}
	if pattern != "" {
		if state, reason := report.match(pattern, expected.Packages); state != goOK {
			return state, reason
		}
	}
	for _, member := range report.details {
		if member.State == goConflict {
			return member.State, member.Name + ": " + member.Reason
		}
	}
	if runErr != nil {
		return goFailed, runErr.Error()
	}
	return report.checkPackages()
}

func (report *goReport) checkPackages() (v1.ProofRecord_Outcome, string) {
	for key, member := range report.events {
		if member.State == goFailed {
			return goConflict, "successful command reported failure: " + member.Name
		}
		if key.test != "" {
			continue
		}
		tests := report.hasTests[key.pkg]
		if report.noTests[key.pkg] {
			if tests || member.State != goSkipped {
				return goConflict, "conflicting no-test output " + key.pkg
			}
			continue
		}
		if member.State == goSkipped {
			return goSkipped, "skipped " + key.pkg
		}
		if !tests && !report.covered[key.pkg] {
			return goMissing, "no test events for " + key.pkg
		}
	}
	return goOK, ""
}

func (report *goReport) match(pattern string, pkgs []string) (v1.ProofRecord_Outcome, string) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return goMissing, err.Error()
	}
	matched := false
	for key, member := range report.events {
		if key.test == "" || strings.Contains(key.test, "/") || !re.MatchString(key.test) {
			continue
		}
		if !slices.ContainsFunc(pkgs, func(pkg string) bool { return pkg == allGo || importPath(pkg) == key.pkg }) {
			continue
		}
		if member.State != goOK {
			return member.State, member.Name + ": " + member.Reason
		}
		matched = true
	}
	if !matched {
		return goMissing, "missing test " + pattern
	}
	return goOK, ""
}

func scanSelector(member proof.Member) (string, string, bool) {
	pkg, pattern, ok := strings.Cut(member.Selector, " ")
	return pkg, pattern, ok && validPackages([]string{pkg}) && pattern != ""
}

func (b *goRun) scan(ctx context.Context, recipe proof.Recipe, expected Expected) {
	start := len(b.obs.Outputs)
	for _, member := range recipe.Members {
		if member.ID != expected.Member {
			continue
		}
		pkg, pattern, ok := scanSelector(member)
		if !ok {
			break
		}
		expected.Packages = []string{pkg}
		report, err := b.test(ctx, expected.Member, "-run", pattern, pkg)
		state, reason := report.result(expected, pattern, err)
		b.add(expected.Member, state, reason, start)
		return
	}
	b.add(expected.Member, goMissing, "missing scan selector", start)
}

func (b *goRun) broadScans(report *goReport, pkgs []string, start int) {
	for _, recipe := range b.req.Pin.Effective.Recipes {
		if recipe.ID != goScans {
			continue
		}
		for _, member := range recipe.Members {
			pkg, pattern, ok := scanSelector(member)
			if !ok || (!slices.Contains(pkgs, allGo) && !slices.Contains(pkgs, pkg)) {
				continue
			}
			state, reason := report.match(pattern, []string{pkg})
			if report.err != nil || !report.finished(importPath(pkg)) {
				state, reason = goMissing, "incomplete scan report"
			} else if summary := report.events[goKey{importPath(pkg), ""}]; summary.State != goOK && state == goOK {
				state, reason = goMixed, "matching test passed in "+summary.Reason+" package"
			}
			b.add(member.ID, state, reason, start)
		}
	}
}

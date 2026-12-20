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
	"time"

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
	events        map[goKey]*v1.ProofRecord_Member
	details       []*v1.ProofRecord_Member
	noTests       map[string]bool
	hasTests      map[string]bool
	covered       map[string]bool
	timeouts      map[string]string
	timeoutReason string
	err           error
}

func readGoReport(files *os.Root, name string) *goReport {
	report := &goReport{
		events:   make(map[goKey]*v1.ProofRecord_Member),
		noTests:  make(map[string]bool),
		hasTests: make(map[string]bool),
		covered:  make(map[string]bool),
		timeouts: make(map[string]string),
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
	report.err = errors.Join(report.err, lines.Err(), file.Close(), report.summarize())
	return report
}

const (
	// The diagnosis names a few packages and members. Every member keeps its own
	// result in report.details, and the raw stream is retained for inspection.
	incompletePackages = 8
	incompleteNames    = 5
)

// Go's alarm aborts the test binary without finishing its children. Only a
// terminal failure of that same package accounts for the missing events.
func (report *goReport) summarize() error {
	var names, pkgs []string
	interrupted := make(map[string][]string)
	seen := make(map[string]bool)
	var missingTests, results int
	for key, member := range report.events {
		pkg := report.events[goKey{key.pkg, ""}]
		if member.State != goMissing && pkg != nil && pkg.State != goMissing {
			continue
		}
		if reason := report.timeouts[key.pkg]; reason != "" && pkg.GetState() == goFailed {
			member.Reason = "missing terminal event after " + reason
			interrupted[key.pkg] = append(interrupted[key.pkg], key.test)
			continue
		}
		names = append(names, member.Name)
		if !seen[key.pkg] {
			seen[key.pkg] = true
			pkgs = append(pkgs, key.pkg)
		}
		if member.State != goMissing {
			results++
		} else if key.test != "" {
			missingTests++
		}
	}
	report.timeoutReason = report.describeTimeouts(interrupted)
	if len(names) == 0 {
		return nil
	}
	var missingPackages int
	for _, pkg := range pkgs {
		if !report.finished(pkg) {
			missingPackages++
		}
	}
	return fmt.Errorf(
		"incomplete Go report: %d test terminals missing, %d package terminals missing, %d results under unfinished packages; %d packages: %s; representative names: %s",
		missingTests,
		missingPackages,
		results,
		len(pkgs),
		goExamples(pkgs, incompletePackages),
		goExamples(names, incompleteNames),
	)
}

func goExamples(names []string, limit int) string {
	slices.Sort(names)
	if len(names) > limit {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:limit], ", "), len(names)-limit)
	}
	return strings.Join(names, ", ")
}

func (report *goReport) describeTimeouts(interrupted map[string][]string) string {
	failures := make([]string, 0, len(report.timeouts))
	for pkg, reason := range report.timeouts {
		if names := interrupted[pkg]; len(names) > 0 {
			reason += fmt.Sprintf(" (%d unfinished tests: %s)", len(names), goExamples(names, incompleteNames))
		}
		failures = append(failures, pkg+": "+reason)
	}
	return goExamples(failures, incompletePackages)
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
		report.output(event)
	case "pass":
		member.State = goOK
	case "fail":
		member.State = goFailed
	case "skip":
		member.State = goSkipped
	default:
		return fmt.Errorf("unknown Go action %q", event.Action)
	}
	if member.State == goMissing {
		return nil
	}
	member.Reason = event.Action
	if event.Test == "" {
		report.packageResult(event, member)
	} else if timeout := report.timeouts[event.Package]; member.State == goFailed && timeout != "" {
		member.Reason = "fail after " + timeout
	}
	return nil
}

func (report *goReport) output(event goEvent) {
	// test2json can attribute the panic to the last running test or the package.
	line := strings.TrimRight(event.Output, "\r\n")
	if duration, ok := strings.CutPrefix(line, "panic: test timed out after "); ok {
		if d, err := time.ParseDuration(duration); err == nil && d > 0 {
			report.timeouts[event.Package] = line
		}
	} else if event.Test == "" &&
		strings.Join(strings.Fields(line), " ") == "? "+event.Package+" [no test files]" {
		report.noTests[event.Package] = true
	} else if strings.HasPrefix(strings.TrimSpace(line), event.Package+"\t\tcoverage:") {
		report.covered[event.Package] = true
	}
}

func (report *goReport) packageResult(event goEvent, member *v1.ProofRecord_Member) {
	if timeout := report.timeouts[event.Package]; timeout != "" {
		member.Reason = timeout
		if member.State != goFailed {
			member.State = goConflict
			member.Reason = event.Action + " after " + timeout
		}
	} else if report.noTests[event.Package] || report.covered[event.Package] {
		member.Reason = "no test files"
	}
}

func (report *goReport) finished(pkg string) bool {
	member := report.events[goKey{pkg, ""}]
	return member != nil && member.State != goMissing
}

func importPath(pkg string) string { return goModule + strings.TrimPrefix(pkg, ".") }

func (report *goReport) gap(reason string) string {
	if report.timeoutReason != "" {
		return reason + "\n" + report.timeoutReason
	}
	return reason
}

func (report *goReport) result(expected Expected, pattern string, runErr error) (v1.ProofRecord_Outcome, string) {
	if report.err != nil {
		return goMissing, report.gap(report.err.Error())
	}
	if len(report.events) == 0 {
		return goMissing, "empty Go report"
	}
	for _, pkg := range expected.Packages {
		if pkg != allGo && !report.finished(importPath(pkg)) {
			return goMissing, report.gap("missing package " + pkg)
		}
	}
	if state, reason := report.requiredTests(expected, pattern); state != goOK {
		return state, reason
	}
	for _, member := range report.details {
		if member.State == goConflict {
			return member.State, member.Name + ": " + member.Reason
		}
	}
	if report.timeoutReason != "" {
		if runErr == nil {
			return goConflict, "successful command reported " + report.timeoutReason
		}
		return goFailed, report.timeoutReason + ": " + runErr.Error()
	}
	if runErr != nil {
		return goFailed, report.failureReason(runErr)
	}
	return report.checkPackages()
}

func (report *goReport) requiredTests(expected Expected, pattern string) (v1.ProofRecord_Outcome, string) {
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
		return report.match(pattern, expected.Packages)
	}
	return goOK, ""
}

func (report *goReport) failureReason(runErr error) string {
	var failed []string
	for _, member := range report.details {
		if member.State == goFailed {
			failed = append(failed, member.Name)
		}
	}
	if len(failed) == 0 {
		return runErr.Error()
	}
	return "failed " + goExamples(failed, incompleteNames) + ": " + runErr.Error()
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
		return goMissing, report.gap("missing test " + pattern)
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

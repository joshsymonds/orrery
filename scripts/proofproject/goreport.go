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
	"github.com/joshsymonds/orrery/internal/keylines"
	"github.com/joshsymonds/orrery/internal/proof"
)

const goModule = "github.com/joshsymonds/orrery"

type goEvent struct {
	Action      string `json:"action"`
	Package     string `json:"package"`
	Test        string `json:"test"`
	Output      string `json:"output"`
	ImportPath  string `json:"importPath"`
	FailedBuild string `json:"failedBuild"`
}
type goKey struct{ pkg, test string }
type goReport struct {
	events       map[goKey]*v1.ProofRecord_Member
	details      []*v1.ProofRecord_Member
	noTests      map[string]bool
	hasTests     map[string]bool
	covered      map[string]bool
	diagnostics  map[string]string
	diagnosis    string
	pendingBuild string
	err          error
}

func readGoReport(files *os.Root, name string) *goReport {
	report := &goReport{
		events:      make(map[goKey]*v1.ProofRecord_Member),
		noTests:     make(map[string]bool),
		hasTests:    make(map[string]bool),
		covered:     make(map[string]bool),
		diagnostics: make(map[string]string),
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

// A failing binary can exit without finishing its tests. Only the package
// failure accounts for those missing events. Each witness stays missing.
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
		if pkg.GetState() == goFailed {
			member.Reason = "missing terminal event in failed package"
			if reason := report.diagnostics[key.pkg]; reason != "" {
				member.Reason += ": " + reason
			}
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
	report.diagnosis = report.describeFailures(interrupted)
	if len(names) == 0 {
		if report.pendingBuild != "" {
			return fmt.Errorf("incomplete Go report: build-fail for %s without package failure", report.pendingBuild)
		}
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

func (report *goReport) describeFailures(interrupted map[string][]string) string {
	for pkg, names := range interrupted {
		reason := report.diagnostics[pkg]
		if reason == "" {
			reason = "failed"
		}
		report.diagnostics[pkg] = fmt.Sprintf(
			"%s (%d unfinished tests: %s)",
			reason,
			len(names),
			goExamples(names, incompleteNames),
		)
	}
	failures := make([]string, 0, len(report.diagnostics))
	for pkg, reason := range report.diagnostics {
		failures = append(failures, pkg+": "+reason)
	}
	return goExamples(failures, incompletePackages)
}

func (report *goReport) consume(event goEvent) error {
	if event.Action == "build-output" {
		return nil
	}
	// Build actions precede the package start. The same failed dependency
	// can affect several packages, each with its own fail and FailedBuild.
	if event.Action == "build-fail" {
		if event.ImportPath == "" || event.Test != "" || event.Package != "" {
			return fmt.Errorf("invalid Go event %q", event.Action)
		}
		report.pendingBuild = event.ImportPath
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
	} else if line := report.diagnostics[event.Package]; member.State == goFailed && line != "" {
		member.Reason = "fail: " + line
	}
	return nil
}

func (report *goReport) output(event goEvent) {
	// test2json can attribute an abort to the last running test or the
	// package. Output can also come from a nested command, so it is only
	// diagnostic. Preserve the alarm even if a signal follows the dump.
	line := strings.TrimRight(event.Output, "\r\n")
	if strings.HasPrefix(line, "panic: ") || strings.HasPrefix(line, "fatal error: ") ||
		strings.HasPrefix(line, "signal: ") || strings.HasPrefix(line, "*** Test ") {
		const alarm = "panic: test timed out after "
		if !strings.HasPrefix(report.diagnostics[event.Package], alarm) || strings.HasPrefix(line, alarm) {
			report.diagnostics[event.Package] = keylines.Cap([]string{line})[0]
		}
	} else if event.Test == "" &&
		strings.Join(strings.Fields(line), " ") == "? "+event.Package+" [no test files]" {
		report.noTests[event.Package] = true
	} else if strings.HasPrefix(strings.TrimSpace(line), event.Package+"\t\tcoverage:") {
		report.covered[event.Package] = true
	}
}

func (report *goReport) packageResult(event goEvent, member *v1.ProofRecord_Member) {
	if member.State == goFailed {
		if event.FailedBuild != "" {
			// Several build actions can fail for a single package. Go names
			// only the build that blocked it in the package terminal.
			report.pendingBuild = ""
			report.diagnostics[event.Package] = "build failed: " + event.FailedBuild
		}
		if reason := report.diagnostics[event.Package]; reason != "" {
			member.Reason = reason
		}
		return
	}
	delete(report.diagnostics, event.Package)
	if report.noTests[event.Package] || report.covered[event.Package] {
		member.Reason = "no test files"
	}
}

func (report *goReport) finished(pkg string) bool {
	member := report.events[goKey{pkg, ""}]
	return member != nil && member.State != goMissing
}

func importPath(pkg string) string { return goModule + strings.TrimPrefix(pkg, ".") }

func (report *goReport) gap(reason string) string {
	if report.diagnosis != "" {
		return reason + "\n" + report.diagnosis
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
	if runErr != nil {
		return goFailed, report.gap(report.failureReason(runErr))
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
			return goConflict, report.gap("successful command reported failure: " + member.Name)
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

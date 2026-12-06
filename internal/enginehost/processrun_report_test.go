package enginehost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/runinfo"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

// The gate the tests here run is reportGateName. Its declaration names reportPath, or reportXMLPath for a JUnit report.
const (
	reportGateName = "unit"
	reportPath     = "out/unit.json"
	reportXMLPath  = "out/unit.xml"
)

// reportGoTestJSON is a go test -json report of three tests: TestAdd passes, TestSub fails and TestSkip skips. The
// package events and the output event name no test, and are not read as one.
const reportGoTestJSON = `{"Action":"run","Package":"example.com/unit","Test":"TestAdd"}
{"Action":"output","Package":"example.com/unit","Test":"TestAdd","Output":"=== RUN   TestAdd\n"}
{"Action":"pass","Package":"example.com/unit","Test":"TestAdd","Elapsed":0.25}
{"Action":"run","Package":"example.com/unit","Test":"TestSub"}
{"Action":"fail","Package":"example.com/unit","Test":"TestSub","Elapsed":1.5}
{"Action":"skip","Package":"example.com/unit","Test":"TestSkip","Elapsed":0}
{"Action":"fail","Package":"example.com/unit","Elapsed":1.5}
`

// reportJUnit is a JUnit report of the same three tests as reportGoTestJSON, in the same order.
const reportJUnit = `<testsuites><testsuite name="example.com/unit">` +
	`<testcase name="TestAdd" classname="example.com/unit" time="0.25"/>` +
	`<testcase name="TestSub" classname="example.com/unit" time="1.5"><failure message="boom"/></testcase>` +
	`<testcase name="TestSkip" classname="example.com/unit" time="0"><skipped/></testcase>` +
	`</testsuite></testsuites>`

// reportTests returns the tests reportGoTestJSON and reportJUnit name, sorted by name.
func reportTests() []store.ProcessRunTest {
	return []store.ProcessRunTest{
		{Name: "TestAdd", Package: "example.com/unit", Duration: 250 * time.Millisecond, Outcome: store.TestPassed},
		{Name: "TestSkip", Package: "example.com/unit", Duration: 0, Outcome: store.TestSkipped},
		{Name: "TestSub", Package: "example.com/unit", Duration: 1500 * time.Millisecond, Outcome: store.TestFailed},
	}
}

// reportProject returns a project file that declares the report gate writes in format, at path relative to its
// workspace.
func reportProject(gate, format, path string) string {
	return fmt.Sprintf("[reports.%s]\nformat = %q\npath = %q\n", gate, format, path)
}

// reportWriteFile writes content to path, making its directory first.
func reportWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("make the directory of %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// reportWorkspace returns a workspace directory whose project file is project.
func reportWorkspace(t *testing.T, project string) string {
	t.Helper()
	dir := t.TempDir()
	reportWriteFile(t, filepath.Join(dir, projectFileRel), project)
	return dir
}

// reportWrite returns a shell command that writes content to path, relative to the working directory, after making its
// directory. content must hold no single quote.
func reportWrite(path, content string) string {
	return fmt.Sprintf("mkdir -p %s && printf '%%s' '%s' > %s", filepath.Dir(path), content, path)
}

// reportHeldArgv returns the argv of a gate that runs command, then waits until $RELEASE exists and exits 0, as the
// gate of costLedgerHeldGate does. The report command writes is therefore in place before the gate ends.
func reportHeldArgv(command string) []string {
	return []string{"/bin/sh", "-c", command + `; until [ -e "$RELEASE" ]; do sleep 0.01; done; exit 0`}
}

// reportHost is a Host that records each launch: the environment the launch is given, and whether the file at report,
// relative to the launch's directory, was there when the launch was made. Each launch goes to the Host it wraps.
type reportHost struct {
	hostexec.Host
	report  string
	envs    [][]string
	existed []bool
}

// Launch records the launch, then launches on the Host it wraps.
func (h *reportHost) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	_, err := h.Host.Stat(ctx, filepath.Join(cfg.Dir, h.report))
	h.existed = append(h.existed, err == nil)
	h.envs = append(h.envs, slices.Clone(cfg.Env))
	return h.Host.Launch(ctx, cfg)
}

// reportGateRun returns the run of the gate reportGateName in dir on host, which runs argv and is held until its launch
// is attached (see costLedgerHeldGate).
func reportGateRun(t *testing.T, host hostexec.Host, dir string, argv []string) gateRun {
	t.Helper()
	run := costLedgerHeldGate(t, host)
	run.Argv = argv
	run.Dir = dir
	run.Gate = reportGateName
	return run
}

// reportRunGate runs run as a granted gate, timed by a fake clock, and enters its process run in a store, which it
// returns with how the gate ended.
func reportRunGate(t *testing.T, run gateRun) (gateResult, *store.Store) {
	t.Helper()
	st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	clock := newProcessRunClock()
	run.Ledger = gateLedger{ledger: st, now: clock.timed(&run)}
	req := costLedgerRequest(grants.KindStepGate, run.Argv)
	result, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run)
	if err != nil {
		t.Fatalf("runGrantedGate: %v", err)
	}
	return result, st
}

// reportStepRun runs a writing step whose gate is reportGateName, whose source is gateSource, and which runs command in
// its repository. The repository's project file is project. The step's done return is green, so the run ends done. It
// returns the fixture the run was made in, once the run has ended.
func reportStepRun(t *testing.T, project, command, gateSource string) *stepLoopFixture {
	t.Helper()
	dir := stepGitTestRepo(t)
	start := stepGitTestCommit(t, dir, map[string]string{projectFileRel: project})
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := stepDoneScript(t, command)
	configure := stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{})
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		configure(cfg)
		cfg.grant.Kind = grants.KindStepGate
		cfg.gateName = reportGateName
		cfg.gateSource = gateSource
	})
	_, done := f.start(t)
	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)
	if row := f.row(t); row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done for a green gate", row.End)
	}
	return f
}

// reportOnlyRun returns the one process run st holds, and fails the test unless st holds exactly one.
func reportOnlyRun(t *testing.T, st *store.Store) store.ProcessRun {
	t.Helper()
	runs, err := st.ProcessRuns(t.Context(), "")
	if err != nil {
		t.Fatalf("list process runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("process runs recorded = %d, want 1", len(runs))
	}
	return runs[0]
}

// reportByName orders tests by name.
func reportByName(a, b store.ProcessRunTest) int {
	return strings.Compare(a.Name, b.Name)
}

// requireReportTests fails unless the tests run ran in st are want, in any order.
func requireReportTests(t *testing.T, st *store.Store, run store.ProcessRun, want []store.ProcessRunTest) {
	t.Helper()
	_, got, err := st.ProcessRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("read process run %d: %v", run.ID, err)
	}
	slices.SortFunc(got, reportByName)
	wantSorted := slices.Clone(want)
	slices.SortFunc(wantSorted, reportByName)
	if !slices.Equal(got, wantSorted) {
		t.Errorf("tests of process run %d = %+v, want %+v", run.ID, got, wantSorted)
	}
}

// requireReportRun fails unless the process run result entered is the one run st holds, and that run ran the tests
// want.
func requireReportRun(t *testing.T, st *store.Store, result gateResult, want []store.ProcessRunTest) {
	t.Helper()
	run := reportOnlyRun(t, st)
	if result.Run != run.ID {
		t.Fatalf("gate entered process run %d, want the run recorded, %d", result.Run, run.ID)
	}
	requireReportTests(t, st, run, want)
}

// TestProcessRunTestsRecorded checks that a gate with a name, whose project file declares a test report for it, records
// the tests that report names against the process run its end entered. A gate whose report is not declared, is missing
// or is malformed records its run without tests, and a declared report is read from the workspace the gate ran in.
func TestProcessRunTestsRecorded(t *testing.T) {
	t.Parallel()
	t.Run("step gate with a go test -json report records its tests", func(t *testing.T) {
		t.Parallel()
		f := reportStepRun(t, reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath),
			reportWrite(reportPath, reportGoTestJSON), gates.SourceProject)
		requireReportTests(t, f.store, reportOnlyRun(t, f.store), reportTests())
	})
	t.Run("gate the epic's contract defines records its tests", func(t *testing.T) {
		t.Parallel()
		// An epic's contract defines its gates, and a step runs one as its command gate, given as data (see build.Start).
		f := reportStepRun(t, reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath),
			reportWrite(reportPath, reportGoTestJSON), stepGateSourceData)
		requireReportTests(t, f.store, reportOnlyRun(t, f.store), reportTests())
	})
	t.Run("junit report records its tests", func(t *testing.T) {
		t.Parallel()
		dir := reportWorkspace(t, reportProject(reportGateName, testreport.FormatJUnit, reportXMLPath))
		run := reportGateRun(t, gateTestHost(), dir, reportHeldArgv(reportWrite(reportXMLPath, reportJUnit)))
		result, st := reportRunGate(t, run)
		requireReportRun(t, st, result, reportTests())
	})
	t.Run("undeclared gate's run has no tests", func(t *testing.T) {
		t.Parallel()
		// The project declares a report for lint only, so the report unit writes at reportPath is never read.
		dir := reportWorkspace(t, reportProject("lint", testreport.FormatGoTestJSON, reportPath))
		run := reportGateRun(t, gateTestHost(), dir, reportHeldArgv(reportWrite(reportPath, reportGoTestJSON)))
		result, st := reportRunGate(t, run)
		requireReportRun(t, st, result, nil)
	})
	t.Run("declared report missing leaves the run without tests", func(t *testing.T) {
		t.Parallel()
		dir := reportWorkspace(t, reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath))
		run := reportGateRun(t, gateTestHost(), dir, reportHeldArgv("true"))
		result, st := reportRunGate(t, run)
		requireReportRun(t, st, result, nil)
	})
	t.Run("malformed report leaves the run without tests", func(t *testing.T) {
		t.Parallel()
		dir := reportWorkspace(t, reportProject(reportGateName, testreport.FormatJUnit, reportXMLPath))
		truncated := `<testsuites><testsuite name="example.com/unit"><testcase name="TestAdd"`
		run := reportGateRun(t, gateTestHost(), dir, reportHeldArgv(reportWrite(reportXMLPath, truncated)))
		result, st := reportRunGate(t, run)
		requireReportRun(t, st, result, nil)
	})
	t.Run("gate's environment carries ORRERY_GATE_REPORT", func(t *testing.T) {
		t.Parallel()
		dir := reportWorkspace(t, reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath))
		host := &reportHost{Host: gateTestHost(), report: reportPath}
		run := reportGateRun(t, host, dir, reportHeldArgv(reportWrite(reportPath, reportGoTestJSON)))
		// orreryd's own environment names a report path too, which the gate must not run with.
		run.Environ = append(run.Environ, runinfo.ReportEnv+"=inherited")
		result, st := reportRunGate(t, run)
		requireReportRun(t, st, result, reportTests())
		if len(host.envs) != 1 {
			t.Fatalf("launches = %d, want 1", len(host.envs))
		}
		var named []string
		for _, entry := range host.envs[0] {
			if strings.HasPrefix(entry, runinfo.ReportEnv+"=") {
				named = append(named, entry)
			}
		}
		if want := []string{runinfo.ReportEnv + "=" + reportPath}; !slices.Equal(named, want) {
			t.Errorf("gate environment names %q, want %q once", named, want)
		}
	})
	t.Run("stale file at the declared path is removed before launch", func(t *testing.T) {
		t.Parallel()
		dir := reportWorkspace(t, reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath))
		// A report left from an earlier run holds tests this run did not run.
		reportWriteFile(t, filepath.Join(dir, reportPath), reportGoTestJSON)
		host := &reportHost{Host: gateTestHost(), report: reportPath}
		run := reportGateRun(t, host, dir, reportHeldArgv("true"))
		result, st := reportRunGate(t, run)
		if !slices.Equal(host.existed, []bool{false}) {
			t.Errorf("report present at each launch = %v, want it removed before the one launch", host.existed)
		}
		requireReportRun(t, st, result, nil)
	})
	t.Run("node check of a named gate records its tests", func(t *testing.T) {
		t.Parallel()
		f := nodeCheckSetup(t)
		commit := stepGitTestCommit(t, f.repo, map[string]string{
			projectFileRel: reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath),
		})
		check := nodeCheckOf(commit, 60, "/bin/sh", "-c", reportWrite(reportPath, reportGoTestJSON))
		check.Gate = reportGateName
		if _, err := f.checks.Run(t.Context(), check); err != nil {
			t.Fatalf("Run: %v", err)
		}
		nodeCheckEnded(t, f.ended)
		if got := nodeCheckStored(t, f.st); got.NotRun != "" || got.Exit != 0 {
			t.Fatalf("stored check = %+v, want it run with exit 0", got)
		}
		requireReportTests(t, f.st, reportOnlyRun(t, f.st), reportTests())
	})
}

// RecordProcessRunTests implements GateCostLedger for costLedgerFake, which keeps no tests. A gate that declares a
// report under the fake logs the refusal and records no tests; the tests in this file record them in a store.
func (*costLedgerFake) RecordProcessRunTests(context.Context, int64, []store.ProcessRunTest) error {
	return errors.New("costLedgerFake keeps no process run tests")
}

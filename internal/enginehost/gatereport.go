package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/runinfo"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

// gateDeclared returns the test report that the project file of run's workspace declares for run's gate, read through
// run.Host, and the zero Declaration when the gate has no name or declares none. A missing project file declares none.
// A project file that cannot be read or parsed is logged and declares none, so no report is read for the gate.
func gateDeclared(ctx context.Context, run gateRun) testreport.Declaration {
	if run.Gate == "" {
		return testreport.Declaration{}
	}
	path := filepath.Join(run.Dir, projectFileRel)
	readCtx, cancel := context.WithTimeout(ctx, clearTimeout)
	defer cancel()
	data, err := run.Host.ReadFile(readCtx, path)
	if errors.Is(err, fs.ErrNotExist) {
		return testreport.Declaration{}
	}
	if err != nil {
		run.Ledger.log().WarnContext(ctx, "gate project file not read", "gate", run.Gate, "path", path, "err", err)
		return testreport.Declaration{}
	}
	decls, err := testreport.Declared(path, data)
	if err != nil {
		run.Ledger.log().WarnContext(ctx, "gate project file not parsed", "gate", run.Gate, "err", err)
		return testreport.Declaration{}
	}
	return decls[run.Gate]
}

// prepareGateReport returns the test report run's gate declares, after the file left at its path in run's workspace is
// removed, so the report read once the gate ends is the run's own. It returns the zero Declaration, which reads no
// report, when the gate declares none, or when the file left there cannot be removed: the failure is logged.
func prepareGateReport(ctx context.Context, run gateRun) testreport.Declaration {
	decl := gateDeclared(ctx, run)
	if decl.Path == "" {
		return decl
	}
	path := filepath.Join(run.Dir, decl.Path)
	removeCtx, cancel := context.WithTimeout(ctx, clearTimeout)
	defer cancel()
	if err := run.Host.Remove(removeCtx, path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		run.Ledger.log().WarnContext(ctx, "gate report left in place not removed",
			"gate", run.Gate, "path", path, "err", err)
		return testreport.Declaration{}
	}
	return decl
}

// gateReportEnviron returns environ without its runinfo.ReportEnv entries, then with runinfo.ReportEnv set to the path
// report declares when report is declared. So a gate never runs with a report path that orreryd's own environment
// carries.
func gateReportEnviron(environ []string, report testreport.Declaration) []string {
	kept := make([]string, 0, len(environ)+1)
	for _, entry := range environ {
		if name, _, _ := strings.Cut(entry, "="); name == runinfo.ReportEnv {
			continue
		}
		kept = append(kept, entry)
	}
	if report.Path == "" {
		return kept
	}
	return append(kept, runinfo.ReportEnv+"="+report.Path)
}

// recordGateReport records the tests in the report result's gate declared, against the process run result entered (see
// gateLedger.record). It reads the report through run.Host in run.Dir. It does nothing when the ledger entered no run
// or the gate declared no report. A report that is missing, unreadable or malformed, and a failed write, are logged,
// and the run stays recorded without tests: nothing here changes the gate's outcome.
func recordGateReport(ctx context.Context, run gateRun, result gateResult) {
	if result.Run == 0 || result.report.Path == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	readCtx, cancel := context.WithTimeout(ctx, clearTimeout)
	defer cancel()
	var tests []testreport.Test
	var err error
	if result.fleetFiles != nil {
		data, ok := result.fleetFiles[result.report.Path]
		if !ok {
			err = fs.ErrNotExist
		} else {
			tests, err = testreport.Read(result.report.Format, data)
		}
	} else {
		tests, err = readGateReport(readCtx, run.Host, run.Dir, result.report)
	}
	if err != nil {
		run.Ledger.log().WarnContext(ctx, "gate report not read",
			"gate", run.Gate, "run", result.Run, "err", err)
		return
	}
	if err = run.Ledger.ledger.RecordProcessRunTests(ctx, result.Run, storeTests(tests)); err != nil {
		run.Ledger.log().WarnContext(ctx, "gate run tests not recorded",
			"gate", run.Gate, "run", result.Run, "err", err)
	}
}

// readGateReport reads the report decl declares under dir on host, and parses it in its declared format.
func readGateReport(
	ctx context.Context, host hostexec.Host, dir string, decl testreport.Declaration,
) ([]testreport.Test, error) {
	path := filepath.Join(dir, decl.Path)
	data, err := host.ReadFile(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("read report %s: %w", path, err)
	}
	tests, err := testreport.Read(decl.Format, data)
	if err != nil {
		return nil, fmt.Errorf("parse report %s: %w", path, err)
	}
	return tests, nil
}

// storeTests returns tests as the store keeps them. A report's outcomes are the store's own: pass, fail and skip.
func storeTests(tests []testreport.Test) []store.ProcessRunTest {
	out := make([]store.ProcessRunTest, 0, len(tests))
	for _, test := range tests {
		out = append(out, store.ProcessRunTest{
			Name: test.Name, Package: test.Package, Duration: test.Duration, Outcome: test.Outcome,
		})
	}
	return out
}

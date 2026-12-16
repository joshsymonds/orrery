package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/engine/capture"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	// A stable, short parent keeps Unix socket paths short and lets the
	// holder reaper find builds left behind by an interrupted invocation.
	goScratch       = "/var/tmp"
	selectedRace    = "selected-race"
	selectedBudget  = "selected-budget"
	selectedSockets = "selected-sockets"
	privateMode     = 0600
	goOK            = v1.ProofRecord_OUTCOME_SUCCEEDED
	goFailed        = v1.ProofRecord_OUTCOME_FAILED
	goMissing       = v1.ProofRecord_OUTCOME_MISSING
	goMixed         = v1.ProofRecord_OUTCOME_MIXED
	goSkipped       = v1.ProofRecord_OUTCOME_SKIPPED
	goConflict      = v1.ProofRecord_OUTCOME_CONTRADICTORY
	allGo           = "./..."
	goWhole         = "go-whole"
	goScans         = "go-scans"
	goTestCmd       = "test"
	cpuRecord       = "test-budget.record"
	budgetLines     = "test-budget.lines"
)

type goRun struct {
	req        Request
	exec       Execute
	obs        *v1.ProofRecord_Observation
	files      *os.Root
	published  *os.Root
	sockets    string
	holders    string
	raceResult *raceMeasurement
	scans      *scanMeasurement
	whole      bool
	tested     bool
	ranBinary  bool
}

func goBatch(
	ctx context.Context,
	req Request,
	recipe proof.Recipe,
	execute Execute,
	scope []Expected,
) (result Result, err error) {
	if scratchErr := capture.OutsideRepository(goScratch); scratchErr != nil {
		return result, fmt.Errorf("go batch scratch directory: %w", scratchErr)
	}
	dir, err := os.MkdirTemp(req.Artifacts, "go-")
	if err != nil {
		return result, fmt.Errorf("private outputs: %w", err)
	}
	// The scratch directory is never part of the attempt's outputs. It is removed on every return path, after the
	// root that holds it is closed below, and os.RemoveAll never follows a symbolic link inside it.
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	files, err := os.OpenRoot(dir)
	if err != nil {
		return result, fmt.Errorf("open outputs: %w", err)
	}
	defer func() { err = errors.Join(err, files.Close()) }()
	artifacts, err := os.OpenRoot(req.Artifacts)
	if err != nil {
		return result, fmt.Errorf("open artifacts: %w", err)
	}
	defer func() { err = errors.Join(err, artifacts.Close()) }()
	sockets, err := os.MkdirTemp(goScratch, "orrery-tmux.")
	if err != nil {
		return result, fmt.Errorf("private sockets: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(sockets)) }()
	// Every package of this run shares one holder build, which holdertest
	// publishes after a successful build and hard-links into each package's
	// private directory. The directory is made here, so no run reuses another
	// run's build of a different source tree or mode, and it is removed when
	// the run ends, whether or not it failed.
	holders, err := os.MkdirTemp(goScratch, "orrery-holder-build.")
	if err != nil {
		return result, fmt.Errorf("private holder build directory: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(holders)) }()
	obs := &v1.ProofRecord_Observation{
		AttemptId:  req.AttemptID,
		ManifestId: req.Manifest.Digest,
		ExitCode:   new(int32),
		Integrity:  goOK,
		Coverage: &v1.ProofRecord_Coverage{
			Kind:  req.Phase,
			Basis: req.Base,
			Gaps:  slices.Clone(req.Manifest.GetCoverage().GetGaps()),
		},
	}
	b := goRun{
		req:       req,
		exec:      execute,
		obs:       obs,
		files:     files,
		published: artifacts,
		sockets:   sockets,
		holders:   holders,
		whole:     recipe.ID == goWhole,
	}
	if err = files.WriteFile(cpuRecord, nil, privateMode); err != nil {
		return result, fmt.Errorf("create CPU record: %w", err)
	}
	b.run(ctx, recipe, scope)
	return Result{Manifest: req.Manifest, Expected: req.Expected, Observation: obs}, nil
}

func (b *goRun) add(id string, state v1.ProofRecord_Outcome, reason string, start int) {
	member := &v1.ProofRecord_Member{
		Name:    id,
		State:   state,
		Reason:  reason,
		Outputs: b.obs.Outputs[start:],
	}
	// Cleanup and other prerequisite records remain diagnostic evidence.
	// Only the requested member can carry its authorized witness.
	for _, item := range b.req.Expected {
		if item.Member == id {
			member.Witness = item.Witness
			break
		}
	}
	b.obs.Members = append(b.obs.Members, member)
	if state != goOK {
		*b.obs.ExitCode = 1
		if b.obs.Integrity == goOK && len(b.obs.Members) == 1 {
			b.obs.Integrity = state
		}
		if b.obs.Integrity != state {
			b.obs.Integrity = goMixed
		}
		b.obs.Coverage.Gaps = append(b.obs.Coverage.Gaps, id+": "+reason)
		return
	}
	if b.obs.Integrity != goOK {
		b.obs.Integrity = goMixed
	}
	if member.Witness != "" {
		b.obs.Coverage.Members = append(b.obs.Coverage.Members, id)
	}
}

// retain publishes one private file of this batch under the attempt's Artifacts root, by its logical name, and records
// a reference to the published bytes. The private copy stays where the batch wrote it, for the batch's own reads.
func (b *goRun) retain(name, kind string) error {
	ref := &v1.ProofRecord_Output{
		Run:       b.req.AttemptID,
		Kind:      kind,
		Name:      name,
		MediaType: "text/plain",
		Integrity: goMissing,
	}
	if strings.HasSuffix(name, ".jsonl") {
		ref.MediaType = "application/x-ndjson"
	}
	b.obs.Outputs = append(b.obs.Outputs, ref)
	size, digest, err := b.publish(name)
	if err != nil {
		return err
	}
	ref.Sha256 = digest
	ref.Size = &size
	ref.Integrity = goOK
	return nil
}

// publish copies a private file into the Artifacts root under the same single-element name, with private mode. The
// create is exclusive, so an entry already there, a symbolic link included, is refused and never followed or
// overwritten. A copy that fails after its create removes that partial file, so no truncated bytes stay under the name.
func (b *goRun) publish(name string) (int64, string, error) {
	if !safeName(name) {
		return 0, "", fmt.Errorf("output name %q is not one file name", name)
	}
	src, err := b.files.Open(name)
	if err != nil {
		return 0, "", fmt.Errorf("open %s: %w", name, err)
	}
	dst, err := b.published.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateMode)
	if err != nil {
		return 0, "", errors.Join(fmt.Errorf("publish %s: %w", name, err), src.Close())
	}
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(dst, h), src)
	if err = errors.Join(err, dst.Close(), src.Close()); err != nil {
		return 0, "", errors.Join(fmt.Errorf("publish %s: %w", name, err), b.published.Remove(name))
	}
	return size, fmt.Sprintf("%x", h.Sum(nil)), nil
}

// safeName reports whether name is one clean file name with no separator.
func safeName(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.Contains(name, "/")
}

func (b *goRun) command(ctx context.Context, name string, argv ...string) error {
	out, err := b.files.Create(name)
	if err != nil {
		return fmt.Errorf("stdout: %w", err)
	}
	diag, err := b.files.Create(name + ".stderr")
	if err != nil {
		return errors.Join(err, out.Close())
	}
	// The run's own holder directory is appended after the inherited
	// environment, which keeps any ORRERY_TEST_HOLDER_DIR the parent carries
	// from reaching the tests.
	env := []string{
		"ORRERY_GATE_REPORT=",
		"TMPDIR=" + goScratch,
		"TMUX_TMPDIR=" + b.sockets,
		"ORRERY_TEST_HOLDER_DIR=" + b.holders,
		"ORRERY_TEST_CPU_FILE=" + filepath.Join(b.files.Name(), cpuRecord),
	}
	err = b.exec(ctx, Command{Argv: argv, Env: env, Stdout: out, Stderr: diag})
	return errors.Join(err, out.Close(), diag.Close(), b.retain(name, "stdout"), b.retain(name+".stderr", "stderr"))
}

func (b *goRun) record(id string, start int, err error) {
	if err != nil {
		b.add(id, goFailed, err.Error(), start)
		return
	}
	if b.scans != nil && (id == scanBudget || id == scanSockets) {
		if state, reason := b.scans.witness(id); state != goOK {
			b.add(id, state, reason, start)
			return
		}
	}
	if b.raceResult != nil &&
		(id == selectedBudget || id == selectedSockets || id == "whole-budget" || id == "whole-sockets") {
		state, reason := b.raceResult.witness(b.req.Expected, id)
		if state != goOK {
			b.add(id, state, "race prerequisite: "+reason, start)
			return
		}
	}
	b.add(id, goOK, "", start)
}

// Each consumer checks its own named tests against the same complete
// stream. A missing name on one consumer cannot invalidate another.
type raceMeasurement struct {
	start    int
	packages []string
	report   *goReport
	err      error
}

func (m *raceMeasurement) witness(expected []Expected, id string) (v1.ProofRecord_Outcome, string) {
	for _, item := range expected {
		if item.Member != id {
			continue
		}
		if id == "whole-sockets" || id == "whole-budget" {
			item.Packages = m.packages
		}
		if slices.Equal(m.packages, item.Packages) {
			return m.report.result(item, "", m.err)
		}
	}
	return goMissing, "different package selection"
}

// Use only the scheduled scope. A standalone diagnostic never defaults
// to all packages or borrows a result from another attempt.
func (b *goRun) selectedPrerequisite() *Expected {
	for _, item := range b.req.Expected {
		if (item.Member == selectedBudget || item.Member == selectedSockets) && validPackages(item.Packages) {
			return &Expected{Member: selectedRace, Packages: item.Packages}
		}
	}
	return nil
}

func (b *goRun) run(ctx context.Context, recipe proof.Recipe, scope []Expected) {
	for _, id := range []string{"reap-test-tmux", "reap-test-holders"} {
		start := len(b.obs.Outputs)
		b.record(id, start, b.command(ctx, id, "just", id))
	}
	if recipe.ID == goScans {
		b.runScans(ctx, recipe, scope)
		return
	}
	var race *Expected
	var budget, sockets string
	for i, expected := range b.req.Expected {
		switch {
		case strings.HasSuffix(expected.Member, "-lint"):
			b.lint(ctx, expected)
		case strings.HasSuffix(expected.Member, "-budget"):
			budget = expected.Member
		case strings.HasSuffix(expected.Member, "-sockets"):
			sockets = expected.Member
		case strings.HasSuffix(expected.Member, "-race"):
			race = &b.req.Expected[i]
		}
	}
	if recipe.ID == selectedRecipe && race == nil {
		race = b.selectedPrerequisite()
	}
	if b.whole && race == nil && b.needsWhole() {
		race = &Expected{Member: "whole-race"}
	}
	if race != nil {
		b.race(ctx, *race)
	}
	b.finish(ctx, budget, sockets)
}

func (b *goRun) finish(ctx context.Context, budget, sockets string) {
	if !b.tested {
		for _, id := range []string{budget, sockets} {
			if id != "" {
				b.add(id, goMissing, "no test execution", len(b.obs.Outputs))
			}
		}
		return
	}
	if sockets != "" {
		start := len(b.obs.Outputs)
		if b.raceResult != nil {
			start = b.raceResult.start
		} else if b.scans != nil {
			start = b.scans.start
		}
		b.record(sockets, start, b.checkSockets())
	}
	b.budget(ctx, budget)
}

func (b *goRun) budget(ctx context.Context, budget string) {
	if budget != "" {
		start := len(b.obs.Outputs)
		err := b.command(
			ctx,
			budget,
			"scripts/test-budget.sh",
			"check",
			"--lines",
			filepath.Join(b.files.Name(), budgetLines),
			filepath.Join(b.files.Name(), cpuRecord),
		)
		err = errors.Join(err, b.retain(cpuRecord, "cpu"), b.retain(budgetLines, "budget"))
		refs := b.obs.Outputs
		if err == nil && (refs[len(refs)-1].GetSize() == 0 || (b.ranBinary && refs[len(refs)-2].GetSize() == 0)) {
			b.add(budget, goMissing, "empty CPU record or budget lines", start)
			return
		}
		b.record(budget, start, err)
	} else {
		start := len(b.obs.Outputs)
		if err := b.retain(cpuRecord, "cpu"); err != nil {
			b.record("cpu-record", start, err)
		}
	}
}

func (b *goRun) needsWhole() bool {
	return b.wants("whole-budget") || b.wants("whole-sockets") || b.wants(profileID) || b.wants(floorID)
}

func (b *goRun) wants(id string) bool {
	return slices.ContainsFunc(b.req.Expected, func(expected Expected) bool { return expected.Member == id })
}

func validPackages(pkgs []string) bool {
	for _, p := range pkgs {
		if !strings.HasPrefix(p, "./") || !filepath.IsLocal(p) || strings.ContainsAny(p, " \t\n\x00") {
			return false
		}
	}
	return len(pkgs) > 0
}

func (b *goRun) lint(ctx context.Context, expected Expected) {
	start := len(b.obs.Outputs)
	pkgs := expected.Packages
	if b.whole || slices.Contains(pkgs, allGo) {
		pkgs = nil
	} else if !validPackages(pkgs) {
		b.add(expected.Member, goMissing, "unresolved lint packages", start)
		return
	}
	b.record(expected.Member, start, b.command(ctx, expected.Member, append([]string{"scripts/lint.sh"}, pkgs...)...))
}

func (b *goRun) checkSockets() error {
	entries, err := os.ReadDir(filepath.Join(b.sockets, fmt.Sprintf("tmux-%d", os.Getuid())))
	if !b.whole && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("tmux directory: %w", err)
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSocket != 0 {
			return fmt.Errorf("leftover tmux socket %s", entry.Name())
		}
	}
	return nil
}

func (b *goRun) test(ctx context.Context, id string, args ...string) (*goReport, error) {
	argv := []string{
		"go",
		goTestCmd,
		"-json",
		"-exec",
		filepath.Join(b.req.Root, "scripts/test-deadline.sh"),
		"-timeout=8m",
		"-count=1",
		"-race",
		"-artifacts",
		"-outputdir",
		b.files.Name(),
	}
	if b.whole {
		argv = append(
			argv,
			"-covermode=atomic",
			"-coverpkg=./...",
			"-coverprofile="+filepath.Join(b.files.Name(), rawProfile),
		)
	}
	name := id + ".jsonl"
	start := len(b.obs.Outputs)
	err := b.command(ctx, name, append(argv, args...)...)
	b.tested = true
	report := readGoReport(b.files, name)
	b.ranBinary = b.ranBinary || len(report.hasTests) > 0
	if report.err != nil {
		b.obs.Truncated = true
		if len(b.obs.Outputs) > start {
			b.obs.Outputs[start].Integrity = goMixed
		}
	}
	for _, detail := range report.details {
		detail.Outputs = b.obs.Outputs[start:]
	}
	b.obs.Members = append(b.obs.Members, report.details...)
	return report, err
}

func (b *goRun) race(ctx context.Context, expected Expected) {
	start := len(b.obs.Outputs)
	pkgs := expected.Packages
	if b.whole {
		pkgs = []string{allGo}
	}
	if !validPackages(pkgs) {
		b.add(expected.Member, goMissing, "unresolved race packages", start)
		return
	}
	report, err := b.test(ctx, expected.Member, pkgs...)
	if b.whole || expected.Member == selectedRace {
		b.raceResult = &raceMeasurement{start: start, packages: pkgs, report: report, err: err}
	}
	if len(expected.Packages) == 0 {
		expected.Packages = pkgs
	}
	state, reason := report.result(expected, "", err)
	id := expected.Member
	if id == selectedRace && !b.wants(id) {
		// The run is evidence for the requested checks. Never claim that
		// the independently authorized race witness was discharged.
		id = "selected-race-prerequisite"
	}
	b.add(id, state, reason, start)
	b.broadScans(report, pkgs, start)
	if b.whole {
		b.coverage(ctx, state == goOK)
	}
}

package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	privateMode = 0600
	goOK        = v1.ProofRecord_OUTCOME_SUCCEEDED
	goFailed    = v1.ProofRecord_OUTCOME_FAILED
	goMissing   = v1.ProofRecord_OUTCOME_MISSING
	goMixed     = v1.ProofRecord_OUTCOME_MIXED
	goSkipped   = v1.ProofRecord_OUTCOME_SKIPPED
	goConflict  = v1.ProofRecord_OUTCOME_CONTRADICTORY
	allGo       = "./..."
	goWhole     = "go-whole"
	goScans     = "go-scans"
	goTestCmd   = "test"
	cpuRecord   = "test-budget.record"
	budgetLines = "test-budget.lines"
)

type goRun struct {
	req       Request
	exec      Execute
	obs       *v1.ProofRecord_Observation
	files     *os.Root
	sockets   string
	whole     bool
	tested    bool
	ranBinary bool
}

func goBatch(ctx context.Context, req Request, recipe proof.Recipe, execute Execute) (result Result, err error) {
	dir, err := os.MkdirTemp(req.Artifacts, "go-")
	if err != nil {
		return result, fmt.Errorf("private outputs: %w", err)
	}
	files, err := os.OpenRoot(dir)
	if err != nil {
		return result, fmt.Errorf("open outputs: %w", err)
	}
	defer func() { err = errors.Join(err, files.Close()) }()
	sockets, err := os.MkdirTemp("/tmp", "orrery-tmux.")
	if err != nil {
		return result, fmt.Errorf("private sockets: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(sockets)) }()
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
	b := goRun{req: req, exec: execute, obs: obs, files: files, sockets: sockets, whole: recipe.ID == goWhole}
	if err = files.WriteFile(cpuRecord, nil, privateMode); err != nil {
		return result, fmt.Errorf("create CPU record: %w", err)
	}
	b.run(ctx, recipe)
	return Result{Manifest: req.Manifest, Expected: req.Expected, Observation: obs}, nil
}

func (b *goRun) add(id string, state v1.ProofRecord_Outcome, reason string, start int) {
	member := &v1.ProofRecord_Member{
		Name:    id,
		Witness: id,
		State:   state,
		Reason:  reason,
		Outputs: b.obs.Outputs[start:],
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
	} else {
		if b.obs.Integrity != goOK {
			b.obs.Integrity = goMixed
		}
		b.obs.Coverage.Members = append(b.obs.Coverage.Members, id)
	}
}

func (b *goRun) retain(name, kind string) error {
	ref := &v1.ProofRecord_Output{
		Run:       b.req.AttemptID,
		Kind:      kind,
		Name:      filepath.Join(filepath.Base(b.files.Name()), name),
		MediaType: "text/plain",
		Integrity: goMissing,
	}
	if strings.HasSuffix(name, ".jsonl") {
		ref.MediaType = "application/x-ndjson"
	}
	b.obs.Outputs = append(b.obs.Outputs, ref)
	file, err := b.files.Open(name)
	if err != nil {
		return fmt.Errorf("open %s: %w", name, err)
	}
	h := sha256.New()
	size, err := io.Copy(h, file)
	if err = errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("hash %s: %w", name, err)
	}
	ref.Sha256 = fmt.Sprintf("%x", h.Sum(nil))
	ref.Size = &size
	ref.Integrity = goOK
	return nil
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
	env := []string{
		"ORRERY_GATE_REPORT=",
		"TMPDIR=/tmp",
		"TMUX_TMPDIR=" + b.sockets,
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
	b.add(id, goOK, "", start)
}

func (b *goRun) run(ctx context.Context, recipe proof.Recipe) {
	for _, id := range []string{"reap-test-tmux", "reap-test-holders"} {
		start := len(b.obs.Outputs)
		b.record(id, start, b.command(ctx, id, "just", id))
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
		case recipe.ID == goScans:
			b.scan(ctx, recipe, expected)
		case strings.HasSuffix(expected.Member, "-race"):
			race = &b.req.Expected[i]
		}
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
		b.record(sockets, len(b.obs.Outputs), b.checkSockets())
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
	if len(expected.Packages) == 0 {
		expected.Packages = pkgs
	}
	state, reason := report.result(expected, "", err)
	b.add(expected.Member, state, reason, start)
	b.broadScans(report, pkgs, start)
	if b.whole {
		b.coverage(ctx, state == goOK)
	}
}

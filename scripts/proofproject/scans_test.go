package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func applicableReaders() []string {
	return []string{
		hostScan,
		"scan-TestKotlinTestsReadAndroidSuite",
		"scan-TestNodeTestsReadWebSuite",
		"scan-TestRetireNoGambitRecordsClientsCarryNoRecordFields",
	}
}

type scanFixture struct {
	*batchFixture
	applicable                           []Expected
	ran                                  []string
	broken, omitCPU, extraCPU, eventsFor string
}

// Discover against the reviewed catalog. Two readers share a package but
// require different expressions. Unrelated catalog readers stay out.
func scanWork(t *testing.T, ids ...string) *scanFixture {
	t.Helper()
	repo := fixtureRepo(t)
	repo.listing += "example/internal/hostexec|\nexample/internal/guard|\nexample/internal/server|\n"
	repo.write(t, "a/a.go", "package a\nconst Changed=1\n")
	repo.write(t, "android/app/src/test/kotlin/Example.kt", "changed")
	repo.write(t, "web/src/example.ts", "changed")
	result := repo.discover(t, scanRecipe)
	if !slices.Equal(
		result.Manifest.Coverage.Members,
		slices.Concat(applicableReaders(), []string{"scan-sockets", "scan-budget"}),
	) {
		t.Fatal(result.Manifest.Coverage)
	}
	fx := newBatchFixture(t, goScans)
	fx.req.Pin = repo.Pin
	fx.req.Manifest = result.Manifest
	fx.req.Phase = "check-changed"
	for _, r := range repo.Pin.Effective.Recipes {
		if r.ID == goScans {
			fx.recipe = r
		}
	}
	for _, id := range ids {
		for _, item := range result.Expected {
			if item.Member == id {
				fx.req.Expected = append(fx.req.Expected, item)
			}
		}
	}
	return &scanFixture{batchFixture: fx, applicable: result.Expected}
}

func (f *scanFixture) execute(ctx context.Context, cmd Command) error {
	args := cmd.Argv
	if args[0] != "scripts/test-deadline.sh" {
		return f.batchFixture.execute(ctx, cmd)
	}
	if len(args) < 5 || args[1] != "go" || args[2] != "test" || args[len(args)-3] != "-run" ||
		!slices.Contains(args, "-race") ||
		!slices.Contains(args, "-count=1") ||
		!slices.Contains(args, "-artifacts") ||
		slices.Contains(args, allGo) {
		return fmt.Errorf("unexpected argv %v", args)
	}
	pkg, pattern := args[len(args)-1], args[len(args)-2]
	name := strings.TrimSuffix(strings.TrimPrefix(pattern, "^"), "$")
	id := "scan-" + name
	f.ran = append(f.ran, id)
	for _, item := range cmd.Env {
		if dir, ok := strings.CutPrefix(item, "TMUX_TMPDIR="); ok {
			f.sockets = dir
		}
	}
	dir := args[slices.Index(args, "-outputdir")+1]
	if f.leak && len(f.ran) == 1 {
		sockDir := filepath.Join(f.sockets, fmt.Sprintf("tmux-%d", os.Getuid()))
		if err := os.MkdirAll(sockDir, 0700); err != nil {
			return err
		}
		sock, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(sockDir, "left"), Net: "unix"})
		if err != nil {
			return err
		}
		sock.SetUnlinkOnClose(false)
		if closeErr := sock.Close(); closeErr != nil {
			return closeErr
		}
	}
	if !slices.ContainsFunc(
		f.recipe.Members,
		func(m proof.Member) bool { return m.ID == id && m.Selector == pkg+" "+pattern },
	) {
		return fmt.Errorf("unexpected selector %s %s", pkg, pattern)
	}
	if id != f.omitCPU {
		file, err := os.OpenFile(filepath.Join(dir, cpuRecord), os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(file, strings.TrimPrefix(pkg, "./"), "1.00")
		if err == nil && id == f.extraCPU {
			_, err = fmt.Fprintln(file, strings.TrimPrefix(pkg, "./"), "2.00")
		}
		if writeErr := errors.Join(err, file.Close()); writeErr != nil {
			return writeErr
		}
	}
	action := "pass"
	if f.broken == id {
		action = "fail"
	}
	events := strings.NewReplacer(hostPath, importPath(pkg), "TestHostSeam", name, `"pass"`, `"`+action+`"`).
		Replace(passedHost)
	if f.eventsFor == id {
		events = strings.SplitN(events, "\n", 2)[0] + "\n"
	}
	_, err := io.WriteString(cmd.Stdout, events)
	if action == "fail" {
		return errors.Join(err, errors.New("scan command failed"))
	}
	return err
}

func (f *scanFixture) measure(t *testing.T) *v1.ProofRecord_Observation {
	t.Helper()
	result, err := goBatch(t.Context(), f.req, f.recipe, f.execute, f.applicable)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Expected) != len(f.req.Expected) {
		t.Fatal("changed scheduled set")
	}
	return result.Observation
}

func TestScanDiagnostics(t *testing.T) {
	for _, ids := range [][]string{
		{"scan-sockets"}, {"scan-budget"}, {"scan-sockets", "scan-budget"},
		{applicableReaders()[2], "scan-sockets", "scan-budget"},
		{hostScan, "scan-budget"},
		{hostScan, applicableReaders()[1], "scan-sockets"},
		slices.Concat(applicableReaders(), []string{"scan-sockets", "scan-budget"}),
	} {
		t.Run(strings.Join(ids, "+"), func(t *testing.T) {
			f := scanWork(t, ids...)
			obs := f.measure(t)
			if !slices.Equal(f.ran, applicableReaders()) {
				t.Fatalf("ran %v, want exactly %v", f.ran, applicableReaders())
			}
			if len(obs.Coverage.Members) != len(ids) {
				t.Fatalf("unexpected evidence credit: %q", obs.Coverage.Members)
			}
			if obs.GetExitCode() != 0 || obs.Truncated {
				t.Fatal(obs.Coverage.Gaps)
			}
			for _, id := range ids {
				m := wantGo(t, obs, id, goOK)
				if m.Witness != id || len(m.Outputs) == 0 {
					t.Fatalf("unlinked witness %s", id)
				}
			}
			for _, id := range applicableReaders() {
				if !slices.Contains(ids, id) &&
					(slices.Contains(obs.Coverage.Members, id) || slices.ContainsFunc(obs.Members, func(m *v1.ProofRecord_Member) bool { return m.Name == id })) {
					t.Fatalf("unscheduled credit %s", id)
				}
			}
		})
	}
}

func TestWholeDiagnosticIncomplete(t *testing.T) {
	fx := newBatchFixture(t, goWhole, "whole-sockets", "whole-budget")
	fx.events = strings.SplitN(passedHost, "\n", 2)[0] + "\n"
	obs := fx.run(t)
	wantGo(t, obs, "whole-budget", goMissing)
	wantGo(t, obs, "whole-sockets", goMissing)
}

func TestScanDiagnosticFailures(t *testing.T) {
	for _, tc := range []struct {
		name            string
		change          func(*scanFixture)
		sockets, budget v1.ProofRecord_Outcome
	}{
		{"leak", func(f *scanFixture) { f.leak = true }, goFailed, goOK},
		{"missing CPU from second guard reader", func(f *scanFixture) { f.omitCPU = applicableReaders()[2] }, goOK, goMissing},
		{"two lines for first guard cannot cover second", func(f *scanFixture) { f.extraCPU = applicableReaders()[1]; f.omitCPU = applicableReaders()[2] }, goOK, goMissing},
		{"missing budget lines", func(f *scanFixture) { f.emptyBudget = true }, goOK, goMissing},
		{"broken prerequisite", func(f *scanFixture) { f.broken = applicableReaders()[1] }, goFailed, goFailed},
		{"missing terminal", func(f *scanFixture) { f.eventsFor = applicableReaders()[3] }, goMissing, goMissing},
		{"required name", func(f *scanFixture) { f.applicable[1].Tests = append(f.applicable[1].Tests, "TestAbsent") }, goMissing, goMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := scanWork(t, hostScan, "scan-sockets", "scan-budget")
			tc.change(f)
			obs := f.measure(t)
			if !slices.Equal(f.ran, applicableReaders()) || obs.GetExitCode() == 0 || obs.Integrity != goMixed {
				t.Fatal("lost a failure or stopped other readers", obs.Coverage)
			}
			wantGo(t, obs, hostScan, goOK)
			wantGo(t, obs, "scan-sockets", tc.sockets)
			wantGo(t, obs, "scan-budget", tc.budget)
			if f.eventsFor != "" && !obs.Truncated {
				t.Fatal("lost truncation")
			}
			if f.broken != "" {
				wantGo(t, obs, "test:"+goModule+"/internal/guard/TestKotlinTestsReadAndroidSuite", goFailed)
			}
		})
	}
}

func TestScanDiagnosticScope(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*scanFixture)
	}{
		{"unverified subset", func(f *scanFixture) { f.applicable = nil }},
		{"missing manifest readers", func(f *scanFixture) { f.req.Manifest.Coverage.Members = nil }},
		{"diagnostics only", func(f *scanFixture) {
			f.applicable = f.applicable[4:]
			f.req.Manifest.Coverage.Members = f.req.Manifest.Coverage.Members[4:]
		}},
		{"duplicate member", func(f *scanFixture) { f.applicable[1] = f.applicable[0]; f.req.Manifest.Coverage.Members[1] = hostScan }},
		{"duplicate selector", func(f *scanFixture) {
			for _, member := range f.recipe.Members {
				if member.ID == hostScan {
					f.recipe.Members = append(f.recipe.Members, member)
					return
				}
			}
		}},
		{"reader missing", func(f *scanFixture) {
			f.recipe.Members = slices.DeleteFunc(f.recipe.Members, func(m proof.Member) bool { return m.ID == hostScan })
		}},
		{"missing pattern", func(f *scanFixture) { f.applicable[1].Tests = nil }},
		{"different package", func(f *scanFixture) { f.applicable[0].Packages = []string{allGo} }},
		{"different witness", func(f *scanFixture) { f.applicable[0].Witness = "not-approved" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := scanWork(t, "scan-sockets", "scan-budget")
			tc.edit(f)
			obs := f.measure(t)
			if len(f.ran) != 0 || obs.GetExitCode() == 0 {
				t.Fatal("guessed scope", f.ran)
			}
			wantGo(t, obs, "scan-budget", goMissing)
			wantGo(t, obs, "scan-sockets", goMissing)
		})
	}
	t.Run("reader alone", func(t *testing.T) {
		f := scanWork(t, applicableReaders()[1])
		wantGo(t, f.measure(t), applicableReaders()[1], goOK)
		if !slices.Equal(f.ran, []string{applicableReaders()[1]}) {
			t.Fatal(f.ran)
		}
	})
}

// Only the fixture has these test packages. Its two reapers are inert.
// The deadline wrapper and budget checker are the project's real scripts.
func scanModule(t *testing.T) discoveryRepo {
	t.Helper()
	repo := fixtureRepo(t)
	repo.write(t, "go.mod", "module "+goModule+"\n\ngo 1.25\n")
	repo.write(t, "justfile", "reap-test-tmux:\n    true\nreap-test-holders:\n    true\n")
	repo.write(t, "testdata/test-budget.json", "{}")
	for _, file := range []string{"scripts/test-deadline.sh", "scripts/test-budget.sh"} {
		data, err := os.ReadFile(filepath.Join("../..", file))
		if err != nil {
			t.Fatal(err)
		}
		repo.write(t, file, string(data))
		if err = os.Chmod(filepath.Join(repo.Root, file), 0700); err != nil {
			t.Fatal(err)
		}
	}
	repo.git(t, "add", ".")
	repo.git(
		t,
		"-c",
		"user.name=test",
		"-c",
		"user.email=test@example.org",
		"commit",
		"--no-gpg-sign",
		"-qm",
		"fixture",
	)
	names := applicableReaders()
	for pkg, ids := range map[string][]string{"hostexec": names[:1], "guard": names[1:3], "server": names[3:]} {
		source := "package " + pkg + "\nimport \"testing\"\nfunc TestUnscheduled(t *testing.T){t.Fatal(\"widened selector\")}\n"
		for _, id := range ids {
			source += "func " + strings.TrimPrefix(id, "scan-") + "(t *testing.T){}\n"
		}
		repo.write(t, "internal/"+pkg+"/a_test.go", source)
	}
	repo.write(t, "web/src/change.ts", "changed")
	repo.write(t, "android/app/src/test/kotlin/Example.kt", "changed")
	return repo
}

// Recheck includes the entire initial inventory. Only the sealed discovery
// for this checkout supplies additional readers to the batch.
func TestScanDiagnosticRuntime(t *testing.T) {
	repo := scanModule(t)
	req := repo.Request
	req.Phase = "check-changed"
	for _, o := range req.Pin.Effective.Obligations {
		if o.Recipe == goScans && slices.Contains(o.Scope.Phases, req.Phase) {
			for _, w := range o.Witnesses {
				req.Expected = append(req.Expected, Expected{Member: w.Member, Witness: w.ID, Obligation: o.ID})
			}
		}
	}
	recipe, err := req.validate([]string{"discover", goScans})
	if err != nil {
		t.Fatal(err)
	}
	result, err := discover(t.Context(), req, recipe, local(req.Root))
	if err != nil {
		t.Fatal(err)
	}
	req.Manifest = result.Manifest
	if err = proof.SealRecipe(req.Manifest); err != nil {
		t.Fatal(err)
	}
	req.Recheck = req.Expected
	req.Expected = nil
	for _, item := range result.Expected {
		if item.Member == scanBudget {
			req.Expected = append(req.Expected, item)
		}
	}
	req.AttemptID = "diagnostic"
	s := stages{goBatch: goBatch}
	var out bytes.Buffer
	if err = s.dispatch(t.Context(), []string{"run", goScans}, encoded(t, req), &out); err != nil {
		t.Fatal(err)
	}
	var got Result
	if err = json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var ran []string
	for _, ref := range got.Observation.Outputs {
		if strings.HasSuffix(ref.Name, ".jsonl") {
			ran = append(ran, strings.TrimSuffix(filepath.Base(ref.Name), ".jsonl"))
		}
	}
	if !slices.Equal(ran, applicableReaders()) || got.Observation.GetExitCode() != 0 || len(got.Expected) != 1 ||
		!slices.Equal(got.Observation.Coverage.Members, []string{scanBudget}) {
		t.Fatalf("ran %v, coverage %v, discovery %v", ran, got.Observation.Coverage, req.Manifest.Coverage)
	}
	repo.write(t, "README.md", "new reader")
	s.goBatch = nil // A stale manifest must never reach execution.
	if err = s.dispatch(
		t.Context(),
		[]string{"run", goScans},
		encoded(t, req),
		io.Discard,
	); !errors.Is(
		err,
		proof.ErrStale,
	) {
		t.Fatalf("scope drift: %v", err)
	}
}

package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	hostPkg    = "./internal/hostexec"
	hostPath   = goModule + "/internal/hostexec"
	hostScan   = "scan-TestHostSeam"
	passedHost = `{"Action":"run","Package":"` + hostPath + `","Test":"TestHostSeam"}
{"Action":"pass","Package":"` + hostPath + `","Test":"TestHostSeam"}
{"Action":"pass","Package":"` + hostPath + `"}
`
	atomicSample = "mode: atomic\nmod/cmd/a.go:1.1,1.2 1 0\nmod/internal/gen/b.go:1.1,1.2 1 0\nmod/x.go:1.1,1.2 5 1\n"
)

type batchFixture struct {
	req                     Request
	recipe                  proof.Recipe
	events, profile, total  string
	calls                   [][]string
	dir, sockets            string
	holders                 []string
	holderMode              fs.FileMode
	holderErr               error
	fail, leak, emptyBudget bool
}

func newBatchFixture(t *testing.T, id string, ids ...string) *batchFixture {
	t.Helper()
	scan := proof.Recipe{ID: goScans, Members: []proof.Member{{ID: hostScan, Selector: hostPkg + " ^TestHostSeam$"}}}
	req := Request{
		Root:      t.TempDir(),
		Artifacts: t.TempDir(),
		AttemptID: "attempt",
		Manifest:  &v1.ProofRecord_Manifest{Digest: "manifest"},
	}
	req.Pin.Effective.Recipes = []proof.Recipe{scan}
	for _, name := range ids {
		req.Expected = append(
			req.Expected,
			Expected{Member: name, Witness: name, Obligation: name, Packages: []string{hostPkg}},
		)
	}
	return &batchFixture{
		req:     req,
		recipe:  proof.Recipe{ID: id, Members: scan.Members},
		events:  passedHost,
		profile: atomicSample,
		total:   "total: (statements) 80.0%\n",
	}
}

func (fx *batchFixture) execute(_ context.Context, cmd Command) error {
	args := cmd.Argv
	fx.calls = append(fx.calls, args)
	switch args[0] {
	case "just", "scripts/lint.sh":
		return nil
	case "scripts/test-budget.sh":
		if fx.emptyBudget {
			return os.WriteFile(args[3], nil, 0600)
		}
		return os.WriteFile(args[3], []byte("test-budget: over twice its baseline\n"), 0600)
	case "go":
		if args[1] == "tool" {
			if args[3] != "-func="+filepath.Join(fx.dir, filteredProfile) {
				return fmt.Errorf("wrong coverage input")
			}
			_, err := io.WriteString(cmd.Stdout, fx.total)
			return err
		}
		return fmt.Errorf("unwrapped test batch %v", args)
	case "scripts/test-deadline.sh":
		fx.dir = args[slices.Index(args, "-outputdir")+1]
		for _, item := range cmd.Env {
			if path, ok := strings.CutPrefix(item, "TMUX_TMPDIR="); ok {
				fx.sockets = path
			}
		}
		fx.recordHolders(cmd.Env)
		if err := fx.outputs(cmd); err != nil {
			return err
		}
		_, err := io.WriteString(cmd.Stdout, fx.events)
		if fx.fail {
			return errors.Join(err, errors.New("test failure"))
		}
		return err
	default:
		return fmt.Errorf("unexpected argv %v", args)
	}
}

// recordHolders keeps every holder directory a go test call was given, and
// whether it existed as a private directory when the call ran.
func (fx *batchFixture) recordHolders(env []string) {
	for _, dir := range envValues(env, "ORRERY_TEST_HOLDER_DIR") {
		fx.holders = append(fx.holders, dir)
		info, err := os.Stat(dir)
		if err == nil && !info.IsDir() {
			err = errors.New("not a directory")
		}
		fx.holderErr = err
		if err == nil {
			fx.holderMode = info.Mode().Perm()
		}
	}
}

func envValues(env []string, key string) []string {
	var values []string
	for _, item := range env {
		if value, ok := strings.CutPrefix(item, key+"="); ok {
			values = append(values, value)
		}
	}
	return values
}

func (fx *batchFixture) outputs(cmd Command) error {
	if fx.sockets == "" || !slices.Contains(cmd.Env, "TMPDIR="+goScratch) ||
		!slices.Contains(cmd.Env, "ORRERY_TEST_CPU_FILE="+filepath.Join(fx.dir, cpuRecord)) {
		return fmt.Errorf("missing environment")
	}
	sockDir := filepath.Join(fx.sockets, fmt.Sprintf("tmux-%d", os.Getuid()))
	if err := os.MkdirAll(sockDir, 0700); err != nil {
		return err
	}
	if fx.leak {
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(sockDir, "left"), Net: "unix"})
		if err != nil {
			return err
		}
		listener.SetUnlinkOnClose(false)
		if err := listener.Close(); err != nil {
			return err
		}
	}
	for _, arg := range cmd.Argv {
		if name, ok := strings.CutPrefix(arg, "-coverprofile="); ok && fx.profile != "" {
			if err := os.WriteFile(name, []byte(fx.profile), 0600); err != nil {
				return err
			}
		}
	}
	return os.WriteFile(filepath.Join(fx.dir, cpuRecord), []byte("internal/hostexec 10.0\n"), 0600)
}

func (fx *batchFixture) run(t *testing.T) *v1.ProofRecord_Observation {
	t.Helper()
	result, err := goBatch(t.Context(), fx.req, fx.recipe, fx.execute, nil)
	if err != nil {
		t.Fatal(err)
	}
	return result.Observation
}

func wantGo(
	t *testing.T,
	obs *v1.ProofRecord_Observation,
	id string,
	state v1.ProofRecord_Outcome,
) *v1.ProofRecord_Member {
	t.Helper()
	for _, member := range obs.Members {
		if member.Name == id {
			if member.State != state {
				t.Fatalf("%s got %s (%s), want %s", id, member.State, member.Reason, state)
			}
			return member
		}
	}
	t.Fatalf("missing %s", id)
	return nil
}

func TestCoverageGoBatch(t *testing.T) {
	t.Run("whole_profile", func(t *testing.T) {
		fx := newBatchFixture(
			t,
			goWhole,
			"whole-lint",
			"whole-race",
			profileID,
			floorID,
			"whole-sockets",
			"whole-budget",
		)
		fx.events += `{"Package":"other","Action":"output","Output":"\tother\t\tcoverage: 0.0% of statements\n"}
{"Package":"other","Action":"pass"}
`
		obs := fx.run(t)
		wantGo(t, obs, "whole-lint", goOK)
		wantGo(t, obs, "whole-race", goOK)
		wantGo(t, obs, profileID, goOK)
		wantGo(t, obs, floorID, goOK)
		wantGo(t, obs, "whole-sockets", goOK)
		wantGo(t, obs, "whole-budget", goOK)
		races := 0
		for _, argv := range fx.calls {
			if slices.Contains(argv, "-race") {
				races++
			}
		}
		if races != 1 {
			t.Fatalf("expected one shared race prerequisite, got %d", races)
		}
		got, err := os.ReadFile(filepath.Join(fx.dir, filteredProfile))
		if err != nil || string(got) != "mode: atomic\nmod/x.go:1.1,1.2 5 1\n" {
			t.Fatalf("filtered %q %v", got, err)
		}
		if !slices.Equal(fx.calls[2], []string{"scripts/lint.sh"}) ||
			!slices.Contains(fx.calls[3], "-covermode=atomic") ||
			!slices.Contains(fx.calls[3], "-coverpkg=./...") ||
			!slices.Contains(fx.calls[3], allGo) {
			t.Fatal(fx.calls)
		}
	})
	t.Run("changed_race", func(t *testing.T) {
		for _, pkg := range []string{hostPkg, allGo} {
			fx := newBatchFixture(t, "go-selected", "selected-lint", "selected-race")
			for i := range fx.req.Expected {
				fx.req.Expected[i].Packages = []string{pkg}
			}
			obs := fx.run(t)
			wantGo(t, obs, "selected-race", goOK)
			wantGo(t, obs, hostScan, goOK)
			lint := []string{"scripts/lint.sh"}
			if pkg != allGo {
				lint = append(lint, pkg)
			}
			want := []string{
				"scripts/test-deadline.sh",
				"go",
				"test",
				"-json",
				"-exec",
				filepath.Join(fx.req.Root, "scripts/test-deadline.sh"),
				"-timeout=8m",
				"-count=1",
				"-race",
				"-artifacts",
				"-outputdir",
				fx.dir,
				pkg,
			}
			if !slices.Equal(fx.calls[2], lint) || !slices.Equal(fx.calls[3], want) ||
				slices.Contains(obs.Coverage.Members, floorID) ||
				slices.Contains(obs.Coverage.Members, profileID) {
				t.Fatalf("changed %v %v", fx.calls, obs.Coverage)
			}
		}
	})
	t.Run("missing_scan", func(t *testing.T) {
		for _, events := range []string{"", strings.ReplaceAll(passedHost, "TestHostSeam", "TestHostSeamExtra"), strings.ReplaceAll(passedHost, hostPath, goModule+"/other")} {
			fx := newBatchFixture(t, goScans, hostScan)
			fx.events = events
			wantGo(t, fx.run(t), hostScan, goMissing)
			if !strings.HasSuffix(strings.Join(fx.calls[2], " "), "-run ^TestHostSeam$ "+hostPkg) {
				t.Fatal(fx.calls)
			}
		}
		fx := newBatchFixture(t, goScans, hostScan)
		fx.req.Expected[0].Tests = []string{"^TestHostSeam$"}
		wantGo(t, fx.run(t), hostScan, goOK)
		fx.events = strings.Replace(passedHost, "pass", "skip", 1)
		wantGo(t, fx.run(t), hostScan, goSkipped)
	})
	t.Run("coverage_drop", func(t *testing.T) {
		fx := newBatchFixture(t, goWhole, floorID)
		fx.total = "total: (statements) 79.9%\n"
		obs := fx.run(t)
		wantGo(t, obs, profileID, goOK)
		if !strings.Contains(wantGo(t, obs, floorID, goFailed).Reason, "79.9%") {
			t.Fatal("lost measured total")
		}
		fx.total = "function 100.0%\n"
		wantGo(t, fx.run(t), floorID, goMissing)
		fx.profile = ""
		obs = fx.run(t)
		wantGo(t, obs, profileID, goMissing)
		wantGo(t, obs, floorID, goMissing)
	})
	t.Run("mixed_results", testGoMixed)
	t.Run("budget_and_cleanup", testGoBudget)
	t.Run("isolated_outputs", func(t *testing.T) {
		fx := newBatchFixture(t, "go-selected", "selected-race")
		first := fx.run(t)
		dir, sockets := fx.dir, fx.sockets
		fx.events = ""
		wantGo(t, fx.run(t), "selected-race", goMissing)
		ref := wantGo(t, first, "selected-race", goOK).Outputs[0]
		data, err := os.ReadFile(filepath.Join(fx.req.Artifacts, ref.Name))
		if err != nil || dir == fx.dir || sockets == fx.sockets || string(data) != passedHost ||
			ref.Sha256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Fatalf("sibling %v %v", ref, err)
		}
	})
}

// Go reports the failing build before starting the selected package. Its
// ImportPath can name a test variant or a dependency shared by many packages.
func TestGoBuildFailureBatch(t *testing.T) {
	for _, path := range []string{hostPath + " [" + hostPath + ".test]", goModule + "/internal/dep"} {
		t.Run(path, func(t *testing.T) {
			fx := newBatchFixture(t, selectedRecipe, selectedRace, selectedBudget)
			fx.fail = true
			fx.req.Expected[1].Tests = []string{"TestHostSeam"}
			fx.events = `{"ImportPath":"` + path + `","Action":"build-output","Output":"bad.go:3:32: undefined: unknown\n"}
{"ImportPath":"` + path + `","Action":"build-fail"}
{"Action":"start","Package":"` + hostPath + `"}
{"Action":"output","Package":"` + hostPath + `","Output":"FAIL\t` + hostPath + ` [build failed]\n","OutputType":"frame"}
{"Action":"fail","Package":"` + hostPath + `","Elapsed":0,"FailedBuild":"` + path + `"}
`
			obs := fx.run(t)
			race := wantGo(t, obs, selectedRace, goFailed)
			pkg := wantGo(t, obs, "package:"+hostPath, goFailed)
			wantGo(t, obs, selectedBudget, goMissing)
			wantGo(t, obs, hostScan, goMissing)
			if obs.Truncated || race.Outputs[0].Integrity != goOK || !strings.Contains(pkg.Reason, path) ||
				!strings.Contains(race.Reason, path) || !strings.Contains(race.Reason, hostPath) {
				t.Fatalf("lost build failure: %v %v", pkg, race)
			}
		})
	}
	for _, stream := range []string{
		`{"Action":"build-fail"}` + "\n" + passedHost,
		passedHost + `{"Action":"build-fail","ImportPath":"other"}` + "\n",
		`{"Action":"build-fail","ImportPath":"` + hostPath + `"}
{"Action":"start","Package":"` + hostPath + `"}
`,
	} {
		fx := newBatchFixture(t, selectedRecipe, selectedRace)
		fx.events, fx.fail = stream, true
		obs := fx.run(t)
		wantGo(t, obs, selectedRace, goMissing)
		if !obs.Truncated {
			t.Fatal("accepted incomplete build report", obs)
		}
	}
}

func testGoMixed(t *testing.T) {
	fx := newBatchFixture(t, "go-selected", "selected-race")
	fx.events += `{"Package":"bad","Test":"TestBad","Action":"fail"}
{"Package":"bad","Action":"fail"}
`
	fx.fail = true
	obs := fx.run(t)
	wantGo(t, obs, "test:"+hostPath+"/TestHostSeam", goOK)
	wantGo(t, obs, "package:bad", goFailed)
	wantGo(t, obs, "selected-race", goFailed)
	if obs.Integrity != goMixed || obs.GetExitCode() == 0 {
		t.Fatal(obs)
	}
	fx.fail = false
	wantGo(t, fx.run(t), "selected-race", goConflict)
	fx.events = passedHost + "{"
	obs = fx.run(t)
	wantGo(t, obs, "selected-race", goMissing)
	wantGo(t, obs, "package:"+hostPath, goOK)
	if !obs.Truncated {
		t.Fatal("lost truncated report")
	}
	fx.events = strings.TrimSuffix(passedHost, `{"Action":"pass","Package":"`+hostPath+`"}`+"\n")
	obs = fx.run(t)
	wantGo(t, obs, "selected-race", goMissing)
	if !obs.Truncated {
		t.Fatal("missing package terminator")
	}
	fx.events = passedHost + passedHost
	wantGo(t, fx.run(t), "selected-race", goConflict)
	fx.events = `{"Package":"` + hostPath + `","Action":"output","Output":"?   \t` + hostPath + `\t[no test files]\n"}
{"Package":"` + hostPath + `","Action":"skip"}
`
	obs = fx.run(t)
	wantGo(t, obs, "selected-race", goOK)
	wantGo(t, obs, hostScan, goMissing)
	fx.req.Expected[0].Tests = []string{"TestRequired"}
	wantGo(t, fx.run(t), "selected-race", goMissing)
}

func testGoBudget(t *testing.T) {
	fx := newBatchFixture(t, "go-selected", "selected-race", "selected-budget", "selected-sockets")
	fx.leak = true
	obs := fx.run(t)
	if !slices.Equal(fx.calls[0], []string{"just", "reap-test-tmux"}) ||
		!slices.Equal(fx.calls[1], []string{"just", "reap-test-holders"}) {
		t.Fatal(fx.calls)
	}
	wantGo(t, obs, "reap-test-holders", goOK)
	wantGo(t, obs, "selected-sockets", goFailed)
	member := wantGo(t, obs, "selected-budget", goOK)
	if len(member.Outputs) != 4 || member.Outputs[3].Kind != "budget" || member.Outputs[2].GetSize() == 0 {
		t.Fatal(member)
	}
	if _, err := os.Stat(fx.sockets); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private directory left: %v", err)
	}
	fx.emptyBudget = true
	wantGo(t, fx.run(t), "selected-budget", goMissing)
}

// A batch run gives each go test call one private holder build directory,
// shared by the packages of the run. The directory is removed when the run
// ends, even after a failure, and a value the parent environment carries is
// never the one the tests receive.
func TestGoBatchHolderDirectory(t *testing.T) {
	inherited := t.TempDir()
	t.Setenv("ORRERY_TEST_HOLDER_DIR", inherited)
	for _, tc := range []struct{ recipe, id string }{
		{"go-selected", "selected-race"},
		{goWhole, "whole-race"},
		{goScans, hostScan},
	} {
		t.Run(tc.recipe, func(t *testing.T) {
			fx := newBatchFixture(t, tc.recipe, tc.id)
			wantGo(t, fx.run(t), tc.id, goOK)
			if len(fx.holders) == 0 {
				t.Fatal("go test ran without ORRERY_TEST_HOLDER_DIR")
			}
			dir := fx.holders[0]
			for _, got := range fx.holders {
				if got != dir {
					t.Fatalf("packages of one run got different holder directories: %v", fx.holders)
				}
			}
			if dir == inherited || filepath.Dir(dir) != goScratch {
				t.Fatalf("holder directory %q is inherited or outside %s", dir, goScratch)
			}
			if fx.holderErr != nil || fx.holderMode != fs.FileMode(0o700) {
				t.Fatalf("holder directory during the run: mode %v, %v", fx.holderMode, fx.holderErr)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("holder directory left after the run: %v", err)
			}

			fx.holders = nil
			fx.fail = true
			wantGo(t, fx.run(t), tc.id, goFailed)
			if len(fx.holders) == 0 || fx.holders[0] == dir {
				t.Fatalf("failed run reused holder directory %v", fx.holders)
			}
			if _, err := os.Stat(fx.holders[0]); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("holder directory left after a failed run: %v", err)
			}
		})
	}
}

func TestRequiredGoWitness(t *testing.T) {
	graph := importGraph{packages: map[string]bool{hostPkg: true}}
	for _, tc := range []struct{ name, recipe, id, pkg string }{
		{"selected", selectedRecipe, "selected-race", hostPkg},
		{"whole", goWhole, "whole-race", allPackages},
		{"scan", goScans, hostScan, hostPkg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, test := range []string{"TestRequired", "TestHostSeam", "TestHost.*"} {
				fx := newBatchFixture(t, tc.recipe, tc.id)
				fx.req.Expected[0].Tests = []string{test}
				if tc.name == "selected" && test == "TestRequired" {
					direct := wantGo(t, fx.run(t), tc.id, goMissing)
					t.Logf("direct %s %s", direct.State, direct.Reason)
					fx.req.Artifacts = t.TempDir()
					fx.calls = nil
				}
				fx.req.Expected[0].Packages = []string{"./stale"}
				want := []string{test}
				if tc.recipe == goScans {
					want = append([]string{"^TestHostSeam$"}, test)
					fx.req.Expected[0].Tests = append(fx.req.Expected[0].Tests, "^TestHostSeam$")
				}
				scope := impact{seeds: map[string]bool{hostPkg: true}, hits: map[string]bool{tc.id: true}}
				result := &manifest{Coverage: &v1.ProofRecord_Coverage{}}
				fx.req.Expected = scope.selectMembers(fx.req, fx.recipe, graph, result)
				obs := fx.run(t)
				got := fx.req.Expected[0]
				if !slices.Equal(got.Packages, []string{tc.pkg}) || !slices.Equal(got.Tests, want) {
					t.Errorf("resolved %+v want %v %v", got, tc.pkg, want)
				}
				wantGo(t, obs, "test:"+hostPath+"/TestHostSeam", goOK)
				args := fx.calls[2]
				if tc.recipe == goScans {
					if !strings.HasSuffix(strings.Join(args, " "), "-run ^TestHostSeam$ "+hostPkg) {
						t.Fatal(args)
					}
				} else {
					wantGo(t, obs, hostScan, goOK)
					if slices.Contains(args, "-run") || args[len(args)-1] != tc.pkg {
						t.Fatal(args)
					}
				}
				state := goMissing
				if test == "TestHostSeam" {
					state = goOK
				}
				wantGo(t, obs, tc.id, state)
			}
		})
	}
	t.Run("selected_scope", testRequiredSelectedScope)
}

func testRequiredSelectedScope(t *testing.T) {
	for _, broad := range []bool{false, true} {
		fx := newBatchFixture(t, selectedRecipe, "selected-race")
		fx.req.Expected[0].Tests = []string{"TestRequired"}
		scope := impact{all: broad}
		result := &manifest{Coverage: &v1.ProofRecord_Coverage{}}
		fx.req.Expected = scope.selectMembers(fx.req, fx.recipe, importGraph{}, result)
		if len(fx.req.Expected) != 1 {
			t.Fatal("required witness filtered", result)
		}
		got := wantGo(t, fx.run(t), "selected-race", goMissing)
		if broad {
			if !slices.Equal(fx.req.Expected[0].Packages, []string{allPackages}) ||
				!strings.Contains(got.Reason, "TestRequired") {
				t.Fatal(got)
			}
		} else if got.Reason != "unresolved race packages" {
			t.Fatal(got)
		}
	}
}

func TestWholeMemberEvidence(t *testing.T) {
	fx := newBatchFixture(t, goWhole, "whole-race", floorID, "whole-budget")
	fx.total = "total: (statements) 79.0%\n"
	fx.emptyBudget = true
	result, err := goBatch(t.Context(), fx.req, fx.recipe, fx.execute, nil)
	if err != nil || !result.MemberResults {
		t.Fatalf("unreported independent members: %v %+v", err, result.Observation)
	}
	obs := result.Observation
	wantGo(t, obs, "whole-race", goOK)
	wantGo(t, obs, floorID, goFailed)
	if !slices.Contains(obs.Coverage.Members, floorID) {
		t.Error("lost measured failing floor")
	}
	if slices.Contains(obs.Coverage.Members, "whole-budget") {
		t.Error("missing budget received credit")
	}
}

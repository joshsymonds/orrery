//go:build proofreplay

package integration_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type coverageInventory struct {
	Revision, Stale, Equivalent, Source, Failure string
	Blobs, Commands                              map[string]string
	Full                                         []string
	Changed                                      struct {
		BeforeDiff, Nonempty               []string
		Base, AllGo, Packages, Go, Exclude string
		Paths                              map[string]string
	}
	Scans  []struct{ Pkg, Run, Paths string }
	Extras map[string]string
}

func readCoverageInventory(t *testing.T) coverageInventory {
	t.Helper()
	data, err := os.ReadFile("testdata/proofcoverage/inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	var inv coverageInventory
	if err = json.Unmarshal(data, &inv); err != nil {
		t.Fatal(err)
	}
	return inv
}

func checkCoverageMembers(t *testing.T, label string, got []string, want string) {
	t.Helper()
	sorted := slices.Clone(got)
	slices.Sort(sorted)
	expected := strings.Fields(want)
	slices.Sort(expected)
	if !slices.Equal(sorted, expected) {
		t.Errorf("%s: got %v, want %v", label, sorted, expected)
	}
}

func TestCoverageInventory(t *testing.T) {
	inv := readCoverageInventory(t)
	t.Run("historical_sources", func(t *testing.T) {
		if inv.Revision != "bb66c901195661392f72f4c38a9ca35e6c798d2e" {
			t.Fatal(inv.Revision)
		}
		for path, blob := range map[string]string{
			"justfile":                 "18cc28123ac79357bae430599e975b66ea29b83a",
			"scripts/check-changed.sh": "573005bfd1d0b2a369aa4de3565cac66a3463146",
			".orrery/project.toml":     "aabdee8530c1573d9fcf8fd90affb104b7d868aa",
		} {
			if inv.Blobs[path] != blob {
				t.Fatalf("%s blob %s", path, inv.Blobs[path])
			}
			t.Logf("git rev-parse %s:%s = %s (verified at reconstruction)", inv.Revision, path, blob)
		}
	})
	t.Run("full_and_changed", func(t *testing.T) {
		const scripts = "lint-cache-test gate-remote-test lint-test role-parity-test box-cache-test test-deadline-test test-budget-test gate-tail-test"
		const conditional = "doc-cites sqlc-diff proto-lint proto-breaking gen-diff web-check web-page alert-check " + scripts
		checkCoverageMembers(t, "check", inv.Full, "reap-test-tmux reap-test-holders pin-check lint cover budget-tail "+conditional)
		checkCoverageMembers(t, "before diff", inv.Changed.BeforeDiff, "reap-test-tmux reap-test-holders")
		checkCoverageMembers(t, "nonempty", inv.Changed.Nonempty, "pin-check")
		var paths []string
		for name, pattern := range inv.Changed.Paths {
			paths = append(paths, name)
			if strings.HasSuffix(name, "-test") && name != "android-test" {
				script := "scripts/" + name + ".sh"
				if name == "gate-tail-test" {
					script = "scripts/verify/" + name + ".sh"
				}
				if !regexp.MustCompile(pattern).MatchString(script) {
					t.Errorf("%s misses %s", pattern, script)
				}
			}
		}
		checkCoverageMembers(t, "changed paths", paths, conditional+" check-changed-test lint-moved-checkout-test android-test")
		for _, name := range slices.Concat(inv.Full, paths, []string{"race", "report", "sockets", "floor", "budget"}) {
			if inv.Commands[name] == "" {
				t.Errorf("missing helper %s", name)
			}
		}
		for name, words := range map[string]string{
			"race":   "-count=1 -race -artifacts -timeout=8m scripts/test-deadline.sh",
			"cover":  "./... -covermode=atomic -coverpkg=./... sockets floor budget",
			"floor":  "/cmd/|/internal/gen/ >= 80.0%",
			"report": "test-artifacts/check.json test-artifacts/check-changed.json pipefail",
			"budget": "testdata/test-budget.json max(15%,5s)",
		} {
			for _, word := range strings.Fields(words) {
				if !strings.Contains(inv.Commands[name], word) {
					t.Errorf("%s missing %s", name, word)
				}
			}
		}
	})
	t.Run("scan_readers", func(t *testing.T) {
		checkCoverageScans(t, inv)
		repo := newCoverageRepo(t)
		listing := coverageListing(t, repo.dir)
		checkSyntheticReaders(t, repo.dir, inv)
		previous := repo.base
		for _, e := range coverageEdits() {
			repo.edit(t, e)
			if diff := stepReadoptGit(t, repo.dir, "diff", "--name-only", previous); diff != e.path {
				t.Fatalf("%s diff %q", e.name, diff)
			}
			// Compare subsequent commits to their own parent.
			previous = stepReadoptGit(t, repo.dir, "rev-parse", "HEAD")
			pkgs := historicalPackages(t, repo.dir, e.path, listing, inv.Changed.AllGo)
			checkCoverageMembers(t, e.name+" packages", pkgs, e.packages)
			var recipes, scans []string
			for name, pattern := range inv.Changed.Paths {
				if regexp.MustCompile(pattern).MatchString(e.path) && !regexp.MustCompile(inv.Changed.Exclude).MatchString(e.path) {
					recipes = append(recipes, name)
				}
			}
			for _, scan := range inv.Scans {
				if regexp.MustCompile(scan.Paths).MatchString(e.path) && !slices.Contains(pkgs, "./...") && !slices.Contains(pkgs, scan.Pkg) {
					scans = append(scans, scan.Pkg)
				}
			}
			checkCoverageMembers(t, e.name+" scans", scans, e.scans)
			checkCoverageMembers(t, e.name+" paths", recipes, e.paths)
		}
	})
	t.Run("fixture_hole", func(t *testing.T) {
		repo := newCoverageRepo(t)
		for _, e := range coverageEdits() {
			if e.path != sharedCoverageInput {
				continue
			}
			repo.edit(t, e)
			diff := stepReadoptGit(t, repo.dir, "diff", "--name-only", repo.base)
			gradle := stepReadoptGit(t, repo.dir, "show", "HEAD:android/app/build.gradle.kts")
			if diff != sharedCoverageInput || !strings.Contains(gradle, "../../"+diff) || !strings.Contains(gradle, "inputs.file(shared)") || regexp.MustCompile(inv.Changed.Paths["android-test"]).MatchString(diff) || e.extras != "android-test" {
				t.Fatalf("unexpected fixture selection %s %s", diff, gradle)
			}
			t.Logf("bb66c9011 historical fixture-only Android omission: %s alone was a declared Gradle input but missed android-test; accepted addition runs android-test", diff)
			return
		}
		t.Fatal("missing shared fixture edit")
	})
	t.Run("accepted_extras", func(t *testing.T) {
		if !strings.Contains(inv.Extras["claims"], "explicit accepted claim") || inv.Extras["android-test"] == "" {
			t.Fatal(inv.Extras)
		}
		var added []string
		for _, e := range coverageEdits() {
			match := regexp.MustCompile(inv.Extras["syntheticAndroid"]).MatchString(e.path)
			if match != (e.extras == "android-test") {
				t.Errorf("%s additions %q", e.name, e.extras)
			}
			if match {
				added = append(added, e.name)
			}
		}
		checkCoverageMembers(t, "additional Android", added, "proto flake lock fixture")
	})
}

func checkCoverageScans(t *testing.T, inv coverageInventory) {
	t.Helper()
	names := strings.Fields("TestHostSeam TestEngineHoldsNoPrivateDetail TestKotlinTestsReadAndroidSuite TestNodeTestsReadWebSuite TestRetireNoGambitRecordsClientsCarryNoRecordFields TestReadmeDailyUseMatchesCard TestReaderPoolRestoreOrderIsStated TestProjectRelease_RepoStepsAllNameKinds TestMetricsExample TestAnyHolder TestAnySession")
	if len(inv.Scans) != len(names) {
		t.Fatal(inv.Scans)
	}
	for i, name := range names {
		if !regexp.MustCompile(inv.Scans[i].Run).MatchString(name) {
			t.Errorf("%s misses %s", inv.Scans[i].Run, name)
		}
	}
	project := regexp.MustCompile(inv.Scans[7].Run)
	for _, name := range strings.Fields("TestProjectMigrations_RepoDeclaresTheStoreMigrations TestProjectRunner_RepoProjectFileParses TestProjectReport_RepoDeclaresBothGates") {
		if !project.MatchString(name) {
			t.Error(name)
		}
	}
	if inv.Stale != names[7] || inv.Equivalent != "TestOrreryReleaseStepsProjectFileAccepted" || project.MatchString(inv.Equivalent) || !strings.Contains(inv.Source, "internal/enginehost/releasesteps_test.go:17-44") {
		t.Fatal(inv.Source)
	}
}

// The only deletion is data, so one listing covers every edit.
func coverageListing(t *testing.T, dir string) []string {
	t.Helper()
	out := coverageGo(t, dir, "list", "-test", "-f", "{{.ImportPath}}|{{join .Deps \" \"}}", "./...")
	return strings.Split(strings.TrimSpace(out), "\n")
}

func coverageGo(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func historicalPackages(t *testing.T, dir, path string, listing []string, all string) []string {
	t.Helper()
	if regexp.MustCompile(all).MatchString(path) {
		return []string{"./..."}
	}
	d := filepath.Dir(path)
	for ; d != "."; d = filepath.Dir(d) {
		files, err := filepath.Glob(filepath.Join(dir, d, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) > 0 {
			break
		}
	}
	if d == "." {
		return nil
	}
	const module = "example.invalid/replay/"
	seed := module + d
	var pkgs, users []string
	for _, line := range listing {
		name, deps, ok := strings.Cut(line, "|")
		if !ok {
			t.Fatal(line)
		}
		variant := strings.Contains(name, " [") || strings.HasSuffix(name, ".test")
		name, _, _ = strings.Cut(name, " [")
		name = strings.TrimSuffix(strings.TrimSuffix(name, ".test"), "_test")
		pkg := "./" + strings.TrimPrefix(name, module)
		imports := strings.Fields(deps)
		if name == seed || slices.Contains(imports, seed) {
			pkgs = append(pkgs, pkg)
		}
		if variant && name != module+"internal/holdertest" && slices.Contains(imports, module+"internal/holdertest") {
			users = append(users, pkg)
		}
	}
	if slices.Contains(pkgs, "./cmd/orrery") {
		pkgs = append(pkgs, users...)
		pkgs = append(pkgs, "./internal/tmuxconf", "./internal/integration")
	}
	if slices.Contains(pkgs, "./cmd/orreryd") {
		pkgs = append(pkgs, "./internal/integration")
	}
	slices.Sort(pkgs)
	return slices.Compact(pkgs)
}

func checkSyntheticReaders(t *testing.T, dir string, inv coverageInventory) {
	t.Helper()
	events := coverageGo(t, dir, "test", "-json", "-count=1", "./...")
	passed := make(map[string][]string)
	for _, line := range strings.Split(strings.TrimSpace(events), "\n") {
		var event struct{ Action, Package, Test string }
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.Action == "pass" && event.Test != "" {
			pkg := "./" + strings.TrimPrefix(event.Package, "example.invalid/replay/")
			passed[pkg] = append(passed[pkg], event.Test)
		}
	}
	for _, scan := range inv.Scans {
		if !slices.ContainsFunc(passed[scan.Pkg], regexp.MustCompile(scan.Run).MatchString) {
			t.Errorf("missing synthetic reader for %s %s", scan.Pkg, scan.Run)
		}
	}
	if !slices.Contains(passed["./internal/enginehost"], inv.Equivalent) {
		t.Error(inv.Equivalent)
	}
}

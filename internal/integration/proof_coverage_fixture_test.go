//go:build proofreplay

package integration_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Packages are the old lint and race scope. Scans are additional race-only
// packages. Paths lists the conditional recipes after Go, excluding the
// common reapers and pin. Extras are incremental, never historical credit.
type coverageEdit struct {
	name, path                     string
	remove                         bool
	packages, scans, paths, extras string
}

const sharedCoverageInput = "testdata/invented/shared.json"

func coverageEdits() []coverageEdit {
	return []coverageEdit{
		{name: "broad", path: "go.mod", packages: "./..."},
		{name: "flake", path: "flake.nix", packages: "./...", extras: "android-test"},
		{name: "lock", path: "flake.lock", packages: "./...", extras: "android-test"},
		{
			name:     "narrow",
			path:     "internal/base/value.go",
			packages: "./internal/base ./internal/mid ./internal/top ./internal/testuser",
			scans:    "./internal/hostexec",
			paths:    "doc-cites",
		},
		{
			name:     "deletion",
			path:     "internal/base/testdata/old.txt",
			remove:   true,
			packages: "./internal/base ./internal/mid ./internal/top ./internal/testuser",
		},
		{name: "script", path: "scripts/lint.sh", paths: "lint-test lint-moved-checkout-test"},
		{name: "report", path: "scripts/go-test-report.sh", paths: "check-changed-test"},
		{name: "fixture", path: sharedCoverageInput, extras: "android-test"},
		{
			name:     "binary",
			path:     "internal/cli/value.go",
			packages: "./internal/cli ./cmd/orrery ./internal/integration ./internal/tmuxconf ./internal/user",
			scans:    "./internal/hostexec",
			paths:    "doc-cites",
		},
		{
			name:     "daemon",
			path:     "cmd/orreryd/main.go",
			packages: "./cmd/orreryd ./internal/integration",
			scans:    "./internal/hostexec",
			paths:    "doc-cites",
		},
		{name: "schema", path: "internal/store/schema.sql", packages: "./...", paths: "sqlc-diff role-parity-test"},
		{
			name:     "proto",
			path:     "proto/example.proto",
			packages: "./...",
			paths:    "proto-lint proto-breaking gen-diff",
			extras:   "android-test",
		},
		{name: "web", path: "web/src/a.ts", scans: "./internal/guard ./internal/server", paths: "web-check web-page"},
		{name: "build", path: "web/build/a.js"},
		{
			name:  "android",
			path:  "android/app/src/test/kotlin/Example.kt",
			scans: "./internal/guard ./internal/server",
			paths: "android-test",
		},
		{
			name:  "ui",
			path:  "android/app/src/main/kotlin/io/github/joshsymonds/orrery/ui/A.kt",
			scans: "./internal/server",
			paths: "android-test web-check web-page",
		},
		{name: "project", path: ".orrery/project.toml", scans: "./internal/enginehost"},
		{name: "docs", path: "docs/architecture.md", scans: "./internal/store", paths: "doc-cites"},
		{name: "readme", path: "README.md", scans: "./internal/help"},
		{name: "alerts", path: "observability/rules.yml", scans: "./cmd/orreryd", paths: "alert-check"},
		{
			name:     "holder",
			path:     "internal/enginehost/testdata/item",
			packages: "./internal/enginehost",
			scans:    "./internal/holder",
		},
		{
			name:     "capture",
			path:     "internal/engine/capture/testdata/item",
			packages: "./internal/engine/capture",
			scans:    "./internal/engine ./internal/engine/session",
		},
	}
}

type coverageRepo struct{ dir, base string }

// Give each replay a fresh, remote-free module and a previous local tag.
func newCoverageRepo(t *testing.T) coverageRepo {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":                           "module example.invalid/replay\n\ngo 1.23\n",
		"internal/base/value.go":           "package base\n",
		"internal/base/testdata/old.txt":   "old\n",
		"internal/mid/value.go":            "package mid\nimport _ \"example.invalid/replay/internal/base\"\n",
		"internal/top/value.go":            "package top\nimport _ \"example.invalid/replay/internal/mid\"\n",
		"internal/testuser/value.go":       "package testuser\n",
		"internal/testuser/value_test.go":  "package testuser_test\nimport _ \"example.invalid/replay/internal/base\"\n",
		"internal/cli/value.go":            "package cli\n",
		"cmd/orrery/main.go":               "package main\nimport _ \"example.invalid/replay/internal/cli\"\nfunc main() {}\n",
		"cmd/orreryd/main.go":              "package main\nfunc main() {}\n",
		"internal/holdertest/value.go":     "package holdertest\n",
		"internal/user/value_test.go":      "package user\nimport _ \"example.invalid/replay/internal/holdertest\"\n",
		"internal/engine/capture/value.go": "package capture\n",
		sharedCoverageInput:                "{}\n",
		"android/app/build.gradle.kts":     "val shared = file(\"../../" + sharedCoverageInput + "\")\ntasks.withType<Test>().configureEach { inputs.file(shared) }\n",
	}
	for _, e := range coverageEdits() {
		if _, ok := files[e.path]; !ok {
			files[e.path] = "\n"
		}
	}
	addCoverageReaders(files)
	for path, body := range files {
		stepReadoptWrite(t, filepath.Join(dir, path), body)
	}
	stepReadoptGit(t, dir, "init", "-b", "main")
	stepReadoptGit(t, dir, "add", ".")
	stepReadoptGit(t, dir, "commit", "-m", "synthetic inputs")
	stepReadoptGit(t, dir, "tag", "v1.0.0")
	return coverageRepo{dir, stepReadoptGit(t, dir, "rev-parse", "HEAD")}
}

func (r coverageRepo) edit(t *testing.T, e coverageEdit) {
	t.Helper()
	path := filepath.Join(r.dir, e.path)
	if e.remove {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	} else {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		body := string(data) + "\n"
		if e.path == sharedCoverageInput {
			body = "{\"changed\":true}\n"
		}
		stepReadoptWrite(t, path, body)
	}
	stepReadoptGit(t, r.dir, "commit", "-am", e.name)
}

// Use the live release witness so running the historical selector alone
// leaves that reader out, even when the other project tests pass.
func addCoverageReaders(files map[string]string) {
	for _, reader := range []struct{ pkg, name, input string }{
		{"internal/integration", "TestCLI", "../../cmd/orrery/main.go"},
		{"internal/integration", "TestDaemon", "../../cmd/orreryd/main.go"},
		{"internal/tmuxconf", "TestCLI", "../../cmd/orrery/main.go"},
		{"internal/user", "TestHolderCLI", "../../cmd/orrery/main.go"},
		{"internal/holder", "TestAnyHolder", "../enginehost/testdata/item"},
		{"internal/engine/session", "TestAnySession", "../capture/testdata/item"},
		{"cmd/orrery-deploy", "TestDeploymentReader", "../../.orrery/project.toml"},
		{"internal/journeys/suite", "TestParsimonyProjectInputs", "../../../.orrery/project.toml"},
		{"internal/reviewers", "TestReviewerReader", "../../.orrery/project.toml"},
		{"internal/enginehost", "TestOrreryReleaseStepsProjectFileAccepted", "../../.orrery/project.toml"},
		{"internal/enginehost", "TestProjectMigrations_RepoDeclaresTheStoreMigrations", "../../.orrery/project.toml"},
		{"internal/enginehost", "TestProjectRunner_RepoProjectFileParses", "../../.orrery/project.toml"},
		{"internal/enginehost", "TestProjectReport_RepoDeclaresBothGates", "../../.orrery/project.toml"},
		{"internal/store", "TestReaderPoolRestoreOrderIsStated", "../../docs/architecture.md"},
		{"internal/help", "TestReadmeDailyUseMatchesCard", "../../README.md"},
		{"internal/hostexec", "TestHostSeam", "../base/value.go"},
		{"internal/engine", "TestEngineHoldsNoPrivateDetail", "capture/testdata/item"},
		{"internal/guard", "TestNodeTestsReadWebSuite", "../../web/src/a.ts"},
		{"internal/guard", "TestKotlinTestsReadAndroidSuite", "../../android/app/src/test/kotlin/Example.kt"},
		{"internal/server", "TestRetireNoGambitRecordsClientsCarryNoRecordFields", "../../android/app/src/test/kotlin/Example.kt"},
		{"cmd/orreryd", "TestIntegratedReviewKeepsOrreryTestParsimony", "../../.orrery/project.toml"},
		{"cmd/orreryd", "TestMetricsExample", "../../observability/rules.yml"},
	} {
		pkg := filepath.Base(reader.pkg)
		if reader.pkg == "cmd/orreryd" || reader.pkg == "cmd/orrery-deploy" {
			pkg = "main"
		}
		files[reader.pkg+"/"+reader.name+"_test.go"] = fmt.Sprintf(`package %s

import (
 "os"
 "testing"
)

func %s(t *testing.T) {
 if _, err := os.ReadFile(%q); err != nil {
  t.Fatal(err)
 }
}
`, pkg, reader.name, reader.input)
	}
}

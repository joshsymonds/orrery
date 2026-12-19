//go:build proofreplay

package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type replayBlob struct {
	oid  string
	data []byte
}

func (b replayBlob) ReadProofBlob(_ context.Context, _, _, _, path string) (string, []byte, bool, error) {
	return b.oid, b.data, path == proof.DeclarationPath, nil
}

type replayCatalog struct {
	pin         *proof.Pin
	binary, buf string
	inv         coverageInventory
}

func reviewedReplayPin(t *testing.T, revision string) (*proof.Pin, string) {
	t.Helper()
	head := stepReadoptGit(t, "../..", "rev-parse", revision)
	oid := stepReadoptGit(t, "../..", "rev-parse", head+":"+proof.DeclarationPath)
	blob, err := exec.CommandContext(t.Context(), "git", "cat-file", "blob", oid).Output()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := proof.Resolve(
		t.Context(),
		replayBlob{oid, blob},
		proof.ResolveRequest{Repository: "orrery", Host: "local", Base: head, Authority: "reviewed replay"},
	)
	if err != nil {
		t.Fatal(err)
	}
	return pin, oid
}

func TestProofCoverage(t *testing.T) {
	inv := readCoverageInventory(t)
	checkCoverageScans(t, inv)
	pin, oid := reviewedReplayPin(t, "HEAD")
	bin := filepath.Join(t.TempDir(), "proofproject")
	coverageGo(t, "../..", "build", "-o", bin, "./scripts/proofproject")
	buf, err := exec.LookPath("buf")
	if err != nil {
		t.Fatal(err)
	}
	c := replayCatalog{pin, bin, buf, inv}
	t.Log(
		"Outcomes 4=pass 5=failed 7=missing. Atomic whole coverage is separate from changed-only selected race, check-changed-test and lint-moved-checkout-test. Extras:",
		inv.Extras,
	)
	t.Logf(
		"historical %s blobs=%v check=%v reviewed %s blob=%s sha256=%s",
		inv.Revision,
		inv.Blobs,
		inv.Full,
		proof.DeclarationPath,
		oid,
		pin.SHA256,
	)
	t.Logf("release-kind equivalent %s -> %s (%s)", inv.Stale, inv.Equivalent, inv.Source)
	edits := map[string]coverageEdit{}
	for _, e := range coverageEdits() {
		edits[e.name] = e
	}
	edits["nix"] = coverageEdit{name: "nix", path: "nix/local.nix"}
	for _, tc := range []struct{ name, edit, phase, only string }{
		{"broad_config", "broad", "check-changed", ""},
		{"whole", "broad", "check", ""},
		{"narrow_package", "narrow", "check-changed", ""},
		{"deletion", "deletion", "check-changed", ""},
		{"script", "script", "check-changed", ""},
		{"report", "report", "check-changed", ""},
		{"fixture", "fixture", "check-changed", ""},
		{"binary_reader", "binary", "check-changed", ""},
		{"daemon", "daemon", "check-changed", ""},
		{"schema", "schema", "check-changed", ""},
		{"web", "web", "check-changed", ""},
		{"android", "android", "check-changed", ""},
		{"project", "project", "check-changed", ""},
		{"alerts", "alerts", "check-changed", ""},
		{"docs", "docs", "check-changed", ""},
		{"readme", "readme", "check-changed", ""},
		{"holder", "holder", "check-changed", ""},
		{"capture", "capture", "check-changed", ""},
		{"proto", "proto", "check-changed", ""},
		{"flake", "flake", "shared-input", ""},
		{"lock", "lock", "shared-input", ""},
		{"flake_changed", "flake", "check-changed", ""},
		{"lock_changed", "lock", "check-changed", ""},
		{"unknown", "nix", "check-changed", ""},
		{"ui", "ui", "check-changed", ""},
		{"claims", "broad", "claim", ""},
		{"coverage_drop", "broad", "check", "go-whole"},
		{"missed_reader", "project", "check-changed", "go-scans"},
		{"script_failure", "script", "check", "scripts"},
		{"missing_witness", "broad", "claim", "claims"},
	} {
		ran := false
		t.Run(tc.name, func(t *testing.T) {
			e, ok := edits[tc.edit]
			if !ok {
				t.Fatal(tc.edit)
			}
			repo := replayCheckout(t, e, tc.name)
			c.compare(t, repo, e, tc.phase, tc.only, tc.name)
			ran = true
		})
		if !ran {
			t.Errorf("required replay incomplete: %s", tc.name)
		}
	}
}

// Preserve the historical inventory while asserting the extra direct
// readers selected by the current project.
func (e coverageEdit) selectedPackages() string {
	if e.name == "project" {
		return "./cmd/orrery-deploy ./internal/journeys/suite ./internal/reviewers"
	}
	return e.packages
}

const replayWhole = "whole-lint whole-race whole-sockets whole-budget coverage-profile coverage-floor"
const replaySelected = "selected-lint selected-race selected-sockets selected-budget"
const replayAndroidMembers = "assembleDebug lintDebug android-jvm-test"

func expandHistorical(names []string) []string {
	var result []string
	for _, name := range names {
		switch name {
		case "lint":
			name = "whole-lint"
		case "cover":
			name = "whole-race whole-sockets coverage-profile coverage-floor"
		case "budget-tail":
			name = "whole-budget"
		case "gen-diff":
			name = "sqlc-generate fresh-schema schema-diff go-generate go-diff android-generate android-diff android-untracked web-generate web-diff web-untracked"
		case "web-check":
			name = "web-stories web-typecheck web-bundle web-tests"
		case "android-test":
			name = replayAndroidMembers
		}
		result = append(result, strings.Fields(name)...)
	}
	return result
}

func (c replayCatalog) expected(t *testing.T, e coverageEdit, phase, only string) []string {
	switch only {
	case "go-whole":
		return strings.Fields(replayWhole)
	case "scripts":
		return strings.Fields(
			"gate-remote-test lint-test role-parity-test postgres-test box-cache-test lint-cache-test test-deadline-test test-budget-test gate-tail-test",
		)
	}
	switch phase {
	case "claim":
		return []string{"accepted-claim"}
	case "check":
		return append(expandHistorical(c.inv.Full), "postgres-test")
	case "shared-input":
		return strings.Fields(replayAndroidMembers)
	}
	var want []string
	if only == "" {
		want = slices.Concat(c.inv.Changed.BeforeDiff, c.inv.Changed.Nonempty)
		var paths []string
		for id, pattern := range c.inv.Changed.Paths {
			if regexp.MustCompile(pattern).MatchString(e.path) {
				paths = append(paths, id)
			}
		}
		checkCoverageMembers(t, "historical paths", paths, e.paths)
		want = append(want, expandHistorical(append(paths, strings.Fields(e.extras)...))...)
		// Extra current readers are independent of the frozen shell inventory.
		switch e.name {
		case "schema":
			want = append(want, "postgres-test", "sqlc-generate", "fresh-schema", "schema-diff")
		case "flake", "lock":
			for _, id := range expandHistorical(c.inv.Full) {
				if !slices.Contains(strings.Fields(replayWhole), id) && !slices.Contains(want, id) {
					want = append(want, id)
				}
			}
			want = append(want, "postgres-test")
		}
		if e.selectedPackages() != "" {
			want = append(want, strings.Fields(replaySelected)...)
		}
	}
	if e.scans != "" {
		want = append(want, "scan-budget", "scan-sockets")
		if e.name == "project" {
			want = append(want, "scan-TestCompositionGateParity", "scan-TestIntegratedReviewKeepsOrreryTestParsimony")
		}
		for _, s := range c.inv.Scans {
			if !regexp.MustCompile(s.Paths).MatchString(e.path) {
				continue
			}
			switch s.Pkg {
			case "./internal/holder":
				want = append(want, "scan-holder")
			case "./internal/engine/session":
				want = append(want, "scan-session")
			case "./internal/enginehost":
				for name := range strings.SplitSeq(strings.Trim(s.Run, "^()$"), "|") {
					want = append(want, "scan-"+strings.ReplaceAll(name, c.inv.Stale, c.inv.Equivalent))
				}
			default:
				want = append(want, "scan-"+strings.Trim(s.Run, "^$"))
			}
		}
	}
	return want
}

type replayItem struct {
	Obligation, Member, Witness string
	Packages, Tests             []string
}
type replayResult struct {
	Expected    []replayItem
	Manifest    *v1.ProofRecord_Manifest
	Observation *v1.ProofRecord_Observation
}

func (c replayCatalog) call(t *testing.T, root, action, id string, req map[string]any) replayResult {
	t.Helper()
	return replayExchange(t, root, root, c.buf, []string{c.binary, action, id}, req)
}

func replayExchange(t *testing.T, source, root, buf string, argv []string, req map[string]any) replayResult {
	t.Helper()
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
	cmd.Dir = source
	cmd.Env = append(
		cmd.Environ(),
		"PATH="+root+"/tools:"+os.Getenv("PATH"),
		"REPLAY_BUF="+buf,
		"GOWORK=off",
		"GOPROXY=off",
		"GOTOOLCHAIN=local",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GORACE=atexit_sleep_ms=0",
	)
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %v %s", argv, err, stderr.String())
	}
	var r replayResult
	if err = json.Unmarshal(out, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func (c replayCatalog) compare(t *testing.T, r coverageRepo, e coverageEdit, phase, only, name string) {
	want := c.expected(t, e, phase, only)
	diff := stepReadoptGit(t, r.dir, "diff", "--name-only", r.base)
	if e.path == sharedCoverageInput {
		gradle := replayRead(t, r.dir+"/android/app/build.gradle.kts")
		if diff != replayShared || !strings.Contains(gradle, "../../"+diff) ||
			regexp.MustCompile(c.inv.Changed.Paths["android-test"]).MatchString(diff) {
			t.Fatal(diff, gradle)
		}
		t.Logf(
			"bb66c9011 fixture-only Android omission: synthetic %s -> %s alone, Gradle input missed by %s; replacement requires android-test",
			e.path,
			diff,
			c.inv.Changed.Paths["android-test"],
		)
	} else if diff != e.path {
		t.Fatal(diff)
	}
	t.Logf(
		"bb66c9011 %s %s packages=%s scans=%s path checks=%s extras=%s expected=%v",
		phase,
		diff,
		e.packages,
		e.scans,
		e.paths,
		e.extras,
		want,
	)
	var got []string
	for _, recipe := range c.pin.Effective.Recipes {
		if only != "" && recipe.ID != only {
			continue
		}
		var items []replayItem
		for _, o := range c.pin.Effective.Obligations {
			if o.Recipe != recipe.ID || !slices.Contains(o.Scope.Phases, phase) {
				continue
			}
			for _, w := range o.Witnesses {
				if !o.Scope.Required || o.ID != w.Member || w.Member != w.ID {
					t.Fatal(o)
				}
				item := replayItem{Obligation: o.ID, Member: w.Member, Witness: w.ID}
				if w.Member == "android-jvm-test" {
					item.Tests = []string{"SharedInputs"}
				}
				items = append(items, item)
			}
		}
		if len(items) == 0 {
			continue
		}
		dir := t.TempDir()
		attempt := name + "/" + recipe.ID
		req := map[string]any{
			"version":           1,
			"pin":               c.pin,
			"declarationSha256": c.pin.SHA256,
			"root":              r.dir,
			"artifacts":         dir,
			"base":              r.base,
			"candidate":         stepReadoptGit(t, r.dir, "rev-parse", "HEAD"),
			"phase":             phase,
			"expected":          items,
		}
		if phase == "claim" {
			var claims []any
			for _, test := range []string{"TestValue", "TestHostSeam"} {
				pkg := "./internal/base"
				if test == "TestHostSeam" {
					pkg = "./internal/hostexec"
				}
				witness := test
				if name == "missing_witness" && test == "TestValue" {
					witness = "TestAbsent"
				}
				claims = append(
					claims,
					map[string]any{
						"agreement":   map[string]any{"contract": "local", "version": 1, "plan": 1},
						"requirement": "R4",
						"phase":       "task",
						"argv":        []string{"go", "test", "-v", "-count=1", "-run", "^" + test + "$", pkg},
						"witnesses":   []string{witness},
					},
				)
			}
			req["claims"] = claims
		}
		d := c.call(t, r.dir, "discover", recipe.ID, req)
		if name == "unknown" {
			if !slices.Equal(d.Manifest.GetCoverage().GetGaps(), []string{"uncovered path: " + diff}) {
				t.Fatal(d.Manifest)
			}
			if recipe.ID == "repository" {
				t.Logf("model review required: %v", d.Manifest.Coverage.Gaps)
			}
		} else if len(d.Manifest.GetCoverage().GetGaps()) != 0 {
			t.Fatal(recipe.ID, d.Manifest.Coverage.Gaps)
		}
		var ids, scans []string
		for _, item := range d.Expected {
			ids = append(ids, item.Member)
			switch recipe.ID {
			case "go-selected":
				checkCoverageMembers(t, item.Member, item.Packages, e.selectedPackages())
			case "go-scans":
				scans = append(scans, item.Packages...)
			}
		}
		if recipe.ID == "go-scans" {
			slices.Sort(scans)
			wantScans := e.scans
			if e.name == "project" {
				// The current daemon also checks the integrated review policy.
				wantScans += " ./cmd/orreryd"
			}
			checkCoverageMembers(t, "scan scope", slices.Compact(scans), wantScans)
		}
		checkCoverageMembers(t, "manifest", d.Manifest.Coverage.Members, strings.Join(ids, " "))
		if len(ids) == 0 {
			continue
		}
		got = append(got, ids...)
		req["expected"], req["manifest"], req["attemptId"] = d.Expected, d.Manifest, attempt
		result := c.call(t, r.dir, "run", recipe.ID, req)
		inspectReplay(t, result.Observation, d, attempt, dir, r.dir, diff, name)
		if name == "schema" && recipe.ID == "generated" {
			// The generator removed the deliberate extra newline. Restore the
			// private fixture so later readers see the original candidate.
			stepReadoptGit(t, r.dir, "restore", "--", diff)
		}
	}
	checkCoverageMembers(t, "discovery union", got, strings.Join(want, " "))
	t.Logf("observed %s members=%v", phase, got)
}

func inspectReplay(t *testing.T, o *v1.ProofRecord_Observation, d replayResult, attempt, dir, root, diff, name string) {
	t.Helper()
	if o.GetAttemptId() != attempt || o.ManifestId != d.Manifest.Digest || o.Truncated || o.ExitCode == nil {
		t.Fatal(o)
	}
	files, details, commands, evidence := replayArtifacts(t, o, d.Manifest.Recipe, attempt, dir, name)
	var results, observedDetails, diagnostics []string
	seen := map[string]int{}
	bad := map[string]string{"coverage_drop": "coverage-floor", "missed_reader": "scan-TestOrreryReleaseStepsProjectFileAccepted", "script_failure": "lint-test", "missing_witness": "accepted-claim"}[name]
	if name == "schema" && d.Manifest.Recipe == "generated" {
		bad = "schema-diff"
	}
	for _, m := range o.Members {
		seen[m.Name]++
		expected := v1.ProofRecord_OUTCOME_SUCCEEDED
		if m.Name == bad && seen[m.Name] == 1 {
			expected = v1.ProofRecord_OUTCOME_FAILED
			if name == "missed_reader" {
				expected = v1.ProofRecord_OUTCOME_MISSING
			}
			if name == "missing_witness" {
				// The claim aggregate carries the batch integrity: one missing witness and one
				// recorded claim make it mixed. Its reason names the missing witness.
				expected = v1.ProofRecord_OUTCOME_MIXED
			}
			t.Logf("control %s %s %s %s", name, m.Name, m.State, m.Reason)
		}
		if name == "missed_reader" && (m.Name == "scan-sockets" || m.Name == "scan-budget") {
			// Run-wide diagnostics inherit the one missing reader's gap, and the reason names that reader.
			expected = v1.ProofRecord_OUTCOME_MISSING
			if !strings.Contains(m.Reason, bad+": missing test") {
				t.Error(m.Reason)
			}
		}
		var raw strings.Builder
		for _, ref := range m.Outputs {
			data, ok := files[ref.Name]
			if !ok {
				t.Fatal(ref)
			}
			raw.WriteString(data)
		}
		if m.State != expected {
			t.Errorf("%s %s want %s: %s %.1500s", m.Name, m.State, expected, m.Reason, raw.String())
		}
		if strings.HasPrefix(m.Name, "package:") || strings.HasPrefix(m.Name, "test:") {
			observedDetails = append(observedDetails, m.Name)
			continue
		}
		if !slices.ContainsFunc(d.Expected, func(item replayItem) bool { return item.Member == m.Name }) {
			// A prerequisite that a Go run records before its tests, such as the
			// pre-test cleanup, is diagnostic evidence: it carries no witness and no coverage.
			// Its raw output is still checked by the switch below.
			if m.Witness != "" || len(m.Outputs) == 0 {
				t.Fatal(m.Name, m.Witness)
			}
			diagnostics = append(diagnostics, m.Name)
		} else if m.Witness != m.Name || len(m.Outputs) == 0 && !strings.HasSuffix(m.Name, "-sockets") {
			t.Fatal(m.Name, m.Witness)
		}
		results = append(results, fmt.Sprintf("%s=%d", m.Name, m.State))
		switch m.Name {
		case "whole-lint", "selected-lint":
			for _, item := range d.Expected {
				if item.Member != m.Name {
					continue
				}
				args := strings.Join(item.Packages, " ")
				if args == "./..." {
					args = ""
				}
				if !strings.HasPrefix(raw.String(), strings.TrimSpace("golangci-lint run "+args)+"\n") {
					t.Error(raw.String())
				}
			}
		case "reap-test-tmux", "reap-test-holders":
			if !strings.Contains(
				raw.String(),
				"removed .orphan-"+strings.TrimSuffix(strings.TrimPrefix(m.Name, "reap-test-"), "s"),
			) {
				t.Error(raw.String())
			}
		case "postgres-test":
			if !strings.Contains(raw.String(), "Ran 1 test") {
				t.Error(raw.String())
			}
		case "fresh-schema":
			if !strings.Contains(raw.String(), "--- PASS: TestStoreFreshSchemaMatchesMigrations") ||
				!strings.Contains(raw.String(), "CREATE TABLE roles") {
				t.Error(raw.String())
			}
		case "web-tests":
			if !strings.Contains(raw.String(), "# pass 1") || !strings.Contains(raw.String(), "# skipped 0") {
				t.Error(raw.String())
			}
		case "proto-breaking":
			if !strings.Contains(m.Reason, "against v1.1.0 ("+d.Manifest.Coverage.Basis+")") {
				t.Error(m.Reason)
			}
		case "coverage-floor":
			t.Logf("whole race atomic -coverpkg=./... filtered /cmd/ /internal/gen/ %s", m.Reason)
			if !strings.Contains(m.Reason, "minimum 80.0%") {
				t.Error(m.Reason)
			}
		case "whole-race", "selected-race":
			inspectRace(t, root, raw.String(), m.Name, d.Expected)
		case "whole-budget", "scan-budget", "selected-budget":
			if !strings.Contains(raw.String(), "test-budget: cost ") {
				t.Error(raw.String())
			}
		case "android-jvm-test":
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(replayRead(t, filepath.Join(root, diff)))))
			if !strings.Contains(raw.String(), hash+"  "+diff) || !strings.Contains(raw.String(), "SharedInputs") {
				t.Error(raw.String())
			}
			t.Logf("android-test SharedInputs actually read %s sha256=%.12s", diff, hash)
		case "accepted-claim":
			// One aggregate member keeps every claim's reason and outputs.
			if !strings.Contains(raw.String(), "--- PASS:") ||
				strings.Count(m.Reason, "local v1 plan 1 R4 task") != 2 ||
				name == "missing_witness" &&
					!strings.Contains(m.Reason, "required witnesses TestAbsent OUTCOME_MISSING") {
				t.Error(m.Reason)
			}
		case "lint-test":
			if name == "script_failure" && !strings.Contains(raw.String(), "broken-lint") {
				t.Error(raw.String())
			}
		}
	}
	checkCoverageMembers(t, "raw package and test events", observedDetails, strings.Join(details, " "))
	for _, member := range diagnostics {
		if slices.Contains(o.Coverage.Members, member) {
			t.Error("diagnostic-only member counted as coverage", member, o.Coverage.Members)
		}
	}
	if len(commands) > 0 &&
		(name == "whole" || name == "script" || name == "report" || name == "claims" || name == "fixture") {
		t.Logf("verified commands %v", commands)
	}
	for _, item := range d.Expected {
		if seen[item.Member] != 1 {
			t.Error(item.Member, seen)
		}
		if strings.HasPrefix(item.Member, "scan-") && item.Member != "scan-budget" && item.Member != "scan-sockets" {
			if len(item.Packages) != 1 || len(item.Tests) != 1 {
				t.Fatal(item)
			}
			test := strings.TrimPrefix(item.Member, "scan-")
			switch test {
			case "holder":
				test = "TestAnyHolder"
			case "session":
				test = "TestAnySession"
			case "TestMetrics":
				test = "TestMetricsExample"
			}
			id := "test:" + replayModule + strings.TrimPrefix(item.Packages[0], ".") + "/" + test
			if !regexp.MustCompile(item.Tests[0]).MatchString(test) ||
				slices.Contains(details, id) != (item.Member != bad) {
				t.Error("scan witness mismatch", item, id, details)
			}
		}
	}
	code := int32(0)
	integrity := v1.ProofRecord_OUTCOME_SUCCEEDED
	if bad != "" {
		integrity = v1.ProofRecord_OUTCOME_MIXED
		code = 1
		if name == "script_failure" {
			code = 23
		}
		if name == "missing_witness" {
			code = 0
		}
		if seen[bad] == 0 || len(o.Coverage.Gaps) == 0 {
			t.Error(bad)
		}
	}
	if d.Manifest.Recipe == "go-selected" && (seen["coverage-floor"] != 0 || seen["coverage-profile"] != 0) {
		t.Error("selected race claimed whole coverage")
	}
	if d.Manifest.Recipe == "go-whole" || d.Manifest.Recipe == "go-selected" || d.Manifest.Recipe == "go-scans" {
		for _, id := range []string{"reap-test-tmux", "reap-test-holders"} {
			if seen[id] != 1 {
				t.Error("missing pre-test cleanup", id)
			}
		}
	} else if len(commands) < len(d.Expected) {
		t.Error("incomplete command evidence", commands)
	}
	if *o.ExitCode != code || o.Integrity != integrity {
		t.Error(*o.ExitCode, o.Integrity, o.Coverage.Gaps)
	}
	if len(o.Outputs) == 0 {
		t.Fatal(attempt)
	}
	t.Logf(
		"attempt=%s manifest=%.10s exit=%d %s artifacts=%d %s %s",
		attempt,
		o.ManifestId,
		*o.ExitCode,
		o.Integrity,
		len(files),
		evidence,
		strings.Join(results, " "),
	)
	for file, data := range files {
		switch filepath.Base(file) {
		case "coverage.out":
			if !strings.HasPrefix(data, "mode: atomic\n") || !strings.Contains(data, "/cmd/") {
				t.Error(data)
			}
		case "coverage.cov.out":
			if strings.Contains(data, "/cmd/") || strings.Contains(data, "/internal/gen/") ||
				!strings.Contains(data, "/internal/base/") {
				t.Error(data)
			}
		case "coverage-floor":
			total := "80.0%"
			if name == "coverage_drop" {
				total = "66.7%"
			}
			if !strings.HasSuffix(strings.TrimSpace(data), total) {
				t.Error(data)
			}
		}
	}
}

func inspectRace(t *testing.T, root, raw, id string, items []replayItem) {
	var scope []string
	for _, item := range items {
		if item.Member == id {
			scope = item.Packages
		}
	}
	want := strings.Fields(coverageGo(t, root, append([]string{"list"}, scope...)...))
	var got, passes, named []string
	for line := range strings.Lines(raw) {
		var event struct{ Action, Package, Test string }
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err, line)
		}
		if event.Action == "pass" {
			if event.Test == "TestRaceBuild" {
				got = append(got, event.Package)
			}
			if event.Test != "" {
				passes = append(passes, event.Test)
				named = append(named, event.Package+"/"+event.Test)
			}
		}
	}
	checkCoverageMembers(t, id, got, strings.Join(want, " "))
	for pkg, tests := range map[string]string{
		"cmd/orrery-deploy":    "TestDeploymentReader",
		"internal/reviewers":   "TestReviewerReader",
		"internal/integration": "TestCLI TestDaemon", "internal/user": "TestHolderCLI", "internal/tmuxconf": "TestCLI", "internal/base": "TestValue"} {
		if slices.Contains(want, replayModule+"/"+pkg) {
			for test := range strings.FieldsSeq(tests) {
				if !slices.Contains(named, replayModule+"/"+pkg+"/"+test) {
					t.Error("missing binary or package reader", pkg, test)
				}
			}
		}
	}
	t.Logf(
		"%s race build passes=%d packages=%v tests=%v",
		id,
		len(got),
		scope,
		slices.DeleteFunc(passes, func(s string) bool { return s == "TestRaceBuild" }),
	)
}

func replayArtifacts(
	t *testing.T,
	o *v1.ProofRecord_Observation,
	recipe, attempt, dir, name string,
) (map[string]string, []string, []string, string) {
	t.Helper()
	files := map[string]string{}
	var details []string
	var commands []string
	var profiles []string
	var evidence string
	for _, out := range o.Outputs {
		data := replayOutput(t, out, attempt, dir)
		files[out.Name] = data
		if data != "" &&
			(evidence == "" || out.Kind == "profile" || out.Kind == "generated" || strings.HasSuffix(out.Name, ".jsonl")) {
			evidence = fmt.Sprintf("%s@%.10s", out.Name, out.Sha256)
		}
		if strings.HasSuffix(out.Name, ".jsonl") {
			for line := range strings.Lines(data) {
				var event struct{ Action, Package, Test string }
				if err := json.Unmarshal([]byte(line), &event); err != nil {
					t.Fatal(err)
				}
				if event.Action == "skip" || event.Action == "fail" {
					t.Fatal(line)
				}
				if event.Action == "pass" {
					id := "package:" + event.Package
					if event.Test != "" {
						id = "test:" + event.Package + "/" + event.Test
					}
					details = append(details, id)
				}
			}
		}
		if out.Kind == "command" {
			var call struct {
				Argv []string
				Exit *int `json:"exitCode"`
			}
			if err := json.Unmarshal([]byte(data), &call); err != nil || call.Exit == nil || len(call.Argv) == 0 {
				t.Fatal(data, err)
			}
			code := 0
			if name == "script_failure" && call.Argv[0] == "scripts/lint-test.sh" {
				code = 23
			}
			if name == "schema" &&
				slices.Equal(call.Argv, []string{"git", "diff", "--exit-code", "--", "internal/store/schema.sql"}) {
				code = 1
			}
			if *call.Exit != code {
				t.Error(data)
			}
			commands = append(commands, strings.Join(call.Argv, " "))
		}
		if out.Kind == "profile" || out.Kind == "filtered" || filepath.Base(out.Name) == "coverage-floor" {
			profiles = append(profiles, filepath.Base(out.Name))
		}
	}
	if recipe == "go-whole" {
		checkCoverageMembers(t, "whole artifacts", profiles, "coverage.out coverage.cov.out coverage-floor")
	} else if len(profiles) > 0 {
		t.Error("unexpected coverage", profiles)
	}
	return files, details, commands, evidence
}

func replayOutput(t *testing.T, out *v1.ProofRecord_Output, attempt, dir string) string {
	t.Helper()
	if !filepath.IsLocal(out.Name) || out.Run != attempt || out.Integrity != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Fatal(out)
	}
	data := replayRead(t, filepath.Join(dir, out.Name))
	if fmt.Sprintf("%x", sha256.Sum256([]byte(data))) != out.Sha256 || int64(len(data)) != out.GetSize() {
		t.Fatal(out)
	}
	return data
}

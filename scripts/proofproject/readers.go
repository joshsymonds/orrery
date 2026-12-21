package main

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	webName          = "web"
	sqlcDiff         = "sqlc-diff"
	protoRecipe      = "proto"
	allPackages      = "./..."
	cliPackage       = "./cmd/orrery"
	holderPackage    = "./internal/holdertest"
	usageFixture     = "testdata/usage/replay.json"
	scanRecipe       = "go-scans"
	selectedRecipe   = "go-selected"
	checkChangedTest = "check-changed-test"
)

// Keys are either catalog members or recipes whose members share a trigger.
func readerPatterns() map[string]*regexp.Regexp {
	patterns := map[string]string{
		"scan-TestProofTraceGuide":                                 `^CONTRIBUTING\.md$`,
		"web-proof-test":                                           `^scripts/(build-web|ensure-web-modules|gen-stories|web-proof-test)\.sh$`,
		"scan-TestHostSeam":                                        `\.go$`,
		"scan-TestEngineHoldsNoPrivateDetail":                      "^internal/engine/",
		"scan-TestKotlinTestsReadAndroidSuite":                     "^android/app/src/test/",
		"scan-TestNodeTestsReadWebSuite":                           "^web/src/",
		"scan-TestRetireNoGambitRecordsClientsCarryNoRecordFields": "^(web/src/|android/app/src/(main|test)/kotlin/)",
		"scan-TestReadmeDailyUseMatchesCard":                       `^README\.md$`,
		"scan-TestReaderPoolRestoreOrderIsStated":                  `^docs/architecture\.md$`,
		"scan-TestCompositionGateParity":                           `^\.orrery/(project|proof-stages)\.toml$`,
		"scan-TestIntegratedReviewKeepsOrreryTestParsimony":        `^\.orrery/(project\.toml|reviewers/test_parsimony\.md)$`,
		"scan-TestMetrics":                                         "^observability/",
		"scan-holder":                                              "^internal/enginehost/testdata/",
		"scan-session":                                             "^internal/engine/capture/testdata/",
		"doc-cites":                                                `^docs/|\.go$|^scripts/check-doc-cites\.sh$`,
		sqlcDiff:                                                   `^internal/store/(.*\.sql$|sqlcgen/)|^sqlc\.yaml$`,
		protoRecipe:                                                "^proto/",
		webName:                                                    `^(desktop/state\.ts$|scripts/(build-web|ensure-web-modules|gen-stories)\.sh$|android/app/src/main/(kotlin/io/github/joshsymonds/orrery/ui/|res/font/)|testdata/(usage/replay\.json$|magnum/json/))`,
		"postgres-test":                                            `^internal/store/|^sqlc\.yaml$`,
		"alerts":                                                   "^observability/",
		"role-parity-test":                                         `^(scripts/role-parity(-test)?\.sh|internal/store/schema\.sql)$`,
		"lint-cache-test":                                          `^(scripts/(lint-cache-test|box-cache)\.sh|devenv-base\.nix|internal/store/sqlitestats\.go)$`,
		checkChangedTest:                                           `^scripts/(check-changed(-test)?|go-test-report|test-deadline)\.sh$`,
		"lint-moved-checkout-test":                                 `^scripts/lint(-moved-checkout-test)?\.sh$`,
		"android":                                                  `^(android/|proto/|flake\.(lock|nix)$|testdata/(magnum/binpb/|usage/replay\.json$)|internal/push/testdata/(epic|design)_payloads\.json$)`,
	}
	// Generated files are inputs to the drift checks even when their
	// generator sources haven't changed.
	for member := range strings.FieldsSeq("sqlc-generate fresh-schema schema-diff") {
		patterns[member] = patterns[sqlcDiff] + "|^proto/"
	}
	for _, group := range []struct{ dir, members string }{
		{goGen, "go-generate go-diff"},
		{androidJava, "android-generate android-diff android-untracked"},
		{webGen, "web-generate web-diff web-untracked"},
	} {
		for member := range strings.FieldsSeq(group.members) {
			patterns[member] = "^proto/|^" + regexp.QuoteMeta(group.dir) + "/"
		}
	}
	for _, name := range strings.Fields("gate-remote lint box-cache test-deadline test-budget verify/gate-tail") {
		patterns[path.Base(name)+"-test"] = "^scripts/" + name + `(-test)?\.sh$`
	}
	for _, name := range []string{"test-deadline-test", checkChangedTest} {
		patterns[name] += `|^internal/store/pgtest/scratch\.sh$`
	}
	for _, name := range strings.Fields("TestOrreryReleaseStepsProjectFileAccepted TestProjectMigrations_RepoDeclaresTheStoreMigrations TestProjectRunner_RepoProjectFileParses TestProjectReport_RepoDeclaresBothGates") {
		patterns["scan-"+name] = `^\.orrery/project\.toml$`
	}
	result := make(map[string]*regexp.Regexp, len(patterns))
	for key, expr := range patterns {
		result[key] = regexp.MustCompile(expr)
	}
	return result
}

func sharedToolchain(file string) bool {
	switch file {
	case "flake.nix",
		"flake.lock",
		"devenv.nix",
		"devenv-base.nix",
		"devenv.yaml",
		"devenv.lock",
		"justfile",
		"scripts/in-devenv":
		return true
	}
	return false
}

func broad(file string) bool {
	return file == ".golangci.yml" || strings.HasPrefix(file, "go.mod") || strings.HasPrefix(file, "go.sum") ||
		strings.HasPrefix(file, "sqlc.yaml") ||
		strings.HasPrefix(file, "proto/") ||
		strings.HasPrefix(file, "internal/store/") && strings.HasSuffix(file, ".sql")
}

type impact struct {
	fixtures                       map[string]bool
	hits                           map[string]bool
	seeds                          map[string]bool
	all, unknown, scans, toolchain bool
	gaps                           []string
}

func classify(changes []string, owners map[string]bool) impact {
	scope := impact{fixtures: map[string]bool{}, hits: map[string]bool{}, seeds: map[string]bool{}}
	patterns := readerPatterns()
	for _, file := range changes {
		covered := scope.seed(file, owners)
		shared := sharedToolchain(file)
		scope.toolchain = scope.toolchain || shared
		if shared || broad(file) {
			scope.all = true
			covered = true
		}
		if strings.HasPrefix(file, "web/") && !strings.HasPrefix(file, "web/build/") {
			scope.hits[webName] = true
			covered = true
		}
		for key, re := range patterns {
			if re.MatchString(file) {
				covered = true
				scope.hits[key] = true
				scope.scans = scope.scans || strings.HasPrefix(key, "scan-")
			}
		}
		if !covered || strings.HasPrefix(file, "nix/") {
			scope.gaps = append(scope.gaps, "uncovered path: "+file)
		}
	}
	scope.hits["pin-check"] = len(changes) > 0
	scope.hits["cleanup"] = true
	return scope
}

// These tests consume checkout files directly. Keep existing owner and scan
// selection, including any gaps for inputs the tests only partially exercise.
func (scope *impact) addFixtureReaders(file string) {
	switch file {
	case "docs/contract.md":
		scope.fixtures["./internal/build"] = true
		scope.fixtures["./internal/store"] = true
	case "docs/usage.md":
		scope.fixtures["./internal/ledger"] = true
		scope.fixtures["./internal/server"] = true
	case "docs/accounts.md":
		scope.fixtures["./internal/accountroute"] = true
	case ".orrery/proof-stages.toml":
		scope.fixtures["./internal/journeys/suite"] = true
	case ".orrery/project.toml":
		scope.fixtures["./cmd/orrery-deploy"] = true
		scope.fixtures["./internal/journeys/suite"] = true
		scope.fixtures["./internal/reviewers"] = true
	case ".orrery/reviewers/test_parsimony.md":
		scope.fixtures["./internal/journeys/suite"] = true
		scope.fixtures["./internal/reviewers"] = true
	case "scripts/release/orrery-deploy":
		scope.fixtures["./cmd/orrery-deploy"] = true
	case "nix/home-manager.nix":
		scope.fixtures[cliPackage] = true
	case "internal/stage/scout.json", "internal/stage/steelman.json", "internal/stage/closure.json",
		"internal/testrunner/schema.json":
		scope.fixtures["./internal/enginehost"] = true
	case "internal/planner/guide/actions.md", "internal/planner/guide/repair.md",
		"internal/planner/role.md", "internal/store/taskladder.go":
		scope.fixtures["./internal/build"] = true
	case "internal/build/verifier.md":
		scope.fixtures["./internal/interpret"] = true
	case "internal/holderhost/testdata/codex.py":
		scope.fixtures["./internal/fleethost"] = true
		scope.fixtures["./internal/holder"] = true
	case "internal/summary/testdata/fake-claude.sh":
		scope.fixtures["./internal/panehost"] = true
	case "internal/enginehost/testdata/fakeclaude.sh":
		scope.fixtures[cliPackage] = true
		scope.fixtures["./cmd/orreryd"] = true
		scope.fixtures["./internal/integration"] = true
		scope.fixtures["./internal/server"] = true
	}
}

func (scope *impact) seed(file string, owners map[string]bool) bool {
	scope.addFixtureReaders(file)
	switch {
	case file == proof.DeclarationPath || file == proof.StagePolicyPath:
		scope.fixtures["./scripts/proofproject"] = true
		scope.fixtures["./cmd/orreryd"] = true
		if file == proof.DeclarationPath {
			scope.fixtures["./internal/enginehost"] = true
		}
		return true
	case file == usageFixture:
		scope.seeds["./internal/server"] = true
	case strings.HasPrefix(file, "testdata/magnum/"):
		scope.seeds["./internal/magnumfixtures"] = true
	}
	dir := path.Dir(file)
	if strings.HasSuffix(file, ".go") && !owners[dir] {
		scope.gaps = append(scope.gaps, "package disappeared or ownership unknown: "+file)
		scope.all = true
	}
	for ; dir != "."; dir = path.Dir(dir) {
		if owners[dir] {
			scope.seeds["./"+dir] = true
			return true
		}
	}
	return file == usageFixture || strings.HasPrefix(file, "testdata/magnum/")
}

// go list supplies transitive dependencies for each production and test variant.
type importGraph struct {
	packages  map[string]bool
	importers map[string]map[string]bool
	holders   map[string]bool
}

func parseGraph(module, listing string) (importGraph, bool) {
	imports := importGraph{map[string]bool{}, map[string]map[string]bool{}, map[string]bool{}}
	prefix := module + "/"
	for line := range strings.Lines(listing) {
		name, deps, ok := strings.Cut(line, "|")
		if !ok || !strings.HasPrefix(name, prefix) {
			return imports, false
		}
		base, _, variant := strings.Cut(name, " [")
		test := variant || strings.HasSuffix(base, ".test")
		if test {
			base = strings.TrimSuffix(strings.TrimSuffix(base, ".test"), "_test")
		}
		pkg := "./" + strings.TrimPrefix(base, prefix)
		if !test {
			imports.packages[pkg] = true
		}
		imports.addDeps(pkg, prefix, deps, test)
	}
	return imports, module != "" && len(imports.packages) > 0
}

func (imports importGraph) addDeps(pkg, prefix, deps string, test bool) {
	for dep := range strings.FieldsSeq(deps) {
		if !strings.HasPrefix(dep, prefix) {
			continue
		}
		key := "./" + strings.TrimPrefix(dep, prefix)
		if imports.importers[key] == nil {
			imports.importers[key] = map[string]bool{}
		}
		imports.importers[key][pkg] = true
		if test && key == holderPackage && pkg != holderPackage {
			imports.holders[pkg] = true
		}
	}
}

func (scope *impact) packages(imports importGraph) []string {
	if scope.all || scope.unknown {
		return []string{allPackages}
	}
	selected := maps.Clone(scope.seeds)
	for seed := range scope.seeds {
		maps.Copy(selected, imports.importers[seed])
	}
	if selected[cliPackage] || selected["./cmd/orreryd"] {
		selected["./internal/integration"] = true
	}
	if selected[cliPackage] {
		selected["./internal/tmuxconf"] = true
		maps.Copy(selected, imports.holders)
	}
	// Tests read these files directly. The binaries their packages build
	// are unchanged, so add them after computing reverse dependencies.
	maps.Copy(selected, scope.fixtures)
	for _, pkg := range slices.Sorted(maps.Keys(selected)) {
		if !imports.packages[pkg] {
			scope.gaps = append(scope.gaps, "missing package or reader: "+pkg)
			scope.all = true
		}
	}
	if scope.all {
		return []string{allPackages}
	}
	return slices.Sorted(maps.Keys(selected))
}

func (scope *impact) applies(recipe, member string, pkgs []string) bool {
	switch recipe {
	case goWhole:
		// Both check and release coverage require the entire suite.
		return true
	case selectedRecipe:
		return len(pkgs) > 0
	case scanRecipe:
		if member == "scan-sockets" || member == "scan-budget" {
			return scope.scans
		}
	}
	return scope.hits[recipe] || scope.hits[member]
}

package main

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestStageReaders(t *testing.T) {
	_, policy := reviewedStages(t)
	const common = "accepted-claim reap-test-tmux reap-test-holders pin-check selected-lint selected-race selected-budget selected-sockets "
	const goSource = "doc-cites scan-TestHostSeam scan-sockets scan-budget"
	const binaries = "./cmd/orrery ./internal/cli ./internal/integration ./internal/tmuxconf ./internal/user"
	const android = "assembleDebug lintDebug android-jvm-test "
	const web = "web-stories web-typecheck web-bundle web-tests web-page "
	const generated = "sqlc-diff sqlc-generate fresh-schema schema-diff go-generate go-diff android-generate android-diff android-untracked web-generate web-diff web-untracked "
	const whole = "whole-lint whole-race whole-budget whole-sockets coverage-profile coverage-floor "
	const project = "scan-TestCompositionGateParity scan-TestIntegratedReviewKeepsOrreryTestParsimony scan-TestOrreryReleaseStepsProjectFileAccepted " +
		"scan-TestProjectMigrations_RepoDeclaresTheStoreMigrations scan-TestProjectRunner_RepoProjectFileParses " +
		"scan-TestProjectReport_RepoDeclaresBothGates scan-sockets scan-budget"
	const tools = web + generated + "doc-cites proto-lint proto-breaking alert-check postgres-test gate-remote-test lint-test role-parity-test box-cache-test lint-cache-test test-deadline-test test-budget-test gate-tail-test"
	for _, tc := range []struct{ stage, file, packages, members string }{
		{"task-gate check_changed", "internal/cli/display.go", binaries, goSource},
		{"task-gate check", "internal/cli/display.go", binaries, whole + tools + " scan-TestHostSeam scan-sockets scan-budget"},
		{"integrate", "internal/cli/display.go", binaries, goSource},
		{"release", "internal/cli/display.go", binaries, whole + goSource},
		{"integrate", "internal/store/taskladder.go", "./cmd/orreryd ./internal/build ./internal/integration ./internal/store", goSource + " postgres-test"},
		{"integrate", "docs/contract.md", "./internal/build ./internal/store", "doc-cites"},
		{"round", "docs/usage.md", "./internal/ledger ./internal/server", "doc-cites"},
		{"integration", "docs/accounts.md", "./internal/accountroute", "doc-cites"},
		{"task-gate check_changed", ".orrery/project.toml", "./cmd/orrery-deploy ./internal/journeys/suite ./internal/reviewers", project},
		{"release", ".orrery/project.toml", "./cmd/orrery-deploy ./internal/journeys/suite ./internal/reviewers", whole + project},
		{"task-gate check_changed", ".orrery/reviewers/test_parsimony.md", "./internal/journeys/suite ./internal/reviewers", "scan-TestIntegratedReviewKeepsOrreryTestParsimony scan-sockets scan-budget"},
		{"task-gate check_changed", proof.StagePolicyPath, "./cmd/orreryd ./internal/journeys/suite ./scripts/proofproject", "scan-TestCompositionGateParity scan-sockets scan-budget"},
		{"task-gate check_changed", proof.DeclarationPath, "./cmd/orreryd ./internal/enginehost ./scripts/proofproject", ""},
		{"task-gate check_changed", usageFixture, "./internal/server", web + android},
		{"task-gate check_changed", "testdata/magnum/binpb/input.bin", "./internal/magnumfixtures", android},
		{"task-gate check_changed", "testdata/magnum/json/input.json", "./internal/magnumfixtures", web},
		{"task-gate check_changed", "internal/store/schema.sql", "./...", "postgres-test sqlc-diff sqlc-generate fresh-schema schema-diff role-parity-test"},
		{"task-gate check_changed", "flake.lock", "./...", android + tools},
	} {
		t.Run(tc.stage+"/"+tc.file, func(t *testing.T) {
			repo := readerRepo(t, tc.file)
			var got []string
			for _, b := range policy.Bindings {
				if strings.TrimSpace(b.Stage+" "+b.Gate) == tc.stage {
					got = stageReaders(t, repo, b, tc.packages)
				}
			}
			want := strings.Fields(common + tc.members)
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("got %v, want %v", got, want)
			}
			t.Logf("selected %s, %d members %v", tc.packages, len(got), got)
		})
	}
}

// Only user tests build the CLI via holdertest. The daemon imports the
// documentation readers so an accidental reverse dependency is observable.
// Of the two codex.py readers, only fleethost also imports holderhost.
const readerListing = `example/internal/cli|
example/cmd/orrery|example/internal/cli
example/cmd/orrery-deploy|
example/cmd/orreryd|example/internal/build example/internal/store example/internal/ledger example/internal/accountroute example/internal/reviewers
example/internal/accountroute|
example/internal/build|
example/internal/planner|
example/internal/interpret|
example/internal/holderhost|
example/internal/fleethost|example/internal/holderhost
example/internal/holder|
example/internal/summary|
example/internal/panehost|
example/internal/store|
example/internal/ledger|
example/internal/reviewers|
example/internal/enginehost|
example/scripts/proofproject|
example/internal/hostexec|
example/internal/server|
example/internal/magnumfixtures|
example/internal/integration|
example/internal/journeys/suite|
example/internal/tmuxconf|
example/internal/holdertest|
example/internal/user|
example/internal/user.test|example/internal/holdertest
example/a|
`

func readerRepo(t *testing.T, file string) discoveryRepo {
	t.Helper()
	repo := fixtureRepo(t)
	repo.listing = readerListing
	if file == proof.DeclarationPath {
		// Keep the candidate equal to the reviewed declaration.
		repo.write(t, file, "# previous declaration")
		repo.git(
			t,
			"-c",
			"user.name=test",
			"-c",
			"user.email=test@example.org",
			"commit",
			"-qam",
			"older pin",
			"--no-gpg-sign",
		)
		repo.git(t, "tag", "--no-sign", "v1")
		repo.git(t, "checkout", "HEAD^", "--", file)
	} else {
		repo.git(t, "tag", "--no-sign", "v1")
		repo.write(t, file, "changed")
	}
	repo.git(t, "add", ".")
	repo.git(t, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qm", "edit")
	run := commands(t.Context(), local(repo.Root))
	repo.Base, _ = revision(run, "v1")
	repo.Candidate, _ = revision(run, "HEAD")
	return repo
}

func stageReaders(t *testing.T, repo discoveryRepo, b proof.StageBinding, packages string) []string {
	t.Helper()
	var selected []string
	results := map[string]Result{}
	for _, ob := range repo.Pin.Effective.Obligations {
		phase := boundPhase(b, ob)
		if phase == "" {
			continue
		}
		key := ob.Recipe + "/" + phase
		result, ok := results[key]
		if !ok {
			repo.Phase = phase
			result = repo.discover(t, ob.Recipe)
			if err := proof.SealRecipe(result.Manifest); err != nil {
				t.Fatal(err)
			}
			results[key] = result
		}
		m := result.Manifest
		if !slices.Contains(m.Coverage.Members, ob.ID) {
			consumer := &v1.ProofRecord_Consumer{Phase: phase, Scope: &v1.ProofRecord_Scope{
				Repository: repo.Pin.Repository, Base: repo.Base, Candidate: repo.Candidate,
			}}
			if !(proof.Activation{}).ExcludesReader(m, consumer, ob.ID) {
				t.Fatalf("%s lacks a sealed exclusion, gaps %v", ob.ID, m.Coverage.Gaps)
			}
			consumer.Requirement = "R1"
			if (proof.Activation{}).ExcludesReader(m, consumer, ob.ID) {
				t.Fatal("project exclusion applied to a Requirement")
			}
			continue
		}
		if len(m.Coverage.Gaps) != 0 {
			t.Fatalf("%s gaps %v", ob.ID, m.Coverage.Gaps)
		}
		selected = append(selected, ob.ID)
		for _, item := range result.Expected {
			if item.Member == ob.ID && ob.Recipe == selectedRecipe &&
				!slices.Equal(item.Packages, strings.Fields(packages)) {
				t.Errorf("%s selected %v, want %s", ob.ID, item.Packages, packages)
			}
		}
	}
	return selected
}

func TestGeneratedReaders(t *testing.T) {
	t.Parallel()
	for file, expected := range map[string]string{
		"internal/gen/api.pb.go":                 "go-generate go-diff",
		"internal/store/sqlcgen/query.sql.go":    "sqlc-generate sqlc-diff fresh-schema schema-diff",
		"android/app/src/main/java/gen/Api.java": "android-generate android-diff android-untracked",
		"web/src/gen/api.ts":                     "web-generate web-diff web-untracked",
	} {
		scope := classify([]string{file}, map[string]bool{"internal/gen": true, "internal/store/sqlcgen": true})
		for _, member := range strings.Fields(expected) {
			if !scope.applies("generated", member, nil) {
				t.Errorf("%s missed %s", file, member)
			}
		}
	}
}

func TestUncoveredPathBlocksExclusion(t *testing.T) {
	repo := readerRepo(t, "nix/module.nix")
	result := repo.discover(t, webName)
	m := result.Manifest
	if err := proof.SealRecipe(m); err != nil {
		t.Fatal(err)
	}
	c := &v1.ProofRecord_Consumer{Phase: "check-changed", Scope: &v1.ProofRecord_Scope{
		Repository: repo.Pin.Repository, Base: repo.Base, Candidate: repo.Candidate,
	}}
	if !slices.Contains(m.Coverage.Gaps, "uncovered path: nix/module.nix") ||
		(proof.Activation{}).ExcludesReader(m, c, "web-tests") {
		t.Fatalf("lost unresolved impact %v", m.Coverage)
	}
}

func TestFixturePackages(t *testing.T) {
	t.Parallel()
	graph, ok := parseGraph("example", readerListing)
	if !ok {
		t.Fatal("invalid graph")
	}
	// Fixture readers need no import of the owner. Their own importers
	// (such as the daemon for build) should stay out of the selection.
	owners := map[string]bool{}
	for pkg := range graph.packages {
		owners[strings.TrimPrefix(pkg, "./")] = true
	}
	for _, tc := range []struct{ file, packages string }{
		{".orrery/reviewers/test_parsimony.md", "./internal/journeys/suite ./internal/reviewers"},
		{"scripts/release/orrery-deploy", "./cmd/orrery-deploy"},
		{"nix/home-manager.nix", "./cmd/orrery"},
		{"internal/planner/role.md", "./internal/build ./internal/planner"},
		{"internal/build/verifier.md", "./cmd/orreryd ./internal/build ./internal/integration ./internal/interpret"},
		{"internal/holderhost/testdata/codex.py", "./internal/fleethost ./internal/holder ./internal/holderhost"},
		{"internal/summary/testdata/fake-claude.sh", "./internal/panehost ./internal/summary"},
		{"internal/enginehost/testdata/fakeclaude.sh",
			"./cmd/orrery ./cmd/orreryd ./internal/enginehost ./internal/integration ./internal/server"},
	} {
		scope := classify([]string{tc.file}, owners)
		if got := scope.packages(graph); !slices.Equal(got, strings.Fields(tc.packages)) {
			t.Errorf("%s selected %v, want %s", tc.file, got, tc.packages)
		}
		if strings.HasPrefix(tc.file, "nix/") && !slices.Contains(scope.gaps, "uncovered path: "+tc.file) {
			t.Error("lost Nix gap")
		}
	}
	delete(graph.packages, "./cmd/orrery-deploy")
	scope := classify([]string{".orrery/project.toml"}, nil)
	if got := scope.packages(graph); !slices.Equal(got, []string{allPackages}) ||
		!slices.Contains(scope.gaps, "missing package or reader: ./cmd/orrery-deploy") {
		t.Fatalf("lost missing reader: %v, gaps %v", got, scope.gaps)
	}
}

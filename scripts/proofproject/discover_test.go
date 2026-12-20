package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestCoverageDiscovery(t *testing.T) {
	t.Run("broad_config", func(t *testing.T) {
		for _, file := range strings.Fields("go.mod go.sum sqlc.yaml proto/a internal/store/m.sql flake.nix flake.lock devenv.nix devenv-base.nix devenv.yaml devenv.lock .golangci.yml justfile scripts/in-devenv") {
			scope := classify([]string{file}, nil)
			if !scope.all {
				t.Errorf("narrow for %s", file)
			}
		}
		for file, member := range map[string]string{
			"scripts/lint.sh":                  "lint-moved-checkout-test",
			"scripts/go-test-report.sh":        "check-changed-test",
			"scripts/test-deadline.sh":         "check-changed-test",
			"internal/store/pgtest/scratch.sh": "check-changed-test",
			"internal/store/schema.sql":        "role-parity-test",
			"scripts/box-cache.sh":             "lint-cache-test",
			"scripts/verify/gate-tail-test.sh": "gate-tail-test",
			"proto/a":                          "web-untracked",
			"docs/a":                           "doc-cites",
		} {
			scope := classify([]string{file}, nil)
			if !scope.applies("generated", member, nil) && !scope.hits[member] {
				t.Errorf("%s misses %s", file, member)
			}
		}
		repo := fixtureRepo(t)
		repo.write(t, "flake.lock", "new")
		selected := repo.discover(t, selectedRecipe)
		if len(selected.Expected) != 4 || !slices.Equal(selected.Expected[0].Packages, []string{"./..."}) ||
			slices.Contains(selected.Manifest.Coverage.Members, "coverage-floor") {
			t.Fatalf("selected: %+v", selected.Expected)
		}
		whole := repo.discover(t, "go-whole")
		if !slices.Contains(whole.Manifest.Coverage.Members, "coverage-floor") {
			t.Fatal("whole floor missing")
		}
	})
	t.Run("reverse_tests", func(t *testing.T) {
		repo := fixtureRepo(t)
		t.Setenv("GOWORK", "off")
		t.Setenv("GOFLAGS", "")
		repo.write(t, "go.mod", "module example\n\ngo 1.25\n")
		repo.write(t, "b/b.go", `package b; import _ "example/a"`)
		repo.write(t, "c/c.go", `package c; import _ "example/b"`)
		repo.write(t, "d/d_test.go", `package d_test; import _ "example/c"`)
		repo.write(t, "e/e_test.go", `package e; import _ "example/a"`)
		repo.write(t, "unrelated/x.go", "package unrelated")
		graph, ok := dependencies(commands(t.Context(), local(repo.Root)), &manifest{})
		scope := classify([]string{"a/data/child/x"}, map[string]bool{"a": true})
		if got := scope.packages(graph); !ok || !slices.Equal(got, strings.Fields("./a ./b ./c ./d ./e")) {
			t.Fatalf("reverse closure %v", got)
		}
	})
	t.Run("deletion", func(t *testing.T) {
		repo := fixtureRepo(t)
		if err := os.Remove(filepath.Join(repo.Root, "a/a.go")); err != nil {
			t.Fatal(err)
		}
		weird := "dir/-x \n;echo *"
		repo.write(t, weird, "bytes")
		result := repo.discover(t, selectedRecipe)
		overlays := result.Manifest.ActualOverlays
		if len(overlays) != 2 || overlays[0].Operation != "delete" || overlays[1].Path != weird ||
			overlays[1].Sha256 != digest("bytes") {
			t.Fatalf("overlay %v", overlays)
		}
		if !strings.Contains(strings.Join(result.Manifest.Coverage.Gaps, " "), "disappeared") ||
			!slices.Equal(result.Expected[0].Packages, []string{"./..."}) {
			t.Fatalf("lost package %v", result.Manifest.Coverage)
		}
	})
	t.Run("binary_readers", func(t *testing.T) {
		graph, ok := parseGraph("example", `example/lib|
example/cmd/orrery|example/lib
example/cmd/orreryd|
example/internal/integration|
example/internal/tmuxconf|
example/internal/holdertest|
example/internal/holdertest.test|example/internal/holdertest
example/new|
example/new.test|example/internal/holdertest
`)
		scope := classify([]string{"lib/x.go"}, map[string]bool{"lib": true})
		got := scope.packages(graph)
		if !ok ||
			!slices.Equal(got, strings.Fields("./cmd/orrery ./internal/integration ./internal/tmuxconf ./lib ./new")) {
			t.Fatalf("binary readers %v", got)
		}
		daemon := classify([]string{"cmd/orreryd/main.go"}, map[string]bool{"cmd/orreryd": true})
		if got := daemon.packages(graph); !slices.Equal(got, strings.Fields("./cmd/orreryd ./internal/integration")) {
			t.Fatalf("daemon %v", got)
		}
		delete(graph.packages, "./internal/integration")
		if got := scope.packages(graph); !slices.Equal(got, []string{"./..."}) || len(scope.gaps) == 0 {
			t.Fatal("missing reader silently dropped")
		}
	})
	t.Run("scans", func(t *testing.T) {
		repo := fixtureRepo(t)
		for _, file := range strings.Fields("go.mod internal/engine/capture/testdata/a android/app/src/test/a web/src/a README.md docs/architecture.md .orrery/project.toml observability/x internal/enginehost/testdata/x a/a.go") {
			repo.write(t, file, "changed")
		}
		result := repo.discover(t, scanRecipe)
		if !strings.Contains(
			strings.Join(result.Manifest.Coverage.Gaps, " "),
			"missing scan reader: ./internal/enginehost",
		) {
			t.Fatal("missing scan package was hidden")
		}
		if len(result.Expected) != 18 {
			t.Fatalf("missing scans %+v", result.Expected)
		}
		required := map[string]string{
			"TestOrreryReleaseStepsProjectFileAccepted":    "./internal/enginehost",
			"TestIntegratedReviewKeepsOrreryTestParsimony": "./cmd/orreryd",
		}
		for name, pkg := range required {
			if !slices.ContainsFunc(result.Expected, func(item Expected) bool {
				return slices.Equal(item.Tests, []string{"^" + name + "$"}) &&
					slices.Equal(item.Packages, []string{pkg})
			}) {
				t.Errorf("missing scan %s in %s", name, pkg)
			}
		}
	})
	t.Run("shared_android", func(t *testing.T) {
		repo := fixtureRepo(t)
		repo.write(t, usageFixture, "{}")
		repo.Phase = "shared-input"
		shared := repo.discover(t, "android")
		if !slices.Contains(shared.Manifest.Coverage.Members, "android-jvm-test") ||
			shared.Manifest.Coverage.Kind != "shared-input" {
			t.Fatal("fixture-only shared scope lost")
		}
		repo.Phase = "check-changed"
		if !slices.Contains(repo.discover(t, "web").Manifest.Coverage.Members, "web-tests") {
			t.Fatal("fixture-only web tests lost")
		}
		for _, file := range strings.Fields("android/x proto/x flake.nix flake.lock testdata/magnum/binpb/x testdata/usage/replay.json internal/push/testdata/epic_payloads.json internal/push/testdata/design_payloads.json") {
			if !classify([]string{file}, nil).hits["android"] {
				t.Errorf("missed Android %s", file)
			}
		}
		for _, file := range strings.Fields("testdata/usage/replay.json testdata/magnum/json/x android/app/src/main/res/font/x android/app/src/main/kotlin/io/github/joshsymonds/orrery/ui/x") {
			if !classify([]string{file}, nil).hits["web"] {
				t.Errorf("missed web %s", file)
			}
		}
		if classify([]string{"web/build/tmp"}, nil).hits["web"] {
			t.Fatal("build output triggered web")
		}
	})
	t.Run("external_inputs", testExternalInputs)
	t.Run("unknown_impact", func(t *testing.T) {
		repo := fixtureRepo(t)
		empty := repo.discover(t, "android")
		if len(empty.Expected) != 0 || empty.Manifest.SelectionBases[4].State != v1.ProofRecord_OUTCOME_NOT_APPLICABLE {
			t.Fatal("missing empty scope reason")
		}
		repo.write(t, "nix/example.nix", "x")
		repo.listing = ""
		result := repo.discover(t, selectedRecipe)
		gaps := strings.Join(result.Manifest.Coverage.Gaps, " ")
		if !strings.Contains(gaps, "nix/example.nix") || !strings.Contains(gaps, "unknown Go importers") ||
			len(result.Expected) == 0 {
			t.Fatalf("lost uncertainty %v", result)
		}
		repo.Manifest = &manifest{
			Coverage: &v1.ProofRecord_Coverage{
				Members: []string{"assembleDebug", "lintDebug", "android-jvm-test"},
			},
			RequestedOverlays: []*v1.ProofRecord_Overlay{{Path: "android/a", Operation: "delete"}},
		}
		mismatch := repo.discover(t, "android").Manifest
		if len(mismatch.RequestedOverlays) != 1 || mismatch.ActualOverlays[0].Path != "nix/example.nix" ||
			!strings.Contains(strings.Join(mismatch.Coverage.Gaps, " "), "requested overlay differs") {
			t.Fatal("overlay mismatch lost")
		}
		repo.Manifest = nil
		repo.Base = "--help"
		unknown := repo.discover(t, "android")
		if len(unknown.Expected) != 3 ||
			unknown.Manifest.SelectionBases[0].State != v1.ProofRecord_OUTCOME_UNAVAILABLE {
			t.Fatal("invalid base treated as empty")
		}
	})
}

func testExternalInputs(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	repo := fixtureRepo(t)
	repo.write(t, "proto/a", "x")
	missing := repo.discover(t, "proto").Manifest
	if missing.External[0].State != v1.ProofRecord_OUTCOME_UNAVAILABLE {
		t.Fatal("missing comparator resolved")
	}
	repo.git(t, "tag", "--no-sign", "v1", "HEAD~1")
	before := repo.discover(t, "proto").Manifest
	repo.git(t, "tag", "--no-sign", "v2", "HEAD~1")
	after := repo.discover(t, "proto").Manifest
	if before.Digest == after.Digest || before.External[0].Sha256 == after.External[0].Sha256 ||
		!strings.Contains(after.External[0].Identity, "v2") {
		t.Fatal("moving tag lost")
	}
	t.Setenv("GOFLAGS", "-mod=readonly")
	changedEnv := repo.discover(t, "proto").Manifest
	if after.Digest == changedEnv.Digest {
		t.Fatal("environment change missed")
	}
	repo.write(t, proof.DeclarationPath, "candidate")
	edited := repo.discover(t, "proto").Manifest
	if edited.DeclarationSha256 != repo.Pin.SHA256 || edited.Digest == changedEnv.Digest ||
		!strings.Contains(strings.Join(edited.Coverage.Gaps, " "), "declaration differs") {
		t.Fatal("candidate replaced review")
	}
	claims := repo.discover(t, "claims").Manifest
	accepted, err := json.Marshal(forRecipe(repo.Request, proof.Recipe{ID: "claims"}).Claims)
	if err != nil {
		t.Fatal(err)
	}
	if claims.External[0].Identity != digest(string(accepted)) {
		t.Fatal("claim inputs missing")
	}
}

type discoveryRepo struct {
	Request
	listing string
}

func fixtureRepo(t *testing.T) discoveryRepo {
	t.Helper()
	data, err := os.ReadFile("../../" + proof.DeclarationPath)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := resolve(data)
	if err != nil {
		t.Fatal(err)
	}
	repo := discoveryRepo{
		Request{
			Version:           1,
			Pin:               *pin,
			DeclarationSHA256: pin.SHA256,
			Root:              t.TempDir(),
			Artifacts:         t.TempDir(),
			Base:              "HEAD",
			Candidate:         "HEAD",
		},
		"example/a|\n",
	}
	repo.git(t, "init", "-q")
	repo.write(t, proof.DeclarationPath, string(data))
	repo.write(t, "a/a.go", "package a")
	repo.git(t, "add", ".")
	for range 2 {
		repo.git(
			t,
			"-c",
			"user.name=test",
			"-c",
			"user.email=test@example.org",
			"commit", "--no-gpg-sign",
			"--allow-empty",
			"-qm",
			"base",
		)
	}
	return repo
}

func (repo discoveryRepo) git(t *testing.T, args ...string) {
	t.Helper()
	run := local(repo.Root)
	if err := run(
		t.Context(),
		Command{Argv: append([]string{"git"}, args...), Stderr: os.Stderr},
	); err != nil {
		t.Fatal(err)
	}
}

func (repo discoveryRepo) write(t *testing.T, file, data string) {
	t.Helper()
	name := filepath.Join(repo.Root, file)
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func (repo discoveryRepo) discover(t *testing.T, id string) Result {
	t.Helper()
	req := repo.Request
	if req.Phase == "" {
		req.Phase = "check-changed"
	}
	if id == goWhole && repo.Phase == "" {
		req.Phase = "check"
	}
	if id == "claims" {
		req.Phase = "claim"
	}
	for _, ob := range req.Pin.Effective.Obligations {
		if ob.Recipe == id && slices.Contains(ob.Scope.Phases, req.Phase) {
			for _, w := range ob.Witnesses {
				req.Expected = append(req.Expected, Expected{Member: w.Member, Obligation: ob.ID, Witness: w.ID})
			}
		}
	}
	if id == "claims" {
		req.Claims = forRecipe(req, proof.Recipe{ID: id}).Claims
	}
	recipe, err := req.validate([]string{"discover", id})
	if err != nil {
		t.Fatal(err)
	}
	result, err := discover(t.Context(), req, recipe, repo.execute)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (repo discoveryRepo) execute(ctx context.Context, cmd Command) error {
	if cmd.Argv[0] == "git" {
		return local(repo.Root)(ctx, cmd)
	}
	output := "version"
	if cmd.Argv[0] == "go" && cmd.Argv[1] == "list" {
		output = "example"
		if cmd.Argv[2] == "-test" {
			output = repo.listing
		}
	}
	if _, err := io.WriteString(cmd.Stdout, output); err != nil {
		return fmt.Errorf("fixture: %w", err)
	}
	return nil
}

// The changed-paths selection base is a measured inventory. An empty diff
// between identical trees is a measurement, so it needs a nonempty identity
// that no legal path or NUL-separated list of paths can equal.
func TestChangedPathsInventory(t *testing.T) {
	changed := func(t *testing.T, m *v1.ProofRecord_Manifest) *v1.ProofRecord_Input {
		t.Helper()
		for _, in := range m.SelectionBases {
			if in.Name == "changed paths" {
				return in
			}
		}
		t.Fatal("changed paths selection base missing")
		return nil
	}
	gapped := func(m *v1.ProofRecord_Manifest) bool {
		return slices.Contains(proof.InputGaps(m), "selection_bases: changed paths")
	}
	t.Run("empty diff between identical trees", func(t *testing.T) {
		m := fixtureRepo(t).discover(t, selectedRecipe).Manifest
		in := changed(t, m)
		// internal/proof excludesCandidate accepts a selection basis only when its
		// Sha256 is the digest of its Identity, so the measured empty set must
		// hash its nonempty identity.
		if in.State != v1.ProofRecord_OUTCOME_SUCCEEDED || in.Sha256 != digest(in.Identity) ||
			in.Identity == "" || fs.ValidPath(in.Identity) {
			t.Fatalf("empty changed paths: %+v", in)
		}
		if gapped(m) {
			t.Fatalf("measured empty diff reported as a gap: %v", proof.InputGaps(m))
		}
	})
	t.Run("nonempty diff keeps its paths", func(t *testing.T) {
		repo := fixtureRepo(t)
		repo.write(t, "a/a.go", "package a\nconst Changed = 1\n")
		repo.write(t, "no-changed-paths", "untracked")
		m := repo.discover(t, selectedRecipe).Manifest
		in := changed(t, m)
		want := "a/a.go\x00no-changed-paths"
		if in.State != v1.ProofRecord_OUTCOME_SUCCEEDED || in.Identity != want ||
			in.Sha256 != digest(want) {
			t.Fatalf("nonempty changed paths: %+v", in)
		}
		if gapped(m) {
			t.Fatalf("nonempty diff reported as a gap: %v", proof.InputGaps(m))
		}
	})
	t.Run("unavailable diff stays a gap", func(t *testing.T) {
		repo := fixtureRepo(t)
		repo.Base = "refs/heads/no-such-base"
		m := repo.discover(t, selectedRecipe).Manifest
		in := changed(t, m)
		if in.State == v1.ProofRecord_OUTCOME_SUCCEEDED || in.Identity != "" {
			t.Fatalf("unavailable changed paths: %+v", in)
		}
		if !gapped(m) {
			t.Fatalf("unavailable diff not reported: %v", proof.InputGaps(m))
		}
	})
}

func TestProofInteractionManifest(t *testing.T) {
	repo := fixtureRepo(t)
	ctx := t.Context()
	run := commands(ctx, local(repo.Root))
	base, ok := revision(run, "HEAD")
	if !ok {
		t.Fatal("base")
	}
	repo.write(t, "a/a.go", "package a\nconst Peer=1\n")
	repo.git(t, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qam", "peer")
	peer, ok := revision(run, "HEAD")
	if !ok {
		t.Fatal("peer")
	}
	repo.write(t, "a/local.go", "package a\nconst Local=Peer\n")
	repo.git(t, "add", ".")
	repo.git(t, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qm", "local")
	head, ok := revision(run, "HEAD")
	if !ok {
		t.Fatal("head")
	}
	req := repo.Request
	req.Pin.Repository = repo.Root
	req.Candidate = head
	req.Base = base
	req.LocalChange = "local"
	req.Delivery = []proof.DeliveryMember{
		{Change: "peer", Repository: repo.Root, Base: base, Candidate: peer},
		{Change: "local", Repository: repo.Root, Candidate: head},
	}
	req.Phase = "check-changed"
	req.Expected = []Expected{
		{
			Member:     "selected-race",
			Obligation: "selected-race",
			Witness:    "selected-race",
			Tests:      []string{"TestRequired"},
		},
	}
	recipe := req.Pin.Effective.Recipes[1]
	result, err := discover(ctx, req, recipe, local(req.Root))
	if err != nil {
		t.Fatal(err)
	}
	req.Manifest = result.Manifest
	if err = proof.SealRecipe(req.Manifest); err != nil {
		t.Fatal(err)
	}
	measured := req.Manifest.Sources[len(req.Manifest.Sources)-1]
	if measured.Name != "peer" || measured.Identity != peer || measured.State != observed ||
		measured.Sha256 == digest(peer) ||
		len(measured.Sha256) != 64 ||
		!strings.Contains(measured.Provenance, repo.Root) {
		t.Fatal(measured)
	}
	t.Log("measured same-repository peer contribution", measured)
	req.Recheck = req.Expected
	req.Expected = result.Expected
	if _, err = verifyRuntime(ctx, req, recipe); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(req.Delivery)
	if _, err = verifyRuntime(ctx, req, recipe); err == nil {
		t.Fatal("reordered delivery accepted")
	}
	slices.Reverse(req.Delivery)
	req.Delivery[1].Authorized.Plan++
	if err = req.verifyDelivery(ctx, req.Manifest); err == nil {
		t.Fatal("report accepted changed local authorization")
	}
	req.Delivery[1].Authorized.Plan--
	repo.write(t, "a/a.go", "package a\nconst Peer=2\n")
	if err = req.verifyDelivery(ctx, req.Manifest); err == nil {
		t.Fatal("report accepted substituted contribution")
	}
	if _, err = verifyRuntime(ctx, req, recipe); err == nil {
		t.Fatal("launch accepted substituted contribution")
	}
	req.Delivery[0].Change = "a/a.go"
	if err = req.deliverySources(
		ctx,
		&manifest{Sources: []*input{{Name: "a/a.go"}}},
		false,
	); err == nil ||
		!strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("source collision: %v", err)
	}
	t.Log("recheck rejected reordered vector, substituted peer bytes at launch and report, and spoofed source name")
}

// Two stacked releases of one repository and target, released in delivery
// order. The earlier release observes its own checkout with the later Change
// bound only by the ordered delivery. The later release holds the earlier
// contribution exactly, measured at its released identity.
func TestStackedReleaseDelivery(t *testing.T) {
	repo := fixtureRepo(t)
	run := commands(t.Context(), local(repo.Root))
	identity := []string{"-c", "user.name=test", "-c", "user.email=test@example.org"}
	commit := func(msg string) string {
		t.Helper()
		repo.git(t, "add", ".")
		repo.git(t, append(identity, "commit", "--no-gpg-sign", "-qm", msg)...)
		rev, ok := revision(run, "HEAD")
		if !ok {
			t.Fatal(msg)
		}
		return rev
	}
	base, ok := revision(run, "HEAD")
	if !ok {
		t.Fatal("base")
	}
	const earlierBytes = "package a\nconst Earlier=1\n"
	repo.write(t, "a/a.go", earlierBytes)
	earlier := commit("earlier")
	repo.write(t, "a/later.go", "package a\nconst Later=Earlier\n")
	later := commit("later")
	// Same tree and parent as the earlier release, another commit identity.
	rebuilt, ok := run(
		append(
			slices.Concat([]string{"git"}, identity),
			"commit-tree",
			"--no-gpg-sign",
			"-p",
			base,
			"-m",
			"rebuilt",
			earlier+"^{tree}",
		)...,
	)
	if rebuilt = strings.TrimSpace(rebuilt); !ok || rebuilt == "" || rebuilt == earlier {
		t.Fatalf("rebuilt %q", rebuilt)
	}
	// A sibling of the earlier release from the shared base, which Git does
	// not show descending from it.
	repo.git(t, "checkout", "-q", "--detach", base)
	repo.write(t, "a/sibling.go", "package a\nconst Sibling=1\n")
	sibling := commit("sibling")
	// A descendant of the earlier release adding a symlink, which is not a
	// regular file.
	repo.git(t, "checkout", "-q", "--detach", earlier)
	if err := os.Symlink("a.go", filepath.Join(repo.Root, "a", "link.go")); err != nil {
		t.Fatal(err)
	}
	symlinked := commit("symlink")
	const target = "refs/heads/main"
	delivery := []proof.DeliveryMember{
		{Change: "earlier", Repository: repo.Root, TargetRef: target, Base: base, Candidate: earlier},
		{Change: "later", Repository: repo.Root, TargetRef: target, Base: earlier, Candidate: later},
	}
	recipe := repo.Pin.Effective.Recipes[1]
	release := func(t *testing.T, change, from, candidate string) (Request, error) {
		t.Helper()
		repo.git(t, "checkout", "-q", "--detach", candidate)
		req := repo.Request
		req.Pin.Repository = repo.Root
		req.Base, req.Candidate, req.LocalChange = from, candidate, change
		req.Delivery = slices.Clone(delivery)
		req.Phase = "check-changed"
		req.Recheck = []Expected{{
			Member:     "selected-race",
			Obligation: "selected-race",
			Witness:    "selected-race",
			Tests:      []string{"TestRequired"},
		}}
		req.Expected = req.Recheck
		result, err := discover(t.Context(), req, recipe, local(req.Root))
		if err != nil {
			return req, err
		}
		req.Manifest, req.Expected = result.Manifest, result.Expected
		return req, proof.SealRecipe(req.Manifest)
	}
	credited := func(m *manifest, change string) *input {
		for _, in := range m.GetSources() {
			if in.Name == change {
				return in
			}
		}
		return nil
	}

	t.Run("earlier release", func(t *testing.T) {
		req, err := release(t, "earlier", base, earlier)
		if err != nil {
			t.Fatalf("earlier release could not observe its own checkout: %v", err)
		}
		if in := credited(req.Manifest, "later"); in != nil {
			t.Fatalf("later Change credited at the earlier release: %v", in)
		}
		if in := credited(req.Manifest, "earlier"); in != nil {
			t.Fatalf("local Change measured as a peer: %v", in)
		}
		vector, err := json.Marshal(req.Delivery)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(req.Manifest.Config, func(in *input) bool {
			return in.Name == "ordered delivery" && in.State == observed && in.Identity == digest(string(vector))
		}) {
			t.Fatalf("ordered delivery not bound: %v", req.Manifest.Config)
		}
		if _, err = verifyRuntime(t.Context(), req, recipe); err != nil {
			t.Fatalf("fresh earlier observation: %v", err)
		}
		empty, ok := run(
			append(
				slices.Concat([]string{"git"}, identity),
				"commit-tree",
				"--no-gpg-sign",
				"-p",
				earlier,
				"-m",
				"empty",
				earlier+"^{tree}",
			)...)
		if !ok {
			t.Fatal("could not create empty descendant")
		}
		for name, edit := range map[string]func(*proof.DeliveryMember){
			"other target":         func(m *proof.DeliveryMember) { m.TargetRef = "refs/heads/other" },
			"unknown revision":     func(m *proof.DeliveryMember) { m.Candidate = strings.Repeat("f", 40) },
			"abbreviated revision": func(m *proof.DeliveryMember) { m.Candidate = later[:12] },
			"empty descendant at the original agreement base": func(m *proof.DeliveryMember) {
				m.Base, m.Candidate = base, strings.TrimSpace(empty)
			},
			"sibling of the earlier release on its target": func(m *proof.DeliveryMember) {
				m.Base, m.Candidate = base, sibling
			},
			"descendant changing nothing from its own base": func(m *proof.DeliveryMember) { m.Base = later },
			"descendant adding a symlink": func(m *proof.DeliveryMember) {
				m.Base, m.Candidate = earlier, symlinked
			},
		} {
			bad := req
			bad.Delivery = slices.Clone(delivery)
			edit(&bad.Delivery[1])
			if _, err = discover(t.Context(), bad, recipe, local(bad.Root)); err == nil {
				t.Errorf("accepted %s", name)
			}
		}
		req.Delivery[1].Candidate = rebuilt
		if _, err = verifyRuntime(t.Context(), req, recipe); err == nil {
			t.Fatal("earlier release accepted a different later release than it was bound to")
		}
	})

	t.Run("later release", func(t *testing.T) {
		req, err := release(t, "later", earlier, later)
		if err != nil {
			t.Fatal(err)
		}
		held := credited(req.Manifest, "earlier")
		want := digest(fmt.Sprintf("%q 100644 %s\n", "a/a.go", digest(earlierBytes)))
		if held == nil || held.Identity != earlier || held.State != observed || held.Sha256 != want ||
			!strings.Contains(held.Provenance, "delivery[0] "+repo.Root) || credited(req.Manifest, "later") != nil {
			t.Fatalf("earlier contribution not held exactly: %v", held)
		}
		if _, err = verifyRuntime(t.Context(), req, recipe); err != nil {
			t.Fatalf("fresh later interaction: %v", err)
		}
		repo.write(t, "a/a.go", "package a\nconst Earlier=2\n")
		if err = req.verifyDelivery(t.Context(), req.Manifest); err == nil {
			t.Fatal("substituted earlier bytes accepted")
		}
		repo.write(t, "a/a.go", earlierBytes)
		// Fresh shared commits are legitimate. Neither a shared commit
		// nor identical bytes permit changing a frozen delivery.
		for name, candidate := range map[string]string{"rebuilt identity": rebuilt, "same revision": later} {
			fresh := req
			fresh.Delivery = slices.Clone(delivery)
			fresh.Delivery[0].Candidate = candidate
			if _, err = verifyRuntime(t.Context(), fresh, recipe); err == nil {
				t.Errorf("%s accepted after discovery", name)
			}
		}
	})
}

func TestSyncReaders(t *testing.T) {
	t.Parallel()
	for path, member := range map[string]string{
		"CONTRIBUTING.md":                  "scan-TestProofTraceGuide",
		"scripts/build-web.sh":             "web-proof-test",
		"scripts/gen-stories.sh":           "web-proof-test",
		"scripts/ensure-web-modules.sh":    "web-proof-test",
		"scripts/web-proof-test.sh":        "web-proof-test",
		"internal/store/pgtest/scratch.sh": "test-deadline-test",
	} {
		s := classify([]string{path}, nil)
		if len(s.gaps) > 0 || !s.hits[member] {
			t.Errorf("%s misses %s: %v", path, member, s.gaps)
		}
	}
	if s := classify([]string{"scripts/unrecognized.sh"}, nil); len(s.gaps) != 1 {
		t.Errorf("lost unknown input: %+v", s)
	}
}

func TestPhysicalSelection(t *testing.T) {
	t.Parallel()
	measure := func(authority, pkg string) *manifest {
		req := Request{Pin: proof.Pin{Authority: authority}, Phase: "check"}
		m := &manifest{Recipe: goWhole, Coverage: &v1.ProofRecord_Coverage{}}
		if err := seal(req, []Expected{{Member: "whole-race", Packages: []string{pkg}}}, m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	a, b := measure("first", "./x"), measure("second", "./x")
	if a.Digest == b.Digest {
		t.Fatal("lost authority seal")
	}
	if len(a.Config) < 2 || a.Config[0].Identity != b.Config[0].Identity ||
		a.Config[0].Identity == measure("second", "./y").Config[0].Identity {
		t.Error("missing distinct physical measurement of effective selection")
	}
}

func TestSelectedMeasurement(t *testing.T) {
	t.Setenv("GOMAXPROCS", "4")
	t.Setenv("ORRERY_TEST_PG_TMPDIR", "/tmp")
	repo := fixtureRepo(t)
	repo.write(t, "a/a.go", "package a\nconst Changed = 1\n")
	repo.git(t, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qam", "edit")
	repo.Base = "HEAD^"
	measure := func(recipe string) []byte {
		t.Helper()
		result := repo.discover(t, recipe)
		if err := proof.SealRecipe(result.Manifest); err != nil {
			t.Fatal(err)
		}
		if len(result.Expected) == 0 || len(proof.InputGaps(result.Manifest)) != 0 {
			t.Fatalf("%s discovery incomplete: %v", recipe, proof.InputGaps(result.Manifest))
		}
		return proof.Measurement(result.Manifest)
	}
	first := measure(selectedRecipe)
	if first == nil {
		t.Fatal("selected Go checks have no physical identity")
	}
	if measure("cleanup") != nil {
		t.Fatal("host cleanup cannot be shared")
	}
	repo.listing += "example/b|example/a\n"
	if slices.Equal(first, measure(selectedRecipe)) {
		t.Fatal("missed new reverse dependency")
	}
	repo.listing = "example/a|\n"
	for key, value := range map[string]string{"GOMAXPROCS": "8", "ORRERY_TEST_PG_TMPDIR": "/dev/shm"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, value)
			if slices.Equal(first, measure(selectedRecipe)) {
				t.Errorf("missed changed %s", key)
			}
		})
	}
	t.Setenv("GOFLAGS", "-tags=other")
	if slices.Equal(first, measure(selectedRecipe)) {
		t.Fatal("missed changed environment")
	}
}

// Exercise the reporter independently of impact filtering. Every case starts
// with complete inputs so a missing measurement cannot be a discovery gap.
func TestMeasurementPhases(t *testing.T) {
	repo := fixtureRepo(t)
	base := repo.discover(t, goWhole)
	measure := func(t *testing.T, recipe string, req Request, want bool) {
		t.Helper()
		m := proto.CloneOf(base.Manifest)
		m.Config = slices.DeleteFunc(m.Config, func(in *input) bool {
			return in.Name == proof.MeasurementSeal || in.Name == proof.ReceiverSeal
		})
		m.Digest, m.Recipe, m.Coverage.Kind = "", recipe, req.Phase
		m.RequestedOverlays = req.Manifest.GetRequestedOverlays()
		m.ActualOverlays = m.RequestedOverlays
		if err := seal(req, base.Expected, m); err != nil {
			t.Fatal(err)
		}
		if err := proof.SealRecipe(m); err != nil || len(proof.InputGaps(m)) != 0 {
			t.Fatalf("%s/%s incomplete: %v %v", recipe, req.Phase, err, proof.InputGaps(m))
		}
		if got := proof.Measurement(m) != nil; got != want {
			t.Errorf("%s/%s measured = %t, want %t", recipe, req.Phase, got, want)
		}
		binding := proof.StageBinding{
			Stage: "integrate",
			Scope: proof.Scope{Required: true, Phases: []string{req.Phase}},
		}
		if _, ok := binding.PeerChecks(req.Phase, m); ok != (want && recipe == selectedRecipe) {
			t.Errorf("%s/%s opted into sharing without a command mapping = %t", recipe, req.Phase, ok)
		}
	}
	for _, recipe := range repo.Pin.Effective.Recipes {
		for _, phase := range []string{"check", "check-changed", "coverage"} {
			req := repo.Request
			req.Phase = phase
			measure(t, recipe.ID, req, recipe.ID == goWhole && phase == "check" ||
				recipe.ID == selectedRecipe && phase == "check-changed")
		}
	}
	for name, req := range map[string]Request{
		"delivery": {Delivery: []proof.DeliveryMember{{}}},
		"claims":   {Claims: []Claim{{}}},
		"overlays": {Manifest: &manifest{RequestedOverlays: []*v1.ProofRecord_Overlay{{Path: "a/a.go", Mode: "100644", Operation: "replace", Sha256: repo.Pin.SHA256}}}},
	} {
		t.Run(name, func(t *testing.T) {
			req.Pin, req.Phase = repo.Pin, "check-changed"
			measure(t, selectedRecipe, req, false)
		})
	}
}

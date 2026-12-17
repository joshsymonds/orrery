package enginehost

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
)

// A pinned reporter that measured an empty changed-paths basis recorded it as
// SUCCEEDED with no identity, and the engine applied that selection on the wire
// manifest the reporter re-derives at runtime. The legacy case builds that
// reporter from the current source, so the regression needs no git history.
// The updated reporter records the empty marker and must apply the same
// selection with no synthetic gap, through the same runtime recheck.
func TestEmptySelectionRunsOnPinnedReporter(t *testing.T) {
	for _, tt := range []struct {
		name   string
		legacy bool
	}{
		{name: "legacy reporter", legacy: true},
		{name: "updated reporter"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			project, req := emptyWholeProject(t)
			if tt.legacy {
				installLegacyReporter(t)
			}
			scope := req.Receiver.Scope
			h := hostexec.NewLocal()
			auth := emptySelectionAuth(scope.Repository)
			resolved, err := project.Resolve(ctx, auth, req)
			if err != nil {
				t.Fatal(err)
			}
			if len(resolved.Unknowns) != 0 || len(resolved.Actual.GetCoverage().GetGaps()) != 0 {
				t.Fatalf("empty selection blocks application: %q", resolved.Unknowns)
			}
			spec := checkSelected(t, project, auth, resolved, "whole-race")
			wire := spec.exchange.req.Manifest
			row := changedPathsRow(wire)
			if tt.legacy {
				if got := wire.GetCoverage().GetGaps(); !slices.Equal(got, []string{syntheticSelectionGap}) ||
					row.GetIdentity() != "" {
					t.Fatalf("legacy wire manifest lost its reporter-sealed form: %q %q", got, row.GetIdentity())
				}
			} else if got := wire.GetCoverage().GetGaps(); len(got) != 0 || row.GetIdentity() != emptyChangedPaths ||
				row.GetSha256() != sha256Hex(emptyChangedPaths) {
				t.Fatalf("updated wire manifest gaps %q, changed paths %v", got, row)
			}
			// A whole-repository race run also reports the scan witnesses it covers
			// (broadScans). This reduced checkout cannot satisfy those, so those gaps
			// are genuine and remain; the assertions below only concern the synthetic gap.
			obs := runSelectedRecipe(t, spec, candidateWorktree(t, h, scope), h)
			if slices.Contains(obs.Coverage.Gaps, syntheticSelectionGap) ||
				slices.ContainsFunc(
					obs.Coverage.Gaps,
					func(gap string) bool { return strings.HasPrefix(gap, "whole-race") },
				) {
				t.Fatalf("synthetic gap echoed or selected member gapped: %q", obs.Coverage.Gaps)
			}
			if !slices.ContainsFunc(obs.Members, func(m *v1.ProofRecord_Member) bool {
				return m.Name == "whole-race" && m.State == v1.ProofRecord_OUTCOME_SUCCEEDED
			}) {
				t.Fatalf("selected member did not run: %v", obs.Members)
			}
		})
	}
}

// Source text of the reporter's changed-paths recording, as it is now and as
// the legacy reporter wrote it before the empty marker existed.
const (
	currentChangedPaths = "\tchanged := strings.Join(tree.changes, \"\\x00\")\n" +
		"\tif len(tree.changes) == 0 {\n\t\tchanged = noChangedPaths\n\t}\n"
	legacyChangedPaths = "\tchanged := strings.Join(tree.changes, \"\\x00\")\n"
)

// installLegacyReporter replaces the reviewed reporter in the test's tools
// directory with a build of the same source that records an empty diff the
// legacy way. go build -overlay supplies the patched file, so the tree and its
// history stay untouched, and the build fails if the source no longer holds
// the lines it patches.
func installLegacyReporter(t *testing.T) {
	t.Helper()
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	reviewed, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(reviewed, "scripts", "proofproject", "manifest.go")
	source, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), currentChangedPaths) {
		t.Fatal("reporter no longer records changed paths in the form the legacy fixture patches")
	}
	dir := t.TempDir()
	patched := filepath.Join(dir, "manifest.go")
	patchedSource := strings.Replace(string(source), currentChangedPaths, legacyChangedPaths, 1)
	if err = os.WriteFile(patched, []byte(patchedSource), 0o600); err != nil {
		t.Fatal(err)
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {manifest: patched}})
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(dir, "overlay.json")
	if err = os.WriteFile(overlayPath, overlay, 0o600); err != nil {
		t.Fatal(err)
	}
	h := hostexec.NewLocal()
	binary := filepath.Join(filepath.Dir(goPath), "recipe")
	if _, err = h.Command(t.Context(), hostexec.CommandCall{
		Dir:  reviewed,
		Argv: []string{"go", "build", "-overlay", overlayPath, "-o", binary, "./scripts/proofproject"},
	}); err != nil {
		t.Fatal(err)
	}
}

// The synthetic gap is dropped from the observation only. A genuine gap the
// reporter reports for the same empty selection stays and keeps it unapplied.
func TestEmptySelectionKeepsGenuineGaps(t *testing.T) {
	ctx := t.Context()
	project, req := reducedProject(t)
	project.Expected[0].Tests = []string{"TestPresent"}
	scope := req.Receiver.Scope
	scope.Base = scope.Candidate
	req.Requested.Coverage.Basis = scope.Candidate
	h := hostexec.NewLocal()
	auth := emptySelectionAuth(scope.Repository)
	resolved, err := project.Resolve(ctx, auth, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.Unknowns) != 0 {
		t.Fatalf("empty selection blocks application: %q", resolved.Unknowns)
	}
	spec := checkSelected(t, project, auth, resolved, "selected-race")
	obs := runSelectedRecipe(t, spec, candidateWorktree(t, h, scope), h)
	if obs.Integrity == v1.ProofRecord_OUTCOME_SUCCEEDED ||
		slices.Contains(obs.Coverage.Gaps, syntheticSelectionGap) ||
		!slices.Contains(obs.Coverage.Gaps, "selected-race: unresolved race packages") {
		t.Fatalf("genuine gap not kept or synthetic echoed: %v %q", obs.Integrity, obs.Coverage.Gaps)
	}
}

// emptyWholeProject reviews the whole recipe, whose race member runs ./...
// and so resolves its packages even when the checkout has no changed paths.
func emptyWholeProject(t *testing.T) (ProjectRecipes, proof.InputRequest) {
	t.Helper()
	project, req := reducedProject(t)
	var recipe *proof.Recipe
	for i := range project.Pin.Effective.Recipes {
		if project.Pin.Effective.Recipes[i].ID == "go-whole" {
			recipe = &project.Pin.Effective.Recipes[i]
		}
	}
	if recipe == nil {
		t.Fatal("reviewed pin has no whole recipe")
	}
	req.Requested.Recipe = recipe.ID
	req.Requested.Argv = recipe.Argv
	req.Requested.Directory = recipe.Directory
	req.Requested.Coverage.Kind = "check"
	project.Expected = []proof.RecipeExpected{
		{Member: "whole-race", Obligation: "whole-race", Witness: "whole-race", Tests: []string{"TestPresent"}},
	}
	scope := req.Receiver.Scope
	scope.Base = scope.Candidate
	req.Requested.Coverage.Basis = scope.Candidate
	return project, req
}

func emptySelectionAuth(repo string) proof.RunAuthority {
	return proof.RunAuthority{
		Isolation: repo,
		Access: proof.Access{
			Principal:  proof.Principal{Kind: "session", ID: "reader"},
			Authorizer: &physicalFixture{},
		},
	}
}

func checkSelected(
	t *testing.T,
	project ProjectRecipes,
	auth proof.RunAuthority,
	resolved proof.ResolvedInputs,
	member string,
) ProofCheck {
	t.Helper()
	work := proof.RunWork{
		Fence:         proof.Fence{WorkID: "job", Generation: 1},
		WardenRequest: "run",
		Source: proof.MemberSet{
			Inputs:    resolved,
			Execution: &v1.ProofRecord_Execution{Members: []string{member}},
		},
	}
	spec, err := project.Check(t.Context(), auth, work)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func candidateWorktree(t *testing.T, h hostexec.Host, scope *v1.ProofRecord_Scope) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "candidate")
	if err := addStepWorktree(t.Context(), h, scope.Repository, root, scope.Candidate); err != nil {
		t.Fatal(err)
	}
	return root
}

// runSelectedRecipe runs the reviewed reporter for a checked exchange and
// projects its observation. It asserts nothing about the outcome.
func runSelectedRecipe(t *testing.T, spec ProofCheck, root string, h hostexec.Host) *v1.ProofRecord_Observation {
	t.Helper()
	ctx := t.Context()
	x := spec.exchange
	dir := t.TempDir()
	prefix, err := x.prepare(ctx, h, root, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.Command(
		ctx,
		hostexec.CommandCall{Dir: root, Argv: slices.Concat(prefix, x.recipe.Argv)},
	); err != nil {
		t.Fatal(err)
	}
	check := physicalCheck{
		spec:        spec,
		exchangeDir: dir,
		capture:     evidenceCapture{host: h, blobs: evidenceBlobs{dir: t.TempDir()}},
		saved:       ProofPlacement{Current: &v1.ProofRecord_Attempt{Run: "occurrence"}},
	}
	obs := &v1.ProofRecord_Observation{AttemptId: x.req.AttemptID, Coverage: &v1.ProofRecord_Coverage{}}
	if err = check.projectObservation(ctx, obs); err != nil {
		t.Fatal(err)
	}
	return obs
}

// A verified empty selection is the only shape whose engine view differs. Each
// other shape keeps the reporter's sealed manifest, gaps included.
func TestEmptySelectionEngineView(t *testing.T) {
	commit := strings.Repeat("1", 40)
	ex, result := legacyEmptyReport(t, commit)
	wire := result.Manifest
	canonical, err := ex.selection(result, wire.Tree)
	if err != nil {
		t.Fatal(err)
	}
	if !ex.emptySelection || len(canonical.GetCoverage().GetGaps()) != 0 {
		t.Fatalf("verified empty selection not canonical: %v %q", ex.emptySelection, canonical.GetCoverage().GetGaps())
	}
	// The identity is the reporter's marker, and its digest is that identity's
	// SHA-256, as internal/proof requires of every selection basis.
	const marker = "/no changed paths"
	row := changedPathsRow(canonical)
	if row == nil || row.Identity != marker || row.Sha256 != sha256Hex(marker) ||
		row.Provenance != "git diff base + untracked" || row.State != v1.ProofRecord_OUTCOME_SUCCEEDED {
		t.Fatalf("canonical row %v", row)
	}
	if digest, err := proof.ManifestDigest(
		canonical,
	); err != nil || digest != canonical.Digest ||
		digest == wire.Digest {
		t.Fatalf("canonical digest %q, wire %q: %v", canonical.Digest, wire.Digest, err)
	}
	if !slices.Equal(wire.GetCoverage().GetGaps(), []string{syntheticSelectionGap}) ||
		changedPathsRow(wire).Identity != "" {
		t.Fatalf("wire manifest altered: %q %q", wire.GetCoverage().GetGaps(), changedPathsRow(wire).Identity)
	}
	// A second, independent discovery of the same selection yields the same view.
	otherEx, otherResult := legacyEmptyReport(t, commit)
	otherView, err := otherEx.selection(otherResult, otherResult.Manifest.Tree)
	if err != nil || !proto.Equal(canonical, otherView) {
		t.Fatalf("canonical view not comparable across discoveries: %v", err)
	}
}

// The engine's view must be a selection the proof itself accepts when it
// excludes a reader: each basis hashes its identity, and the candidate and
// base are the commit the consumer names.
func TestEmptySelectionViewIsExcludable(t *testing.T) {
	commit := strings.Repeat("1", 40)
	ex, result := legacyEmptyReport(t, commit)
	canonical, err := ex.selection(result, result.Manifest.Tree)
	if err != nil {
		t.Fatal(err)
	}
	view := proto.CloneOf(canonical)
	const member = "other-member"
	// The excluded reader's own basis, as the engine hashes it when it excludes.
	view.SelectionBases = append(view.SelectionBases, &v1.ProofRecord_Input{
		Name:       member,
		State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
		Identity:   "not applicable",
		Sha256:     sha256Hex("not applicable"),
		Provenance: "reader exclusion",
	})
	seal(t, view)
	consumer := &v1.ProofRecord_Consumer{
		Scope: &v1.ProofRecord_Scope{Repository: "example-repository", Base: commit, Candidate: commit},
		Phase: "check",
	}
	if !(proof.Activation{}).ExcludesReader(view, consumer, member) {
		t.Fatalf("engine view refused by the proof's exclusion rule: %v", view.SelectionBases)
	}
}

// Only an empty selection whose base and candidate are the same nonempty
// commit may take the canonical view. Two empty revisions are not a commit.
func TestEmptySelectionNeedsCommit(t *testing.T) {
	ex, result := legacyEmptyReport(t, strings.Repeat("1", 40))
	ex.req.Base, ex.req.Candidate = "", ""
	wire := result.Manifest
	if err := proof.SealRecipe(wire); err != nil {
		t.Fatal(err)
	}
	if got := wire.GetCoverage().GetGaps(); !slices.Equal(got, []string{syntheticSelectionGap}) {
		t.Fatalf("fixture gaps %q", got)
	}
	if _, ok := ex.canonicalSelection(wire, true); ok {
		t.Fatal("empty revisions took the canonical empty selection")
	}
}

func TestEmptySelectionRefusesOtherShapes(t *testing.T) {
	commit := strings.Repeat("1", 40)
	overlay := &v1.ProofRecord_Overlay{Path: "x", Operation: "write", Mode: "-rw-r--r--", Sha256: sha256Hex("x")}
	tests := []struct {
		name string
		edit func(*projectExchange, *v1.ProofRecord_Manifest)
		want []string
		// view is set only for the verified empty selection itself.
		view bool
	}{
		{
			name: "verified empty selection",
			edit: func(*projectExchange, *v1.ProofRecord_Manifest) {},
			view: true,
		},
		{
			name: "duplicate changed paths",
			edit: func(_ *projectExchange, m *v1.ProofRecord_Manifest) {
				m.SelectionBases = append(m.SelectionBases, changedPathsRow(m))
			},
			want: []string{syntheticSelectionGap},
		},
		{
			name: "failed changed paths",
			edit: func(_ *projectExchange, m *v1.ProofRecord_Manifest) {
				changedPathsRow(m).State = v1.ProofRecord_OUTCOME_FAILED
			},
			want: []string{syntheticSelectionGap},
		},
		{
			name: "unknown changed paths",
			edit: func(_ *projectExchange, m *v1.ProofRecord_Manifest) {
				changedPathsRow(m).State = v1.ProofRecord_OUTCOME_UNKNOWN
			},
			want: []string{syntheticSelectionGap},
		},
		{
			name: "missing changed paths",
			edit: func(_ *projectExchange, m *v1.ProofRecord_Manifest) {
				m.SelectionBases = slices.DeleteFunc(m.SelectionBases, func(in *v1.ProofRecord_Input) bool {
					return in.Name == changedPathsInput
				})
			},
		},
		{
			name: "identified changed paths",
			edit: func(_ *projectExchange, m *v1.ProofRecord_Manifest) {
				row := changedPathsRow(m)
				row.Identity, row.Sha256 = "a.go", sha256Hex("a.go")
			},
		},
		{
			name: "changed paths from another producer",
			edit: func(_ *projectExchange, m *v1.ProofRecord_Manifest) {
				changedPathsRow(m).Provenance = "fixture changed paths"
			},
			want: []string{syntheticSelectionGap},
		},
		{
			name: "base differs from candidate",
			edit: func(ex *projectExchange, _ *v1.ProofRecord_Manifest) {
				ex.req.Candidate = strings.Repeat("3", 40)
			},
			want: []string{syntheticSelectionGap},
		},
		{
			name: "overlay",
			edit: func(ex *projectExchange, m *v1.ProofRecord_Manifest) {
				ex.req.Manifest.RequestedOverlays = []*v1.ProofRecord_Overlay{overlay}
				m.RequestedOverlays = []*v1.ProofRecord_Overlay{overlay}
			},
			want: []string{"requested overlay differs from actual", syntheticSelectionGap},
		},
		{
			name: "reported gap before sealing",
			edit: func(_ *projectExchange, m *v1.ProofRecord_Manifest) {
				m.Coverage.Gaps = []string{"candidate declaration differs from reviewed pin"}
			},
			want: []string{"candidate declaration differs from reviewed pin", syntheticSelectionGap},
		},
		{
			name: "genuine gap beside the empty selection",
			edit: func(_ *projectExchange, m *v1.ProofRecord_Manifest) {
				m.Sources[0].State = v1.ProofRecord_OUTCOME_UNAVAILABLE
			},
			want: []string{syntheticSelectionGap, "sources: a.go"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex, result := legacyEmptyReport(t, commit)
			tt.edit(&ex, result.Manifest)
			seal(t, result.Manifest)
			view, err := ex.selection(result, result.Manifest.Tree)
			if err != nil {
				t.Fatal(err)
			}
			if tt.view {
				if !ex.emptySelection || len(view.GetCoverage().GetGaps()) != 0 {
					t.Fatalf("not the empty selection view: %v %q", ex.emptySelection, view.GetCoverage().GetGaps())
				}
				return
			}
			if ex.emptySelection || !slices.Equal(view.GetCoverage().GetGaps(), tt.want) ||
				!proto.Equal(view, result.Manifest) {
				t.Fatalf("view %v gaps %q, want %q", ex.emptySelection, view.GetCoverage().GetGaps(), tt.want)
			}
		})
	}
	t.Run("tampered digest", func(t *testing.T) {
		ex, result := legacyEmptyReport(t, commit)
		result.Manifest.Digest = "tampered"
		if _, err := ex.selection(result, result.Manifest.Tree); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("accepted unsealed digest: %v", err)
		}
	})
}

// Only the synthetic gap is dropped from a verified report, and only for an
// empty selection. Every other gap, including a repeated one, stays.
func TestEmptySelectionReportedGaps(t *testing.T) {
	gap := "recipe exit 1"
	empty := projectExchange{emptySelection: true}
	if got := empty.reportedGaps([]string{syntheticSelectionGap, gap}); !slices.Equal(got, []string{gap}) {
		t.Fatalf("empty selection kept %q", got)
	}
	if got := empty.reportedGaps(
		[]string{syntheticSelectionGap, syntheticSelectionGap},
	); !slices.Equal(
		got,
		[]string{syntheticSelectionGap},
	) {
		t.Fatalf("repeated synthetic gap %q", got)
	}
	if got := empty.reportedGaps(
		[]string{"selection_bases: changed paths extra", gap},
	); !slices.Equal(
		got,
		[]string{"selection_bases: changed paths extra", gap},
	) {
		t.Fatalf("other gap cleared %q", got)
	}
	shaped := projectExchange{}
	if got := shaped.reportedGaps(
		[]string{syntheticSelectionGap, gap},
	); !slices.Equal(
		got,
		[]string{syntheticSelectionGap, gap},
	) {
		t.Fatalf("non-empty selection cleared %q", got)
	}
}

// legacyEmptyReport is a reporter-shaped manifest whose changed-paths basis is
// the measured empty diff: SUCCEEDED, no identity, the digest of nothing.
func legacyEmptyReport(t *testing.T, commit string) (projectExchange, proof.RecipeResult) {
	t.Helper()
	item := proof.RecipeExpected{
		Obligation: "whole-race",
		Member:     "whole-race",
		Witness:    "whole-race",
		Tests:      []string{"TestPresent"},
	}
	m := &v1.ProofRecord_Manifest{
		Recipe:            "go-whole",
		Argv:              []string{"go", "run", "./scripts/proofproject", "run", "go-whole"},
		Directory:         ".",
		DeclarationSha256: sha256Hex("declaration"),
		Tree:              sha256Hex("tree"),
		Coverage:          &v1.ProofRecord_Coverage{Kind: "check", Basis: commit, Members: []string{item.Member}},
		Sources:           []*v1.ProofRecord_Input{verifiedRow("a.go")},
		Dependencies:      []*v1.ProofRecord_Input{verifiedRow("go.sum")},
		Toolchain:         []*v1.ProofRecord_Input{verifiedRow("go")},
		Environment:       []*v1.ProofRecord_Input{verifiedRow("PATH")},
		Config:            []*v1.ProofRecord_Input{verifiedRow(".orrery/proofs.toml")},
		External:          []*v1.ProofRecord_Input{verifiedRow("external inventory")},
		SelectionBases: []*v1.ProofRecord_Input{
			commitRow("base", commit),
			commitRow("candidate", commit),
			commitRow("HEAD", commit),
			{
				Name:       changedPathsInput,
				State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
				Sha256:     sha256Hex(""),
				Provenance: "git diff base + untracked",
			},
		},
	}
	seal(t, m)
	ex := projectExchange{req: proof.RecipeRequest{
		Version:           proof.Version,
		DeclarationSHA256: m.DeclarationSha256,
		Base:              commit,
		Candidate:         commit,
		Phase:             "check",
		Expected:          []proof.RecipeExpected{item},
		Manifest:          &v1.ProofRecord_Manifest{},
	}}
	return ex, proof.RecipeResult{
		Version:           proof.Version,
		DeclarationSHA256: m.DeclarationSha256,
		Phase:             "check",
		Expected:          []proof.RecipeExpected{item},
		Manifest:          m,
	}
}

func verifiedRow(name string) *v1.ProofRecord_Input {
	return &v1.ProofRecord_Input{
		Name:       name,
		State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
		Identity:   "identity " + name,
		Sha256:     sha256Hex(name),
		Provenance: "fixture " + name,
	}
}

func commitRow(name, commit string) *v1.ProofRecord_Input {
	in := verifiedRow(name)
	in.Identity, in.Sha256 = commit, sha256Hex(commit)
	return in
}

func changedPathsRow(m *v1.ProofRecord_Manifest) *v1.ProofRecord_Input {
	for _, in := range m.SelectionBases {
		if in.Name == changedPathsInput {
			return in
		}
	}
	return nil
}

func sha256Hex(s string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}

// seal gives a manifest the digest a reporter would, before the engine seals it.
func seal(t *testing.T, m *v1.ProofRecord_Manifest) {
	t.Helper()
	m.Digest = ""
	digest, err := proof.ManifestDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	m.Digest = digest
}

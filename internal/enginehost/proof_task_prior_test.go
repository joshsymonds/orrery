package enginehost

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Exercise the reviewed dispatcher in separate checkouts. The index, HEAD,
// changed paths and source inventories change even for an unrelated edit.
func TestMeasuredWriterCandidates(t *testing.T) {
	project, req, auth := measuredRecipe(t, false)
	scope := req.Receiver.Scope
	before := stepGitTestCommit(
		t,
		scope.Repository,
		map[string]string{"android/app/src/main/AndroidManifest.xml": "<manifest/>"},
	)
	after := stepGitTestCommit(t, scope.Repository, map[string]string{"README.md": "updated instructions"})
	edited := stepGitTestCommit(
		t,
		scope.Repository,
		map[string]string{"small/a.go": "package small\nfunc changed() int {return 1}\n"},
	)
	for _, recipe := range project.Pin.Effective.Recipes {
		if recipe.ID != "go-selected" && recipe.ID != "android" {
			continue
		}
		measure := func(head string) proof.ResolvedInputs {
			t.Helper()
			c := proto.CloneOf(req.Receiver)
			c.Scope.Candidate, c.Phase, c.Task = head, "check-changed", "T1"
			c.Obligation, c.Expectation = recipe.Members[0].ID, recipe.Members[0].ID
			m := proto.CloneOf(req.Requested)
			m.Recipe, m.Argv, m.Directory = recipe.ID, recipe.Argv, recipe.Directory
			in, err := project.Resolve(t.Context(), auth, proof.InputRequest{Receiver: c, Requested: m})
			if err != nil {
				t.Fatal(err)
			}
			return in
		}
		a, b := measure(before), measure(after)
		if a.Actual.Tree == b.Actual.Tree || !proof.ComparableWriterChecks(scope.Base, a, b) {
			t.Errorf("%s: changed candidates not comparable, gaps %v and %v", recipe.ID, a.Unknowns, b.Unknowns)
		}
		if recipe.ID == "go-selected" {
			c := measure(edited)
			if !proof.ComparableWriterChecks(scope.Base, b, c) {
				t.Fatal("same selector should permit comparison")
			}
			checkWriterComparison(t, b, c)
		}
		if recipe.ID == "android" &&
			!slices.Equal(b.Actual.Coverage.Members, []string{"assembleDebug", "lintDebug", "android-jvm-test"}) {
			t.Errorf("Android readers: %v", b.Actual.Coverage.Members)
		}
		for name, change := range map[string]func(*v1.ProofRecord_Manifest){
			"environment": func(m *v1.ProofRecord_Manifest) { m.Environment[0].Identity = "changed" },
			"selector":    func(m *v1.ProofRecord_Manifest) { m.Config[len(m.Config)-1].Identity = m.Digest },
			"unsure":      func(m *v1.ProofRecord_Manifest) { m.Coverage.Gaps = []string{"unknown reader"} },
			"overlay":     func(m *v1.ProofRecord_Manifest) { m.RequestedOverlays = []*v1.ProofRecord_Overlay{{Path: "dirty"}} },
			"wrong head":  func(m *v1.ProofRecord_Manifest) { m.SelectionBases = a.Actual.SelectionBases },
		} {
			changed := b
			changed.Actual = proto.CloneOf(b.Actual)
			change(changed.Actual)
			var err error
			changed.Actual.Digest, err = proof.ManifestDigest(changed.Actual)
			if err != nil {
				t.Fatal(err)
			}
			if proof.ComparableWriterChecks(scope.Base, a, changed) {
				t.Errorf("%s accepted %s", recipe.ID, name)
			}
		}
	}
}

func checkWriterComparison(t *testing.T, b, c proof.ResolvedInputs) {
	t.Helper()
	f := newAssessFixture(assessApplies)
	j := f.judgment
	j.Request.GetRequest().GetApplicability().Source.Scope.Candidate = b.Receiver.Scope.Candidate
	j.Request.Scope.Candidate = c.Receiver.Scope.Candidate
	for _, rec := range j.Citations {
		switch rec.Id {
		case "source-manifest":
			rec.Payload = &v1.ProofRecord_Manifest_{Manifest: b.Actual}
		case "green-manifest":
			rec.Payload = &v1.ProofRecord_Manifest_{Manifest: c.Actual}
		}
	}
	if _, _, err := f.assess(t); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`Changed Sources (1, preview): ["small/a.go"]`, b.Receiver.Scope.Candidate, c.Receiver.Scope.Candidate, "reopens the affected work"} {
		if !strings.Contains(f.probe.starts[0].Prompt, want) {
			t.Errorf("missing %s from source comparison", want)
		}
	}
}

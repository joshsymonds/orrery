package compose

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

func TestProofOverlayInventory(t *testing.T) {
	repo := composeRepo(t)
	base := composeRevision(
		t,
		repo,
		"",
		"before",
		map[string]string{"a": "old", "same": "stable", "gone": "old", "solution": "broken"},
		nil,
	)
	candidate := composeRevision(
		t,
		repo,
		base,
		"after",
		map[string]string{"a": "new", ":literal": "test", "solution": "fixed"},
		[]string{"gone"},
	)
	paths := []string{"a", "same", "gone", ":literal", "missing"}
	host := hostexec.NewLocal()
	commit, err := Overlay(t.Context(), host, repo, base, candidate, paths, testRef)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := InspectOverlay(t.Context(), host, repo, base, candidate, commit, paths)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"a":        "changed",
		"same":     "unchanged",
		"gone":     "deleted",
		":literal": "added",
		"missing":  "absent",
	}
	if inv.Base != base || inv.Candidate != candidate || inv.Tree == inv.BaseTree || inv.Tree == inv.CandidateTree ||
		composeFiles(t, repo, commit)["solution"] != "broken" {
		t.Fatal(inv)
	}
	for _, e := range inv.Entries {
		if e.Operation != want[e.Path] || e.Candidate != e.Actual {
			t.Fatal(e)
		}
		delete(want, e.Path)
		if e.Path == "a" &&
			(e.Actual.Mode != "100644" || e.Actual.Object == e.Base.Object || e.Actual.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("new")))) {
			t.Fatal(e)
		}
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
	bad, err := InspectOverlay(t.Context(), host, repo, base, candidate, candidate, []string{"a"})
	if err != nil || bad.Entries[len(bad.Entries)-1].Operation != "extraneous" {
		t.Fatal(bad, err)
	}
	mismatch, err := InspectOverlay(t.Context(), host, repo, base, candidate, base, []string{"a"})
	if err != nil || mismatch.Entries[0].Operation != "mismatch" {
		t.Fatal(mismatch, err)
	}
}

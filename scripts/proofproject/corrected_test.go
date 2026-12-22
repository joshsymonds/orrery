package main

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

// A corrective Change replaces what an earlier Change of the same Contract released. Both stay in the ordered
// delivery, and the corrected release must still be measurable for its new combined judgment.
func TestCorrectedReleaseDelivery(t *testing.T) {
	repo := fixtureRepo(t)
	run := commands(t.Context(), local(repo.Root))
	commit := func(msg, text string) string {
		t.Helper()
		repo.write(t, "a/a.go", text)
		repo.git(t, "add", ".")
		repo.git(t, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--no-gpg-sign", "-qm", msg)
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
	defective := commit("defective", "package a\nconst Released=1\n")
	corrected := commit("corrected", "package a\nconst Released=2\n")
	const target = "refs/heads/main"
	req := repo.Request
	req.Pin.Repository = repo.Root
	req.Base, req.Candidate, req.LocalChange = defective, corrected, "corrected"
	req.Delivery = []proof.DeliveryMember{
		{Change: "defective", Repository: repo.Root, TargetRef: target, Base: base, Candidate: defective},
		{Change: "corrected", Repository: repo.Root, TargetRef: target, Base: defective, Candidate: corrected},
	}
	req.Phase = "check-changed"
	req.Recheck = []Expected{{
		Member: "selected-race", Obligation: "selected-race", Witness: "selected-race", Tests: []string{"TestRequired"},
	}}
	req.Expected = req.Recheck
	result, err := discover(t.Context(), req, repo.Pin.Effective.Recipes[1], local(req.Root))
	if err != nil {
		t.Fatalf("the corrected release cannot be measured beside the release it corrects: %v", err)
	}
	if !slices.ContainsFunc(result.Manifest.Config, func(in *input) bool { return in.Name == "ordered delivery" }) {
		t.Fatalf("ordered delivery not bound: %v", result.Manifest.Config)
	}
}

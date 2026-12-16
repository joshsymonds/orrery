package enginehost

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// reopenWithIdentity sets the resolved identity the physical check carries on the fixture's exchange: the expected witnesses
// and a required recheck, with the host directories discover assigns. The attempt is not set here: production Reopen does not
// know it, and the recipe takes it from the caller. It then reserves and reopens the check through the real producer.
func reopenWithIdentity(t *testing.T, x *reopenFixture) ReviewedReservation {
	t.Helper()
	x.f.mu.Lock()
	req := &x.f.spec.exchange.req
	req.Version = proof.Version
	req.Phase = "check"
	req.Manifest.Coverage = &v1.ProofRecord_Coverage{Kind: req.Phase, Basis: x.base}
	req.Expected = []proof.RecipeExpected{{
		Obligation: "obligation-1", Member: "unit", Witness: "witness-1",
		Packages: []string{"./pkg"}, Tests: []string{"TestOne"},
	}}
	req.Recheck = []proof.RecipeExpected{{Obligation: "obligation-1", Member: "unit", Witness: "witness-1"}}
	req.Root = filepath.Join(t.TempDir(), "work")
	req.Artifacts = filepath.Join(t.TempDir(), "outputs")
	x.f.mu.Unlock()
	want := x.reserved(t)
	got, err := x.producer.Reopen(t.Context(), want)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	return got
}

// decodeReviewedRecipe decodes a recipe exactly as the reporter does: one JSON document of the proof.RecipeRequest wire type,
// with no unknown fields and no trailing data.
func decodeReviewedRecipe(t *testing.T, data []byte) proof.RecipeRequest {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var req proof.RecipeRequest
	if err := dec.Decode(&req); err != nil {
		t.Fatalf("decode reporter request: %v\n%s", err, data)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		t.Fatalf("trailing recipe data: %v", err)
	}
	return req
}

func TestReviewedRecipeFromReopenedReservation(t *testing.T) {
	t.Run("full-request-round-trips-through-reporter-contract", func(t *testing.T) {
		x := newReopenFixture(t)
		got := reopenWithIdentity(t, x)
		recipe, err := got.Recipe("attempt-recipe")
		if err != nil {
			t.Fatalf("recipe: %v", err)
		}
		req := decodeReviewedRecipe(t, recipe)
		if err := proof.CheckVersion(req.Version); err != nil {
			t.Fatalf("version: %v", err)
		}
		if err := req.Pin.Validate(); err != nil {
			t.Fatalf("reporter pin validation: %v", err)
		}
		if req.DeclarationSHA256 != req.Pin.SHA256 || req.Base != x.base || req.Candidate != x.f.rev ||
			req.Phase == "" {
			t.Fatalf(
				"selection = declaration %q base %q candidate %q phase %q",
				req.DeclarationSHA256,
				req.Base,
				req.Candidate,
				req.Phase,
			)
		}
		if req.AttemptID != "attempt-recipe" {
			t.Fatalf("attempt = %q, want the caller's attempt", req.AttemptID)
		}
		if req.Root != reviewedRecipeRoot || req.Artifacts != reviewedRecipeArtifacts ||
			req.Pin.Repository != reviewedRecipeRepository {
			t.Fatalf("logical paths = root %q artifacts %q repository %q", req.Root, req.Artifacts, req.Pin.Repository)
		}
		carried := got.exchange.req
		if !reflect.DeepEqual(req.Expected, carried.Expected) || !reflect.DeepEqual(req.Recheck, carried.Recheck) {
			t.Fatalf(
				"expected %+v recheck %+v, want carried %+v %+v",
				req.Expected,
				req.Recheck,
				carried.Expected,
				carried.Recheck,
			)
		}
		if !proto.Equal(req.Manifest, carried.Manifest) {
			t.Fatalf("manifest = %v, want carried %v", req.Manifest, carried.Manifest)
		}
	})
	t.Run("no-host-paths-or-secrets", func(t *testing.T) {
		x := newReopenFixture(t)
		got := reopenWithIdentity(t, x)
		recipe, err := got.Recipe("attempt-recipe")
		if err != nil {
			t.Fatalf("recipe: %v", err)
		}
		check := x.prepared(t)
		for _, host := range []string{x.f.repo, check.dir, got.exchange.req.Root, got.exchange.req.Artifacts} {
			if host != "" && bytes.Contains(recipe, []byte(host)) {
				t.Fatalf("recipe discloses host path %q: %s", host, recipe)
			}
		}
	})
	t.Run("distinct-attempts-yield-distinct-requests", func(t *testing.T) {
		x := newReopenFixture(t)
		got := reopenWithIdentity(t, x)
		first, err := got.Recipe("attempt-a")
		if err != nil {
			t.Fatalf("first recipe: %v", err)
		}
		second, err := got.Recipe("attempt-b")
		if err != nil {
			t.Fatalf("second recipe: %v", err)
		}
		if bytes.Equal(first, second) {
			t.Fatal("distinct attempts produced identical recipes")
		}
		if a := decodeReviewedRecipe(t, first).AttemptID; a != "attempt-a" {
			t.Fatalf("first attempt = %q", a)
		}
		if b := decodeReviewedRecipe(t, second).AttemptID; b != "attempt-b" {
			t.Fatalf("second attempt = %q", b)
		}
	})
	t.Run("preserves-original-without-alias", func(t *testing.T) {
		x := newReopenFixture(t)
		got := reopenWithIdentity(t, x)
		root, artifacts := got.exchange.req.Root, got.exchange.req.Artifacts
		repository, witness := got.exchange.req.Pin.Repository, got.exchange.req.Expected[0].Witness
		first, err := got.Recipe("attempt-recipe")
		if err != nil {
			t.Fatalf("recipe: %v", err)
		}
		if got.exchange.req.Root != root || got.exchange.req.Artifacts != artifacts ||
			got.exchange.req.Pin.Repository != repository || got.exchange.req.AttemptID != "" ||
			got.exchange.req.Expected[0].Witness != witness {
			t.Fatalf("recipe changed the reservation: %+v", got.exchange.req)
		}
		decoded := decodeReviewedRecipe(t, first)
		decoded.Expected[0].Witness = "mutated"
		decoded.Manifest.Argv[0] = "mutated"
		second, err := got.Recipe("attempt-recipe")
		if err != nil {
			t.Fatalf("second recipe: %v", err)
		}
		if !bytes.Equal(first, second) {
			t.Fatalf("recipe changed after the caller mutated a decoded copy:\n%s\n%s", first, second)
		}
	})
	t.Run("refuse-disclosure-of-host-path", func(t *testing.T) {
		x := newReopenFixture(t)
		got := reopenWithIdentity(t, x)
		got.exchange.req.Manifest.Argv = append(got.exchange.req.Manifest.Argv, got.exchange.req.Root)
		if recipe, err := got.Recipe("attempt-recipe"); !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("recipe=%s err=%v, want ErrReviewedAuthority", recipe, err)
		}
	})
	t.Run("refuse-carried-attempt-that-differs", func(t *testing.T) {
		x := newReopenFixture(t)
		got := reopenWithIdentity(t, x)
		got.exchange.req.AttemptID = "attempt-carried"
		if recipe, err := got.Recipe("attempt-other"); !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("recipe=%s err=%v, want ErrReviewedSubstitution", recipe, err)
		}
		if recipe, err := got.Recipe("attempt-carried"); err != nil {
			t.Fatalf("matching carried attempt refused: %v (%s)", err, recipe)
		}
	})
	t.Run("refuse-missing-identity", func(t *testing.T) {
		cases := map[string]func(*ReviewedReservation){
			"zero-reservation":    func(r *ReviewedReservation) { *r = ReviewedReservation{} },
			"no-expected":         func(r *ReviewedReservation) { r.exchange.req.Expected = nil },
			"no-manifest":         func(r *ReviewedReservation) { r.exchange.req.Manifest = nil },
			"no-repository":       func(r *ReviewedReservation) { r.exchange.req.Pin.Repository = "" },
			"no-pin-base":         func(r *ReviewedReservation) { r.exchange.req.Pin.Base = "" },
			"source-not-pin-base": func(r *ReviewedReservation) { r.Source = strings.Repeat("c", 40) },
			"unsupported-version": func(r *ReviewedReservation) { r.exchange.req.Version = 0 },
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				x := newReopenFixture(t)
				got := reopenWithIdentity(t, x)
				mutate(&got)
				if recipe, err := got.Recipe("attempt-recipe"); !errors.Is(err, ErrReviewedAuthority) {
					t.Fatalf("%s: recipe=%s err=%v, want ErrReviewedAuthority", name, recipe, err)
				}
			})
		}
		t.Run("no-attempt-argument", func(t *testing.T) {
			x := newReopenFixture(t)
			got := reopenWithIdentity(t, x)
			if recipe, err := got.Recipe(""); !errors.Is(err, ErrReviewedAuthority) {
				t.Fatalf("recipe=%s err=%v, want ErrReviewedAuthority", recipe, err)
			}
		})
	})
}

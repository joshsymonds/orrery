package enginehost

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

// reviewedRecipeWant is the reporter's canonical private recipe: logical sandbox paths only, never a host path.
const reviewedRecipeWant = `{"root":"work","artifacts":"reports/members","pin":{"repository":"reviewed"}}`

// reopenWithIdentity sets the proof identity the recipe request carries on the physical fixture's exchange: an attempt, the
// expected witnesses and a required recheck. It then reserves and reopens the check through the real producer.
func reopenWithIdentity(t *testing.T, x *reopenFixture) ReviewedReservation {
	t.Helper()
	x.f.mu.Lock()
	req := &x.f.spec.exchange.req
	req.AttemptID = "attempt-recipe"
	req.Expected = []proof.RecipeExpected{{
		Obligation: "obligation-1", Member: "unit", Witness: "witness-1",
		Packages: []string{"./pkg"}, Tests: []string{"TestOne"},
	}}
	req.Recheck = []proof.RecipeExpected{{Obligation: "obligation-1", Member: "unit", Witness: "witness-1"}}
	x.f.mu.Unlock()
	want := x.reserved(t)
	got, err := x.producer.Reopen(t.Context(), want)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	return got
}

func TestReviewedRecipeFromReopenedReservation(t *testing.T) {
	t.Run("canonical-logical-recipe-without-host-paths", func(t *testing.T) {
		x := newReopenFixture(t)
		got := reopenWithIdentity(t, x)
		recipe, err := got.Recipe()
		if err != nil {
			t.Fatalf("recipe: %v", err)
		}
		if string(recipe) != reviewedRecipeWant {
			t.Fatalf("recipe = %s, want %s", recipe, reviewedRecipeWant)
		}
		check := x.prepared(t)
		for _, host := range []string{x.f.repo, check.dir} {
			if host != "" && bytes.Contains(recipe, []byte(host)) {
				t.Fatalf("recipe discloses host path %q: %s", host, recipe)
			}
		}
	})
	t.Run("carries-proof-identity-of-resolved-exchange", func(t *testing.T) {
		x := newReopenFixture(t)
		got := reopenWithIdentity(t, x)
		req := got.exchange.req
		if req.AttemptID != "attempt-recipe" {
			t.Fatalf("attempt = %q, want attempt-recipe", req.AttemptID)
		}
		if len(req.Expected) != 1 || req.Expected[0].Witness != "witness-1" || req.Expected[0].Member != "unit" {
			t.Fatalf("expected = %+v, want the resolved witness", req.Expected)
		}
		if len(req.Recheck) != 1 || req.Recheck[0].Witness != "witness-1" {
			t.Fatalf("recheck = %+v, want the resolved recheck", req.Recheck)
		}
		if argv := req.Manifest.GetArgv(); strings.Join(argv, " ") != "/bin/check check" {
			t.Fatalf("selected manifest argv = %v, want the approved argv", argv)
		}
		if got.Source != x.base || req.Pin.Base != x.base {
			t.Fatalf("source = %q, pin base = %q, want earlier source %q", got.Source, req.Pin.Base, x.base)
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
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				x := newReopenFixture(t)
				got := reopenWithIdentity(t, x)
				mutate(&got)
				if recipe, err := got.Recipe(); !errors.Is(err, ErrReviewedAuthority) {
					t.Fatalf("%s: recipe=%s err=%v, want ErrReviewedAuthority", name, recipe, err)
				}
			})
		}
	})
}

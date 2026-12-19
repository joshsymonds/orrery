package delivery

import (
	"encoding/json"
	"fmt"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Candidate is resolved by the host from its Git object database independently
// of the discovery reporter.
type Candidate struct {
	Commit string
	Tree   string
}

// CheckMeasurement identifies an ordinary shared check after discovery.
// The controller supplies the delivery, isolation and sampling policy. An
// exact match permits looking up evidence, never taking another stage's
// authority. Independent samples and deployment checks stay with their owners.
func CheckMeasurement(id string, auth proof.RunAuthority, run proof.RecipeRequest, git Candidate) (Measurement, error) {
	m := run.Manifest
	if blank(id) || !ordinary(auth, run) || !measured(run) || git.Commit != run.Candidate || git.Tree != m.Tree ||
		!declaredCheck(run) {
		return Measurement{}, ErrInvalid
	}
	digest, err := proof.ManifestDigest(m)
	if err != nil || m.Digest != digest || run.Pin.Validate() != nil {
		return Measurement{}, ErrInvalid
	}
	// Selection and overrides belong to the reviewed request even when
	// the reporter doesn't include them in the physical manifest digest.
	inputs, err := json.Marshal(struct {
		Isolation   string                 `json:"isolation"`
		Manifest    string                 `json:"manifest"`
		Overrides   *proof.Overrides       `json:"overrides"`
		Declaration proof.Declaration      `json:"effective"`
		Expected    []proof.RecipeExpected `json:"expected"`
		Recheck     []proof.RecipeExpected `json:"recheck"`
	}{auth.Isolation, digest, run.Pin.Overrides, run.Pin.Effective, run.Expected, run.Recheck})
	if err != nil {
		return Measurement{}, fmt.Errorf("encode reviewed check: %w", err)
	}
	return Measurement{
		Delivery:  id,
		Candidate: run.Candidate,
		Recipe:    m.Recipe,
		Inputs:    Digest(string(inputs)),
		Sample:    "shared",
	}, nil
}

func ordinary(auth proof.RunAuthority, run proof.RecipeRequest) bool {
	return !blank(auth.Isolation) && !auth.Fresh && !auth.Independent && auth.FreshnessID == "" &&
		run.Version == proof.Version &&
		len(run.Delivery)+len(run.Claims) == 0 && run.LocalChange == "" && len(run.Expected) != 0
}

func measured(run proof.RecipeRequest) bool {
	m := run.Manifest
	return !blank(run.Candidate) && !blank(run.Base) && m != nil &&
		len(m.RequestedOverlays)+len(m.ActualOverlays) == 0 && len(proof.InputGaps(m)) == 0 &&
		m.GetCoverage().GetBasis() == run.Base && m.GetCoverage().GetKind() == run.Phase &&
		m.DeclarationSha256 == run.DeclarationSHA256 && run.Pin.SHA256 == run.DeclarationSHA256
}

func declaredCheck(run proof.RecipeRequest) bool {
	decl := run.Pin.Effective
	m := run.Manifest
	if !slices.ContainsFunc(decl.Recipes, func(r proof.Recipe) bool {
		return r.ID == m.Recipe && r.Directory == m.Directory && slices.Equal(r.Argv, m.Argv) && coversInputs(r, run)
	}) {
		return false
	}
	if len(run.Expected) != len(m.Coverage.Members) {
		return false
	}
	for i, item := range run.Expected {
		if item.Member != m.Coverage.Members[i] {
			return false
		}
		if !slices.ContainsFunc(decl.Obligations, func(o proof.Obligation) bool {
			s := o.Scope
			return o.ID == item.Obligation && o.Recipe == m.Recipe && proof.ReusableCheck(&v1.ProofRecord_Obligation{
				Consumer: &v1.ProofRecord_Consumer{
					Phase: run.Phase,
				},
				Fresh:        s.Fresh,
				Always:       s.Always,
				AfterRelease: s.AfterRelease,
			}) &&
				slices.Contains(s.Phases, run.Phase) && slices.ContainsFunc(o.Witnesses, func(w proof.Witness) bool {
				return w.ID == item.Witness && w.Member == item.Member
			})
		}) {
			return false
		}
	}
	return true
}

// The protocol inventories can be nonempty and still omit a required
// declaration. Unknown input mappings cannot establish equivalence.
func coversInputs(recipe proof.Recipe, run proof.RecipeRequest) bool {
	m := run.Manifest
	groups := map[string][]*v1.ProofRecord_Input{
		"tree": m.SelectionBases, "selection": m.SelectionBases, "source": m.Sources,
		"dependency": m.Dependencies, "toolchain": m.Toolchain, "environment": m.Environment,
		"config": m.Config, "external": m.External,
	}
	for _, in := range recipe.Inputs {
		if !in.Required {
			continue
		}
		name := in.Name
		if in.Path != "" {
			name = in.Path
		}
		if !slices.ContainsFunc(groups[in.Kind], func(record *v1.ProofRecord_Input) bool {
			return record.Name == name && (in.Kind != "tree" || record.Identity == run.Candidate) &&
				(in.Kind != "selection" || record.Identity == run.Base)
		}) {
			return false
		}
	}
	return true
}

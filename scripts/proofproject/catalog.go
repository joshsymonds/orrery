package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/proof"
)

func directory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("absolute directory required: %q", path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve directory: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() || resolved == "/" {
		return "", fmt.Errorf("invalid directory %q", resolved)
	}
	return resolved, nil
}

func (r *Request) validate(args []string) (proof.Recipe, error) {
	var empty proof.Recipe
	if err := proof.CheckVersion(r.Version); err != nil {
		return empty, fmt.Errorf("request: %w", err)
	}
	if err := r.Pin.Validate(); err != nil {
		return empty, fmt.Errorf("pin: %w", err)
	}
	if r.DeclarationSHA256 != r.Pin.SHA256 || strings.TrimSpace(r.Base) == "" || strings.TrimSpace(r.Candidate) == "" {
		return empty, fmt.Errorf("missing selection or mismatched declaration")
	}
	var err error
	r.Root, err = directory(r.Root)
	if err != nil {
		return empty, err
	}
	r.Artifacts, err = directory(r.Artifacts)
	if err != nil {
		return empty, err
	}
	if strings.HasPrefix(r.Root+"/", r.Artifacts+"/") || strings.HasPrefix(r.Artifacts+"/", r.Root+"/") {
		return empty, fmt.Errorf("overlapping directories")
	}
	for _, recipe := range r.Pin.Effective.Recipes {
		if recipe.ID == args[1] {
			return recipe, r.validateRecipe(args, recipe)
		}
	}
	return empty, fmt.Errorf("unknown recipe %q", args[1])
}

func (r *Request) validateRecipe(args []string, recipe proof.Recipe) error {
	if len(recipe.Discovery) != 1 || recipe.Directory != "." {
		return fmt.Errorf("unsupported recipe layout")
	}
	argv := recipe.Discovery[0].Argv
	if args[0] == runAction {
		argv = recipe.Argv
		if err := r.validateManifest(recipe); err != nil {
			return err
		}
	}
	if !slices.Equal(argv, append([]string{"go", "run", "./scripts/proofproject"}, args...)) {
		return fmt.Errorf("command differs from reviewed argv")
	}
	if (recipe.Discovery[0].Kind == "claim") != (len(r.Claims) > 0) {
		return fmt.Errorf("claims required only for claim batch")
	}
	if err := r.validateClaims(); err != nil {
		return err
	}
	return r.validateExpected(recipe)
}

func (r *Request) validateExpected(recipe proof.Recipe) error {
	type link struct{ obligation, member, witness string }
	allowed := map[link]bool{}
	for _, o := range r.Pin.Effective.Obligations {
		if o.Recipe == recipe.ID && slices.Contains(o.Scope.Phases, r.Phase) {
			for _, w := range o.Witnesses {
				allowed[link{o.ID, w.Member, w.ID}] = true
			}
		}
	}
	if len(r.Expected) == 0 {
		return fmt.Errorf("missing expected members")
	}
	for _, e := range r.Expected {
		key := link{e.Obligation, e.Member, e.Witness}
		if r.AttemptID != "" && r.Manifest != nil && !slices.Contains(r.Manifest.GetCoverage().GetMembers(), e.Member) {
			return fmt.Errorf("member %q absent from manifest", e.Member)
		}
		if !allowed[key] {
			return fmt.Errorf("unknown or duplicate expectation %v", key)
		}
		delete(allowed, key)
	}
	return nil
}

func (r *Request) validateClaims() error {
	for _, claim := range r.Claims {
		if err := validateClaimIdentity(claim); err != nil {
			return err
		}
		for _, w := range claim.Witnesses {
			if strings.TrimSpace(w) == "" {
				return fmt.Errorf("empty claim witness")
			}
		}
		for _, output := range claim.Evidence {
			if output.GetSha256() == "" || output.GetName() == "" {
				return fmt.Errorf("missing claim evidence identity")
			}
		}
	}
	return nil
}

func (r *Request) validateManifest(recipe proof.Recipe) error {
	manifest := r.Manifest
	if manifest == nil || manifest.Tree == "" || manifest.Digest == "" || r.AttemptID == "" {
		return fmt.Errorf("missing resolved manifest or attempt")
	}
	if manifest.Recipe != recipe.ID || manifest.Directory != recipe.Directory ||
		!slices.Equal(manifest.Argv, recipe.Argv) {
		return fmt.Errorf("manifest recipe mismatch")
	}
	coverage := manifest.GetCoverage()
	if manifest.DeclarationSha256 != r.DeclarationSHA256 || coverage.GetBasis() != r.Base ||
		coverage.GetKind() != r.Phase {
		return fmt.Errorf("manifest selection or declaration mismatch")
	}
	return nil
}

func hasAgreement(claim Claim) bool {
	agreement := claim.Agreement
	return agreement.GetContract() != "" && agreement.GetVersion() > 0 && agreement.GetPlan() > 0
}

func validateClaimIdentity(claim Claim) error {
	if !hasAgreement(claim) || len(claim.Artifacts) > 0 && len(claim.Argv) == 0 ||
		claim.Requirement == "" && (claim.Task == "" || claim.Run == "") ||
		claim.Phase == "" ||
		len(claim.Witnesses) == 0 && (strings.TrimSpace(claim.Conclusion) == "" || len(claim.Argv) == 0) ||
		(len(claim.Argv) == 0) == (len(claim.Evidence) == 0) ||
		len(claim.Argv) > 0 && strings.TrimSpace(claim.Argv[0]) == "" {
		return fmt.Errorf("incomplete accepted claim")
	}
	return nil
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func discover(ctx context.Context, req Request, recipe proof.Recipe, execute Execute) (Result, error) {
	run := commands(ctx, execute)
	result := &manifest{
		Recipe: recipe.ID, Argv: recipe.Argv, Directory: recipe.Directory, DeclarationSha256: req.DeclarationSHA256,
		Coverage:          &v1.ProofRecord_Coverage{Kind: req.Phase, Basis: req.Base},
		RequestedOverlays: req.Manifest.GetRequestedOverlays(),
	}
	tree := inventory(run, req, result)
	if err := req.deliverySources(ctx, result, true); err != nil {
		return Result{}, err
	}
	if err := runtimeInputs(run, req, result); err != nil {
		return Result{}, err
	}
	if len(result.RequestedOverlays) > 0 &&
		!slices.EqualFunc(
			result.RequestedOverlays,
			result.ActualOverlays,
			func(a, b *v1.ProofRecord_Overlay) bool { return proto.Equal(a, b) },
		) {
		tree.unknown = true
		result.Coverage.Gaps = append(result.Coverage.Gaps, "requested overlay differs from checkout")
	}
	scope := classify(tree.changes, tree.owners)
	if tree.unknown {
		scope.unknown = true
		scope.gaps = append(scope.gaps, "unknown impact: incomplete checkout or selection base")
	}
	var graph importGraph
	if recipe.Discovery[0].Kind == "go" {
		var ok bool
		graph, ok = dependencies(run, result)
		if !ok {
			scope.gaps = append(scope.gaps, "unknown Go importers: incomplete go list -test")
			if recipe.ID == selectedRecipe {
				scope.all = true
			}
		}
	}
	expected := scope.selectMembers(req, recipe, graph, result)
	if recipe.ID == androidName {
		tree.androidInputs(result)
	}
	result.Coverage.Gaps = append(result.Coverage.Gaps, scope.gaps...)
	result.Config = append(
		result.Config,
		record(proof.RuntimeCheckSeal, proof.RuntimeCheckIdentity, proof.RuntimeCheckProvenance, true),
	)
	if err := seal(req, expected, result); err != nil {
		return Result{}, err
	}
	return Result{Manifest: result, Expected: expected}, nil
}

func dependencies(run query, result *manifest) (importGraph, bool) {
	module, found := run("go", "list", "-m", "-f", "{{.Path}}")
	listing, listed := run("go", "list", "-test", "-f", `{{.ImportPath}}|{{join .Deps " "}}`, "./...")
	graph, parsed := parseGraph(strings.TrimSpace(module), listing)
	ok := found && listed && parsed
	if result.Recipe == selectedRecipe {
		result.Dependencies = append(
			result.Dependencies,
			record(
				"holdertest binary consumers",
				fmt.Sprint(slices.Sorted(maps.Keys(graph.holders))),
				"go list test variants importing internal/holdertest",
				ok,
			),
			record(
				"integration and tmuxconf binary readers",
				"cmd/orrery -> internal/integration internal/tmuxconf; cmd/orreryd -> internal/integration",
				"project reader mapping",
				true,
			),
		)
	}
	result.Dependencies = append(
		result.Dependencies,
		record(
			"production and test reverse imports",
			digest(module+listing),
			"go list -test ./... (includes holdertest binary consumers)",
			ok,
		),
	)
	return graph, ok
}

func (scope *impact) selectMembers(req Request, recipe proof.Recipe, imports importGraph, result *manifest) []Expected {
	var packages []string
	switch recipe.ID {
	case selectedRecipe:
		packages = scope.packages(imports)
	case goWhole:
		packages = []string{allPackages}
	}
	expected := make([]Expected, 0, len(req.Expected))
	for _, item := range req.Expected {
		required := requiresGoWitness(item, recipe.ID)
		if !required && !scope.mandatory(req, item) &&
			!scope.applies(recipe.ID, item.Member, packages) {
			result.SelectionBases = append(
				result.SelectionBases,
				&input{
					Name:       item.Member,
					State:      v1.ProofRecord_OUTCOME_NOT_APPLICABLE,
					Provenance: "no changed input matched reader or package scope",
				},
			)
			continue
		}
		if recipe.ID == scanRecipe {
			scope.scan(recipe, &item, imports)
		} else if len(packages) > 0 || required {
			item.Packages = packages
		}
		result.Coverage.Members = append(result.Coverage.Members, item.Member)
		expected = append(expected, item)
	}
	return expected
}

func (scope *impact) mandatory(req Request, item Expected) bool {
	if req.Phase == "check" || len(req.Claims) > 0 || scope.unknown {
		return true
	}
	return slices.ContainsFunc(req.Pin.Effective.Obligations, func(o proof.Obligation) bool {
		if o.ID != item.Obligation {
			return false
		}
		// A shared build environment change reaches every whole-check
		// reader and the Android toolchain, even with no source edits.
		return o.Scope.Always || o.Scope.Fresh || o.Scope.AfterRelease ||
			scope.toolchain && (slices.Contains(o.Scope.Phases, "check") || o.Recipe == androidName)
	})
}

func (scope *impact) scan(recipe proof.Recipe, item *Expected, imports importGraph) {
	for _, member := range recipe.Members {
		if member.ID != item.Member {
			continue
		}
		pkg, pattern, ok := strings.Cut(member.Selector, " ")
		if !ok || !strings.HasPrefix(pkg, "./") {
			return
		}
		item.Packages = []string{pkg}
		names := item.Tests
		item.Tests = []string{pattern}
		for _, name := range names {
			if name != pattern {
				item.Tests = append(item.Tests, name)
			}
		}
		if !imports.packages[pkg] {
			scope.gaps = append(scope.gaps, "missing scan reader: "+pkg+" "+pattern)
		}
		return
	}
}

func seal(req Request, expected []Expected, result *manifest) error {
	data, err := json.Marshal(struct {
		Pin      proof.Pin  `json:"pin"`
		Expected []Expected `json:"expected"`
	}{req.Pin, expected})
	if err != nil {
		return fmt.Errorf("encode discovery authority: %w", err)
	}
	// Both Go batches keep their own reports, sockets and holder builds.
	// Each batch also reaps orphaned test resources before running. Seal
	// the resolved package and test list, leaving the standalone cleanup
	// obligations due for each owner.
	isolated := result.Recipe == goWhole && req.Phase == "check" ||
		result.Recipe == selectedRecipe && req.Phase == "check-changed" && len(req.Delivery) == 0
	if isolated && len(req.Claims) == 0 && len(req.Manifest.GetRequestedOverlays()) == 0 {
		pin := req.Pin
		pin.Authority = ""
		physical, physicalErr := json.Marshal([]any{pin, expected})
		if physicalErr != nil {
			return fmt.Errorf("encode physical inputs: %w", physicalErr)
		}
		if result.Recipe == selectedRecipe {
			result.Config = append(
				result.Config,
				record(proof.PeerPhaseSeal, req.Phase, "reviewed selected Go check", true),
			)
		}
		result.Config = append(
			result.Config,
			record(proof.MeasurementSeal, digest(string(physical)), "reviewed recipe and resolved expectations", true),
		)
	}
	result.Config = append(
		result.Config,
		record(proof.ReceiverSeal, digest(string(data)), "reviewed pin and resolved expectations", true),
	)
	for _, group := range [][]*input{result.Environment, result.Toolchain, result.External, result.Dependencies, result.SelectionBases, result.Sources} {
		for _, in := range group {
			if in.State == v1.ProofRecord_OUTCOME_UNAVAILABLE {
				result.Coverage.Gaps = append(result.Coverage.Gaps, "unavailable: "+in.Name)
			}
		}
	}
	encoded, err := (proto.MarshalOptions{Deterministic: true}).Marshal(result)
	if err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}
	result.Digest = digest(string(encoded))
	return nil
}

// Re-run the original selection inside the actual execution envelope. The
// scheduled subset must still be part of that exact discovery.
func verifyRuntime(ctx context.Context, req Request, recipe proof.Recipe) ([]Expected, error) {
	original := req
	original.Expected = req.Recheck
	current, err := discover(ctx, original, recipe, local(req.Root))
	if err != nil {
		return nil, err
	}
	if err = proof.SealRecipe(current.Manifest); err != nil {
		return nil, fmt.Errorf("runtime manifest: %w", err)
	}
	if !proto.Equal(current.Manifest, req.Manifest) {
		return nil, proof.ErrStale
	}
	for _, e := range req.Expected {
		if !slices.ContainsFunc(current.Expected, func(item Expected) bool {
			return item.Member == e.Member && item.Obligation == e.Obligation && item.Witness == e.Witness &&
				slices.Equal(item.Tests, e.Tests) &&
				slices.Equal(item.Packages, e.Packages)
		}) {
			return nil, proof.ErrIntegrity
		}
	}
	return current.Expected, nil
}

func requiresGoWitness(item Expected, recipe string) bool {
	return len(item.Tests) > 0 && (recipe == selectedRecipe || recipe == goWhole || recipe == scanRecipe)
}

func (req *Request) verifyDelivery(ctx context.Context, result *manifest) error {
	if len(req.Delivery) == 0 {
		return nil
	}
	current := new(manifest)
	if err := req.deliverySources(ctx, current, false); err != nil {
		return err
	}
	if !slices.ContainsFunc(
		result.GetConfig(),
		func(config *input) bool { return proto.Equal(config, current.Config[0]) },
	) {
		return proof.ErrStale
	}
	start := len(result.Sources) - len(current.Sources)
	if start < 0 ||
		!slices.EqualFunc(
			current.Sources,
			result.Sources[start:],
			func(a, b *input) bool { return proto.Equal(a, b) },
		) {
		return proof.ErrStale
	}
	return nil
}

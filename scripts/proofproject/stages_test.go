package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

func reviewedStages(t *testing.T) (*proof.Pin, proof.StagePolicy) {
	t.Helper()
	stages, err := os.ReadFile("../../" + proof.StagePolicyPath)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../" + proof.DeclarationPath)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := resolve(data)
	if err != nil {
		t.Fatal(err)
	}
	stagePin, err := proof.PinStages(pin, "stages", stages)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := stagePin.Policy(pin)
	if err != nil {
		t.Fatal(err)
	}
	return pin, policy
}

// RunBinding takes the first match in declaration order.
func boundPhase(b proof.StageBinding, o proof.Obligation) string {
	for _, phase := range o.Scope.Phases {
		if slices.Contains(b.Scope.Phases, phase) {
			return phase
		}
	}
	return ""
}

func TestProofStagePolicy(t *testing.T) {
	pin, policy := reviewedStages(t)
	due := map[string]bool{}
	for _, b := range policy.Bindings {
		key := strings.TrimSpace(b.Stage + " " + b.Gate)
		if due[key] || !b.Scope.Required || b.Scope.AfterRelease {
			t.Fatalf("invalid binding %v", b)
		}
		due[key] = true
		want := []string{"check-changed", "shared-input", "claim"}
		switch key {
		case "task-gate check", "take_main", "fulfillment":
			want = append([]string{"check"}, want...)
		case "release":
			want = append([]string{"coverage"}, want...)
		case "task-baseline", "task-witness":
			want = []string{"red"}
		case "task-candidate":
			want = []string{"green"}
		}
		if !slices.Equal(b.Scope.Phases, want) || b.Scope.Fresh {
			t.Fatalf("%s scope %v want %v", key, b.Scope, want)
		}
		for _, o := range pin.Effective.Obligations {
			phase := boundPhase(b, o)
			needed := o.ID == "accepted-claim"
			if slices.Contains(want, "check-changed") {
				needed = o.Recipe != goWhole || slices.Contains(want, "coverage") || slices.Contains(want, "check")
			}
			if !o.Scope.Required || (phase != "") != needed {
				t.Errorf("%s obligation %s in phase %q, needed %v", key, o.ID, phase, needed)
			}
		}
		if key == "take_main" && (len(b.Checks) != 1 || b.Checks[0].Name != "check" || b.Checks[0].Phase != "check") {
			t.Fatal("missing reviewed sync check", b.Checks)
		}
		t.Log(key, b.Scope.Phases)
	}
	stages := []string{
		"integrate",
		"round",
		"task-gate check",
		"task-gate check_changed",
		"task-baseline",
		"task-witness",
		"task-candidate",
		"take_main",
		"release",
		"fulfillment",
	}
	if len(due) != len(stages) {
		t.Fatalf("unexpected stages %v", due)
	}
	for _, stage := range stages {
		if !due[stage] {
			t.Fatalf("missing %s", stage)
		}
	}
	for phase, controls := range map[string]string{
		"check":         "whole-lint whole-race whole-sockets whole-budget coverage-profile coverage-floor proto-breaking schema-diff web-page",
		"coverage":      "whole-lint whole-race whole-sockets whole-budget coverage-profile coverage-floor",
		"check-changed": "postgres-test selected-lint selected-race selected-sockets selected-budget scan-TestHostSeam scan-budget scan-sockets check-changed-test lint-moved-checkout-test reap-test-tmux reap-test-holders",
		"shared-input":  "assembleDebug lintDebug android-jvm-test",
		"claim":         "accepted-claim",
		"red":           "accepted-claim",
		"green":         "accepted-claim",
	} {
		for _, id := range strings.Fields(controls) {
			if !slices.ContainsFunc(
				pin.Effective.Obligations,
				func(o proof.Obligation) bool { return o.ID == id && slices.Contains(o.Scope.Phases, phase) },
			) {
				t.Fatalf("missing %s in %s", id, phase)
			}
		}
	}
	empty := classify(nil, nil)
	shared := classify([]string{"testdata/magnum/binpb/case"}, nil)
	unknown := classify([]string{"nix/module.nix"}, nil)
	if empty.applies(androidName, "assembleDebug", nil) || !shared.applies(androidName, "assembleDebug", nil) ||
		!empty.applies("cleanup", "reap-test-tmux", nil) ||
		len(unknown.gaps) == 0 {
		t.Fatal("incorrect impact classification")
	}
}

func TestAndroidStageInputs(t *testing.T) {
	repo := fixtureRepo(t)
	repo.write(t, "testdata/magnum/binpb/example", "fixture")
	repo.Phase = "shared-input"
	result := repo.discover(t, androidName)
	if len(result.Expected) != 3 {
		t.Fatal(result.Expected)
	}
	for _, name := range []string{"android/", "proto/", "flake.nix", "flake.lock", "shared test fixtures"} {
		if !slices.ContainsFunc(result.Manifest.SelectionBases, func(in *input) bool {
			return in.Name == name && in.Sha256 != "" &&
				(name != "shared test fixtures" || in.Identity == digest("testdata/magnum/binpb/example"))
		}) {
			t.Fatal("unmeasured Android selection", name)
		}
	}
}

// Check both directions so changes to either entry point need a review.
func TestWholeCheckInventory(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("../../justfile")
	if err != nil {
		t.Fatal(err)
	}
	_, deps, found := strings.Cut(string(body), "\ncheck: ")
	if !found {
		t.Fatal("missing check recipe")
	}
	deps, _, _ = strings.Cut(deps, "\n")
	groups := map[string]string{
		"cover":     "whole-race whole-sockets whole-budget coverage-profile coverage-floor",
		"lint":      "whole-lint",
		"sqlc-diff": "sqlc-diff sqlc-generate fresh-schema schema-diff",
		"gen-diff":  "go-generate go-diff android-generate android-diff android-untracked web-generate web-diff web-untracked",
		"web-check": "web-stories web-typecheck web-bundle web-tests",
	}
	var want, got []string
	for _, name := range strings.Fields(deps) {
		if group := groups[name]; group != "" {
			want = append(want, strings.Fields(group)...)
		} else {
			want = append(want, name)
		}
	}
	data, err := os.ReadFile("../../" + proof.DeclarationPath)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := resolve(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, ob := range pin.Effective.Obligations {
		if slices.Contains(ob.Scope.Phases, "check") {
			got = append(got, ob.ID)
		}
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		t.Fatalf("check needs %v, policy has %v", want, got)
	}
}

// An existing pin must retain its assessments. A new pin can move the
// accepted claim to integration only while every other duty survives.
func TestIntegratedClaimPolicy(t *testing.T) {
	pin, policy := reviewedStages(t)
	policy.IntegratedComparisons = true
	if !policy.CanIntegrateClaims(pin) {
		t.Fatal("new project pin must retain the claim through fulfillment")
	}
	policy.IntegratedComparisons = false
	if policy.CanIntegrateClaims(pin) {
		t.Fatal("changed an older pin")
	}
	policy.IntegratedComparisons = true
	for i := range policy.Bindings {
		b := &policy.Bindings[i]
		if b.Stage == "task-gate" {
			continue
		}
		save := *b
		b.Scope.Phases = []string{"check"}
		if policy.CanIntegrateClaims(pin) {
			t.Errorf("lost the claim at %s", b.Stage)
		}
		*b = save
	}
	for i := range pin.Effective.Obligations {
		o := &pin.Effective.Obligations[i]
		if o.ID != "accepted-claim" {
			continue
		}
		o.Scope.Fresh = true
		if policy.CanIntegrateClaims(pin) {
			t.Error("folded an independent sample")
		}
		o.Scope.Fresh = false
		o.Witnesses[0].Artifact = "file"
		if policy.CanIntegrateClaims(pin) {
			t.Error("folded a required artifact")
		}
	}
}
